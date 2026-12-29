package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestDefaultWindowTitleFallback(t *testing.T) {
	// `go test` / `go build` 下 nsgo 工具未注入 nsgo.yaml 的 name，core.App().Name 为空；
	// 此时窗口标题必须兜底成 Amadeus，而不是 NSGo 的默认名。
	if core.App().Name == "" {
		if got := defaultWindowTitle(); got != "Amadeus" {
			t.Fatalf("defaultWindowTitle() = %q, want Amadeus", got)
		}
	}
	if windowTitleFallback != "Amadeus" {
		t.Fatalf("windowTitleFallback = %q", windowTitleFallback)
	}
	// nil scope 不 panic。
	applyDefaultWindowTitle(nil)
}
