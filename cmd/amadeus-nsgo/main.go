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
	sc := loadInitialSystemCapabilities(ctx, provider)
	var capsHolder atomic.Pointer[config.SystemCapabilities]
	capsCopy := sc
	capsHolder.Store(&capsCopy)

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
				return p.Reminders.Enabled
			}
			return true
		},
		Sound: func() bool {
			if p := capsHolder.Load(); p != nil {
				return p.Reminders.Sound
			}
			return true
		},
		MissedPolicy: sc.Reminders.MissedPolicy,
		OnChange: func() {
			log.Printf("amadeus-nsgo: reminders updated (total=%d)", len(reminderSvc.List()))
		},
		OnLog: log.Printf,
	})
	if err := reminderSvc.Load(); err != nil {
		log.Printf("amadeus-nsgo: load reminders warning: %v", err)
	}
	reminderSvc.Start()
	defer reminderSvc.Close()

	mcpReg := mcp.NewRegistry()
	mcp.RegisterReminderTools(mcpReg, reminderMCPAdapter{svc: reminderSvc}, func() bool {
		if p := capsHolder.Load(); p != nil {
			return p.Reminders.Enabled
		}
		return true
	})
	mcpSrv := mcp.NewServer(mcp.ServerOptions{
		Registry:        mcpReg,
		ServerName:      sc.MCP.ServerName,
		ServerVersion:   sc.MCP.ServerVersion,
		ProtocolVersion: sc.MCP.ProtocolVersion,
		Enabled: func() bool {
			if p := capsHolder.Load(); p != nil {
				return p.MCP.Enabled
			}
			return true
		},
		OnLog: log.Printf,
	})
	mcpClient := mcp.NewClient(mcpSrv)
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
		provider:       provider,
		capsHolder:     &capsHolder,
		reminders:      reminderSvc,
		mcpRegistry:    mcpReg,
		mcpServer:      mcpSrv,
		mcpInitialized: mcpInitOK,
		mcpLastErr:     mcpLastErr,
		scopeHost:      scopeHost,
		platform:       host.CurrentPlatform(),
	}

	resolvedListen, note := resolveListenAddr(*listenAddr, func(a string) (net.Listener, error) {
		return net.Listen("tcp", a)
	})
	if note != "" {
		log.Printf("amadeus-nsgo: %s", note)
	}

	srv, err := appserver.Start(ctx, appserver.Options{
		ConfigProvider: provider,
		WebFS:          webFS,
		ListenAddr:     resolvedListen,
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
		AppVersion: sc.MCP.ServerVersion,
		DeviceID:   "amadeus-nsgo",
	})
	initJS := srv.AutoLoginScript() + "\n" + bridgeJS

	nsgo.Run(makeApp(appOptions{
		URL:       srv.URL,
		InitJS:    initJS,
		NoTray:    *noTray,
		ScopeHost: scopeHost,
		SysHost:   sysHost,
	}), nsgo.WindowSize(430, 900))
}

func loadInitialSystemCapabilities(ctx context.Context, provider config.LocalConfigProvider) config.SystemCapabilities {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cfg, err := provider.GetUserConfigWithContext(readCtx, config.UserConfigRequest{DeviceID: "amadeus-nsgo", AgentID: "local"})
	if err != nil {
		log.Printf("amadeus-nsgo: using default systemCapabilities (%v)", err)
		return config.DefaultSystemCapabilities()
	}
	return cfg.SystemCapabilities.Normalized()
}

// resolveListenAddr checks whether addr can be bound; if a fixed port is busy,
// it falls back to 127.0.0.1:0 with an explanatory Chinese note.
func resolveListenAddr(addr string, listenFn func(string) (net.Listener, error)) (string, string) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return "127.0.0.1:0", ""
	}
	hostPart, port, err := net.SplitHostPort(trimmed)
	if err != nil || port == "" || port == "0" {
		return trimmed, ""
	}
	ln, err := listenFn(trimmed)
	if err == nil {
		_ = ln.Close()
		return trimmed, ""
	}
	fallback := "127.0.0.1:0"
	if hostPart != "" && hostPart != "127.0.0.1" && !strings.EqualFold(hostPart, "localhost") {
		fallback = net.JoinHostPort(hostPart, "0")
	}
	return fallback, fmt.Sprintf("端口 %s 被占用，回退随机端口（localStorage 可能无法跨重启保留）", port)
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
