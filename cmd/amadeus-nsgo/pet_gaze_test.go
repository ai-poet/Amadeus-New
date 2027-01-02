//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestPetHandGazeClassificationAndFallback(t *testing.T) {
	// 5 向视线判定：死区居中、左右优先、正上/正下与非法值保护
	cases := []struct {
		x, y          float64
		allowVertical bool
		want          string
	}{
		{0.5, 0.5, true, "center"},
		{0.40, 0.52, true, "center"},
		{0.60, 0.48, true, "center"},
		{0.15, 0.5, true, "left"},
		{0.85, 0.5, true, "right"},
		{0.5, 0.12, true, "up"},
		{0.5, 0.88, true, "down"},
		{0.2, 0.2, true, "left"},   // 45° 水平优先
		{0.8, 0.8, true, "right"},  // 45° 水平优先
		{0.5, 0.1, false, "center"}, // 禁用纵向时退回 3 向
		{math.NaN(), 0.5, true, "center"},
	}
	for _, tc := range cases {
		if got := classifyPetHandGaze(tc.x, tc.y, tc.allowVertical); got != tc.want {
			t.Fatalf("classifyPetHandGaze(%v,%v,%v) = %q, want %q", tc.x, tc.y, tc.allowVertical, got, tc.want)
		}
	}

	// 无 gaze 图皮肤的表情近似映射
	if got := petGazeFallbackExpression("left"); got != "side" {
		t.Fatalf("fallback(left) = %q, want side", got)
	}
	if got := petGazeFallbackExpression("right"); got != "side" {
		t.Fatalf("fallback(right) = %q, want side", got)
	}
	if got := petGazeFallbackExpression("up"); got != "sided_pleasant" {
		t.Fatalf("fallback(up) = %q, want sided_pleasant", got)
	}
	if got := petGazeFallbackExpression("down"); got != "sided_thinking" {
		t.Fatalf("fallback(down) = %q, want sided_thinking", got)
	}
	if got := petGazeFallbackExpression("center"); got != "" {
		t.Fatalf("fallback(center) = %q, want empty", got)
	}
}

func TestPetHandGazeTrackerSmoothThrottleAndLeaveReset(t *testing.T) {
	tr := newPetHandGazeTracker()
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	// 1. 首帧直通进入左侧视线
	dir, changed, _ := tr.Update(0.1, 0.5, true, true, t0)
	if dir != "left" || !changed || tr.Direction() != "left" {
		t.Fatalf("first update = (%q,%v) dir=%q, want (left,true)", dir, changed, tr.Direction())
	}

	// 2. 80ms 节流窗口内的突发坐标被节流忽略
	dir2, changed2, _ := tr.Update(0.9, 0.5, true, true, t0.Add(30*time.Millisecond))
	if dir2 != "left" || changed2 {
		t.Fatalf("throttled update = (%q,%v), want (left,false)", dir2, changed2)
	}

	// 3. 越过节流后连续移到右侧，经平滑切换为 right
	tr.Update(0.9, 0.5, true, true, t0.Add(100*time.Millisecond))
	dir3, _, _ := tr.Update(0.9, 0.5, true, true, t0.Add(200*time.Millisecond))
	if dir3 != "right" {
		t.Fatalf("after moving right = %q, want right", dir3)
	}

	// 4. 显式离开（visible=false）立即复位
	dir4, changed4, _ := tr.Update(0.9, 0.5, false, true, t0.Add(260*time.Millisecond))
	if dir4 != "" || !changed4 || tr.Direction() != "" {
		t.Fatalf("leave reset = (%q,%v) dir=%q, want empty", dir4, changed4, tr.Direction())
	}

	// 5. 久无更新超时（>1800ms）自动复位
	tr.Update(0.5, 0.1, true, true, t0.Add(300*time.Millisecond))
	if tr.Direction() != "up" {
		t.Fatalf("direction = %q, want up", tr.Direction())
	}
	if tr.Expire(t0.Add(1500 * time.Millisecond)) {
		t.Fatal("must not expire before timeout")
	}
	if !tr.Expire(t0.Add(2200 * time.Millisecond)) || tr.Direction() != "" {
		t.Fatalf("must expire after timeout, dir=%q", tr.Direction())
	}
}

func TestPetSpriteGazeFrameDefaultAndChristmas(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	lib := newPetSpriteLibrary(webFS)
	if !lib.HasGaze("default") {
		t.Fatal("default skin manifest must support gaze")
	}
	for _, dir := range []string{"left", "center", "right", "up", "down"} {
		if img := lib.GazeFrame("default", dir); img.Empty() {
			t.Fatalf("default GazeFrame(%q) must not be empty", dir)
		}
	}
	// 圣诞皮肤无 gaze 帧，绝不跨皮回退默认皮肤
	if lib.HasGaze("christmas") {
		t.Fatal("christmas skin must report HasGaze=false")
	}
	if img := lib.GazeFrame("christmas", "left"); !img.Empty() {
		t.Fatal("christmas GazeFrame must remain empty (no cross-skin fallback)")
	}
}

func TestPetHandGazeAndNewGesturesInPetWindow(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var mu sync.Mutex
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	fun := config.DefaultSystemCapabilities().Fun
	fun.PetTouch.Enabled = true

	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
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
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	sh := newScopeHost(nil)
	sh.SetPetHandHandler(ctrl.HandleHandRequest)
	bridge := host.NewBridge(host.BridgeOptions{Host: sh})

	callHand := func(id, payload string) host.PetHandResult {
		t.Helper()
		type out struct {
			raw []byte
			ok  bool
		}
		done := make(chan out, 1)
		go func() {
			raw, ok := bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"`+id+`","op":"pet.hand","args":`+payload+`}`)
			done <- out{raw, ok}
		}()
		pump := time.NewTicker(time.Millisecond)
		defer pump.Stop()
		deadline := time.After(3 * time.Second)
		var res out
		for {
			select {
			case res = <-done:
				goto parsed
			case <-pump.C:
				app.Advance(10 * time.Millisecond)
			case <-deadline:
				t.Fatalf("pet.hand %s timed out", id)
			}
		}
	parsed:
		if !res.ok {
			t.Fatalf("bridge dropped pet.hand %s", id)
		}
		var resp struct {
			OK     bool               `json:"ok"`
			Result host.PetHandResult `json:"result"`
		}
		if err := json.Unmarshal(res.raw, &resp); err != nil || !resp.OK {
			t.Fatalf("pet.hand %s failed: err=%v raw=%s", id, err, res.raw)
		}
		return resp.Result
	}

	// 1. 仅传手部坐标（包围盒外、无手势）→ 驱动桌宠 5 向 gaze 并渲染 pet-gaze-layer
	res := callHand("g1", `{"x":0.12,"y":0.5,"gesture":"","inside":false,"visible":true,"confidence":0.95}`)
	if !res.Accepted {
		t.Fatalf("cursor gaze packet must be accepted, got %+v", res)
	}
	if got := ctrl.handGazeSig.GetUntracked(); got != "left" {
		t.Fatalf("handGazeSig = %q, want left", got)
	}
	app.Advance(30 * time.Millisecond)
	app.Find("id:pet-gaze-layer")

	// 2. 手离开（visible=false）→ 立即归位空闲，恢复分层立绘
	mu.Lock()
	now = now.Add(150 * time.Millisecond)
	mu.Unlock()
	leaveRes := callHand("g2", `{"x":0.12,"y":0.5,"gesture":"","inside":false,"visible":false,"confidence":0}`)
	if !leaveRes.Accepted {
		t.Fatalf("leave packet must be accepted, got %+v", leaveRes)
	}
	if got := ctrl.handGazeSig.GetUntracked(); got != "" {
		t.Fatalf("handGazeSig after leave = %q, want empty", got)
	}
	app.Advance(30 * time.Millisecond)
	app.Find("id:pet-layered-sprite")

	// 3. 新手势 wave / heart / palm_stop 均能正确触发对应表情与气泡（带冷却）
	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	if w := callHand("g3", `{"x":0.5,"y":0.3,"gesture":"wave","inside":false,"visible":true}`); !w.Accepted {
		t.Fatalf("wave must be accepted, got %+v", w)
	}
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGestureWaveExpression {
		t.Fatalf("wave emotion = %q, want %q", emo, petGestureWaveExpression)
	}

	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	if h := callHand("g4", `{"x":0.5,"y":0.3,"gesture":"heart","inside":false,"visible":true}`); !h.Accepted {
		t.Fatalf("heart must be accepted, got %+v", h)
	}
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGestureHeartExpression {
		t.Fatalf("heart emotion = %q, want %q", emo, petGestureHeartExpression)
	}

	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	if ps := callHand("g5", `{"x":0.5,"y":0.5,"gesture":"palm_stop","inside":true,"visible":true}`); !ps.Accepted {
		t.Fatalf("palm_stop must be accepted, got %+v", ps)
	}
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGesturePalmStopExpression {
		t.Fatalf("palm_stop emotion = %q, want %q", emo, petGesturePalmStopExpression)
	}

	// 4. look_point 在桌宠侧绝不绕过主舞台权限静默截屏
	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	if lp := callHand("g6", `{"x":0.5,"y":0.5,"gesture":"look_point","inside":true,"visible":true}`); lp.Accepted {
		t.Fatalf("look_point on pet must not silently capture, got %+v", lp)
	}

	// 5. 关闭开关后立即清空视线并拒绝后续坐标
	mu.Lock()
	fun.PetTouch.Enabled = false
	now = now.Add(2 * time.Second)
	mu.Unlock()
	if off := callHand("g7", `{"x":0.88,"y":0.5,"gesture":"","inside":false,"visible":true}`); off.Accepted {
		t.Fatalf("disabled petTouch must reject gaze update, got %+v", off)
	}
	if got := ctrl.handGazeSig.GetUntracked(); got != "" {
		t.Fatalf("handGazeSig must be cleared when disabled, got %q", got)
	}
}
