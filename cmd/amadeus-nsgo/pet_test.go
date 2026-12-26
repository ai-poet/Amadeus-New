//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestPetSpriteLibraryResolvesEmbeddedDefaultAndChristmasLayers(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	lib := newPetSpriteLibrary(webFS)

	// Default skin neutral -> open-eyed normal + mouth thresholds + blink.
	closedMouth := lib.ResolveFrame("default", "neutral", false, 0.0)
	if len(closedMouth.Body.Data) == 0 || len(closedMouth.Head.Data) == 0 || len(closedMouth.Mouth.Data) == 0 {
		t.Fatalf("default neutral sprite missing layers: body=%d head=%d mouth=%d",
			len(closedMouth.Body.Data), len(closedMouth.Head.Data), len(closedMouth.Mouth.Data))
	}
	if closedMouth.ExpressionKey != "normal" {
		t.Fatalf("default neutral expression = %q, want normal", closedMouth.ExpressionKey)
	}

	openMouth := lib.ResolveFrame("default", "happy", true, 0.75)
	if openMouth.ExpressionKey != "happy" || len(openMouth.Head.Data) == 0 || len(openMouth.Mouth.Data) == 0 {
		t.Fatalf("default happy open-mouth blink frame invalid: %+v", openMouth.ExpressionKey)
	}

	// Christmas skin resolves xmas_* expressions.
	xmas := lib.ResolveFrame("christmas", "happy", false, 0.25)
	if xmas.ExpressionKey != "xmas_happy" || len(xmas.Body.Data) == 0 {
		t.Fatalf("christmas happy expression = %q (body=%d)", xmas.ExpressionKey, len(xmas.Body.Data))
	}
}

func TestDesktopPetHeadlessRenderHubAndQuickInput(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var mu sync.Mutex
	var events []map[string]any
	var hub *StageStateHub
	var ctrl *desktopPetController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(ev string, data any) {
			mu.Lock()
			if m, ok := data.(map[string]any); ok {
				cp := map[string]any{"event": ev}
				for k, v := range m {
					cp[k] = v
				}
				events = append(events, cp)
			}
			mu.Unlock()
		})
		return ctrl.renderPetContent(cx)
	}, nsgotest.Environment(core.Environment{
		OS: core.OSMacOS,
		WindowCapabilities: core.WindowCapabilities{
			Transparent: true,
			Place:       true,
			Level:       true,
			Workspaces:  true,
			SkipTaskbar: true,
		},
	}), nsgotest.Size(260, 356))

	// Sprite stage mounts immediately.
	app.Find("id:pet-sprite-stage")

	// Updating StageStateHub subtitle displays the floating dark-gold bubble.
	sub := "El Psy Kongroo!"
	speaking := true
	lvl := float32(0.6)
	hub.ApplyPatch(host.StageStatePayload{
		Expression: "happy",
		Speaking:   &speaking,
		MouthLevel: &lvl,
		Subtitle:   &sub,
	})
	app.Advance(50 * time.Millisecond)
	app.Find("id:pet-bubble")
	app.Find("text:El Psy Kongroo!")

	// Tapping the pet sprite opens the mini quick-input capsule.
	app.Press("id:pet-sprite-stage")
	app.Find("id:pet-quick-capsule")
	app.Find("id:pet-quick-input")

	// Pressing voice button emits pet.quickAction(toggleListen).
	app.Press("id:pet-voice-btn")
	mu.Lock()
	gotVoice := false
	for _, ev := range events {
		if ev["event"] == "pet.quickAction" && ev["action"] == "toggleListen" {
			gotVoice = true
		}
	}
	mu.Unlock()
	if !gotVoice {
		t.Fatalf("expected pet.quickAction toggleListen event, got %+v", events)
	}

	// Typing & submitting text in the quick input capsule emits pet.quickAction(sendText).
	app.Type("id:pet-quick-input", "你好红莉栖")
	app.Submit("id:pet-quick-input")
	mu.Lock()
	gotText := false
	for _, ev := range events {
		if ev["event"] == "pet.quickAction" && ev["action"] == "sendText" && ev["text"] == "你好红莉栖" {
			gotText = true
		}
	}
	mu.Unlock()
	if !gotText {
		t.Fatalf("expected pet.quickAction sendText event, got %+v", events)
	}

	// Reminder bubble overrides idle state.
	hub.SetReminderBubble("实验提醒", "该喝 Dr Pepper 了")
	app.Advance(50 * time.Millisecond)
	app.Find("text:该喝 Dr Pepper 了")
}

func TestDesktopPetReportsUnsupportedWhenNoTransparentCompositor(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var ctrl *desktopPetController
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return core.View{}
	}, nsgotest.Environment(core.Environment{
		OS: core.OSLinux,
		WindowCapabilities: core.WindowCapabilities{
			Transparent: false,
		},
	}))

	st := ctrl.Status()
	if st.Supported {
		t.Fatalf("expected pet unsupported when Transparent=false, got %+v", st)
	}
	if st.Reason == "" {
		t.Fatal("expected clear Chinese reason when Transparent=false")
	}
}

func TestWebProcessRecoveryBackoff(t *testing.T) {
	now := time.Now()
	r := newWebProcessRecovery()
	r.now = func() time.Time { return now }

	for i, want := range []time.Duration{500 * time.Millisecond, 2 * time.Second, 5 * time.Second} {
		got, ok := r.nextDelay()
		if !ok || got != want {
			t.Fatalf("attempt %d: got (%v, %v), want (%v, true)", i, got, ok, want)
		}
		now = now.Add(time.Second)
	}
	if _, ok := r.nextDelay(); ok {
		t.Fatal("4th crash within 60s must stop auto-reloading")
	}
	// After 60s window expires, recovery budget resets.
	now = now.Add(65 * time.Second)
	if got, ok := r.nextDelay(); !ok || got != 500*time.Millisecond {
		t.Fatalf("after 60s cooldown: got (%v, %v), want (500ms, true)", got, ok)
	}
}
