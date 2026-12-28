//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// 2-2 看屏轻量版「你在干嘛」.
//
// Reads exactly three things ONCE per call, on demand (no polling, no
// background loop):
//   - the frontmost application's name (and id) via desktop.FrontmostApp;
//   - whether its frontmost window is in full screen (FrontmostAppInfo.FullScreen);
//   - how long the user has been idle via desktop.IdleTime.
//
// It never takes a screenshot, never reads window titles (NSGo's
// FrontmostAppInfo has none) and never uploads anything: the reading only
// goes back to the caller of device.status / self.get_device_status.
//
// Off by default: fun.screenAware.enabled=false does not call any NSGo
// frontmost/idle API (FrontmostApp is only reachable through
// screenAwareReading when the switch is on AND the app was started with
// -screen-aware / AMADEUS_SCREEN_AWARE=1). The app's own Go code is allowed
// by default without Scope.ProvideAccess (core/access.go: restrictions are
// for code the host did not write), so no access declaration is provided.
const (
	// screenAwareLaunchFlag / screenAwareLaunchEnv name the two launch
	// switches (the flag is declared in main.go).
	screenAwareLaunchFlag = "screen-aware"
	screenAwareLaunchEnv  = "AMADEUS_SCREEN_AWARE"
)

// screenAwareLaunchEnabled reports whether the launch switch is on:
// -screen-aware flag or AMADEUS_SCREEN_AWARE=1/true/yes/on (set by main).
var screenAwareLaunchEnabled bool

// resolveScreenAwareLaunch parses the -screen-aware flag / AMADEUS_SCREEN_AWARE
// env switch. Any truthy value turns it on; unset/empty/"0"/"false" is off.
func resolveScreenAwareLaunch(flagOn bool, getenv func(string) string) bool {
	if flagOn {
		return true
	}
	if getenv == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv(screenAwareLaunchEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// screenAwareReader is the injectable seam over the NSGo desktop API, so unit
// tests can pin the reading (and spy on whether anything was called) without
// a real X11/macOS/Windows session.
type screenAwareReader struct {
	// canReadFrontmost / canReadIdle mirror desktop.CanReadFrontmostApp /
	// desktop.CanReadIdleTime.
	canReadFrontmost func(cx *core.Scope) bool
	canReadIdle      func(cx *core.Scope) bool
	// frontmost mirrors desktop.FrontmostApp.
	frontmost func(cx *core.Scope) desktop.FrontmostAppInfo
	// idle mirrors desktop.IdleTime: calls done once with the idle duration.
	idle func(cx *core.Scope, done func(time.Duration, bool))
	// now is time.Now for ReadAt.
	now func() time.Time
}

func defaultScreenAwareReader() screenAwareReader {
	return screenAwareReader{
		canReadFrontmost: desktop.CanReadFrontmostApp,
		canReadIdle:      desktop.CanReadIdleTime,
		frontmost:        desktop.FrontmostApp,
		idle:             desktop.IdleTime,
		now:              time.Now,
	}
}

// idleSampleWait bounds how long the caller waits for desktop.IdleTime's
// callback when it is delivered asynchronously (a driver event pumped by the
// engine loop). The wait happens on the caller's own goroutine, never on the
// engine goroutine, so the engine keeps running and can deliver the callback.
var idleSampleWait = 1500 * time.Millisecond

// read does one on-demand reading on the engine goroutine.
//
// The reading is split in two parts because desktop.IdleTime answers
// asynchronously through the engine's event loop:
//   - the synchronous part (availability, frontmost app name/id, full screen)
//     is returned right away;
//   - when idle time can be read, idleCh receives one sample (seconds) once
//     desktop.IdleTime's callback lands. Callers off the engine goroutine
//     (ScopeHost.DeviceStatus) wait on it with idleSampleWait; a reader that
//     answers synchronously yields a closed, buffered channel right away.
//
// Available is false with a Reason when the platform cannot answer (e.g.
// Xvfb/XWayland without a supported focus source).
func (r screenAwareReader) read(cx *core.Scope) (host.ForegroundStatus, <-chan float64) {
	nowFn := r.now
	if nowFn == nil {
		nowFn = time.Now
	}
	out := host.ForegroundStatus{ReadAt: nowFn().Format(time.RFC3339)}
	if cx == nil {
		out.Reason = "screenAware unavailable: no app scope"
		return out, nil
	}

	// Check the frontmost API first: false → unavailable + reason, and do not
	// call FrontmostApp (which would log a refusal / read nothing on Wayland).
	if r.canReadFrontmost == nil || !r.canReadFrontmost(cx) {
		out.Reason = "frontmost app not readable on this platform/session"
		return out, nil
	}
	info := r.frontmost(cx)
	if strings.TrimSpace(info.Name) == "" && strings.TrimSpace(info.ID) == "" {
		out.Reason = "frontmost app not readable on this platform/session"
		return out, nil
	}
	out.Available = true
	out.AppName = strings.TrimSpace(info.Name)
	out.AppID = strings.TrimSpace(info.ID)
	out.FullScreen = info.FullScreen

	// Idle seconds are optional: when the platform cannot read them (most
	// Wayland compositors) the rest of the reading still stands.
	if r.canReadIdle != nil && r.canReadIdle(cx) && r.idle != nil {
		idleCh := make(chan float64, 1)
		r.idle(cx, func(d time.Duration, ok bool) {
			if !ok || d < 0 {
				close(idleCh)
				return
			}
			select {
			case idleCh <- d.Seconds():
			default:
			}
			close(idleCh)
		})
		return out, idleCh
	}
	return out, nil
}

// waitIdle waits (on the caller's goroutine, not the engine's) for the idle
// sample; 0,false when the platform gave none in time.
func waitIdle(ch <-chan float64, timeout time.Duration) (float64, bool) {
	if ch == nil {
		return 0, false
	}
	select {
	case secs, ok := <-ch:
		return secs, ok
	default:
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case secs, ok := <-ch:
		return secs, ok
	case <-t.C:
		return 0, false
	}
}

// ScreenAwareDeviceStatus is the reading attached to DeviceStatus.Screen for
// each device.status op call: nil (field omitted) unless the config switch is
// on AND the launch switch is on. Must be called on the engine goroutine; the
// returned channel (may be nil) yields the idle sample later — the caller
// waits on it off the engine goroutine (see waitIdle).
func (h *ScopeHost) ScreenAwareDeviceStatus(cx *core.Scope) (*host.ForegroundStatus, <-chan float64) {
	if h == nil || cx == nil {
		return nil, nil
	}
	return screenAwareReading(cx, h.screenAwareCapsEnabled(), screenAwareLaunchEnabled)
}

// screenAwareReading is the engine-side reading: nil unless BOTH
// fun.screenAware.enabled and the -screen-aware launch switch are on. When it
// returns nil no NSGo frontmost/idle API is called.
func screenAwareReading(cx *core.Scope, capsEnabled bool, launch bool) (*host.ForegroundStatus, <-chan float64) {
	if !capsEnabled || !launch {
		return nil, nil
	}
	if cx == nil {
		return &host.ForegroundStatus{Reason: "screenAware unavailable: no app scope"}, nil
	}
	status, idleCh := screenAwareCurrentReader.read(cx)
	return &status, idleCh
}

// screenAwareCurrentReader is the NSGo-backed reader; tests swap it.
var screenAwareCurrentReader = defaultScreenAwareReader()
