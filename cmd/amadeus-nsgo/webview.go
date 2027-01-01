package main

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/diag"
)

type webviewConfig struct {
	OnMessage       func(string)
	OnMessageFrom   func(core.WebMessage)
	MessageOrigins  []string
	Ref             *core.Ref
	OnOpenWindow    func(core.WebWindowRequest)
	OnLoadStart     func(core.WebNavigation)
	OnLoad          func(core.WebNavigation)
	OnError         func(error)
	OnFileDrop      func([]string)
	OnFileDragEnter func()
	OnFileDragLeave func()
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

func withWebViewOnError(fn func(error)) webviewOpt {
	return func(c *webviewConfig) { c.OnError = fn }
}

func withWebViewFileDrop(onDrop func([]string), onEnter, onLeave func()) webviewOpt {
	return func(c *webviewConfig) {
		c.OnFileDrop = onDrop
		c.OnFileDragEnter = onEnter
		c.OnFileDragLeave = onLeave
	}
}

func isMobileOS() bool {
	return runtime.GOOS == "ios" || runtime.GOOS == "android"
}

// webProcessRecovery tracks ErrWebProcessGone occurrences and enforces
// exponential backoff (500ms / 2s / 5s, max 3 reloads per 60s window).
type webProcessRecovery struct {
	mu       sync.Mutex
	attempts []time.Time
	now      func() time.Time
}

var webRecoveryBackoffs = []time.Duration{
	500 * time.Millisecond,
	2 * time.Second,
	5 * time.Second,
}

func newWebProcessRecovery() *webProcessRecovery {
	return &webProcessRecovery{now: time.Now}
}

func (r *webProcessRecovery) nextDelay() (time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	cutoff := now.Add(-60 * time.Second)
	kept := r.attempts[:0]
	for _, ts := range r.attempts {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	r.attempts = kept
	if len(r.attempts) >= len(webRecoveryBackoffs) {
		return 0, false
	}
	delay := webRecoveryBackoffs[len(r.attempts)]
	r.attempts = append(r.attempts, now)
	return delay, true
}

// Only mobile surfaces need keyboard layout. Desktop file drop requires
// a View for its callbacks, but otherwise the WebView is the root.
func newRoot(url, initJS string, opts ...webviewOpt) func(*core.Scope) core.Node {
	var cfg webviewConfig
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}
	return func(cx *core.Scope) core.Node {
		var platform core.OS
		if cx != nil {
			platform = cx.Env().OS()
		}
		mobile := platform == core.OSAndroid || platform == core.OSIOS
		if platform == core.OSAndroid {
			safeTop := cx.Env().SafeArea().Top
			if safeTop < 0 {
				safeTop = 0
			}
			// WebView's injected JS runs before the page's own scripts; set the
			// CSS variable early and again once the document element exists.
			safeJS := fmt.Sprintf(
				`(function(){try{var v=%q;var set=function(){var e=document.documentElement;if(e&&e.style){e.style.setProperty("--am-safe-top",v);}};set();document.addEventListener("DOMContentLoaded",set);}catch(_){}})();`,
				strconv.FormatFloat(float64(safeTop), 'f', -1, 32)+"px",
			)
			if initJS != "" {
				initJS = initJS + "\n" + safeJS
			} else {
				initJS = safeJS
			}
		}
		wv := core.WebView{
			TestID:                          "amadeus-webview",
			Source:                          core.WebSrc(url),
			InjectedJavaScriptBeforeContent: initJS,
			Media:                           core.WebMicrophone | core.WebCamera,
			BackForwardGestures:             mobile,
			PreserveState:                   true,
			Style: core.Style{
				Width:  core.Pct(100),
				Height: core.Pct(100),
			},
			OnMessage:      cfg.OnMessage,
			OnMessageFrom:  cfg.OnMessageFrom,
			MessageOrigins: cfg.MessageOrigins,
			OnOpenWindow:   cfg.OnOpenWindow,
			OnLoad:         cfg.OnLoad,
			OnLoadStart:    cfg.OnLoadStart,
			Ref:            cfg.Ref,
			OnError: func(err error) {
				reportWebError(err)
				if cfg.OnError != nil {
					cfg.OnError(err)
				}
			},
		}
		if !mobile && cfg.OnFileDrop == nil && cfg.OnFileDragEnter == nil && cfg.OnFileDragLeave == nil {
			return wv
		}
		root := core.View{
			Style:           wv.Style,
			OnFileDrop:      cfg.OnFileDrop,
			OnFileDragEnter: cfg.OnFileDragEnter,
			OnFileDragLeave: cfg.OnFileDragLeave,
			Children:        []core.Node{wv},
		}

		if mobile {
			root.Style.PaddingEnv.Bottom = core.EnvKeyboard
		}
		if platform == core.OSAndroid {
			// Android WebViews don't all expose CSS safe-area insets, and the
			// activity is edge-to-edge. Reserve only the bottom inset here
			// (max(safe, IME), not their sum) and let the WebView extend under
			// the transparent status bar so the page background fills it
			// instead of leaving a black band above the content. The top safe
			// area is passed to CSS as --am-safe-top and consumed by body
			// padding in tokens.css. EnvKeyboard still drives NSGo's layout animation.
			base := root.Style
			root.StyleFunc = func() core.Style {
				style := base
				insets := core.Insets(cx)
				style.Padding = core.Edges{Bottom: max(0, insets.Bottom-cx.Env().KeyboardHeight())}
				return style
			}
		}
		return root
	}
}

func reportWebError(err error) {
	if errors.Is(err, core.ErrWebProcessGone) {
		diag.Crash("webview", "renderer_ended")
	} else {
		diag.Warn("webview", "load_failed")
	}
}
