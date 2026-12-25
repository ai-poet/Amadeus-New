package main

import (
	"log"
	"strings"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

type appOptions struct {
	URL       string
	InitJS    string
	NoTray    bool
	ScopeHost *ScopeHost
	SysHost   *shellSystemHost
	// Reminders is started (missed catch-up + scheduling) once the desktop host
	// scope is attached: notifying before the NSGo scope exists always fails and
	// would consume missed one-time reminders without showing anything.
	Reminders reminderStarter
}

// reminderStarter is the subset of the reminder service the app lifecycle drives.
type reminderStarter interface {
	Start()
}

// makeApp builds the NSGo App callback. The returned func runs on the engine
// (graph) goroutine and must not block on ScopeHost calls that Post back to it.
func makeApp(opts appOptions) func(cx *core.Scope) {
	return func(cx *core.Scope) {
		ref := &core.Ref{}
		nav := newNavDispatcher()

		// trayOK is true when the tray icon exists and is currently visible. It
		// is maintained on the engine goroutine (tray.Visible() reads a Signal
		// and must only be called there) and read from any goroutine through an
		// atomic snapshot (ScopeHost.TrayVisible / capabilities HTTP).
		var trayOK atomic.Bool
		trayVisible := func() bool {
			return trayOK.Load()
		}

		if opts.ScopeHost != nil {
			opts.ScopeHost.Attach(opsFromScope(cx, trayVisible))
		}

		bridge := host.NewBridge(host.BridgeOptions{
			Host:         opts.ScopeHost,
			Capabilities: opts.SysHost.Capabilities,
			Send: func(msg []byte) {
				payload := string(msg)
				cx.Post(func() {
					ref.PostMessage(payload)
				})
			},
			OnLog: log.Printf,
		})
		if opts.SysHost != nil {
			opts.SysHost.setBridge(bridge)
		}

		showWindow := func() {
			if w := cx.MainWindow(); w != nil {
				w.Show()
				w.Focus()
			}
		}
		navigateTo := func(path string) {
			// Keep the pending path in the host (engine-side queue) until a
			// page reports the navigation was applied: a click can arrive
			// before the page (or the next document after a reload) exists, and
			// Ref.Evaluate(expr, nil) is a no-op, so the script is injected with
			// Ref.InjectJavaScript and re-sent on every page load.
			nav.set(path)
			nav.send(ref)
		}

		var tray *desktop.Tray
		if !opts.NoTray {
			tray = setupTray(cx, showWindow, navigateTo)
		}
		// Track the tray's visibility reactively. The effect runs on the engine
		// goroutine, so reading tray.Visible() here is legal; every other
		// goroutine only sees the atomic snapshot.
		if tray != nil {
			cx.Effect(func() {
				trayOK.Store(tray.Visible())
			})
		} else {
			trayOK.Store(false)
		}

		cx.OnNotificationPress(func(id string) {
			if strings.HasPrefix(id, "amadeus:reminder:") {
				showWindow()
				navigateTo("/reminders")
			}
		})

		root := newRoot(
			opts.URL,
			opts.InitJS,
			withWebViewRef(ref),
			withWebViewMessageFrom(func(msg core.WebMessage) {
				// A navigation acknowledgement from the page (amadeus.navigate.ack)
				// clears the host-side pending path.
				if nav.handleMessage(msg.Data) {
					return
				}
				// Run off the engine goroutine so ScopeHost calls using cx.Post never deadlock.
				go bridge.HandleMessage(msg.Origin, msg.Data)
			}),
			withWebViewOnLoad(func(_ core.WebNavigation) {
				// A (new) document is loaded: re-send the pending navigation so a
				// click that arrived before the page existed is not lost.
				nav.send(ref)
			}),
			withWebViewOpenWindow(func(req core.WebWindowRequest) {
				if req.UserInitiated && host.AllowedURL(req.URL) {
					cx.OpenURL(req.URL, nil)
				}
			}),
		)

		nsgo.SetMainView(cx, root)

		if w := cx.MainWindow(); w != nil {
			w.OnClosing(cx, func(c *core.WindowClosing) {
				if !opts.NoTray && tray != nil && tray.Visible() {
					c.Cancel()
					w.Hide()
				}
			})
		}

		// The host is attached now: start reminder scheduling and missed-reminder
		// catch-up off the engine goroutine (Notifying blocks on Scope.Post).
		if opts.Reminders != nil {
			go opts.Reminders.Start()
		}
	}
}
