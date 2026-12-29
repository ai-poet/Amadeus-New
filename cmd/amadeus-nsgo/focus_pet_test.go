//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestPetControlBubbleActionDisplaysOnDesktopPet(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var hub *StageStateHub
	var ctrl *desktopPetController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	// Production wiring: Bridge -> ScopeHost -> desktopPetController.Control.
	sh := newScopeHost(nil)
	sh.SetStageHub(hub)
	sh.SetPetController(ctrl.Control)
	bridge := host.NewBridge(host.BridgeOptions{Host: sh})

	callBridge := func(msg string) ([]byte, bool) {
		type res struct {
			raw []byte
			ok  bool
		}
		ch := make(chan res, 1)
		go func() {
			raw, ok := bridge.HandleMessage("http://127.0.0.1:39200", msg)
			ch <- res{raw: raw, ok: ok}
		}()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			app.Advance(10 * time.Millisecond)
			select {
			case r := <-ch:
				return r.raw, r.ok
			default:
			}
		}
		t.Fatalf("bridge call timed out: %s", msg)
		return nil, false
	}

	// 1. Valid pet.control bubble action sets bubble text + emotion + expiry and renders pet-bubble.
	raw, ok := callBridge(
		`{"id":"b1","op":"pet.control","args":{"action":"bubble","text":"辛苦了，先喝口水吧！","emotion":"happy","durationMs":6000}}`,
	)
	if !ok {
		t.Fatal("bridge dropped pet.control bubble")
	}
	var resp struct {
		OK     bool           `json:"ok"`
		Result host.PetStatus `json:"result"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || !resp.OK {
		t.Fatalf("pet.control bubble failed: err=%v raw=%s", err, raw)
	}

	app.Advance(30 * time.Millisecond)
	app.Find("id:pet-bubble")
	app.Find("text:辛苦了，先喝口水吧！")

	var gotBubble, gotEmotion string
	var gotExpire time.Time
	app.Post(func() {
		gotBubble = ctrl.localBubbleSig.GetUntracked()
		gotEmotion = ctrl.localEmotionSig.GetUntracked()
		gotExpire = ctrl.bubbleExpireSig.GetUntracked()
	})
	app.Settle()
	if gotBubble != "辛苦了，先喝口水吧！" {
		t.Fatalf("localBubbleSig = %q, want 辛苦了，先喝口水吧！", gotBubble)
	}
	if gotEmotion != "happy" {
		t.Fatalf("localEmotionSig = %q, want happy", gotEmotion)
	}
	if rem := time.Until(gotExpire); rem < 4*time.Second || rem > 7*time.Second {
		t.Fatalf("unexpected bubble expiry duration remaining: %v", rem)
	}

	// 2. Empty text is rejected by both Bridge and ScopeHost.ControlPet.
	badRaw, ok := callBridge(
		`{"id":"b2","op":"pet.control","args":{"action":"bubble","text":"  "}}`,
	)
	if !ok {
		t.Fatal("bridge must reply to invalid bubble request")
	}
	var badResp host.Response
	if err := json.Unmarshal(badRaw, &badResp); err != nil || badResp.OK || badResp.Error == nil || badResp.Error.Code != "invalid_args" {
		t.Fatalf("expected invalid_args for empty bubble text, got %s", badRaw)
	}
	empty := "   "
	if _, err := sh.ControlPet(host.PetControlRequest{Action: host.PetControlActionBubble, Text: &empty}); err == nil {
		t.Fatal("ScopeHost.ControlPet must reject empty bubble text")
	}

	// 3. Duration helper defaults & clamps cleanly.
	if d := resolvePetBubbleDuration(nil, nil); d != petControlBubbleDefaultDuration {
		t.Fatalf("default duration = %v, want %v", d, petControlBubbleDefaultDuration)
	}
	tooShort := 200
	if d := resolvePetBubbleDuration(&tooShort, nil); d != petControlBubbleMinDuration {
		t.Fatalf("short clamp = %v, want %v", d, petControlBubbleMinDuration)
	}
	tooLong := 99000
	if d := resolvePetBubbleDuration(nil, &tooLong); d != petControlBubbleMaxDuration {
		t.Fatalf("long clamp = %v, want %v", d, petControlBubbleMaxDuration)
	}
}

func TestDesktopPetSuppressesRandomIdleQuipDuringFocus(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var hub *StageStateHub
	var ctrl *desktopPetController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	focusOn := true
	hub.ApplyPatch(host.StageStatePayload{Focus: &focusOn})
	app.Advance(30 * time.Millisecond)

	// Open then close quick capsule by tapping sprite twice: during Focus, no idle quip bubble pops.
	app.Press("id:pet-sprite-stage")
	app.Press("id:pet-sprite-stage")
	app.Advance(30 * time.Millisecond)

	var gotBubble string
	app.Post(func() {
		gotBubble = ctrl.localBubbleSig.GetUntracked()
	})
	app.Settle()
	if gotBubble != "" {
		t.Fatalf("expected no random idle quip during focus, got %q", gotBubble)
	}
}
