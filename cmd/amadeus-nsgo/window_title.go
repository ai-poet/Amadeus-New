package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// windowTitleFallback is the main window title used when the binary was not
// built by the nsgo tool, which injects nsgo.yaml's `name` via -ldflags -X.
// A plain `go build ./cmd/amadeus-nsgo` leaves core.App().Name empty and NSGo
// falls back to its own product name "NSGo" as the window title; we want the
// app to always show "Amadeus".
const windowTitleFallback = "Amadeus"

// defaultWindowTitle returns the app name from nsgo.yaml when the build has it,
// else the Amadeus fallback.
func defaultWindowTitle() string {
	if name := core.App().Name; name != "" {
		return name
	}
	return windowTitleFallback
}

// applyDefaultWindowTitle sets the main window title when the nsgo tool did
// not inject the app name (go build / go run). No-op when the name is present.
func applyDefaultWindowTitle(cx *core.Scope) {
	if cx == nil {
		return
	}
	if core.App().Name != "" {
		return
	}
	desktop.SetTitle(cx, windowTitleFallback)
}
