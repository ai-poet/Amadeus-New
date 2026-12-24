// Command amadeus-nsgo launches the Amadeus desktop shell: a full-window NSGo
// WebView loading the embedded Vue frontend backed by an in-process HTTP/WS
// server and Qwen Realtime voice core.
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
	"strings"
	"syscall"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/web"
)

func main() {
	configPath := flag.String("config", "", "local JSON config (default ~/.amadeus/config.json)")
	webDir := flag.String("web", "", "optional directory overriding embedded web/dist")
	// Keep the default on loopback: the local API has no authentication
	// (see warnIfExposed).
	listenAddr := flag.String("listen", "127.0.0.1:0", "local HTTP/WS listen address (loopback recommended; non-loopback is logged as a warning)")
	flag.Parse()

	webFS, err := resolveWebFS(*webDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "amadeus-nsgo:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := appserver.Start(ctx, appserver.Options{
		ConfigProvider: config.LocalConfigProvider{Path: *configPath},
		WebFS:          webFS,
		ListenAddr:     *listenAddr,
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
	warnIfExposed(*listenAddr)
	if err := desktopLibsCheck(); err != nil {
		fmt.Fprintf(os.Stderr, "amadeus-nsgo: %v\n", err)
		fmt.Fprintf(os.Stderr, "amadeus-nsgo: 无法打开桌面窗口；本地 UI 已在 %s 提供，可用同一机器的浏览器打开。\n", srv.URL)
		os.Exit(1)
	}
	nsgo.Run(newRoot(srv.URL, srv.AutoLoginScript()), nsgo.WindowSize(430, 900))
}

// warnIfExposed logs a warning when the -listen address binds beyond loopback.
// The local HTTP/WS API has no authentication (any login is accepted, the raw
// local config is exposed and the realtime voice session is bridged), so it
// must stay on the loopback interface unless the user explicitly opts into
// LAN exposure. The flag value is checked rather than the bound address: the
// app doesn't expose the resolved address, and an empty host (":8080") means
// all interfaces.
func warnIfExposed(listenAddr string) {
	host, _, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		host = listenAddr // no port: a bare host or IP
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		log.Printf("WARNING: amadeus-nsgo: -listen %q binds on all interfaces; the local API has no authentication, do not expose it to untrusted networks", listenAddr)
		return
	}
	if strings.EqualFold(host, "localhost") {
		return
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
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

func newRoot(url, initJS string) func(*core.Scope) core.Node {
	return func(*core.Scope) core.Node {
		return core.WebView{
			Source:                          core.WebSrc(url),
			InjectedJavaScriptBeforeContent: initJS,
			Media:                           core.WebMicrophone | core.WebCamera,
			AllowNavigation:                 []string{"127.0.0.1", "localhost"},
			Style: core.Style{
				Width:  core.Pct(100),
				Height: core.Pct(100),
			},
			OnError: func(err error) {
				log.Printf("amadeus-nsgo: webview error: %v", err)
			},
		}
	}
}
