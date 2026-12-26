//go:build ios || android || (!darwin && !windows && !linux)

package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// desktopRuntime is a zero-cost no-op stub on iOS and Android (no desktop tray,
// no local reminder host process, no os/exec).
type desktopRuntime struct{}

func prepareDesktopRuntime(_ context.Context, _ string) *desktopRuntime {
	return &desktopRuntime{}
}

func (*desktopRuntime) Hooks() *appstate.DesktopHostHooks { return nil }

func (*desktopRuntime) AttachToScope(_ *core.Scope, _ stage.KVStore, _ bool, _ func(string)) {}

func (*desktopRuntime) Close() {}
