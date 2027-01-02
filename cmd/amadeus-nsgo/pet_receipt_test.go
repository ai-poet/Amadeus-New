//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestPetAlpha8Receipts(t *testing.T) {
	fs, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	var ctrl *desktopPetController
	now := time.Now()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctrl = newDesktopPetController(cx, fs, newStageStateHub(cx), nil, nil, nil)
		ctrl.gestureNow = func() time.Time { return now }
		ctrl.backgroundFor = ctrl.sprites.SameSkinBackground
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))
	click := func(label, text, id string) {
		t.Helper()
		app.RightClick("id:pet-sprite-stage")
		app.ChoosePopup(label)
		app.Advance(time.Millisecond)
		app.Find("text:" + text)
		icon := app.Find("id:pet-drag-receipt-icon")
		if !bytes.Equal(icon.Image.Source.Data, receiptIcons[id].Data) || icon.Image.Source.Empty() || icon.Frame.Size.Width != 24 {
			t.Fatalf("wrong icon: %s, width %v", id, icon.Frame.Size.Width)
		}
		if app.Find("id:pet-drag-receipt").Props.PointerEvents != core.PointerEventsNone {
			t.Fatal("receipt intercepted input")
		}
	}
	click("摸摸她", "收到轻抚", "pet")
	click("戳一下", "轻一点", "tap")
	click("招招手", "你好呀", "wave")
	first := ctrl.hub.Snapshot()
	if first.Clip != "wave_hello" {
		t.Fatal(first.Clip)
	}
	now = now.Add(59999 * time.Millisecond)
	click("招招手", "你好呀", "wave")
	if ctrl.hub.Snapshot().ClipSeq != first.ClipSeq {
		t.Fatal("greeting replayed before cooldown")
	}
	now = now.Add(time.Millisecond)
	click("招招手", "你好呀", "wave")
	if ctrl.hub.Snapshot().ClipSeq <= first.ClipSeq {
		t.Fatal("greeting did not restart at cooldown boundary")
	}
	yes, no := true, false
	ctrl.hub.ClearClip()
	ctrl.hub.ApplyPatch(host.StageStatePayload{Speaking: &yes})
	click("比个心", "收到心意", "heart")
	if ctrl.hub.Snapshot().Clip != "" || ctrl.localEmotionSig.GetUntracked() == petGestureHeartExpression {
		t.Fatal("gesture took over speech")
	}
	ctrl.hub.ApplyPatch(host.StageStatePayload{Speaking: &no, Skin: "christmas", SceneTime: "noon"})
	app.Advance(time.Millisecond)
	click("比个心", "收到心意", "heart")
	if ctrl.hub.Snapshot().Clip != "" {
		t.Fatal("borrowed default clip")
	}
	frame := ctrl.sprites.ResolveFrame("christmas", "blush/pose-shy-clasp", true, 1)
	if !frame.FullOnly || !frame.Head.Empty() || !frame.Mouth.Empty() || frame.Body.Empty() || frame.ExpressionKey != "xmas_blush" {
		t.Fatal("bad christmas pose")
	}
	bg := app.Find("id:pet-phone-bg")
	if !bytes.Equal(bg.Image.Source.Data, mustReadWebAsset(t, fs, "sprites/christmas/backgrounds/desk-night.webp")) {
		t.Fatal("borrowed noon background")
	}
}

func TestPetDragBlurRestoresOriginalWindow(t *testing.T) {
	env := core.Environment{OS: core.OSMacOS, CanPlaceWindows: true, Lifecycle: core.LifecycleActive, WindowFrame: core.WindowFrame{Width: 334, Height: 520, Move: true, X: 100, Y: 82}}
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctrl = newDesktopPetController(cx, nil, newStageStateHub(cx), nil, nil, nil)
		return ctrl.renderPetContent(cx)
	}, nsgotest.Environment(env), nsgotest.Size(334, 520))
	app.Advance(300 * time.Millisecond)
	env.WindowFrame.X = 125
	app.SetEnvironment(env)
	if r := ctrl.dragReceiptSig.GetUntracked(); r.Text != dragReceiptMoving {
		t.Fatalf("no start: %+v", r)
	}
	n := len(app.Window)
	env.Lifecycle = core.LifecycleInactive
	app.SetEnvironment(env)
	app.Advance(300 * time.Millisecond)
	frames := setFrameRequestsSince(app.Window, n)
	if len(frames) == 0 || frames[len(frames)-1].X != 100 {
		t.Fatalf("bad drag rollback: %+v", frames)
	}
	if r := ctrl.dragReceiptSig.GetUntracked(); r.Text != dragReceiptCancelled || ctrl.liftedSig.GetUntracked() {
		t.Fatalf("cancel overwritten: %+v", r)
	}
}
