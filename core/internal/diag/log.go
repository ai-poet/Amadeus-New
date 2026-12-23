// Package diag maps the realtime core's diagnostics to the standard logger.
// Conversation output stays on stdout. Enable slog.LevelDebug to trace turns.
package diag

import (
	"context"
	"fmt"
	"log"
	"log/slog"
)

func Debugf(format string, args ...any) {
	if slog.Default().Enabled(context.Background(), slog.LevelDebug) {
		slog.Debug(fmt.Sprintf(format, args...))
	}
}

func Infof(format string, args ...any) { Debugf(format, args...) }
func Warnf(format string, args ...any) { log.Printf(format, args...) }
