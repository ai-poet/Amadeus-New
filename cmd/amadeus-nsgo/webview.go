package main

import (
	"log"

	"github.com/nsgo-dev/nsgo/core"
)

type webviewConfig struct {
	OnMessage      func(string)
	OnMessageFrom  func(core.WebMessage)
	MessageOrigins []string
	Ref            *core.Ref
	OnOpenWindow   func(core.WebWindowRequest)
	OnLoad         func(core.WebNavigation)
}

type webviewOpt func(*webviewConfig)

func withWebViewMessageFrom(fn func(core.WebMessage)) webviewOpt {
	return func(c *webviewConfig) { c.OnMessageFrom = fn }
}

func withWebViewMessageOrigins(origins []string) webviewOpt {
	return func(c *webviewConfig) { c.MessageOrigins = origins }
}

func withWebViewRef(ref *core.Ref) webviewOpt {
	return func(c *webviewConfig) { c.Ref = ref }
}

func withWebViewOpenWindow(fn func(core.WebWindowRequest)) webviewOpt {
	return func(c *webviewConfig) { c.OnOpenWindow = fn }
}

func withWebViewOnLoad(fn func(core.WebNavigation)) webviewOpt {
	return func(c *webviewConfig) { c.OnLoad = fn }
}

// newRoot builds the root WebView component. Calling newRoot(url, initJS) with
// no extra options remains compatible with existing unit tests and nil scopes.
func newRoot(url, initJS string, opts ...webviewOpt) func(*core.Scope) core.Node {
	var cfg webviewConfig
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}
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
			OnMessage:      cfg.OnMessage,
			OnMessageFrom:  cfg.OnMessageFrom,
			MessageOrigins: cfg.MessageOrigins,
			OnOpenWindow:   cfg.OnOpenWindow,
			OnLoad:         cfg.OnLoad,
			Ref:            cfg.Ref,
			OnError: func(err error) {
				log.Printf("amadeus-nsgo: webview error: %v", err)
			},
		}
	}
}
