package main

import (
	"errors"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

type webviewConfig struct {
	OnMessage       func(string)
	OnMessageFrom   func(core.WebMessage)
	MessageOrigins  []string
	Ref             *core.Ref
	OnOpenWindow    func(core.WebWindowRequest)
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

// newRoot builds the root WebView component for NSGo v0.7.0 across all five
// platforms (macOS, Windows, Linux, iOS, Android). The root core.View applies
// PaddingEnv Bottom=EnvKeyboard so that on Android 15 edge-to-edge (and iOS),
// where windowSoftInputMode="adjustResize" no longer shrinks the root view,
// the child WebView shrinks above the soft keyboard while remaining unchanged
// on desktop (KeyboardHeight == 0).
func newRoot(url, initJS string, opts ...webviewOpt) func(*core.Scope) core.Node {
	var cfg webviewConfig
	for _, fn := range opts {
		if fn != nil {
			fn(&cfg)
		}
	}
	return func(*core.Scope) core.Node {
		wv := core.WebView{
			Source:                          core.WebSrc(url),
			InjectedJavaScriptBeforeContent: initJS,
			Media:                           core.WebMicrophone | core.WebCamera,
			BackForwardGestures:             isMobileOS(),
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
			Ref:            cfg.Ref,
			OnError: func(err error) {
				if errors.Is(err, core.ErrWebProcessGone) {
					log.Printf("amadeus-nsgo: webview renderer process ended: %v", err)
				} else {
					log.Printf("amadeus-nsgo: webview error: %v", err)
				}
				if cfg.OnError != nil {
					cfg.OnError(err)
				}
			},
		}
		return core.View{
			Style: core.Style{
				Width:      core.Pct(100),
				Height:     core.Pct(100),
				PaddingEnv: core.EnvEdges{Bottom: core.EnvKeyboard},
			},
			OnFileDrop:      cfg.OnFileDrop,
			OnFileDragEnter: cfg.OnFileDragEnter,
			OnFileDragLeave: cfg.OnFileDragLeave,
			Children:        []core.Node{wv},
		}
	}
}
