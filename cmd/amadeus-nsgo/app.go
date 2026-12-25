package main

import (
	"fmt"
	"log"
	"strings"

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
}

func makeApp(opts appOptions) func(cx *core.Scope) {
	return func(cx *core.Scope) {
		var tray *desktop.Tray
		ref := &core.Ref{}

		trayVisible := func() bool {
			return !opts.NoTray && tray != nil && tray.Visible()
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

		showWindow := func() {
			if w := cx.MainWindow(); w != nil {
				w.Show()
				w.Focus()
			}
		}
		navigateTo := func(path string) {
			expr := fmt.Sprintf(`(()=>{try{window.dispatchEvent(new CustomEvent("amadeus:navigate",{detail:{path:%q}}))}catch(_){}})()`, path)
			ref.Evaluate(expr, nil)
		}

		if !opts.NoTray {
			tray = setupTray(cx, showWindow, navigateTo)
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
			withWebViewOnLoad(func(core.WebNavigation) {}),
			withWebViewMessageFrom(func(msg core.WebMessage) {
				// Run off the engine goroutine so ScopeHost calls using cx.Post never deadlock.
				go bridge.HandleMessage(msg.Origin, msg.Data)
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
	}
}
