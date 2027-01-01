// Package diag emits only fixed diagnostic codes. Never format caller data,
// even when debug logging or the optional local store is enabled.
package diag

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"os"
	"regexp"
	"sync"
	"time"
)

type record struct {
	Timestamp int64  `json:"ts,omitempty"` // UTC Unix milliseconds, assigned by the store
	Build     string `json:"build,omitempty"`
	Platform  string `json:"platformClass,omitempty"`
	Phase     string `json:"phase"`
	Reason    string `json:"reason"`
	Latency   string `json:"latencyBucket,omitempty"`
}

var output struct {
	sync.Mutex
	writer          io.Writer
	store           *Store
	build, platform string
}

var buildPattern = regexp.MustCompile(`^[0-9A-Za-z._+-]{1,48}$`)

func safeBuild(v string) string {
	if buildPattern.MatchString(v) {
		return v
	}
	return "unknown"
}

func safePlatform(v string) string {
	switch v {
	case "android", "ios", "windows", "macos", "linux", "web":
		return v
	}
	return "unknown"
}

func SetBuild(build string) {
	output.Lock()
	defer output.Unlock()
	output.build = safeBuild(build)
}

func SetPlatformClass(platform string) {
	output.Lock()
	defer output.Unlock()
	output.platform = safePlatform(platform)
}

// SetOutput overrides the console writer. nil restores the standard logger's
// writer. Write directly to avoid arbitrary logger prefixes and source paths.
func SetOutput(w io.Writer) {
	output.Lock()
	defer output.Unlock()
	output.writer = w
}

func SetStore(s *Store) {
	output.Lock()
	defer output.Unlock()
	output.store = s
}

func ReasonOf(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return "timeout"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "closed"
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	default:
		return "error"
	}
}

func bucket(d time.Duration) string {
	switch {
	case d < 0:
		return ""
	case d < 10*time.Millisecond:
		return "lt10ms"
	case d < 100*time.Millisecond:
		return "lt100ms"
	case d < 500*time.Millisecond:
		return "lt500ms"
	case d < time.Second:
		return "lt1s"
	case d < 5*time.Second:
		return "lt5s"
	default:
		return "ge5s"
	}
}

// clean is also applied to untrusted JSONL on read. Crash records have no
// metadata. Only these two fields (plus the storage timestamp) survive.
func (r record) clean() record {
	r.Phase = safePhase(r.Phase)
	r.Reason = safeReason(r.Reason)
	if r.Build == "" && r.Platform == "" {
		r.Latency = ""
		return r
	}
	r.Build = safeBuild(r.Build)
	r.Platform = safePlatform(r.Platform)
	switch r.Latency {
	case "lt10ms", "lt100ms", "lt500ms", "lt1s", "lt5s", "ge5s":
	default:
		r.Latency = ""
	}
	return r
}

func (r record) line() []byte {
	data, _ := json.Marshal(r)
	return append(data, '\n')
}

func emit(level, phase, reason string, latency time.Duration) {
	debug := slog.Default().Enabled(context.Background(), slog.LevelDebug)
	if level == "DEBUG" && !debug {
		return
	}
	output.Lock()
	defer output.Unlock()
	if level == "INFO" && !debug && output.store == nil {
		return
	}
	r := record{Phase: phase, Reason: reason}
	if level != "CRASH" {
		r.Build, r.Platform = output.build, output.platform
		if r.Build == "" {
			r.Build = "unknown"
		}
		r.Latency = bucket(latency)
	}
	r = r.clean()
	if output.store != nil {
		output.store.append(r)
	}
	if level == "INFO" && !debug {
		return
	}
	w := output.writer
	if w == nil {
		w = log.Writer()
	}
	_, _ = w.Write(append([]byte(level+" "), r.line()...))
}

func Debug(phase, reason string)                         { emit("DEBUG", phase, reason, -1) }
func Info(phase, reason string)                          { emit("INFO", phase, reason, -1) }
func Warn(phase, reason string)                          { emit("WARNING", phase, reason, -1) }
func Crash(phase, reason string)                         { emit("CRASH", phase, reason, -1) }
func Timing(phase, reason string, latency time.Duration) { emit("INFO", phase, reason, latency) }

// Compatibility only. Arguments are deliberately never evaluated by a formatter.
func Debugf(string, ...any) { Debug("legacy", "debug") }
func Infof(string, ...any)  { Debug("legacy", "info") }
func Warnf(string, ...any)  { Warn("legacy", "warn") }
