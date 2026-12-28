//go:build !((darwin && !ios) || windows || (linux && !android))

package main

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// 2-2 看屏轻量版 is desktop-only (frontmost app / idle time). On phones the
// read never happens and device.status carries no Screen field.

// screenAwareLaunchEnabled is false on non-desktop targets.
var screenAwareLaunchEnabled bool

// resolveScreenAwareLaunch is accepted on every target for flag parity.
func resolveScreenAwareLaunch(_ bool, _ func(string) string) bool { return false }

// ScreenAwareDeviceStatus always returns nil off desktop.
func (h *ScopeHost) ScreenAwareDeviceStatus(_ *core.Scope) *host.ForegroundStatus { return nil }
