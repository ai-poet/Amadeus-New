package stage

import (
	"math"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// AssetImageCache pins loaded NSGo asset ImageSources with refcounting and
// memory-pressure trimming, ensuring smooth 60fps Canvas draws without re-decoding.
type AssetImageCache struct {
	mu      sync.Mutex
	cx      *core.Scope
	sources map[string]core.ImageSource
	keepers map[string]func()
	gen     map[string]uint64
}

func NewAssetImageCache(cx *core.Scope) *AssetImageCache {
	c := &AssetImageCache{
		cx:      cx,
		sources: map[string]core.ImageSource{},
		keepers: map[string]func(){},
		gen:     map[string]uint64{},
	}
	if cx != nil {
		cx.OnMemoryPressure(func(_ core.MemoryPressure) {
			c.TrimAll()
		})
	}
	return c
}

func (c *AssetImageCache) Load(path string) error {
	if path == "" {
		return nil
	}
	c.mu.Lock()
	if _, ok := c.sources[path]; ok {
		c.mu.Unlock()
		return nil
	}
	src := core.Src(path)
	c.sources[path] = src
	c.gen[path]++
	loadGen := c.gen[path]
	cx := c.cx
	c.mu.Unlock()

	if cx != nil && !cx.Disposed() {
		cx.Post(func() {
			release := cx.KeepImage(src)
			var toRelease func()
			c.mu.Lock()
			if _, still := c.sources[path]; still && c.gen[path] == loadGen {
				toRelease = c.keepers[path]
				c.keepers[path] = release
			} else {
				toRelease = release
			}
			c.mu.Unlock()
			if toRelease != nil {
				toRelease()
			}
		})
	}
	return nil
}

func (c *AssetImageCache) Unload(path string) {
	c.mu.Lock()
	delete(c.sources, path)
	c.gen[path]++
	rel := c.keepers[path]
	delete(c.keepers, path)
	cx := c.cx
	c.mu.Unlock()

	if rel != nil && cx != nil && !cx.Disposed() {
		cx.Post(rel)
	}
}

func (c *AssetImageCache) TrimAll() {
	c.mu.Lock()
	rels := make([]func(), 0, len(c.keepers))
	for k, rel := range c.keepers {
		if rel != nil {
			rels = append(rels, rel)
		}
		delete(c.keepers, k)
	}
	// 清空 sources 并递增所有已记录路径的代际 gen，确保 TrimAll 前已 Post 但尚未执行的
	// KeepImage 回调立即自我释放，且后续 Load(path) 会按需重新 pin。
	for k := range c.sources {
		delete(c.sources, k)
	}
	for k := range c.gen {
		c.gen[k]++
	}
	cx := c.cx
	c.mu.Unlock()

	if len(rels) > 0 && cx != nil && !cx.Disposed() {
		cx.Post(func() {
			for _, rel := range rels {
				rel()
			}
		})
	}
}

func (c *AssetImageCache) Source(path string) (core.ImageSource, bool) {
	if path == "" {
		return core.ImageSource{}, false
	}
	c.mu.Lock()
	src, ok := c.sources[path]
	c.mu.Unlock()
	if ok {
		return src, true
	}
	return core.Src(path), true
}

// DrawFrame renders a StageEngine FrameSnapshot onto an NSGo *core.Drawing.
// Pure function of (d, snap, cache, singingLevel, elapsedSec, reducedMotion).
func DrawFrame(
	d *core.Drawing,
	snap FrameSnapshot,
	cache *AssetImageCache,
	singingLevel float64,
	elapsedSec float64,
	reducedMotion bool,
) {
	if snap.CanvasW <= 0 || snap.CanvasH <= 0 {
		return
	}
	imgOf := func(p string) (core.ImageSource, bool) {
		if p == "" {
			return core.ImageSource{}, false
		}
		if cache != nil {
			return cache.Source(p)
		}
		return core.Src(p), true
	}

	drawFadeLayer := func(l FrameLayerSnapshot) {
		if !l.Visible {
			return
		}
		d.Save()
		applyTransform(d, l.Transform)
		if l.BackVis && l.BackPath != "" && l.BackAlpha > 0.001 {
			if src, ok := imgOf(l.BackPath); ok {
				d.Save()
				d.SetAlpha(float32(clamp01(l.BackAlpha)))
				d.DrawImageIn(src, float32(l.BackOff.X), float32(l.BackOff.Y), float32(snap.PackWidth), float32(snap.PackWidth))
				d.Restore()
			}
		}
		if l.FrontPath != "" && l.FrontAlp > 0.001 {
			if src, ok := imgOf(l.FrontPath); ok {
				d.Save()
				d.SetAlpha(float32(clamp01(l.FrontAlp)))
				d.DrawImageIn(src, 0, 0, float32(snap.PackWidth), float32(snap.PackWidth))
				d.Restore()
			}
		}
		d.Restore()
	}

	d.Save()
	applyTransform(d, snap.Root)

	// 1. underlay -> 2. body
	drawFadeLayer(snap.Underlay)
	drawFadeLayer(snap.Body)

	// 3. face(head, mouth)
	d.Save()
	applyTransform(d, snap.Face)
	drawFadeLayer(snap.Head)
	drawFadeLayer(snap.Mouth)
	d.Restore()

	d.Restore()

	// 4. Singing overlay (halo rings + floating golden notes/stars)
	if snap.Singing && !reducedMotion {
		drawSingingOverlay(d, float32(snap.ViewportW), float32(snap.ViewportH), clamp01(singingLevel), elapsedSec)
	}
}

func applyTransform(d *core.Drawing, t LayerTransform) {
	if t.X != 0 || t.Y != 0 {
		d.Translate(float32(t.X), float32(t.Y))
	}
	if t.Rotation != 0 {
		d.Rotate(float32(t.Rotation))
	}
	if t.ScaleX != 1 || t.ScaleY != 1 {
		d.Scale(float32(t.ScaleX), float32(t.ScaleY))
	}
	if t.PivotX != 0 || t.PivotY != 0 {
		d.Translate(float32(-t.PivotX), float32(-t.PivotY))
	}
}

type singingParticle struct {
	xPct     float64
	yPct     float64
	size     float64
	duration float64
	delay    float64
	kind     int // 0=note, 1=pair, 2=star
}

var singingParticles = []singingParticle{
	{14, 27, 24, 6.4, -2.2, 1},
	{7, 43, 19, 5.1, -3.7, 0},
	{16, 57, 26, 5.8, -0.8, 0},
	{84, 30, 23, 4.9, -3.0, 0},
	{91, 49, 27, 6.8, -2.6, 1},
	{8, 33, 13, 4.2, -0.7, 2},
	{91, 38, 16, 5.6, -2.4, 2},
	{79, 56, 12, 4.6, -3.4, 2},
}

func drawSingingOverlay(d *core.Drawing, vw, vh float32, level float64, elapsedSec float64) {
	if vw <= 0 || vh <= 0 {
		return
	}
	gold := core.RGB(0xFFD700)
	goldHi := core.RGB(0xFFE455)

	// 3 expanding pulse rings around lower-mid stage (matches SingingOverlay.vue)
	cx := vw * 0.5
	cy := vh * 0.62
	baseRx := vw * 0.44
	baseRy := vh * 0.04 * float32(0.8+level*0.5)
	ringBaseAlpha := 0.52 + level*0.4

	for i := range 3 {
		phase := math.Mod(elapsedSec+float64(i)*1.2, 3.6) / 3.6
		scale := 0.48 + phase*(1.25-0.48)
		var alpha float64
		if phase < 0.3 {
			alpha = (phase / 0.3) * 0.72
		} else {
			alpha = (1 - (phase-0.3)/0.7) * 0.72
		}
		a := clamp01(alpha * ringBaseAlpha)
		if a <= 0.01 {
			continue
		}
		d.Save()
		d.Translate(cx, cy)
		d.Scale(float32(scale), float32(scale*(float64(baseRy)/math.Max(1, float64(baseRx)))))
		d.SetAlpha(float32(a))
		d.SetStrokeColor(goldHi)
		d.BeginPath()
		d.Arc(0, 0, baseRx, 0, float32(2*math.Pi), false)
		d.Stroke()
		d.Restore()
	}

	// 8 floating golden notes and 4-point stars
	for _, p := range singingParticles {
		t := math.Mod(elapsedSec-p.delay, p.duration)
		if t < 0 {
			t += p.duration
		}
		u := t / p.duration // 0..1
		var alpha float64
		switch {
		case u < 0.25:
			alpha = (u / 0.25) * 0.85
		case u < 0.50:
			alpha = 0.85 + ((u-0.25)/0.25)*0.10
		case u < 0.75:
			alpha = 0.95 - ((u-0.50)/0.25)*0.20
		default:
			alpha = 0.75 * (1 - (u-0.75)/0.25)
		}
		if alpha <= 0.01 {
			continue
		}
		x := float32(p.xPct/100.0)*vw + float32(math.Sin(u*2*math.Pi)*10)
		y := float32(p.yPct/100.0)*vh + float32((0.04-0.12*u)*float64(vh))
		rot := float32(math.Sin(u*2*math.Pi) * 0.21)
		r := float32(p.size * 0.5)

		d.Save()
		d.Translate(x, y)
		d.Rotate(rot)
		d.SetAlpha(float32(clamp01(alpha)))
		d.SetFillColor(gold)
		if p.kind == 2 {
			// 4-point sparkle star
			d.BeginPath()
			d.MoveTo(0, -r)
			d.LineTo(r*0.24, -r*0.24)
			d.LineTo(r, 0)
			d.LineTo(r*0.24, r*0.24)
			d.LineTo(0, r)
			d.LineTo(-r*0.24, r*0.24)
			d.LineTo(-r, 0)
			d.LineTo(-r*0.24, -r*0.24)
			d.ClosePath()
			d.Fill()
		} else {
			// Musical note head + stem (+ beam for pair)
			d.BeginPath()
			d.Arc(-r*0.25, r*0.45, r*0.32, 0, float32(2*math.Pi), false)
			d.Fill()
			d.FillRect(-r*0.02, -r*0.8, r*0.18, r*1.2)
			if p.kind == 1 {
				d.BeginPath()
				d.Arc(r*0.45, r*0.30, r*0.30, 0, float32(2*math.Pi), false)
				d.Fill()
				d.FillRect(r*0.64, -r*0.95, r*0.18, r*1.2)
				d.FillRect(-r*0.02, -r*0.95, r*0.84, r*0.22)
			} else {
				d.FillRect(-r*0.02, -r*0.8, r*0.48, r*0.22)
			}
		}
		d.Restore()
	}
}

// CanvasViewProps configures the NSGo StageCanvasView component.
type CanvasViewProps struct {
	Engine       func() *Engine
	Cache        *AssetImageCache
	Background   func() string
	SingingLevel func() float64
	// Active 指示当前 Canvas 是否处于前台活跃态（nil 视为始终活跃）。
	// 多个页面共享同一 Engine 时，非活跃页面停止排 RAF、不调用 Tick、不重绘，避免双时钟重复推进。
	Active  func() bool
	OnPress func(core.PressEvent)
	TestID  string
}

// CanvasView renders the background image + 4-layer sprite stage + singing overlay
// driven by cx.RequestAnimationFrame with graded frame rates:
//   - 淡入淡出 / 说话摇摆 / 唱歌特效：全帧率每显示帧推进（AnimationIntervalMS()==0）
//   - 仅呼吸微摆：按 AnimationIntervalMS() (~50ms / 20fps) 节流跳过中间帧，Tick 仍传入真实帧间隔
//   - 静止 / ReduceMotion（无淡入）/ 后台 / 非活跃：0 FPS 停止 RAF
func CanvasView(cx *core.Scope, props CanvasViewProps) core.Node {
	tickSig := core.NewSignal(cx, uint64(0))
	elapsedSec := 0.0
	lastTickAt := time.Time{}
	pendingRedraw := false
	activeNow := false
	var lastEng *Engine

	// Animate whenever the window is visible (Active or Inactive); pause only in Background.
	// Desktop windows without OS focus (and headless Xvfb windows without a WM) report LifecycleInactive
	// while still visible on screen — pausing there froze crossfades mid-transition.
	isVisible := func() bool {
		return cx.Env().Lifecycle() != core.LifecycleBackground
	}
	isActive := func() bool {
		if props.Active == nil {
			return true
		}
		return props.Active()
	}

	var stopRAF func()
	var unsubDirty func()
	var schedule func()
	schedule = func() {
		if cx.Disposed() || stopRAF != nil {
			return
		}
		// Run under CanvasView's scope cx so an enclosing cx.Effect re-run never
		// silently cancels the RAF while leaving stopRAF non-nil.
		cx.Run(func() {
			stopRAF = cx.RequestAnimationFrame(func(at time.Time) {
				stopRAF = nil
				if !isActive() || !isVisible() {
					return
				}
				eng := props.Engine()
				if eng == nil {
					return
				}
				// 分级帧率节流：仅呼吸微摆时距上次 Tick 不足 interval 则跳过本次 Tick 与重绘，
				// 仍继续排下一个 RAF 等待到达间隔；一旦切入 fade/说话等高帧率状态 interval 归零立即全速推进。
				if intervalMS := eng.AnimationIntervalMS(); intervalMS > 0 && !lastTickAt.IsZero() {
					gap := at.Sub(lastTickAt)
					if gap >= 0 && gap < time.Duration(intervalMS*float64(time.Millisecond)) {
						if eng.NeedsAnimation() && isActive() && isVisible() {
							schedule()
						}
						return
					}
				}
				dt := 16.67
				if !lastTickAt.IsZero() {
					d := at.Sub(lastTickAt).Seconds() * 1000.0
					if d > 0 && d < 250 {
						dt = d
					}
				}
				lastTickAt = at
				elapsedSec += dt / 1000.0
				eng.Tick(dt)
				tickSig.Set(tickSig.GetUntracked() + 1)
				if eng.NeedsAnimation() && isActive() && isVisible() {
					schedule()
				}
			})
		})
	}

	cx.Effect(func() {
		if unsubDirty != nil {
			unsubDirty()
			unsubDirty = nil
		}
		if stopRAF != nil {
			stopRAF()
			stopRAF = nil
		}
		// 无条件读取全部响应式依赖，保证 Engine / Active / Lifecycle / ReduceMotion 任一变化都触发 Effect。
		eng := props.Engine()
		active := isActive()
		visible := isVisible()
		reduced := cx.Env().ReduceMotion()
		wasActive := activeNow
		activeNow = active
		if eng != nil {
			eng.SetReducedMotion(reduced)
			unsubDirty = eng.AddOnDirty(func() {
				if cx.Disposed() {
					return
				}
				cx.Post(func() {
					if cx.Disposed() {
						return
					}
					if !activeNow {
						pendingRedraw = true
						return
					}
					pendingRedraw = false
					tickSig.Set(tickSig.GetUntracked() + 1)
					if stopRAF == nil && eng.NeedsAnimation() && isVisible() {
						lastTickAt = time.Time{}
						schedule()
					}
				})
			})
			if !active {
				lastEng = eng
				return
			}
			// 首次激活、引擎切换、从非活跃恢复或存在积压 dirty 时，立即强制重绘。
			if eng != lastEng || !wasActive || pendingRedraw {
				pendingRedraw = false
				tickSig.Set(tickSig.GetUntracked() + 1)
			}
			lastEng = eng
		} else {
			lastEng = nil
		}
		if eng != nil && active && visible && eng.NeedsAnimation() {
			lastTickAt = time.Time{}
			schedule()
		}
	})

	cx.Cleanup(func() {
		if unsubDirty != nil {
			unsubDirty()
			unsubDirty = nil
		}
		if stopRAF != nil {
			stopRAF()
			stopRAF = nil
		}
	})

	bgNode := core.Show{
		When: func() bool {
			return props.Background != nil && props.Background() != ""
		},
		Then: func(cx *core.Scope) core.Node {
			return core.Image{
				SourceFunc: func() core.ImageSource {
					return core.Src(props.Background())
				},
				ResizeMode: core.Cover,
				Style: core.Style{
					Position: core.Absolute,
					Top:      core.Pt(0),
					Left:     core.Pt(0),
					Right:    core.Pt(0),
					Bottom:   core.Pt(0),
				},
			}
		},
	}

	canvasNode := core.Canvas{
		TestID:  props.TestID,
		OnPress: props.OnPress,
		Style: core.Style{
			Position: core.Absolute,
			Top:      core.Pt(0),
			Left:     core.Pt(0),
			Right:    core.Pt(0),
			Bottom:   core.Pt(0),
		},
		OnLayout: func(b core.Bounds) {
			if !activeNow {
				return
			}
			if eng := props.Engine(); eng != nil && b.Size.Width > 0 && b.Size.Height > 0 {
				eng.Resize(float64(b.Size.Width), float64(b.Size.Height))
			}
		},
		Draw: func(d *core.Drawing, size core.Size) {
			_ = tickSig.Get()
			eng := props.Engine()
			if eng == nil || size.Width <= 0 || size.Height <= 0 {
				return
			}
			snap := eng.Snapshot()
			if activeNow && (math.Abs(snap.ViewportW-float64(size.Width)) > 0.5 || math.Abs(snap.ViewportH-float64(size.Height)) > 0.5) {
				eng.Resize(float64(size.Width), float64(size.Height))
				snap = eng.Snapshot()
			}
			lvl := 0.0
			if props.SingingLevel != nil {
				lvl = props.SingingLevel()
			}
			DrawFrame(d, snap, props.Cache, lvl, elapsedSec, cx.Env().ReduceMotion())
		},
	}

	return core.View{
		Style: core.Style{
			Position: core.Relative,
			Width:    core.Pct(100),
			Height:   core.Pct(100),
			Overflow: core.Hidden,
		},
		Children: []core.Node{bgNode, canvasNode},
	}
}

// BootLogoProps configures the 39-frame cold-boot animation (AmBootLogo.vue).
type BootLogoProps struct {
	OnDone func()
}

// BootLogoView plays the 39-frame 6x7 sprite sheet (boot-logo.webp, 320x278 per frame,
// 40ms/frame = 1.56s), supports full-screen tap-to-skip, and skips under ReduceMotion.
func BootLogoView(cx *core.Scope, props BootLogoProps) core.Node {
	const (
		totalFrames = 39
		cols        = 6
		frameW      = float32(320)
		frameH      = float32(278)
		frameMS     = 40 * time.Millisecond
	)

	frame := core.NewSignal(cx, 0)
	doneCalled := false
	finish := func() {
		if doneCalled {
			return
		}
		doneCalled = true
		if props.OnDone != nil {
			props.OnDone()
		}
	}

	if cx.Env().ReduceMotion() {
		cx.Post(finish)
		return core.View{}
	}

	sheet := core.Src("asset:brand/boot-logo.webp")
	release := cx.KeepImage(sheet)
	cx.Cleanup(func() {
		if release != nil {
			release()
		}
	})

	var stopStep func() bool
	var advance func()
	advance = func() {
		if cx.Disposed() || doneCalled {
			return
		}
		stopStep = cx.AfterFunc(frameMS, func() {
			if doneCalled {
				return
			}
			next := frame.GetUntracked() + 1
			if next >= totalFrames {
				finish()
				return
			}
			frame.Set(next)
			advance()
		})
	}
	advance()
	cx.Cleanup(func() {
		if stopStep != nil {
			stopStep()
		}
	})

	return core.View{
		TestID: "am-boot-logo",
		Style: core.Style{
			Position:       core.Absolute,
			Top:            core.Pt(0),
			Left:           core.Pt(0),
			Right:          core.Pt(0),
			Bottom:         core.Pt(0),
			Background:     core.RGB(0x000000),
			JustifyContent: core.JustifyCenter,
			AlignItems:     core.AlignCenter,
		},
		OnPress: func(core.PressEvent) { finish() },
		Children: []core.Node{
			core.Canvas{
				Style: core.Style{
					Width:  core.Pt(240),
					Height: core.Pt(208),
				},
				Draw: func(d *core.Drawing, size core.Size) {
					idx := frame.Get()
					if idx < 0 || idx >= totalFrames {
						return
					}
					col := idx % cols
					row := idx / cols
					sx := float32(col) * frameW
					sy := float32(row) * frameH
					d.DrawImageFrom(sheet, sx, sy, frameW, frameH, 0, 0, float32(size.Width), float32(size.Height))
				},
			},
		},
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
