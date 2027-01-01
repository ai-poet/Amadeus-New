// Package diag exposes the core's local diagnostics to the NSGo command,
// which is outside the core/internal import boundary.
package diag

import (
	"io"

	internal "github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

type Store = internal.Store

func Configure(build, platform string, stderr io.Writer) {
	internal.SetBuild(build)
	internal.SetPlatformClass(platform)
	internal.SetOutput(stderr)
}

func NewStore(root string) *Store { return internal.NewStore(root) }
func SetStore(s *Store)           { internal.SetStore(s) }
func Debug(phase, reason string)  { internal.Debug(phase, reason) }
func Info(phase, reason string)   { internal.Info(phase, reason) }
func Warn(phase, reason string)   { internal.Warn(phase, reason) }
func Crash(phase, reason string)  { internal.Crash(phase, reason) }

// Callback preserves the existing host/MCP hook type. No variadic data is logged.
func Callback(phase string) func(string, ...any) {
	return func(reason string, _ ...any) { Warn(phase, reason) }
}
