// Command amadeus-nsgo launches the Amadeus five-platform hybrid shell:
// a full-window NSGo WebView loading the embedded Vue frontend backed by an
// in-process HTTP/WS server (Cloud Proxy + Local BYOK dual mode), built-in MCP
// server, local reminder scheduler, and cross-platform native capabilities bridge.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"strings"

	"github.com/nsgo-dev/nsgo"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

const (
	defaultListenAddr = "127.0.0.1:39200"
	appVersion        = "2.0.0-alpha-6"
	appBuild          = "205"
)

func main() {
	diag.Configure(appBuild, host.CurrentPlatform(), os.Stderr)
	// Third-party default loggers can include request data and source paths.
	log.SetOutput(io.Discard)
	var journal *bootJournal
	defer func() {
		if recover() != nil {
			journal.fail("panic")
			diag.Crash("boot", "panic")
			os.Exit(1)
		}
	}()
	flags := flag.NewFlagSet("amadeus-nsgo", flag.ContinueOnError)
	// The flag package echoes bad arguments on parse errors.
	flags.SetOutput(io.Discard)
	localDiagnostics := flags.Bool("local-diagnostics", false, "save redacted diagnostics locally for this run")
	configPath := flags.String("config", "", "local JSON config (desktop default ~/.amadeus/config.json, mobile DataDir/config.json)")
	webDir := flags.String("web", "", "optional directory overriding embedded web/dist")
	listenAddr := flags.String("listen", defaultListenAddr, "local HTTP/WS listen address (loopback recommended; falls back to 127.0.0.1:0 if busy)")
	backendMode := flags.String("mode", appserver.BackendModeAuto, "backend mode: auto (local when apiKey present else cloud), cloud, or local")
	cloudURL := flags.String("cloud-url", "", "override the cloud manager URL (default "+appserver.DefaultCloudManagerURL+"; env AMADEUS_CLOUD_MANAGER_URL)")
	cloudWS := flags.String("cloud-ws", "", "override the cloud WebSocket URL (default "+appserver.DefaultCloudWSURL+"; env AMADEUS_CLOUD_WS_URL)")
	noTray := flags.Bool("no-tray", false, "disable desktop system tray hide-on-close")
	screenFallback := flags.Bool("screen-fallback", false, "reserved for P4-2 screen capture fallback")
	controlDryRun := flags.Bool("control-debug-dry-run", false, "reserved for P4-2 input control dry-run mode")
	screenAware := flags.Bool("screen-aware", false, "enable the 2-2 lightweight screen awareness (frontmost app name + full screen + idle seconds; no screenshots, no window titles). Also AMADEUS_SCREEN_AWARE=1; off by default and needs fun.screenAware.enabled=true")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			flags.SetOutput(os.Stdout)
			flags.Usage()
			return
		}
		diag.Crash("boot", "invalid_flags")
		os.Exit(2)
	}

	// 2-2 启动开关：-screen-aware 或 AMADEUS_SCREEN_AWARE=1，默认关（关时不调用任何
	// 前台/空闲 API）。这里只记录开关；真正读取还要 fun.screenAware.enabled=true。
	screenAwareLaunchEnabled = resolveScreenAwareLaunch(*screenAware, os.Getenv)

	if *screenFallback {
		diag.Warn("boot", "screen_fallback_ignored")
	}
	if *controlDryRun {
		diag.Warn("boot", "dry_run_ignored")
	}

	// D-01：-cloud-url / -cloud-ws 或 AMADEUS_CLOUD_MANAGER_URL / AMADEUS_CLOUD_WS_URL。
	cloudManagerURL, cloudWSURL, err := resolveCloudOverrides(*cloudURL, *cloudWS, os.Getenv)
	if err != nil {
		diag.Crash("boot", "invalid_cloud_override")
		os.Exit(2)
	}

	// Mobile obtains its private DataDir only once NSGo has started.
	if !isMobileOS() {
		journal = beginBoot(hostStateDir(""))
		journal.stage(bootLibs)
	}
	if err := desktopLibsCheck(); err != nil {
		journal.fail("desktop_libs_missing")
		diag.Crash("boot", "desktop_libs_missing")
		os.Exit(1)
	}
	if cloudManagerURL != "" || cloudWSURL != "" {
		diag.Info("boot", "cloud_override")
	}

	setupUpdateTransport()
	nsgo.Run(makeApp(appOptions{
		journal:          journal,
		ConfigPath:       *configPath,
		LocalDiagnostics: *localDiagnostics,
		WebDir:           *webDir,
		ListenAddr:       *listenAddr,
		BackendMode:      *backendMode,
		CloudManagerURL:  cloudManagerURL,
		CloudWSURL:       cloudWSURL,
		NoTray:           *noTray,
	}), platformWindowOptions()...)
}

func startAppServer(ctx context.Context, addr string, opts appserver.Options) (*appserver.Server, string, error) {
	opts.ListenAddr = addr
	srv, err := appserver.Start(ctx, opts)
	if err == nil {
		return srv, srv.Addr, nil
	}
	if fallback, _, ok := fallbackListenAddr(addr, err); ok {
		diag.Warn("boot", "port_busy")
		opts.ListenAddr = fallback
		srv, err2 := appserver.Start(ctx, opts)
		if err2 == nil {
			return srv, srv.Addr, nil
		}
		return nil, "", err2
	}
	return nil, "", err
}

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

func warnIfExposed(listenAddr string) {
	h, _, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		h = listenAddr
	}
	h = strings.Trim(h, "[]")
	if h == "" {
		diag.Warn("boot", "unauthenticated_all_interfaces")
		return
	}
	if strings.EqualFold(h, "localhost") {
		return
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return
	}
	diag.Warn("boot", "unauthenticated_non_loopback")
}

func resolveWebFS(webDir string) (fs.FS, error) {
	if webDir != "" {
		return os.DirFS(webDir), nil
	}
	return web.Dist()
}
