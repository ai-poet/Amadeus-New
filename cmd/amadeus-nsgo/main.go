// Command amadeus-nsgo launches the Amadeus desktop shell: a full-window NSGo
// WebView loading the embedded Vue frontend backed by an in-process HTTP/WS
// server, built-in MCP server, local reminder scheduler, and Qwen Realtime voice core.
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nsgo-dev/nsgo"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/web"
)

const defaultListenAddr = "127.0.0.1:39200"

// appVersion is the application version exposed to the page (window.__AMADEUS_NATIVE__.info.version).
// It is independent from systemCapabilities.mcp.serverVersion, which is the built-in MCP server's version.
const appVersion = "0.1.0"

func main() {
	configPath := flag.String("config", "", "local JSON config (default ~/.amadeus/config.json)")
	webDir := flag.String("web", "", "optional directory overriding embedded web/dist")
	listenAddr := flag.String("listen", defaultListenAddr, "local HTTP/WS listen address (loopback recommended; falls back to 127.0.0.1:0 if busy)")
	noTray := flag.Bool("no-tray", false, "disable system tray hide-on-close (closing the window exits immediately)")
	screenFallback := flag.Bool("screen-fallback", false, "reserved for P3-P1 screen capture fallback command (not implemented in P3-P0)")
	controlDryRun := flag.Bool("control-debug-dry-run", false, "reserved for P3-P2 input control dry-run mode (not implemented in P3-P0)")
	flag.Parse()

	if *screenFallback {
		log.Printf("amadeus-nsgo: -screen-fallback ignored (P3-P1 screen capture is not implemented in P3-P0)")
	}
	if *controlDryRun {
		log.Printf("amadeus-nsgo: -control-debug-dry-run ignored (P3-P2 input control is not implemented in P3-P0)")
	}

	webFS, err := resolveWebFS(*webDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "amadeus-nsgo:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	provider := config.LocalConfigProvider{Path: *configPath}
	sc, configInvalid, configProblem := loadInitialSystemCapabilities(ctx, provider)
	// capsHolder publishes an immutable capabilities snapshot
	// (capabilitiesState) with ONE Store, so tools/list, tools/call and the
	// tool gates all see one single config generation: revision and content
	// can never be observed half-published.
	var capsHolder atomic.Pointer[capabilitiesState]
	capsHolder.Store(newCapabilitiesState(sc, 0))

	token, err := host.NewToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, "amadeus-nsgo: generate bridge token:", err)
		os.Exit(1)
	}

	var sysHost *shellSystemHost
	scopeHost := newScopeHost(func() host.CapabilitiesSnapshot {
		if sysHost != nil {
			return sysHost.Capabilities()
		}
		return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: host.CurrentPlatform()}
	})

	var reminderSvc *system.ReminderService
	reminderSvc = system.NewReminderService(system.ReminderOptions{
		Host: host.NewReminderHost(scopeHost),
		Path: sc.Reminders.PersistTo,
		Enabled: func() bool {
			if p := capsHolder.Load(); p != nil {
				return p.caps.Reminders.Enabled
			}
			return true
		},
		Sound: func() bool {
			if p := capsHolder.Load(); p != nil {
				return p.caps.Reminders.Sound
			}
			return true
		},
		MissedPolicy: sc.Reminders.MissedPolicy,
		OnChange: func() {
			reminders := reminderSvc.List()
			log.Printf("amadeus-nsgo: reminders updated (total=%d)", len(reminders))
			emitReminderChanged(reminders)
		},
		OnDeliveryFailed: func(id string) {
			log.Printf("amadeus-nsgo: reminder %s notification failed", id)
			emitReminderDeliveryFailed(id)
		},
		OnLog: log.Printf,
	})
	if configInvalid {
		// The local config is invalid: do not touch the (default-path) reminders
		// file at all — no Load, no Start, no missed catch-up persist. Reminder
		// writes are refused by the system host until the config is fixed.
		log.Printf("amadeus-nsgo: local config is invalid; reminder storage is left untouched until it is fixed")
	} else if err := reminderSvc.Load(); err != nil {
		// Load keeps the previous (empty) list and reports the parse/read error;
		// the reminder service stays read-only for the corrupt file until it is fixed.
		log.Printf("amadeus-nsgo: load reminders warning: %v", err)
	}
	// Scheduling and missed-reminder catch-up start only after the desktop host
	// scope is attached (see makeApp): notifying before the NSGo scope exists
	// would always fail and the once-reminder would already be marked fired.
	defer reminderSvc.Close()

	mcpReg := mcp.NewRegistry()
	// captureCaps loads the published capabilities SNAPSHOT (revision + caps
	// in one immutable object, published with a single atomic Store). The MCP
	// server calls it once at the start of every tools/list / tools/call and
	// pins the result in the request context; the MCP switch and every tool
	// gate below resolve the SAME pinned snapshot, so one reply can never mix
	// two config generations.
	captureCaps := func() any {
		if st := capsHolder.Load(); st != nil {
			return st
		}
		return newCapabilitiesState(config.DefaultSystemCapabilities(), 0)
	}
	// pinnedCaps resolves the capabilities from the generation pinned for the
	// current request (falling back to the live snapshot outside a request).
	pinnedCaps := func(ctx context.Context) config.SystemCapabilities {
		gen, ok := mcp.Pinned(ctx)
		if ok {
			if st, isState := gen.(*capabilitiesState); isState && st != nil {
				return st.caps
			}
		}
		if st, isState := captureCaps().(*capabilitiesState); isState && st != nil {
			return st.caps
		}
		return config.DefaultSystemCapabilities()
	}
	mcp.RegisterReminderTools(mcpReg, reminderMCPAdapter{svc: reminderSvc}, mcp.PinningGate(func(gen any, pinned bool) bool {
		if pinned {
			if st, isState := gen.(*capabilitiesState); isState && st != nil {
				return st.caps.Reminders.Enabled
			}
		}
		if st := capsHolder.Load(); st != nil {
			return st.caps.Reminders.Enabled
		}
		return true
	}))
	mcpSrv := mcp.NewServer(mcp.ServerOptions{
		Registry:        mcpReg,
		ServerName:      sc.MCP.ServerName,
		ServerVersion:   sc.MCP.ServerVersion,
		ProtocolVersion: sc.MCP.ProtocolVersion,
		Capture:         captureCaps,
		EnabledCtx: func(ctx context.Context) bool {
			return pinnedCaps(ctx).MCP.Enabled
		},
		OnLog: log.Printf,
	})
	mcpClient := mcp.NewClientWithOptions(mcp.ClientOptions{
		Server: mcpSrv,
		// Surface protocol anomalies (e.g. a dropped unsolicited reverse request).
		OnLog: log.Printf,
	})
	defer mcpClient.Close()

	mcpInitOK := false
	mcpLastErr := ""
	initCtx, initCancel := context.WithTimeout(ctx, 3*time.Second)
	if err := mcpClient.Initialize(initCtx); err != nil {
		mcpLastErr = err.Error()
		log.Printf("amadeus-nsgo: local MCP initialize warning: %v", err)
	} else {
		mcpInitOK = true
		if tools, err := mcpClient.ListTools(initCtx); err != nil {
			mcpLastErr = err.Error()
			log.Printf("amadeus-nsgo: local MCP tools/list warning: %v", err)
		} else {
			log.Printf("amadeus-nsgo: built-in MCP ready (%d tools)", len(tools))
		}
	}
	initCancel()

	sysHost = &shellSystemHost{
		provider:      provider,
		capsHolder:    &capsHolder,
		reminders:     reminderSvc,
		mcpRegistry:   mcpReg,
		mcpServer:     mcpSrv,
		mcpClient:     mcpClient,
		scopeHost:     scopeHost,
		platform:      host.CurrentPlatform(),
		configInvalid: configInvalid,
		configProblem: configProblem,
	}
	sysHost.setMCPState(mcpInitOK, mcpLastErr)
	emitReminderChanged = sysHost.emitRemindersChanged
	emitReminderDeliveryFailed = sysHost.emitDeliveryFailed

	srv, resolvedListen, err := startAppServer(ctx, *listenAddr, appserver.Options{
		ConfigProvider: provider,
		WebFS:          webFS,
		SystemHost:     sysHost,
		SystemToken:    token,
		SessionOptions: session.Options{MCP: mcpClient},
		Platform:       host.CurrentPlatform(),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "amadeus-nsgo:", err)
		os.Exit(1)
	}
	defer func() {
		if err := srv.Close(); err != nil {
			log.Printf("amadeus-nsgo: server shutdown: %v", err)
		}
	}()

	log.Printf("amadeus-nsgo: serving UI at %s", srv.URL)
	warnIfExposed(resolvedListen)
	if err := desktopLibsCheck(); err != nil {
		fmt.Fprintf(os.Stderr, "amadeus-nsgo: %v\n", err)
		fmt.Fprintf(os.Stderr, "amadeus-nsgo: 无法打开桌面窗口；本地 UI 已在 %s 提供，可用同一机器的浏览器打开。\n", srv.URL)
		os.Exit(1)
	}

	bridgeJS := NativeBridgeScript(BridgeScriptOptions{
		Version:    host.FormatVersion,
		Platform:   host.CurrentPlatform(),
		Token:      token,
		OS:         runtime.GOOS,
		AppVersion: appVersion,
		DeviceID:   "amadeus-nsgo",
	})
	initJS := srv.AutoLoginScript() + "\n" + bridgeJS

	var remindersStarter reminderStarter = reminderSvc
	if configInvalid {
		// Invalid config: never start reminder scheduling/catch-up (default
		// storage path would be consumed and persisted).
		remindersStarter = nil
	}
	nsgo.Run(makeApp(appOptions{
		URL:       srv.URL,
		InitJS:    initJS,
		NoTray:    *noTray,
		ScopeHost: scopeHost,
		SysHost:   sysHost,
		Reminders: remindersStarter,
	}), nsgo.WindowSize(430, 900))
}

// loadInitialSystemCapabilities reads systemCapabilities from the local config.
//
// A missing config file (first run) or a config without systemCapabilities uses
// the defaults. A config that exists but cannot be parsed/validated (e.g. a
// nested unknown key now rejected by the strict decoder) must NOT silently fall
// back to defaults, which would re-enable switches the user explicitly turned
// off: it returns fail-safe capabilities (every switch off) and configInvalid,
// so the host refuses capability writes until the file is fixed (otherwise a
// later PUT would persist the defaults over the user's settings).
func loadInitialSystemCapabilities(ctx context.Context, provider config.LocalConfigProvider) (sc config.SystemCapabilities, invalid bool, problem string) {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cfg, err := provider.GetUserConfigWithContext(readCtx, config.UserConfigRequest{DeviceID: "amadeus-nsgo", AgentID: "local"})
	if err != nil {
		path, perr := provider.ResolvedPath()
		if perr == nil {
			if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
				log.Printf("amadeus-nsgo: no local config yet, using default systemCapabilities (%v)", err)
				return config.DefaultSystemCapabilities(), false, ""
			}
		}
		log.Printf("amadeus-nsgo: local config is invalid (%v); systemCapabilities are disabled until it is fixed", err)
		return failSafeSystemCapabilities(), true, err.Error()
	}
	return cfg.SystemCapabilities.Normalized(), false, ""
}

// failSafeSystemCapabilities switches every gated capability off: used while the
// local config cannot be read, so nothing (reminder catch-up, MCP tools) runs
// on assumptions the user may have explicitly disabled.
func failSafeSystemCapabilities() config.SystemCapabilities {
	sc := config.DefaultSystemCapabilities()
	sc.ScreenCapture.Enabled = false
	sc.InputControl.Enabled = false
	sc.Reminders.Enabled = false
	sc.MCP.Enabled = false
	return sc
}

// startAppServer binds the local appserver to addr without probing and
// re-binding: the first net.Listen is the real bind. Only when that fixed-port
// bind fails with EADDRINUSE (another process holds the port) does it retry on
// an ephemeral port and log the Chinese note; any other listen error is returned.
func startAppServer(ctx context.Context, addr string, opts appserver.Options) (*appserver.Server, string, error) {
	opts.ListenAddr = addr
	srv, err := appserver.Start(ctx, opts)
	if err == nil {
		return srv, srv.Addr, nil
	}
	if fallback, note, ok := fallbackListenAddr(addr, err); ok {
		log.Printf("amadeus-nsgo: %s", note)
		opts.ListenAddr = fallback
		srv, err2 := appserver.Start(ctx, opts)
		if err2 == nil {
			// Report the port actually bound (an ephemeral ":0" becomes a real port).
			return srv, srv.Addr, nil
		}
		return nil, "", err2
	}
	return nil, "", err
}

// fallbackListenAddr decides whether a failed bind on addr should fall back to an
// ephemeral port. Only address-in-use errors qualify; invalid addresses,
// permission problems, etc. are reported as-is.
func fallbackListenAddr(addr string, err error) (string, string, bool) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" || err == nil {
		return "", "", false
	}
	if !isAddrInUse(err) {
		return "", "", false
	}
	hostPart, port, splitErr := net.SplitHostPort(trimmed)
	if splitErr != nil || port == "" || port == "0" {
		return "", "", false
	}
	fallback := "127.0.0.1:0"
	if hostPart != "" && hostPart != "127.0.0.1" && !strings.EqualFold(hostPart, "localhost") {
		fallback = net.JoinHostPort(hostPart, "0")
	}
	return fallback, fmt.Sprintf("端口 %s 被占用，回退随机端口（localStorage 可能无法跨重启保留）", port), true
}

// isAddrInUse reports whether err is a bind failure caused by an address already in use.
// The platform errno check is authoritative on every OS (Windows uses
// WSAEADDRINUSE 10048, not the POSIX value); the message check is only a
// fallback for wrapped errors whose errno was lost.
func isAddrInUse(err error) bool {
	if err == nil {
		return false
	}
	if addrInUseErrno(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") || strings.Contains(msg, "only one usage of each socket address")
}

// warnIfExposed logs a warning when the -listen address binds beyond loopback.
func warnIfExposed(listenAddr string) {
	h, _, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		h = listenAddr
	}
	h = strings.Trim(h, "[]")
	if h == "" {
		log.Printf("WARNING: amadeus-nsgo: -listen %q binds on all interfaces; the local API has no authentication, do not expose it to untrusted networks", listenAddr)
		return
	}
	if strings.EqualFold(h, "localhost") {
		return
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return
	}
	log.Printf("WARNING: amadeus-nsgo: -listen %q is not a loopback address; the local API has no authentication and will be reachable from the network", listenAddr)
}

func resolveWebFS(webDir string) (fs.FS, error) {
	if webDir != "" {
		return os.DirFS(webDir), nil
	}
	return web.Dist()
}
