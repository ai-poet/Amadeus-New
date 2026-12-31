// Command amadeus-nsgo launches the Amadeus five-platform hybrid shell:
// a full-window NSGo WebView loading the embedded Vue frontend backed by an
// in-process HTTP/WS server (Cloud Proxy + Local BYOK dual mode), built-in MCP
// server, local reminder scheduler, and cross-platform native capabilities bridge.
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"strings"

	"github.com/nsgo-dev/nsgo"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/web"
)

const (
	defaultListenAddr = "127.0.0.1:39200"
	appVersion        = "2.0.0-alpha-5"
	appBuild          = "204"
)

func main() {
	configPath := flag.String("config", "", "local JSON config (desktop default ~/.amadeus/config.json, mobile DataDir/config.json)")
	webDir := flag.String("web", "", "optional directory overriding embedded web/dist")
	listenAddr := flag.String("listen", defaultListenAddr, "local HTTP/WS listen address (loopback recommended; falls back to 127.0.0.1:0 if busy)")
	backendMode := flag.String("mode", appserver.BackendModeAuto, "backend mode: auto (local when apiKey present else cloud), cloud, or local")
	cloudURL := flag.String("cloud-url", "", "override the cloud manager URL (default "+appserver.DefaultCloudManagerURL+"; env AMADEUS_CLOUD_MANAGER_URL)")
	cloudWS := flag.String("cloud-ws", "", "override the cloud WebSocket URL (default "+appserver.DefaultCloudWSURL+"; env AMADEUS_CLOUD_WS_URL)")
	noTray := flag.Bool("no-tray", false, "disable desktop system tray hide-on-close")
	screenFallback := flag.Bool("screen-fallback", false, "reserved for P4-2 screen capture fallback")
	controlDryRun := flag.Bool("control-debug-dry-run", false, "reserved for P4-2 input control dry-run mode")
	screenAware := flag.Bool("screen-aware", false, "enable the 2-2 lightweight screen awareness (frontmost app name + full screen + idle seconds; no screenshots, no window titles). Also AMADEUS_SCREEN_AWARE=1; off by default and needs fun.screenAware.enabled=true")
	flag.Parse()

	// 2-2 启动开关：-screen-aware 或 AMADEUS_SCREEN_AWARE=1，默认关（关时不调用任何
	// 前台/空闲 API）。这里只记录开关；真正读取还要 fun.screenAware.enabled=true。
	screenAwareLaunchEnabled = resolveScreenAwareLaunch(*screenAware, os.Getenv)

	if *screenFallback {
		log.Printf("amadeus-nsgo: -screen-fallback ignored (P4-2 screen capture not yet delivered)")
	}
	if *controlDryRun {
		log.Printf("amadeus-nsgo: -control-debug-dry-run ignored (P4-2 input control not yet delivered)")
	}

	// D-01：-cloud-url / -cloud-ws 或 AMADEUS_CLOUD_MANAGER_URL / AMADEUS_CLOUD_WS_URL。
	cloudManagerURL, cloudWSURL, err := resolveCloudOverrides(*cloudURL, *cloudWS, os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "amadeus-nsgo: %v\n", err)
		os.Exit(2)
	}

	if err := desktopLibsCheck(); err != nil {
		fmt.Fprintf(os.Stderr, "amadeus-nsgo: %v\n", err)
		os.Exit(1)
	}
	if cloudManagerURL != "" || cloudWSURL != "" {
		log.Printf("amadeus-nsgo: cloud override: manager=%s ws=%s",
			firstNonBlank(cloudManagerURL, appserver.DefaultCloudManagerURL),
			firstNonBlank(cloudWSURL, appserver.DefaultCloudWSURL))
	}

	nsgo.Run(makeApp(appOptions{
		ConfigPath:      *configPath,
		WebDir:          *webDir,
		ListenAddr:      *listenAddr,
		BackendMode:     *backendMode,
		CloudManagerURL: cloudManagerURL,
		CloudWSURL:      cloudWSURL,
		NoTray:          *noTray,
	}), platformWindowOptions()...)
}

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
