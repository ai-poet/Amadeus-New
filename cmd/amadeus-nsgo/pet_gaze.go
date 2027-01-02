package main

import (
	"math"
	"strings"
	"time"
)

// 桌面桌宠摄像头手势 2.0 视线跟随（纯逻辑可单测）：
// 将前端经 pet.hand 桥节流转发的归一化指尖坐标 (x, y) 映射为 5 方向视线
// （left / center / right / up / down），与主舞台 gaze.ts 使用同一套死区与水平优先规则：
//   - 默认皮肤 manifest.gaze 已内置 5 方向整图，直接切 gaze 帧；
//   - 圣诞皮肤等无 gaze 配置时，用现有表情（side / sided_pleasant / sided_thinking）近似，
//     绝不跨皮回退默认皮肤。
//
// 隐私边界：仅消费归一化 (x, y) 坐标，不读图像、不落盘、不上传。
const (
	petGazeDeadzoneX          = 0.12
	petGazeDeadzoneY          = 0.14
	petGazeHorizontalPriority = 1.25
	petHandGazeThrottle       = 80 * time.Millisecond
	petHandGazeTimeout        = 1800 * time.Millisecond
	petHandGazeSmoothAlpha    = 0.45
)

// classifyPetHandGaze 将归一化坐标 [0,1]×[0,1] 映射为 5 向视线（allowVertical=false 时退化为 3 向）。
func classifyPetHandGaze(x, y float64, allowVertical bool) string {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return "center"
	}
	cx := math.Max(0, math.Min(1, x))
	dx := cx - 0.5

	if allowVertical && !math.IsNaN(y) && !math.IsInf(y, 0) {
		cy := math.Max(0, math.Min(1, y))
		dy := cy - 0.5
		absX := math.Abs(dx)
		absY := math.Abs(dy)
		if absY > petGazeDeadzoneY && absY > absX*petGazeHorizontalPriority {
			if dy < 0 {
				return "up"
			}
			return "down"
		}
	}

	if dx < -petGazeDeadzoneX {
		return "left"
	}
	if dx > petGazeDeadzoneX {
		return "right"
	}
	return "center"
}

// petGazeFallbackExpression 在当前皮肤没有 gaze 帧（如圣诞皮肤）时，用现有表情近似视线方向。
func petGazeFallbackExpression(dir string) string {
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "left", "right":
		return "side"
	case "up":
		return "sided_pleasant"
	case "down":
		return "sided_thinking"
	default:
		return ""
	}
}

// petHandGazeTracker 维护桌面桌宠的手部视线平滑、节流与离开/超时复位状态（纯逻辑，仅引擎协程访问）。
type petHandGazeTracker struct {
	throttle time.Duration
	timeout  time.Duration
	alpha    float64

	active       bool
	dir          string
	smoothX      float64
	smoothY      float64
	hasSmooth    bool
	lastUpdateAt time.Time
	expireAt     time.Time
}

func newPetHandGazeTracker() *petHandGazeTracker {
	return &petHandGazeTracker{
		throttle: petHandGazeThrottle,
		timeout:  petHandGazeTimeout,
		alpha:    petHandGazeSmoothAlpha,
	}
}

func (t *petHandGazeTracker) Direction() string {
	if t == nil || !t.active {
		return ""
	}
	return t.dir
}

func (t *petHandGazeTracker) Clear() bool {
	if t == nil {
		return false
	}
	wasActive := t.active || t.dir != ""
	t.active = false
	t.dir = ""
	t.hasSmooth = false
	t.lastUpdateAt = time.Time{}
	t.expireAt = time.Time{}
	return wasActive
}

func (t *petHandGazeTracker) Expire(now time.Time) bool {
	if t == nil || !t.active || t.expireAt.IsZero() {
		return false
	}
	if !now.Before(t.expireAt) || now.Before(t.lastUpdateAt) {
		return t.Clear()
	}
	return false
}

// Update 接收一帧归一化手部坐标，返回最新视线方向（"" 表示已归位空闲）、方向是否变化以及过期时间。
func (t *petHandGazeTracker) Update(x, y float64, visible, allowVertical bool, now time.Time) (dir string, changed bool, expireAt time.Time) {
	if t == nil {
		return "", false, time.Time{}
	}
	if !visible || math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		return "", t.Clear(), time.Time{}
	}
	cx := math.Max(0, math.Min(1, x))
	cy := math.Max(0, math.Min(1, y))

	if t.active && !t.lastUpdateAt.IsZero() && t.throttle > 0 && !now.Before(t.lastUpdateAt) && now.Sub(t.lastUpdateAt) < t.throttle {
		t.expireAt = now.Add(t.timeout)
		return t.dir, false, t.expireAt
	}

	if !t.hasSmooth {
		t.smoothX = cx
		t.smoothY = cy
		t.hasSmooth = true
	} else {
		a := t.alpha
		if a <= 0 || a > 1 {
			a = petHandGazeSmoothAlpha
		}
		t.smoothX = t.smoothX + a*(cx-t.smoothX)
		t.smoothY = t.smoothY + a*(cy-t.smoothY)
	}

	nextDir := classifyPetHandGaze(t.smoothX, t.smoothY, allowVertical)
	prevDir := t.dir
	wasActive := t.active
	t.active = true
	t.dir = nextDir
	t.lastUpdateAt = now
	t.expireAt = now.Add(t.timeout)
	return nextDir, !wasActive || nextDir != prevDir, t.expireAt
}
