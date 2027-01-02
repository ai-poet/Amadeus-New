package main

import (
	"math"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEdgeDockStateLeftRightAndFree(t *testing.T) {
	// 屏幕 0..390，margin=8，宽 112 -> 左贴边 8，右贴边 270
	left := edgeDockState(8, 112, 0, 390, 8, true)
	if left.Side != edgeDockLeft || !left.Peeking || left.PeekOffsetX >= 0 || left.Opacity >= 1 {
		t.Fatalf("left dock unexpected: %+v", left)
	}

	right := edgeDockState(270, 112, 0, 390, 8, true)
	if right.Side != edgeDockRight || !right.Peeking || right.PeekOffsetX <= 0 || right.Opacity >= 1 {
		t.Fatalf("right dock unexpected: %+v", right)
	}

	// 居中位置不进入贴边探头态
	free := edgeDockState(140, 112, 0, 390, 8, true)
	if free.Side != edgeDockNone || free.Peeking || free.PeekOffsetX != 0 || free.Opacity != 1 {
		t.Fatalf("free position unexpected: %+v", free)
	}

	// 贴边但主动退出探头（peeking=false）时恢复无偏移全不透明
	restored := edgeDockState(8, 112, 0, 390, 8, false)
	if restored.Side != edgeDockLeft || restored.Peeking || restored.PeekOffsetX != 0 || restored.Opacity != 1 {
		t.Fatalf("restored dock unexpected: %+v", restored)
	}
}

func TestDragSwayStopsAndResets(t *testing.T) {
	if dock := edgeDockState(-500, 112, 0, 390, 8, true); dock.Peeking {
		t.Fatal("window on another display should not peek")
	}
	now := time.Unix(0, 0)
	busy := true
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		anim := newPetAnimState(cx, petAnimConfig{nowFn: func() time.Time { return now }, dragging: func() bool { return busy }})
		anim.step()
		now = now.Add(125 * time.Millisecond)
		anim.step()
		if math.Abs(anim.dragPhase.GetUntracked()-math.Pi/2) > 0.001 {
			t.Error("sway did not advance during drag")
		}
		now = now.Add(2 * time.Second)
		anim.step()
		if anim.dragPhase.GetUntracked() != 4*math.Pi {
			t.Error("sway not bounded")
		}
		busy = false
		anim.step()
		if anim.dragPhase.GetUntracked() != 0 {
			t.Error("sway not reset")
		}
		return core.View{}
	})
}

func TestDragTiltClampedAndIdleZero(t *testing.T) {
	idle := dragTilt(dragTiltState{Dragging: false, DeltaX: 120, Phase: 1.5})
	if idle.Lifted || idle.RotateDeg != 0 || idle.OffsetY != 0 {
		t.Fatalf("idle dragTilt must be zero: %+v", idle)
	}

	movingRight := dragTilt(dragTiltState{Dragging: true, DeltaX: 80, Phase: 0})
	if !movingRight.Lifted || movingRight.RotateDeg >= 0 || movingRight.OffsetY >= 0 {
		t.Fatalf("movingRight dragTilt unexpected: %+v", movingRight)
	}

	// 极大位移下倾斜角仍被钳制在 [-dragTiltMaxDeg, +dragTiltMaxDeg]
	extreme := dragTilt(dragTiltState{Dragging: true, DeltaX: 5000, Phase: math.Pi / 2})
	if math.Abs(float64(extreme.RotateDeg)) > float64(dragTiltMaxDeg)+1e-4 {
		t.Fatalf("dragTilt exceeded clamp: %v > %v", extreme.RotateDeg, dragTiltMaxDeg)
	}
}

func TestPickPetLiftQuoteNoRepeat(t *testing.T) {
	first := pickPetLiftQuote("", func(int) int { return 0 })
	second := pickPetLiftQuote(first, func(int) int { return 0 })
	if first == "" || second == "" || first == second {
		t.Fatalf("expected non-empty distinct lift quotes, got %q then %q", first, second)
	}
}

func TestMobileOverlayDragEdgeDockPeekAndRestore(t *testing.T) {
	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			Hub:   hub,
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(androidOverlayEnv(390, 844)), nsgotest.Size(mobileOverlayPhoneW, mobileOverlayPhoneH))

	// 拖到屏幕左侧边缘 → 吸附左边界并进入探头态，拎起态归零
	app.Drag("id:mobile-pet-phone", core.Point{X: -400, Y: 0})
	if ctrl.liftedSig.GetUntracked() {
		t.Fatal("liftedSig must be false after drag ends")
	}
	if ctrl.dockSideSig.GetUntracked() != edgeDockLeft || !ctrl.dockPeekSig.GetUntracked() {
		t.Fatalf("expected left dock peek after edge drag, got side=%q peek=%v",
			ctrl.dockSideSig.GetUntracked(), ctrl.dockPeekSig.GetUntracked())
	}

	// 拖离边缘到屏幕中间 → 自动退出贴边探头态
	app.Drag("id:mobile-pet-phone", core.Point{X: 130, Y: 0})
	if ctrl.dockSideSig.GetUntracked() != edgeDockNone || ctrl.dockPeekSig.GetUntracked() {
		t.Fatalf("expected undocked after dragging to center, got side=%q peek=%v",
			ctrl.dockSideSig.GetUntracked(), ctrl.dockPeekSig.GetUntracked())
	}

	// 再次拖到右边缘进入探头态，随后点按手机 → 退出探头态并展开面板
	app.Drag("id:mobile-pet-phone", core.Point{X: 400, Y: 0})
	if ctrl.dockSideSig.GetUntracked() != edgeDockRight || !ctrl.dockPeekSig.GetUntracked() {
		t.Fatalf("expected right dock peek, got side=%q peek=%v",
			ctrl.dockSideSig.GetUntracked(), ctrl.dockPeekSig.GetUntracked())
	}
	app.Press("id:mobile-pet-phone")
	if ctrl.dockPeekSig.GetUntracked() {
		t.Fatal("tapping docked phone must restore from peek state")
	}
	if !ctrl.panelOpenSig.GetUntracked() {
		t.Fatal("tapping phone must still open chat panel")
	}
}
