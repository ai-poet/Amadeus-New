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

func TestDragReceiptStateMachineCornersAndFixedHost(t *testing.T) {
	// 1. 内嵌 move.webp 与交付包完全一致（2584B，WebP 头）
	moveIcon := receiptMoveIconSource()
	if len(moveIcon.Data) != 2584 || string(moveIcon.Data[:4]) != "RIFF" || string(moveIcon.Data[8:12]) != "WEBP" {
		t.Fatalf("unexpected embedded move icon: len=%d", len(moveIcon.Data))
	}

	// 2. 四象限反侧窗角：避开指尖与落点
	if got := oppositeCornerForPointer(20, 20, 200, 400); got != dragCornerBottomRight {
		t.Fatalf("top-left pointer should place badge bottom-right, got %q", got)
	}
	if got := oppositeCornerForPointer(180, 20, 200, 400); got != dragCornerBottomLeft {
		t.Fatalf("top-right pointer should place badge bottom-left, got %q", got)
	}
	if got := oppositeCornerForPointer(20, 360, 200, 400); got != dragCornerTopRight {
		t.Fatalf("bottom-left pointer should place badge top-right, got %q", got)
	}
	if got := oppositeCornerForPointer(180, 360, 200, 400); got != dragCornerTopLeft {
		t.Fatalf("bottom-right pointer should place badge top-left, got %q", got)
	}

	// 窄窗（112pt）不显示图标只留文字，桌面宽屏（268pt）显示图标
	if dragReceiptShowIconForWidth(mobileOverlayPhoneW, true) {
		t.Fatal("compact 112pt phone overlay must drop drag icon and keep text only")
	}
	if !dragReceiptShowIconForWidth(petPhoneScreenW, true) {
		t.Fatal("desktop pet 268pt screen should show move icon when available")
	}
	if dragReceiptShowIconForWidth(petPhoneScreenW, false) {
		t.Fatal("missing icon must not show icon placeholder")
	}

	// 3. 一次拖动：Begin 发一次「移动中」，多次采样不刷回执，Commit 发「已移动」
	var tr dragReceiptTracker
	origin := core.WindowFrame{X: 100, Y: 200, Width: 268, Height: 420, Move: true}
	msg, changed := tr.Begin(true, origin, 20, 20, 268, 420, true, 0, 0)
	if !changed || msg != dragReceiptMoving || tr.Corner() != dragCornerBottomRight || tr.EmitCount() != 1 {
		t.Fatalf("Begin unexpected: msg=%q changed=%v corner=%q emits=%d", msg, changed, tr.Corner(), tr.EmitCount())
	}
	// 移动采样绝不重复发回执
	for i := 0; i < 10; i++ {
		if m2, c2 := tr.Begin(true, origin, 30, 30, 268, 420, true, 5, 5); c2 || m2 != "" {
			t.Fatalf("duplicate Begin must be ignored while active: (%q, %v)", m2, c2)
		}
		tr.UpdateSample(core.Points(i), core.Points(i))
	}
	if tr.EmitCount() != 1 {
		t.Fatalf("move samples must not spam receipts, got emitCount=%d", tr.EmitCount())
	}
	msg, changed = tr.Commit()
	if !changed || msg != dragReceiptMoved || tr.Active() || tr.EmitCount() != 2 {
		t.Fatalf("Commit unexpected: msg=%q changed=%v active=%v emits=%d", msg, changed, tr.Active(), tr.EmitCount())
	}

	// 4. 取消/失焦：输出「已取消」并返回原位回滚
	msg, changed = tr.Begin(true, origin, 200, 300, 268, 420, true, 0, 0)
	if !changed || msg != dragReceiptMoving {
		t.Fatalf("second Begin failed: (%q, %v)", msg, changed)
	}
	cancelMsg, rollback, hasRollback := tr.Cancel()
	if cancelMsg != dragReceiptCancelled || !hasRollback || rollback != origin || tr.Active() {
		t.Fatalf("Cancel unexpected: msg=%q hasRollback=%v rollback=%+v active=%v", cancelMsg, hasRollback, rollback, tr.Active())
	}

	// 5. 无法拖动 / 位置固定：提示「位置固定」，绝不报告移动成功
	fixedMsg, fixedChanged := tr.Begin(false, origin, 10, 10, 268, 420, true, 0, 0)
	if !fixedChanged || fixedMsg != dragReceiptFixed || tr.Active() {
		t.Fatalf("fixed host Begin unexpected: msg=%q changed=%v active=%v", fixedMsg, fixedChanged, tr.Active())
	}
	if commitMsg, commitOK := tr.Commit(); commitOK || commitMsg != "" {
		t.Fatalf("fixed host must never report commit success: (%q, %v)", commitMsg, commitOK)
	}
}

func TestMobileOverlayDragReceiptLifecycleAndCancelRollback(t *testing.T) {
	var ctrl *mobilePetOverlayController
	clock := core.NewManualClock(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			Hub:   hub,
			Now:   clock.Now,
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Clock(clock), nsgotest.Environment(androidOverlayEnv(390, 844)),
		nsgotest.Size(mobileOverlayPhoneW, mobileOverlayPhoneH))

	phone := app.Find("id:mobile-pet-phone")
	pan := func(phase core.GesturePhase, x, y core.Points) {
		app.Report(nsgotest.Event{ID: phone.ID, Kind: nsgotest.EventPan, Phase: phase, Point: core.Point{X: x, Y: y}})
	}

	// 1. 拖动开始 → 显示「移动中」，松手提交 → 显示「已移动」
	pan(core.GestureBegan, -20, 10)
	if got := ctrl.dragReceiptSig.GetUntracked(); !got.Active || got.Text != dragReceiptMoving {
		t.Fatalf("during drag expected %q, got %+v", dragReceiptMoving, got)
	}
	app.Find("id:mobile-pet-drag-receipt")
	pan(core.GestureChanged, -60, 18)
	if got := ctrl.dragReceiptSig.GetUntracked(); !got.Active || got.Text != dragReceiptMoving {
		t.Fatalf("mid-drag move sample changed receipt unexpectedly: %+v", got)
	}
	pan(core.GestureEnded, -80, 20)
	if got := ctrl.dragReceiptSig.GetUntracked(); !got.Active || got.Text != dragReceiptMoved {
		t.Fatalf("after drag commit expected %q, got %+v", dragReceiptMoved, got)
	}

	// 2. 拖动中途取消 → 回滚到拖动前原位并显示「已取消」，且不误开面板或菜单
	beforeCancel := len(app.Window)
	pan(core.GestureBegan, -24, 24)
	movedFrames := setFrameRequestsSince(app.Window, beforeCancel)
	if len(movedFrames) == 0 {
		t.Fatal("expected frame move when drag began")
	}
	originX := movedFrames[0].X + 24
	pan(core.GestureCancelled, -100, 100)
	allFrames := setFrameRequestsSince(app.Window, beforeCancel)
	lastFrame := allFrames[len(allFrames)-1]
	if math.Abs(float64(lastFrame.X-originX)) > 2 {
		t.Fatalf("cancel must roll back window frame to pre-drag originX=%v, got %+v", originX, lastFrame)
	}
	if got := ctrl.dragReceiptSig.GetUntracked(); !got.Active || got.Text != dragReceiptCancelled {
		t.Fatalf("after drag cancel expected %q, got %+v", dragReceiptCancelled, got)
	}
	if ctrl.panelOpenSig.GetUntracked() || ctrl.menuOpenSig.GetUntracked() {
		t.Fatal("cancelled drag must not leak tap/menu")
	}
}
