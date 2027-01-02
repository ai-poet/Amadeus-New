package main

import (
	"io/fs"
	"math"
	"math/rand/v2"
	"time"

	"github.com/ai-poet/amadeus-system-new/web"
	"github.com/nsgo-dev/nsgo/core"
)

var receiptIcons = func() map[string]core.ImageSource {
	icons := make(map[string]core.ImageSource)
	for _, id := range []string{"pet", "tap", "wave", "heart", "move"} {
		raw, err := web.ReceiptIcons.ReadFile("public/stickers/receipt/" + id + ".webp")
		if err == nil {
			icons[id] = core.ImageSource{Data: raw}
		}
	}
	return icons
}()

func receiptMoveIconSource() core.ImageSource { return receiptIcons["move"] }

// dragReceiptIconForFS prefers webFS stickers/receipt/move.webp when built into
// web/dist, and falls back to the embedded copy so drag receipts render the move
// icon immediately without requiring a web/dist rebuild.
func dragReceiptIconForFS(webFS fs.FS) core.ImageSource {
	if webFS != nil {
		if raw, err := fs.ReadFile(webFS, "stickers/receipt/move.webp"); err == nil && len(raw) > 0 {
			return core.ImageSource{Data: raw}
		}
	}
	return receiptMoveIconSource()
}

// R05 拖动回执常量与纯状态机（HANDOFF R05）：
// - 开始拖动（越过拖动阈值）：显示「移动中」（仅一次，移动采样绝不刷回执）；
// - 松开提交：显示「已移动」；
// - 取消 / 失焦：显示「已取消」并回滚原位，松开不补点；
// - 无法拖动 / 位置固定：提示「位置固定」，绝不报告移动成功；
// - 摆放：置于与指针相反的窗角以避让落点；窄窗空间不够（<140pt）只留远侧文字、不占图标位。
const (
	dragReceiptMoving    = "移动中"
	dragReceiptMoved     = "已移动"
	dragReceiptCancelled = "已取消"
	dragReceiptFixed     = "位置固定"

	dragReceiptEndDuration       = 1600 * time.Millisecond
	dragReceiptIconMinBoxWidth   = core.Points(140)
	dragReceiptIconDisplayPoints = core.Points(24)
)

func (r petDragReceipt) icon(move core.ImageSource) core.ImageSource {
	if !r.ShowIcon {
		return core.ImageSource{}
	}
	if r.IconID == "" {
		return move
	}
	return receiptIcons[r.IconID]
}

func gestureReceipt(gesture string) petDragReceipt {
	r := petDragReceipt{Active: true, ShowIcon: true, Corner: dragCornerBottomRight}
	switch gesture {
	case petGesturePet:
		r.Text, r.IconID = "收到轻抚", "pet"
	case petGesturePoke:
		r.Text, r.IconID = "轻一点", "tap"
	case petGestureWave:
		r.Text, r.IconID, r.Corner = "你好呀", "wave", dragCornerBottomLeft
	case petGestureHeart:
		r.Text, r.IconID = "收到心意", "heart"
	default:
		return petDragReceipt{}
	}
	return r
}

type dragReceiptCorner string

const (
	dragCornerTopLeft     dragReceiptCorner = "top-left"
	dragCornerTopRight    dragReceiptCorner = "top-right"
	dragCornerBottomLeft  dragReceiptCorner = "bottom-left"
	dragCornerBottomRight dragReceiptCorner = "bottom-right"
)

type petDragReceipt struct {
	IconID   string
	Text     string
	Corner   dragReceiptCorner
	ShowIcon bool
	Active   bool
}

// oppositeCornerForPointer chooses the corner opposite the pointer inside boxW×boxH
// so the R05 drag receipt avoids the fingertip, drag path, and predicted landing spot.
func oppositeCornerForPointer(pointerX, pointerY, boxW, boxH core.Points) dragReceiptCorner {
	if boxW <= 0 || boxH <= 0 {
		return dragCornerTopLeft
	}
	leftHalf := pointerX < boxW/2
	topHalf := pointerY < boxH/2
	switch {
	case leftHalf && topHalf:
		return dragCornerBottomRight
	case !leftHalf && topHalf:
		return dragCornerBottomLeft
	case leftHalf && !topHalf:
		return dragCornerTopRight
	default:
		return dragCornerTopLeft
	}
}

// oppositeCornerForDelta chooses the corner opposite the drag movement vector
// when pointer coordinates inside the window are not directly reported (e.g. OS WindowDrag).
func oppositeCornerForDelta(dx, dy core.Points) dragReceiptCorner {
	movingRight := dx >= 0
	movingDown := dy >= 0
	switch {
	case movingRight && movingDown:
		return dragCornerTopLeft
	case !movingRight && movingDown:
		return dragCornerTopRight
	case movingRight && !movingDown:
		return dragCornerBottomLeft
	default:
		return dragCornerBottomRight
	}
}

// dragReceiptShowIconForWidth reports whether the window screen is wide enough
// to show the move icon alongside text (narrow compact overlays drop the icon
// and keep far-side text only, per HANDOFF R05).
func dragReceiptShowIconForWidth(boxW core.Points, iconAvailable bool) bool {
	return iconAvailable && boxW >= dragReceiptIconMinBoxWidth
}

// dragReceiptCornerStyle builds the non-blocking absolute badge style pinned to corner.
func dragReceiptCornerStyle(corner dragReceiptCorner, margin core.Points, z int, compact bool) core.Style {
	padV := core.Points(4)
	padH := core.Points(8)
	radius := core.Points(10)
	if compact {
		padV = 2
		padH = 6
		radius = 8
	}
	st := core.Style{
		Position:      core.Absolute,
		ZIndex:        z,
		Direction:     core.Row,
		AlignItems:    core.AlignCenter,
		Gap:           4,
		Padding:       core.Symmetric(padV, padH),
		Background:    core.RGBA(0x14111B, 0.90),
		BorderWidth:   1,
		BorderColor:   core.RGBA(0xFFD700, 0.45),
		CornerRadius:  radius,
		PointerEvents: core.PointerEventsNone,
	}
	switch corner {
	case dragCornerTopRight:
		st.Top = core.Pt(margin)
		st.Right = core.Pt(margin)
	case dragCornerBottomLeft:
		st.Bottom = core.Pt(margin)
		st.Left = core.Pt(margin)
	case dragCornerBottomRight:
		st.Bottom = core.Pt(margin)
		st.Right = core.Pt(margin)
	default:
		st.Top = core.Pt(margin)
		st.Left = core.Pt(margin)
	}
	return st
}

// dragReceiptTracker tracks one R05 drag lifecycle:
// - one Begin ("移动中") per drag, ignoring move samples so receipts never spam;
// - one Commit ("已移动") on release, or one Cancel ("已取消" + origin rollback) on cancel/blur;
// - fixed/undraggable host reports "位置固定" and never commits success.
type dragReceiptTracker struct {
	active      bool
	hasOrigin   bool
	origin      core.WindowFrame
	corner      dragReceiptCorner
	phase       string
	text        string
	emitCount   int
	sampleCount int
}

func (t *dragReceiptTracker) Begin(
	canDrag bool,
	origin core.WindowFrame,
	pointerX, pointerY, boxW, boxH core.Points,
	hasPointer bool,
	dx, dy core.Points,
) (string, bool) {
	if !canDrag {
		t.active = false
		t.hasOrigin = false
		t.phase = "fixed"
		t.text = dragReceiptFixed
		t.corner = oppositeCornerForPointer(pointerX, pointerY, boxW, boxH)
		t.emitCount++
		return dragReceiptFixed, true
	}
	if t.active {
		// 移动采样绝不重复刷新回执
		return "", false
	}
	t.active = true
	t.origin = origin
	t.hasOrigin = origin.Width > 0 && origin.Height > 0
	if hasPointer {
		t.corner = oppositeCornerForPointer(pointerX, pointerY, boxW, boxH)
	} else {
		t.corner = oppositeCornerForDelta(dx, dy)
	}
	t.phase = "moving"
	t.text = dragReceiptMoving
	t.emitCount++
	return dragReceiptMoving, true
}

func (t *dragReceiptTracker) UpdateSample(_, _ core.Points) {
	if !t.active {
		return
	}
	// 只计数采样，绝不刷新回执文字或增加 emitCount
	t.sampleCount++
}

func (t *dragReceiptTracker) Commit() (string, bool) {
	if !t.active {
		return "", false
	}
	t.active = false
	t.hasOrigin = false
	t.phase = "moved"
	t.text = dragReceiptMoved
	t.emitCount++
	return dragReceiptMoved, true
}

func (t *dragReceiptTracker) Cancel() (string, core.WindowFrame, bool) {
	if !t.active {
		return "", core.WindowFrame{}, false
	}
	origin := t.origin
	hasOrigin := t.hasOrigin
	t.active = false
	t.hasOrigin = false
	t.phase = "cancelled"
	t.text = dragReceiptCancelled
	t.emitCount++
	return dragReceiptCancelled, origin, hasOrigin
}

func (t *dragReceiptTracker) Active() bool {
	return t.active
}

func (t *dragReceiptTracker) Corner() dragReceiptCorner {
	if t.corner == "" {
		return dragCornerTopLeft
	}
	return t.corner
}

func (t *dragReceiptTracker) EmitCount() int {
	return t.emitCount
}

func (t *dragReceiptTracker) Reset() {
	*t = dragReceiptTracker{}
}

// 拎起晃动与贴边探头/停靠纯状态计算（A5-4b，跨 Android 悬浮窗与桌面桌宠复用）。
//
// 仅作用于立绘/渲染容器内部 transform，绝不修改窗口安全区、点击命中区或输入法避让边界。
// 真机（Android OEM 14/15 边缘手势区与各桌面窗口管理器 X11/Wayland/Windows/macOS）
// 的实际手势阻尼与半身观感需在真机上回归核对，不在本机假实现。

type edgeDockSide string

const (
	edgeDockNone  edgeDockSide = ""
	edgeDockLeft  edgeDockSide = "left"
	edgeDockRight edgeDockSide = "right"

	// edgeDockDetectTolerance 允许窗口坐标存在 <= 2pt 舍入误差仍识别为贴边。
	edgeDockDetectTolerance core.Points = 2
	// edgeDockPeekRatio 贴边探头态仅在容器内偏移立绘 28%，确保主体可见且易点按恢复。
	edgeDockPeekRatio float32 = 0.28
	// edgeDockPeekOpacity 贴边探头态轻微降不透明度，减少对背后内容的干扰。
	edgeDockPeekOpacity float32 = 0.88

	// dragTiltMaxDeg 拎起晃动时的最大倾斜角度（度），避免过度旋转导致立绘裁切变形。
	dragTiltMaxDeg float32 = 12
	// dragTiltSwayDeg 拎起过程中的周期性轻晃幅度（度）。
	dragTiltSwayDeg float32 = 3.2
	// dragLiftOffsetY 拎起时轻微上提的纵向偏移（pt）。
	dragLiftOffsetY core.Points = -4
)

type edgeDockResult struct {
	Side        edgeDockSide
	Peeking     bool
	PeekOffsetX core.Points
	Opacity     float32
}

// edgeDockState 根据窗口坐标与屏幕可用区判断是否贴靠左/右边缘，并计算探头态的容器内偏移。
// 窗口本身仍严格留在安全区内，不遮挡系统返回手势或输入法。
func edgeDockState(x, width, screenLeft, screenWidth, margin core.Points, peeking bool) edgeDockResult {
	if width <= 0 || screenWidth <= 0 || x+width <= screenLeft || x >= screenLeft+screenWidth {
		return edgeDockResult{Side: edgeDockNone, Opacity: 1}
	}
	leftEdge := screenLeft + margin
	rightEdge := max(leftEdge, screenLeft+screenWidth-width-margin)

	side := edgeDockNone
	distLeft := x - leftEdge
	distRight := rightEdge - x
	switch {
	case distLeft <= edgeDockDetectTolerance && distRight <= edgeDockDetectTolerance:
		if distLeft <= distRight {
			side = edgeDockLeft
		} else {
			side = edgeDockRight
		}
	case distLeft <= edgeDockDetectTolerance:
		side = edgeDockLeft
	case distRight <= edgeDockDetectTolerance:
		side = edgeDockRight
	}

	if side == edgeDockNone || !peeking {
		return edgeDockResult{
			Side:        side,
			Peeking:     false,
			PeekOffsetX: 0,
			Opacity:     1,
		}
	}

	offset := core.Points(float32(width) * edgeDockPeekRatio)
	if side == edgeDockLeft {
		offset = -offset
	}
	return edgeDockResult{
		Side:        side,
		Peeking:     true,
		PeekOffsetX: offset,
		Opacity:     edgeDockPeekOpacity,
	}
}

type dragTiltState struct {
	Dragging bool
	DeltaX   core.Points
	Phase    float64
}

type dragTiltResult struct {
	Lifted    bool
	RotateDeg float32
	OffsetY   core.Points
}

// dragTilt 根据拖动状态、水平位移和动画相位计算「拎起晃动」角度与微抬位移。
func dragTilt(s dragTiltState) dragTiltResult {
	if !s.Dragging {
		return dragTiltResult{}
	}
	// 水平拖动方向带动轻微惯性摆角，叠加柔和正弦晃动，限制在 [-12°, +12°]。
	base := float32(-s.DeltaX) * 0.08
	sway := float32(math.Sin(s.Phase)) * dragTiltSwayDeg
	deg := base + sway
	if deg > dragTiltMaxDeg {
		deg = dragTiltMaxDeg
	} else if deg < -dragTiltMaxDeg {
		deg = -dragTiltMaxDeg
	}
	return dragTiltResult{
		Lifted:    true,
		RotateDeg: deg,
		OffsetY:   dragLiftOffsetY,
	}
}

var builtinPetLiftQuotes = []string{
	"喂喂，要掉下去了啦！",
	"别随便把我拎起来啊！",
	"头要晕了…快放我下来！",
}

func pickPetLiftQuote(lastText string, intN func(int) int) string {
	if len(builtinPetLiftQuotes) == 0 {
		return ""
	}
	if len(builtinPetLiftQuotes) == 1 {
		return builtinPetLiftQuotes[0]
	}
	if intN == nil {
		intN = rand.IntN
	}
	candidates := make([]string, 0, len(builtinPetLiftQuotes))
	for _, q := range builtinPetLiftQuotes {
		if q != lastText {
			candidates = append(candidates, q)
		}
	}
	if len(candidates) == 0 {
		candidates = builtinPetLiftQuotes
	}
	idx := intN(len(candidates))
	if idx < 0 || idx >= len(candidates) {
		idx = 0
	}
	return candidates[idx]
}
