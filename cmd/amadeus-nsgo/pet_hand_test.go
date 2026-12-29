//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestPetHandBridgeOpTriggersGestureWithCooldownAndGates(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var mu sync.Mutex
	var events []map[string]any
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	fun := config.DefaultSystemCapabilities().Fun
	fun.PetTouch.Enabled = true

	root := core.NewRoot(core.RootOptions{
		Post:    func(fn func()) { fn() },
		Windows: &core.WindowOptions{Width: petTestWindowWidth, Height: petTestWindowHeight},
	})
	tree := core.NewTree(root, core.ApproxTextEngine{})
	tree.SetEnvironment(core.Environment{
		OS: core.OSMacOS,
		WindowCapabilities: core.WindowCapabilities{
			Transparent: true,
			Place:       true,
			Level:       true,
			Workspaces:  true,
			SkipTaskbar: true,
		},
	})
	defer root.Dispose()

	var ctrl *desktopPetController
	tree.Mount(core.AppRoot(func(cx *core.Scope) {
		hub := newStageStateHub(cx)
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
		ctrl.handNow = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		}
		ctrl.funCaps = func() config.FunConfig {
			mu.Lock()
			defer mu.Unlock()
			return fun
		}
	}))
	tree.Commit()

	// Wire Bridge -> ScopeHost -> desktopPetController.HandleHandRequest (production wiring).
	sh := newScopeHost(nil)
	sh.SetPetHandHandler(ctrl.HandleHandRequest)
	bridge := host.NewBridge(host.BridgeOptions{Host: sh})

	callHand := func(id, payload string) host.PetHandResult {
		raw, ok := bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"`+id+`","op":"pet.hand","args":`+payload+`}`)
		if !ok {
			t.Fatalf("bridge dropped pet.hand %s", id)
		}
		var resp struct {
			OK     bool               `json:"ok"`
			Result host.PetHandResult `json:"result"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil || !resp.OK {
			t.Fatalf("pet.hand %s failed: err=%v raw=%s", id, err, raw)
		}
		return resp.Result
	}

	// 1. pet gesture triggers TriggerGesture("pet") -> happy emotion + bubble + pet.quickAction + hand dot.
	res := callHand("h1", `{"x":0.5,"y":0.6,"gesture":"pet","inside":true,"confidence":0.95}`)
	if !res.Accepted {
		t.Fatalf("pet gesture must be accepted, got %+v", res)
	}
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGesturePetExpression {
		t.Fatalf("emotion after pet.hand(pet) = %q, want %q", emo, petGesturePetExpression)
	}
	if bubble := ctrl.localBubbleSig.GetUntracked(); bubble == "" {
		t.Fatal("bubble text must be set after pet.hand(pet)")
	}
	if dot := ctrl.handDotSig.GetUntracked(); !dot.Visible || dot.X != 0.5 || dot.Y != 0.6 {
		t.Fatalf("hand dot not updated: %+v", dot)
	}

	// 2. Second gesture within 1.6s cooldown is debounced by Go side.
	mu.Lock()
	now = now.Add(800 * time.Millisecond)
	mu.Unlock()
	cdRes := callHand("h2", `{"x":0.5,"y":0.6,"gesture":"poke","inside":true}`)
	if cdRes.Accepted || cdRes.Reason != "冷却中" {
		t.Fatalf("gesture during cooldown must be rejected, got %+v", cdRes)
	}

	// 3. After >=1.6s, poke succeeds and switches to angry expression.
	mu.Lock()
	now = now.Add(900 * time.Millisecond)
	mu.Unlock()
	if !ctrl.HandleHand("poke") {
		t.Fatal("HandleHand(poke) after cooldown must succeed")
	}
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGesturePokeExpression {
		t.Fatalf("emotion after HandleHand(poke) = %q, want %q", emo, petGesturePokeExpression)
	}

	// 4. stroke maps to pet gesture after cooldown.
	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	strokeRes := callHand("h4", `{"x":0.55,"y":0.62,"gesture":"stroke","inside":true}`)
	if !strokeRes.Accepted {
		t.Fatalf("stroke gesture must be accepted, got %+v", strokeRes)
	}
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGesturePetExpression {
		t.Fatalf("emotion after stroke = %q, want %q", emo, petGesturePetExpression)
	}

	// 5. fun.petTouch.enabled=false blocks pet.hand.
	mu.Lock()
	fun.PetTouch.Enabled = false
	now = now.Add(3 * time.Second)
	mu.Unlock()
	offRes := callHand("h5", `{"x":0.5,"y":0.6,"gesture":"pet","inside":true}`)
	if offRes.Accepted {
		t.Fatalf("pet.hand must be rejected when fun.petTouch.enabled=false, got %+v", offRes)
	}

	// 6. chatOpen=true blocks pet.hand even when fun.petTouch.enabled=true.
	mu.Lock()
	fun.PetTouch.Enabled = true
	now = now.Add(3 * time.Second)
	mu.Unlock()
	ctrl.setChatPageURL("http://127.0.0.1:39200")
	open := true
	ctrl.SetChatOpen(&open)
	chatRes := callHand("h6", `{"x":0.5,"y":0.6,"gesture":"pet","inside":true}`)
	if chatRes.Accepted || chatRes.Reason != "桌宠处于对话态" {
		t.Fatalf("pet.hand must be rejected while chatOpen=true, got %+v", chatRes)
	}

	// Verify pet.quickAction events were emitted for pet, poke, and stroke(->pet).
	mu.Lock()
	defer mu.Unlock()
	var gestures []string
	for _, ev := range events {
		if ev["event"] == "pet.quickAction" && ev["action"] == "gesture" {
			if g, ok := ev["gesture"].(string); ok {
				gestures = append(gestures, g)
			}
		}
	}
	if len(gestures) != 3 || gestures[0] != "pet" || gestures[1] != "poke" || gestures[2] != "pet" {
		t.Fatalf("unexpected emitted gestures: %v", gestures)
	}
}

func TestPetHandDotRendersInPetUIAndCapabilitiesDefaultFalse(t *testing.T) {
	// Capabilities snapshot exposes fun.petTouch.enabled=false by default.
	defCaps := config.DefaultSystemCapabilities()
	snap := buildCapabilitiesSnapshot("linux", defCaps, 0, "", true, 3, "", map[string]string{}, false)
	if snap.Capabilities.Fun == nil {
		t.Fatal("Capabilities.Fun must not be nil")
	}
	if snap.Capabilities.Fun.PetTouch.Enabled {
		t.Fatal("default Capabilities.Fun.PetTouch.Enabled must be false")
	}
	defCaps.Fun.PetTouch.Enabled = true
	snapOn := buildCapabilitiesSnapshot("linux", defCaps, 0, "", true, 3, "", map[string]string{}, false)
	if !snapOn.Capabilities.Fun.PetTouch.Enabled {
		t.Fatal("Capabilities.Fun.PetTouch.Enabled must reflect true")
	}

	// Verify hand dot renders inside pet UI when active.
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	app.Post(func() {
		ctrl.updateHandDotOnEngine(0.5, 0.65, true, petGesturePet)
		ok, _ := ctrl.handleHandOnEngine(petGesturePet)
		if !ok {
			t.Error("handleHandOnEngine(pet) failed")
		}
	})
	app.Advance(30 * time.Millisecond)
	app.Find("id:pet-hand-dot")
	app.Find("id:pet-bubble")
}
