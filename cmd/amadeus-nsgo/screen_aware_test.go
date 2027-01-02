//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

// spyScreenReader counts NSGo API calls and answers with fixed values.
type spyScreenReader struct {
	canFront       bool
	canIdle        bool
	info           desktop.FrontmostAppInfo
	idle           time.Duration
	frontCalls     atomic.Int32
	canFrontCalls  atomic.Int32
	canIdleCalls   atomic.Int32
	idleCalls      atomic.Int32
	syncIdleAnswer bool
}

func (s *spyScreenReader) reader() screenAwareReader {
	return screenAwareReader{
		canReadFrontmost: func(*core.Scope) bool { s.canFrontCalls.Add(1); return s.canFront },
		canReadIdle:      func(*core.Scope) bool { s.canIdleCalls.Add(1); return s.canIdle },
		frontmost:        func(*core.Scope) desktop.FrontmostAppInfo { s.frontCalls.Add(1); return s.info },
		idle: func(_ *core.Scope, done func(time.Duration, bool)) {
			s.idleCalls.Add(1)
			if s.syncIdleAnswer {
				done(s.idle, s.canIdle)
				return
			}
			go done(s.idle, true)
		},
		now: func() time.Time { return time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC) },
	}
}

func (s *spyScreenReader) totalCalls() int32 {
	return s.frontCalls.Load() + s.canFrontCalls.Load() + s.canIdleCalls.Load() + s.idleCalls.Load()
}

func withScreenReader(t *testing.T, r screenAwareReader) {
	t.Helper()
	prev := screenAwareCurrentReader
	screenAwareCurrentReader = r
	t.Cleanup(func() { screenAwareCurrentReader = prev })
}

func TestScreenAwareLaunchSwitchResolution(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	if resolveScreenAwareLaunch(false, env("")) {
		t.Fatal("default must be off")
	}
	for _, off := range []string{"0", "false", "off", "no", " ", "nope"} {
		if resolveScreenAwareLaunch(false, env(off)) {
			t.Fatalf("env %q must not enable screen awareness", off)
		}
	}
	for _, on := range []string{"1", "true", "YES", "On", " true "} {
		if !resolveScreenAwareLaunch(false, env(on)) {
			t.Fatalf("env %q must enable screen awareness", on)
		}
	}
	if !resolveScreenAwareLaunch(true, env("")) {
		t.Fatal("-screen-aware flag must enable screen awareness")
	}
	if resolveScreenAwareLaunch(false, nil) {
		t.Fatal("nil getenv must stay off")
	}
}

func TestScreenAwareDefaultOffCallsNoAPIs(t *testing.T) {
	spy := &spyScreenReader{canFront: true, canIdle: true, info: desktop.FrontmostAppInfo{ID: "com.app", Name: "App"}}
	withScreenReader(t, spy.reader())

	// Config off (default) even with the launch switch on: nil, no calls.
	if got, _ := screenAwareReading(nil, false, true); got != nil {
		t.Fatalf("disabled config must return nil, got %+v", got)
	}
	// Config on but launch switch off: nil, no calls.
	if got, _ := screenAwareReading(nil, true, false); got != nil {
		t.Fatalf("launch switch off must return nil, got %+v", got)
	}
	if spy.totalCalls() != 0 {
		t.Fatalf("disabled screen awareness must not call any NSGo API, got %d calls", spy.totalCalls())
	}

	// Same guarantee through the ScopeHost path with a real scope.
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return core.View{Children: []core.Node{core.Text{Content: "x"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.Size(300, 200))
	_ = app
	sh := newScopeHost(func() host.CapabilitiesSnapshot {
		return buildCapabilitiesSnapshot("linux", config.DefaultSystemCapabilities(), 0, "", false, 0, "", nil, false)
	})
	prev := screenAwareLaunchEnabled
	screenAwareLaunchEnabled = true // launch on, config still off (default)
	defer func() { screenAwareLaunchEnabled = prev }()
	if sh.screenAwareCapsEnabled() {
		t.Fatal("default fun.screenAware.enabled must be false")
	}
	if spy.totalCalls() != 0 {
		t.Fatalf("calls happened while config off: %d", spy.totalCalls())
	}
}

func TestScreenAwareEnabledReturnsReading(t *testing.T) {
	spy := &spyScreenReader{
		canFront: true,
		canIdle:  true,
		info:     desktop.FrontmostAppInfo{ID: "com.app", Name: "App", PID: 42, FullScreen: true},
		idle:     95 * time.Second,
	}
	withScreenReader(t, spy.reader())
	var cx *core.Scope
	nsgotest.Start(t, func(c *core.Scope) core.Node {
		cx = c
		return core.View{Children: []core.Node{core.Text{Content: "x"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.Size(300, 200))

	got, idleCh := screenAwareReading(cx, true, true)
	if got == nil || !got.Available {
		t.Fatalf("enabled reading = %+v, want available", got)
	}
	if got.AppName != "App" || !got.FullScreen {
		t.Fatalf("reading fields = %+v", got)
	}
	secs, ok := waitIdle(idleCh, time.Second)
	if !ok || secs != 95 {
		t.Fatalf("IdleSeconds = %v,%v, want 95,true", secs, ok)
	}
	got.IdleSeconds = &secs
	if got.ReadAt == "" {
		t.Fatal("ReadAt must be set")
	}
	if got.Reason != "" {
		t.Fatalf("available reading must not carry a reason: %q", got.Reason)
	}
	// Exactly one reading: one frontmost + one idle sample, no polling.
	if spy.frontCalls.Load() != 1 || spy.idleCalls.Load() != 1 {
		t.Fatalf("expected one on-demand read, front=%d idle=%d", spy.frontCalls.Load(), spy.idleCalls.Load())
	}
	// Per-call: a second call reads once more (never cached/polled).
	got2, idleCh2 := screenAwareReading(cx, true, true)
	if got2 == nil || spy.frontCalls.Load() != 2 {
		t.Fatalf("second call must read again once: calls=%d", spy.frontCalls.Load())
	}
	if _, ok := waitIdle(idleCh2, time.Second); !ok {
		t.Fatal("second idle sample must arrive")
	}
}

func TestScreenAwareAsyncIdleCallbackStillReads(t *testing.T) {
	spy := &spyScreenReader{
		canFront:       true,
		canIdle:        true,
		info:           desktop.FrontmostAppInfo{ID: "com.app", Name: "App"},
		idle:           12 * time.Second,
		syncIdleAnswer: false, // callback arrives from another goroutine
	}
	withScreenReader(t, spy.reader())
	var cx *core.Scope
	nsgotest.Start(t, func(c *core.Scope) core.Node {
		cx = c
		return core.View{Children: []core.Node{core.Text{Content: "x"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.Size(300, 200))

	got, idleCh := screenAwareReading(cx, true, true)
	if got == nil || !got.Available {
		t.Fatalf("async idle reading = %+v", got)
	}
	if secs, ok := waitIdle(idleCh, time.Second); !ok || secs != 12 {
		t.Fatalf("async idle sample = %v,%v, want 12,true", secs, ok)
	}
}

func TestScreenAwareUnavailableReasons(t *testing.T) {
	// CanReadFrontmostApp false (e.g. Xvfb / XWayland, Wayland w/o protocol):
	// unavailable + reason, and FrontmostApp is not called at all.
	spy := &spyScreenReader{canFront: false, canIdle: true}
	withScreenReader(t, spy.reader())
	var cx *core.Scope
	nsgotest.Start(t, func(c *core.Scope) core.Node {
		cx = c
		return core.View{Children: []core.Node{core.Text{Content: "x"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.Size(300, 200))

	got, idleCh := screenAwareReading(cx, true, true)
	if got == nil || got.Available || got.Reason == "" || idleCh != nil {
		t.Fatalf("CanReadFrontmostApp=false reading = %+v idleCh=%v, want unavailable+reason", got, idleCh)
	}
	if spy.frontCalls.Load() != 0 || spy.idleCalls.Load() != 0 {
		t.Fatalf("unavailable platform must not read frontmost/idle: front=%d idle=%d", spy.frontCalls.Load(), spy.idleCalls.Load())
	}

	// Readable frontmost but empty answer (platform refuses): unavailable+reason.
	spy2 := &spyScreenReader{canFront: true, canIdle: false, info: desktop.FrontmostAppInfo{}}
	withScreenReader(t, spy2.reader())
	if got, _ := screenAwareReading(cx, true, true); got == nil || got.Available || got.Reason == "" {
		t.Fatalf("empty frontmost reading = %+v, want unavailable+reason", got)
	}

	// Frontmost readable, idle unreadable: still available, IdleSeconds nil.
	spy3 := &spyScreenReader{canFront: true, canIdle: false, info: desktop.FrontmostAppInfo{ID: "x", Name: "X"}}
	withScreenReader(t, spy3.reader())
	got, idleCh = screenAwareReading(cx, true, true)
	if got == nil || !got.Available || got.AppName != "X" || got.IdleSeconds != nil || idleCh != nil {
		t.Fatalf("frontmost-only reading = %+v", got)
	}
	if spy3.idleCalls.Load() != 0 {
		t.Fatalf("CanReadIdleTime=false must not call IdleTime, got %d", spy3.idleCalls.Load())
	}

	// No scope: unavailable+reason, no calls.
	spy4 := &spyScreenReader{canFront: true, canIdle: true}
	withScreenReader(t, spy4.reader())
	if got, _ := screenAwareReading(nil, true, true); got == nil || got.Available || got.Reason == "" || spy4.totalCalls() != 0 {
		t.Fatalf("nil scope reading = %+v calls=%d", got, spy4.totalCalls())
	}
}

func TestCapabilitiesScreenAwareLaunchEnabledAlwaysSerialized(t *testing.T) {
	prevLaunch := screenAwareLaunchEnabled
	t.Cleanup(func() { screenAwareLaunchEnabled = prevLaunch })

	// /api/system/capabilities serializes the whole CapabilitiesSnapshot: the
	// fun.screenAware.launchEnabled key must be present and false when the
	// app was started without -screen-aware / AMADEUS_SCREEN_AWARE=1 (B1:
	// omitempty used to drop the key, so the settings page hint never showed).
	build := func(enabled, launch bool) []byte {
		t.Helper()
		screenAwareLaunchEnabled = launch
		caps := config.DefaultSystemCapabilities()
		caps.Fun.ScreenAware.Enabled = enabled
		snap := buildCapabilitiesSnapshot("linux", caps, 0, "", false, 0, "", nil, false)
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("marshal capabilities snapshot: %v", err)
		}
		return raw
	}
	screenAwareOf := func(raw []byte) map[string]any {
		t.Helper()
		var whole map[string]any
		if err := json.Unmarshal(raw, &whole); err != nil {
			t.Fatalf("capabilities JSON %s: %v", raw, err)
		}
		rawCaps, _ := whole["capabilities"].(map[string]any)
		fun, ok := rawCaps["fun"].(map[string]any)
		if !ok {
			t.Fatalf("capabilities.fun missing from %s", raw)
		}
		sa, ok := fun["screenAware"].(map[string]any)
		if !ok {
			t.Fatalf("capabilities.fun.screenAware missing from %s", raw)
		}
		return sa
	}

	// Launch switch off (config on, the reported bug): the key exists and is false.
	sa := screenAwareOf(build(true, false))
	v, has := sa["launchEnabled"]
	if !has {
		t.Fatalf("fun.screenAware.launchEnabled key missing with launch off: %v", sa)
	}
	if b, ok := v.(bool); !ok || b {
		t.Fatalf("fun.screenAware.launchEnabled = %#v, want false", v)
	}

	// Config off and launch off (default start): enabled false, launchEnabled false.
	sa = screenAwareOf(build(false, false))
	if b, ok := sa["enabled"].(bool); !ok || b {
		t.Fatalf("fun.screenAware.enabled = %#v, want false", sa["enabled"])
	}
	if b, ok := sa["launchEnabled"].(bool); !ok || b {
		t.Fatalf("default start fun.screenAware.launchEnabled = %#v, want false (key present)", sa["launchEnabled"])
	}

	// Launch switch on: launchEnabled true.
	sa = screenAwareOf(build(true, true))
	if b, ok := sa["launchEnabled"].(bool); !ok || !b {
		t.Fatalf("launch on fun.screenAware.launchEnabled = %#v, want true", sa["launchEnabled"])
	}
}

func TestDeviceStatusCarriesScreenOnlyWhenEnabled(t *testing.T) {
	spy := &spyScreenReader{
		canFront: true,
		canIdle:  true,
		info:     desktop.FrontmostAppInfo{ID: "code", Name: "Code", FullScreen: false},
		idle:     30 * time.Second,
	}
	withScreenReader(t, spy.reader())

	prevLaunch := screenAwareLaunchEnabled
	screenAwareLaunchEnabled = true
	defer func() { screenAwareLaunchEnabled = prevLaunch }()

	// One live app; a host whose caps snapshot has screenAware on (or off).
	withCaps := func(enabled bool) *ScopeHost {
		return newScopeHost(func() host.CapabilitiesSnapshot {
			caps := config.DefaultSystemCapabilities()
			caps.Fun.ScreenAware.Enabled = enabled
			return buildCapabilitiesSnapshot("linux", caps, 0, "", false, 0, "", nil, false)
		})
	}
	var live *core.Scope
	app := nsgotest.Start(t, func(c *core.Scope) core.Node {
		live = c
		return core.View{Children: []core.Node{core.Text{Content: "x"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.Size(300, 200))

	read := func(sh *ScopeHost, manual bool) host.DeviceStatus {
		t.Helper()
		sh.Attach(opsFromScopeFor(live, sh, nil))
		// Like the bridge handler: called from a plain goroutine, never the
		// engine's, so the engine keeps pumping while it waits.
		type res struct {
			st  host.DeviceStatus
			err error
		}
		done := make(chan res, 1)
		go func() {
			readStatus := sh.DeviceStatus
			if manual {
				readStatus = sh.DeviceStatusWithForeground
			}
			st, err := readStatus()
			done <- res{st, err}
		}()
		// Advance drives virtual time only. Give the real bridge goroutine a
		// scheduling opportunity even on a busy builder.
		pump := time.NewTicker(time.Millisecond)
		defer pump.Stop()
		deadline := time.After(4 * time.Second)
		for {
			select {
			case r := <-done:
				if r.err != nil {
					t.Fatalf("DeviceStatus: %v", r.err)
				}
				return r.st
			case <-pump.C:
				app.Advance(10 * time.Millisecond)
			case <-deadline:
				t.Fatal("DeviceStatus timed out")
			}
		}
	}

	// Generic device, lifecycle and MCP requests never sample the foreground.
	initial := spy.totalCalls()
	if st := read(withCaps(true), false); st.Screen != nil || spy.totalCalls() != initial {
		t.Fatalf("ordinary status read the foreground: %+v", st.Screen)
	}

	// Enabled: DeviceStatus.Screen filled and serialized.
	st := read(withCaps(true), true)
	if st.Screen == nil || !st.Screen.Available || st.Screen.AppName != "Code" || st.Screen.IdleSeconds == nil || *st.Screen.IdleSeconds != 30 {
		t.Fatalf("enabled DeviceStatus.Screen = %+v", st.Screen)
	}
	raw, _ := json.Marshal(st)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if _, ok := m["screen"]; !ok {
		t.Fatalf("device.status JSON must carry screen when enabled: %s", raw)
	}

	// Disabled (default): Screen is nil, JSON has no screen key, and no NSGo
	// frontmost/idle API is called for the whole device.status.
	before := spy.totalCalls()
	st2 := read(withCaps(false), true)
	if st2.Screen != nil {
		t.Fatalf("disabled DeviceStatus.Screen = %+v, want nil", st2.Screen)
	}
	raw2, _ := json.Marshal(st2)
	var m2 map[string]any
	_ = json.Unmarshal(raw2, &m2)
	if _, ok := m2["screen"]; ok {
		t.Fatalf("device.status JSON must omit screen when disabled: %s", raw2)
	}
	if spy.totalCalls() != before {
		t.Fatalf("disabled device.status called NSGo frontmost/idle API: %d -> %d", before, spy.totalCalls())
	}

	// Launch switch off with caps on: still nil and no calls.
	screenAwareLaunchEnabled = false
	before = spy.totalCalls()
	if st3 := read(withCaps(true), true); st3.Screen != nil || spy.totalCalls() != before {
		t.Fatalf("launch off must not read: screen=%+v calls=%d->%d", st3.Screen, before, spy.totalCalls())
	}
}
