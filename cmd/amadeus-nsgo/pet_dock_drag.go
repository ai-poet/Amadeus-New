package main

import (
	"math"
	"math/rand/v2"

	"github.com/nsgo-dev/nsgo/core"
)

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
