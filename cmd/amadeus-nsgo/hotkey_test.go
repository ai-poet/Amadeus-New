//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func findHotKeyCap(caps []host.HotKeyCap, id string) (host.HotKeyCap, bool) {
	for _, c := range caps {
		if c.ID == id {
			return c, true
		}
	}
	return host.HotKeyCap{}, false
}

func runUpdateHotKey(t *testing.T, app *nsgotest.App, mgr *desktopMenuManager, req host.HotKeyUpdateRequest) ([]host.HotKeyCap, error) {
	t.Helper()
	type result struct {
		caps []host.HotKeyCap
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		caps, err := mgr.UpdateHotKey(req)
		ch <- result{caps: caps, err: err}
	}()
	var got result
	app.WaitUntil(2*time.Second, func() bool {
		select {
		case got = <-ch:
			return true
		default:
			return false
		}
	})
	app.Settle()
	return got.caps, got.err
}

func TestDefaultHotKeysAndMigrationIncludesSummonDialog(t *testing.T) {
	defs := defaultHotKeyPrefs()
	if len(defs) != 3 {
		t.Fatalf("defaultHotKeyPrefs len = %d, want 3", len(defs))
	}
	want := map[string]struct {
		comb    string
		enabled bool
	}{
		"summon":        {"alt+space", true},
		"toggle_pet":    {"alt+shift+p", true},
		"summon_dialog": {"ctrl+shift+a", true},
	}
	for _, p := range defs {
		w, ok := want[p.ID]
		if !ok {
			t.Fatalf("unexpected default hotkey id %q", p.ID)
		}
		if p.Combination != w.comb || p.Enabled != w.enabled {
			t.Fatalf("hotkey %q = (%q, %v), want (%q, %v)", p.ID, p.Combination, p.Enabled, w.comb, w.enabled)
		}
	}

	// Legacy saved prefs lacking summon_dialog still bring summon_dialog in with defaults.
	legacy, _ := json.Marshal([]hotKeyPref{
		{ID: "summon", Combination: "alt+space", Enabled: false},
		{ID: "toggle_pet", Combination: "alt+shift+p", Enabled: true},
	})
	var loaded []hotKeyPref
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		loaded = loadHotKeyPrefs(cx)
		return core.View{}
	}, nsgotest.Storage(map[string]string{hotkeysStorageKey: string(legacy)}))

	var foundDialog bool
	for _, p := range loaded {
		if p.ID == "summon" && p.Enabled {
			t.Fatal("saved summon.enabled=false must be preserved")
		}
		if p.ID == "summon_dialog" {
			foundDialog = true
			if p.Combination != "ctrl+shift+a" || !p.Enabled {
				t.Fatalf("migrated summon_dialog = %+v", p)
			}
		}
	}
	if !foundDialog {
		t.Fatal("legacy storage migration must include summon_dialog")
	}
}

func TestSummonDialogHotKeyUpdateToggleAndNonDisruptiveTrigger(t *testing.T) {
	var mu sync.Mutex
	var showCalls int
	var focusEvents int
	var mgr *desktopMenuManager

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		mgr = setupDesktopMenuAndHotKeys(
			cx,
			nil,
			func() {
				mu.Lock()
				showCalls++
				mu.Unlock()
			},
			func(string) {},
			func(event string, _ any) {
				if event == "dialog.focusInput" {
					mu.Lock()
					focusEvents++
					mu.Unlock()
				}
			},
			nil,
		)
		return core.View{}
	}, nsgotest.Environment(core.Environment{
		OS:        core.OSMacOS,
		Lifecycle: core.LifecycleInactive,
	}))
	app.Settle()

	caps := mgr.Capabilities()
	sd, ok := findHotKeyCap(caps, "summon_dialog")
	if !ok || sd.Combination != "ctrl+shift+a" || !sd.Enabled || sd.State != "registered" {
		t.Fatalf("initial summon_dialog = %+v (found=%v)", sd, ok)
	}

	// Inactive window: hotkey wakes window + focuses input.
	app.HotKey("ctrl+shift+a")
	mu.Lock()
	gotShow, gotFocus := showCalls, focusEvents
	mu.Unlock()
	if gotShow != 1 || gotFocus != 1 {
		t.Fatalf("inactive trigger: showCalls=%d focusEvents=%d, want 1, 1", gotShow, gotFocus)
	}

	// Active window: non-disruptive — skips showWindow, still emits focusInput.
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Lifecycle: core.LifecycleActive})
	app.HotKey("ctrl+shift+a")
	mu.Lock()
	gotShow, gotFocus = showCalls, focusEvents
	mu.Unlock()
	if gotShow != 1 || gotFocus != 2 {
		t.Fatalf("active trigger must not re-show window: showCalls=%d focusEvents=%d, want 1, 2", gotShow, gotFocus)
	}

	// UpdateHotKey changes combination -> new combination registers and fires.
	newCombo := "ctrl+shift+k"
	caps, err := runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{
		ID:          "summon_dialog",
		Combination: &newCombo,
	})
	if err != nil {
		t.Fatalf("UpdateHotKey to ctrl+shift+k failed: %v", err)
	}
	sd, _ = findHotKeyCap(caps, "summon_dialog")
	if sd.Combination != "ctrl+shift+k" || sd.State != "registered" {
		t.Fatalf("updated summon_dialog = %+v", sd)
	}
	app.HotKey("ctrl+shift+k")
	mu.Lock()
	gotFocus = focusEvents
	mu.Unlock()
	if gotFocus != 3 {
		t.Fatalf("new combination did not fire: focusEvents=%d, want 3", gotFocus)
	}

	// Disabling summon_dialog marks it disabled.
	off := false
	caps, err = runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{
		ID:      "summon_dialog",
		Enabled: &off,
	})
	if err != nil {
		t.Fatalf("UpdateHotKey disable failed: %v", err)
	}
	sd, _ = findHotKeyCap(caps, "summon_dialog")
	if sd.Enabled || sd.State != "disabled" {
		t.Fatalf("disabled summon_dialog = %+v", sd)
	}
}

func TestUpdateHotKeyTakenPreservesOldCombinationAndUnsupportedDoesNotCrash(t *testing.T) {
	var focusEvents int
	var mgr *desktopMenuManager

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		mgr = setupDesktopMenuAndHotKeys(
			cx,
			nil,
			func() {},
			func(string) {},
			func(event string, _ any) {
				if event == "dialog.focusInput" {
					focusEvents++
				}
			},
			nil,
		)
		return core.View{}
	},
		nsgotest.Environment(core.Environment{OS: core.OSLinux}),
		nsgotest.HotKeyTaken("ctrl+alt+k"),
	)
	app.Settle()

	// Attempting to rebind to an OS-taken combination must fail with ErrHotKeyTaken
	// and preserve the previous ctrl+shift+a combination.
	takenCombo := "ctrl+alt+k"
	_, err := runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{
		ID:          "summon_dialog",
		Combination: &takenCombo,
	})
	if !errors.Is(err, ErrHotKeyTaken) {
		t.Fatalf("expected ErrHotKeyTaken for OS-taken combo, got %v", err)
	}
	sd, _ := findHotKeyCap(mgr.Capabilities(), "summon_dialog")
	if sd.Combination != "ctrl+shift+a" || sd.State != "registered" {
		t.Fatalf("after taken rollback summon_dialog = %+v, want ctrl+shift+a registered", sd)
	}
	// Old combination still works!
	app.HotKey("ctrl+shift+a")
	if focusEvents != 1 {
		t.Fatalf("old ctrl+shift+a must still trigger after taken rollback, focusEvents=%d", focusEvents)
	}

	// Colliding with another enabled shortcut of this app (summon = alt+space) also preserves old combo.
	dupCombo := "Alt + Space"
	_, err = runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{
		ID:          "summon_dialog",
		Combination: &dupCombo,
	})
	if !errors.Is(err, ErrHotKeyTaken) {
		t.Fatalf("expected ErrHotKeyTaken for duplicate app shortcut, got %v", err)
	}
	sd, _ = findHotKeyCap(mgr.Capabilities(), "summon_dialog")
	if sd.Combination != "ctrl+shift+a" {
		t.Fatalf("duplicate conflict overwrote combination: %+v", sd)
	}

	// Unsupported platform state does not crash and reports state="unsupported".
	var unsupMgr *desktopMenuManager
	appUnsup := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		unsupMgr = setupDesktopMenuAndHotKeys(cx, nil, func() {}, func(string) {}, nil, nil)
		return core.View{}
	},
		nsgotest.Environment(core.Environment{OS: core.OSLinux}),
		nsgotest.HotKeyUnsupported("ctrl+shift+a"),
	)
	appUnsup.Settle()
	sdUnsup, ok := findHotKeyCap(unsupMgr.Capabilities(), "summon_dialog")
	if !ok || sdUnsup.State != "unsupported" {
		t.Fatalf("unsupported hotkey cap = %+v (ok=%v), want state=unsupported", sdUnsup, ok)
	}
}

func TestHotKeyCapReportsSharedSystemBindings(t *testing.T) {
	if !hotKeyCombinationShared("Ctrl + Alt + Right") || !hotKeyCombinationShared("ctrl+alt+l") || !hotKeyCombinationShared("super+1") {
		t.Fatal("GNOME/KDE default bindings must be reported as shared")
	}
	if hotKeyCombinationShared("ctrl+shift+a") || hotKeyCombinationShared("ctrl+alt+k") || hotKeyCombinationShared("alt+space") {
		t.Fatal("ordinary bindings must not be reported as shared")
	}

	var mgr *desktopMenuManager
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		mgr = setupDesktopMenuAndHotKeys(cx, nil, func() {}, func(string) {}, nil, nil)
		return core.View{}
	},
		nsgotest.Environment(core.Environment{OS: core.OSLinux}),
	)
	app.Settle()
	sharedCombo := "ctrl+alt+l"
	caps, err := runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{
		ID:          "summon_dialog",
		Combination: &sharedCombo,
	})
	if err != nil {
		t.Fatalf("OS-shared (registered) combination must bind, got %v", err)
	}
	sd, _ := findHotKeyCap(caps, "summon_dialog")
	if sd.Combination != "ctrl+alt+l" || sd.State != "registered" || !sd.SharedCombination {
		t.Fatalf("shared hotkey cap = %+v, want registered with sharedCombination=true", sd)
	}
	// Switching away from the shared family clears the flag.
	plain := "ctrl+shift+a"
	caps, err = runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{
		ID:          "summon_dialog",
		Combination: &plain,
	})
	if err != nil {
		t.Fatalf("UpdateHotKey back to ctrl+shift+a failed: %v", err)
	}
	sd, _ = findHotKeyCap(caps, "summon_dialog")
	if sd.Combination != "ctrl+shift+a" || sd.SharedCombination {
		t.Fatalf("plain hotkey cap = %+v, want ctrl+shift+a without sharedCombination", sd)
	}
}

func TestUpdateHotKeyDoesNotResetUnrelatedHotKeysToPending(t *testing.T) {
	var mgr *desktopMenuManager

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		mgr = setupDesktopMenuAndHotKeys(
			cx,
			nil,
			func() {},
			func(string) {},
			nil,
			nil,
		)
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows}))
	app.Settle()

	// All 3 hotkeys start registered.
	for _, id := range []string{"summon", "toggle_pet", "summon_dialog"} {
		c, ok := findHotKeyCap(mgr.Capabilities(), id)
		if !ok || c.State != "registered" {
			t.Fatalf("initial %s = %+v (ok=%v), want registered", id, c, ok)
		}
	}

	// Rebinding toggle_pet must return ALL 3 hotkeys settled (registered),
	// never leaving summon or summon_dialog in "pending" (DEEP-07).
	newPetCombo := "alt+shift+o"
	caps, err := runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{
		ID:          "toggle_pet",
		Combination: &newPetCombo,
	})
	if err != nil {
		t.Fatalf("UpdateHotKey toggle_pet failed: %v", err)
	}
	for _, id := range []string{"summon", "toggle_pet", "summon_dialog"} {
		c, ok := findHotKeyCap(caps, id)
		if !ok || c.State != "registered" {
			t.Fatalf("after toggle_pet rebind, %s = %+v (ok=%v), want registered", id, c, ok)
		}
	}

	// Disabling toggle_pet leaves remaining enabled hotkeys settled (registered).
	off := false
	caps, err = runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{ID: "toggle_pet", Enabled: &off})
	if err != nil {
		t.Fatalf("disable toggle_pet failed: %v", err)
	}
	if tp, _ := findHotKeyCap(caps, "toggle_pet"); tp.State != "disabled" {
		t.Fatalf("disabled toggle_pet = %+v", tp)
	}
	for _, id := range []string{"summon", "summon_dialog"} {
		c, _ := findHotKeyCap(caps, id)
		if c.State != "registered" {
			t.Fatalf("after disabling toggle_pet, %s = %+v, want registered", id, c)
		}
	}

	// Re-enabling toggle_pet returns all 3 hotkeys registered (not pending).
	on := true
	caps, err = runUpdateHotKey(t, app, mgr, host.HotKeyUpdateRequest{ID: "toggle_pet", Enabled: &on})
	if err != nil {
		t.Fatalf("re-enable toggle_pet failed: %v", err)
	}
	for _, id := range []string{"summon", "toggle_pet", "summon_dialog"} {
		c, _ := findHotKeyCap(caps, id)
		if c.State != "registered" {
			t.Fatalf("after re-enabling toggle_pet, %s = %+v, want registered", id, c)
		}
	}
}
