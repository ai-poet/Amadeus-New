package stage

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type spyLoader struct {
	mu       sync.Mutex
	loaded   []string
	unloaded []string
}

func (s *spyLoader) Load(p string) error {
	s.mu.Lock()
	s.loaded = append(s.loaded, p)
	s.mu.Unlock()
	return nil
}

func (s *spyLoader) Unload(p string) {
	s.mu.Lock()
	s.unloaded = append(s.unloaded, p)
	s.mu.Unlock()
}

type memKV struct {
	data map[string]string
}

func (m *memKV) GetString(k string) (string, bool) {
	v, ok := m.data[k]
	return v, ok
}

func (m *memKV) SetString(k, v string) {
	if m.data == nil {
		m.data = map[string]string{}
	}
	m.data[k] = v
}

func loadRealManifests(t *testing.T) (*SpriteManifest, *SpriteManifest) {
	t.Helper()
	spritesDir := filepath.Join("..", "..", "cmd", "amadeus-nsgo", "resources", "sprites")
	fsys := os.DirFS(spritesDir)
	defM, err := LoadManifestFromFS(fsys, SkinDefault, SpritesBaseAsset)
	if err != nil {
		t.Fatalf("LoadManifestFromFS(default): %v", err)
	}
	xmasM, err := LoadManifestFromFS(fsys, SkinChristmas, SpritesBaseAsset)
	if err != nil {
		t.Fatalf("LoadManifestFromFS(christmas): %v", err)
	}
	return defM, xmasM
}

func TestFadeLayerAntiGhostingCoverage(t *testing.T) {
	l := NewFadeLayer()
	// First write must not fade.
	if l.FadeTo("a.webp") {
		t.Fatal("initial FadeTo should return false")
	}
	if l.FrontAlpha != 1 || l.BackVisible {
		t.Fatalf("unexpected initial state: alpha=%v backVis=%v", l.FrontAlpha, l.BackVisible)
	}
	// Transition to b.webp triggers double-buffer fade.
	if !l.FadeTo("b.webp") {
		t.Fatal("second FadeTo should start fade")
	}
	minCoverage := 1.0
	for i := 0; i <= 100; i++ {
		p := float64(i) / 100.0
		l.ApplyFade(p)
		// Porter-Duff over coverage: alpha_front + alpha_back*(1 - alpha_front)
		cov := l.FrontAlpha + l.BackAlpha*(1-l.FrontAlpha)
		if cov < minCoverage {
			minCoverage = cov
		}
	}
	if minCoverage < 0.93 {
		t.Fatalf("minimum coverage %.4f < 0.93", minCoverage)
	}
	l.Commit()
	if l.IsFading() || l.BackVisible || l.FrontAlpha != 1 {
		t.Fatalf("Commit failed to settle layer: %+v", l)
	}
}

func TestMouthOffsetsAndClosedEyes(t *testing.T) {
	m := &SpriteManifest{
		Canvas:    CanvasSize{Width: 1024, Height: 1024},
		PackWidth: 768,
		Expressions: map[string]ExpressionEntry{
			"normal": {
				MouthOffsets: &MouthOffsets{
					Small: &Vec2{X: 0.01, Y: -0.02},
					Open:  &Vec2{X: 0.02, Y: -0.04},
				},
				Poses: map[string]PoseEntry{
					"pose-explain": {
						Kind: "layered",
						MouthOffsets: &MouthOffsets{
							Open: &Vec2{X: -0.01, Y: 0.03},
						},
					},
				},
			},
		},
	}
	if got := MouthOffsetFor(m, "normal", MouthClosed, ""); got != (Vec2{}) {
		t.Fatalf("closed mouth must return zero offset, got %+v", got)
	}
	if got := MouthOffsetFor(m, "normal", MouthSmall, ""); math.Abs(got.X-7.68) > 1e-6 || math.Abs(got.Y+15.36) > 1e-6 {
		t.Fatalf("unexpected rig small offset: %+v", got)
	}
	// Pose offset overrides expression offset (no stacking).
	if got := MouthOffsetFor(m, "normal", MouthOpen, "pose-explain"); math.Abs(got.X+7.68) > 1e-6 || math.Abs(got.Y-23.04) > 1e-6 {
		t.Fatalf("unexpected posed open offset: %+v", got)
	}

	if IsClosedEyesExpression("eyes_closed", true) {
		t.Fatal("when enabled=true, eyes_closed should be allowed")
	}
	if !IsClosedEyesExpression("eyes_closed", false) {
		t.Fatal("when enabled=false, eyes_closed should be hidden")
	}
	if got := ResolveExpressionName("eyes_closed", false); got != "normal" {
		t.Fatalf("ResolveExpressionName(eyes_closed, false) = %q, want normal", got)
	}
	if got := ResolveExpressionName("sided_eyes_closed", false); got != "sided_pleasant" {
		t.Fatalf("ResolveExpressionName(sided_eyes_closed, false) = %q, want sided_pleasant", got)
	}
}

func TestPosePoolStripsSkinPrefixes(t *testing.T) {
	if got := PosePoolFor("xmas_sided_eyes_closed"); len(got) != 3 || got[0] != "pose-clasped-hands" {
		t.Fatalf("PosePoolFor(xmas_sided_eyes_closed) = %v", got)
	}
	if got := PosePoolFor("singing"); len(got) != 0 {
		t.Fatalf("singing should have empty pose pool, got %v", got)
	}
}

func TestStageEngineMountLayoutRefCountAndChristmasFallback(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, xmasM := loadRealManifests(t)

	loader1 := &spyLoader{}
	loader2 := &spyLoader{}

	e1 := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		BottomInset:   114,
		Random:        func() float64 { return 0.0 },
		Loader:        loader1,
		DisableTimers: true,
	})
	if err := e1.Mount(390, 844); err != nil {
		t.Fatalf("e1.Mount: %v", err)
	}
	snap1 := e1.Snapshot()
	if snap1.Root.ScaleX <= 0 || snap1.Body.FrontPath == "" {
		t.Fatalf("invalid snapshot after mount: %+v", snap1)
	}
	// Reset entry memory so e2 loads the exact same initial textures and bumps refcounts to 2.
	ResetEntryMemory()
	e2 := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		BottomInset:   72,
		Random:        func() float64 { return 0.0 },
		Loader:        loader2,
		DisableTimers: true,
	})
	if err := e2.Mount(390, 844); err != nil {
		t.Fatalf("e2.Mount: %v", err)
	}
	sharedPath := snap1.Body.FrontPath
	if rc := TextureRefCount(sharedPath); rc != 2 {
		t.Fatalf("TextureRefCount(%q) = %d, want 2", sharedPath, rc)
	}
	// Destroying e1 must NOT unload shared texture while e2 still holds it.
	e1.Destroy()
	if rc := TextureRefCount(sharedPath); rc != 1 {
		t.Fatalf("after e1.Destroy refcount = %d, want 1", rc)
	}
	for _, u := range loader1.unloaded {
		if u == sharedPath {
			t.Fatalf("e1 unloaded shared texture %q while e2 was still alive", sharedPath)
		}
	}
	e2.Destroy()
	if rc := TextureRefCount(sharedPath); rc != 0 {
		t.Fatalf("after e2.Destroy refcount = %d, want 0", rc)
	}

	// Christmas skin engine falls back gracefully to default skin for missing expressions/backgrounds.
	xEng := NewEngine(EngineOptions{
		BaseURL:         xmasM.BaseURL,
		Manifest:        xmasM,
		DefaultManifest: defM,
		DefaultBaseURL:  defM.BaseURL,
		Random:          func() float64 { return 0.1 },
		DisableTimers:   true,
	})
	defer xEng.Destroy()
	if err := xEng.Mount(430, 900); err != nil {
		t.Fatalf("xEng.Mount: %v", err)
	}
	if err := xEng.ApplyEmotion(EmotionSing); err != nil {
		t.Fatalf("xEng.ApplyEmotion(sing): %v", err)
	}
	if !xEng.IsSinging() {
		t.Fatalf("expected singing expression after EmotionSing, got %q", xEng.CurrentExpression())
	}
	if bg, ok := xEng.BackgroundPath(SceneLounge, SceneNight); !ok || bg == "" {
		t.Fatalf("expected background path for lounge/night, got %q (%v)", bg, ok)
	}
}

func TestMouthTransitionsHysteresisAndSingingFx(t *testing.T) {
	defM, _ := loadRealManifests(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		Now:           func() time.Time { return now },
		Random:        func() float64 { return 0 },
		DisableTimers: true,
	})
	defer e.Destroy()
	if err := e.Mount(430, 900); err != nil {
		t.Fatal(err)
	}

	e.DriveMouth(0.45) // open
	if e.CurrentMouth() != MouthOpen {
		t.Fatalf("expected MouthOpen, got %s", e.CurrentMouth())
	}
	// Within 150ms hold window, 0 must not close mouth.
	now = now.Add(80 * time.Millisecond)
	e.DriveMouth(0)
	if e.CurrentMouth() != MouthOpen {
		t.Fatalf("hysteresis violated: mouth closed too early at +80ms")
	}
	// Past 150ms hold window, 0 closes mouth.
	now = now.Add(100 * time.Millisecond)
	e.DriveMouth(0)
	if e.CurrentMouth() != MouthClosed {
		t.Fatalf("expected MouthClosed after hysteresis, got %s", e.CurrentMouth())
	}
	// CloseMouth bypasses hysteresis immediately.
	now = now.Add(200 * time.Millisecond)
	e.DriveMouth(0.5)
	e.CloseMouth()
	if e.CurrentMouth() != MouthClosed {
		t.Fatalf("CloseMouth must close immediately, got %s", e.CurrentMouth())
	}

	// Singing Fx state
	if st := ComputeSingingFxState(EmotionSing, false); !st.Active || !st.Animated {
		t.Fatalf("unexpected singing fx state: %+v", st)
	}
	if st := ComputeSingingFxState(EmotionSing, true); !st.Active || st.Animated {
		t.Fatalf("reduced motion should disable animation: %+v", st)
	}
	if got := EmotionLabel(string(EmotionSing)); got != "唱歌" {
		t.Fatalf("EmotionLabel(sing) = %q", got)
	}
}

func TestStageBusHydrateAutoTickAndDetachRace(t *testing.T) {
	kv := &memKV{data: map[string]string{
		keyScenePlace: "desk",
		keySceneTime:  "dusk", // legacy 4-slot time -> normalizes to night
		keySceneMode:  "manual",
	}}
	b := NewBus(kv)
	noon := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	b.SetNow(func() time.Time { return noon })
	b.Hydrate()
	sc := b.Scene()
	if sc.Place != SceneDesk || sc.Time != SceneNight || sc.Mode != SceneModeManual {
		t.Fatalf("unexpected hydrated scene: %+v", sc)
	}

	b.UseAutoTime()
	if b.Scene().Time != SceneNoon || b.Scene().Mode != SceneModeAuto {
		t.Fatalf("UseAutoTime failed: %+v", b.Scene())
	}
	night := time.Date(2026, 12, 26, 19, 0, 0, 0, time.Local)
	b.SetNow(func() time.Time { return night })
	if !b.RefreshAutoTime() || b.Scene().Time != SceneNight {
		t.Fatalf("RefreshAutoTime failed at 19:00: %+v", b.Scene())
	}

	// Detach old engine after new engine attached must NOT clear new engine.
	oldEng := NewEngine(EngineOptions{DisableTimers: true})
	newEng := NewEngine(EngineOptions{DisableTimers: true})
	b.Attach(oldEng)
	b.Attach(newEng)
	b.Detach(oldEng)
	if b.Engine() != newEng {
		t.Fatal("detaching stale engine wiped active engine")
	}
}

func TestSkinSwitchRigPoseCrossfadeKeepsHeadAndRefs(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, xmasM := loadRealManifests(t)

	loader := &spyLoader{}
	hasLoaded := func(p string) bool {
		loader.mu.Lock()
		defer loader.mu.Unlock()
		for _, item := range loader.loaded {
			if item == p {
				return true
			}
		}
		return false
	}

	// 1. Mount default skin engine and verify rig head is visible & loaded.
	eDef1 := NewEngine(EngineOptions{
		BaseURL:         defM.BaseURL,
		Manifest:        defM,
		DefaultManifest: defM,
		DefaultBaseURL:  defM.BaseURL,
		BottomInset:     114,
		Random:          func() float64 { return 0.0 },
		Loader:          loader,
		DisableTimers:   true,
	})
	if err := eDef1.Mount(430, 800); err != nil {
		t.Fatalf("eDef1.Mount: %v", err)
	}
	snapDef1 := eDef1.Snapshot()
	if !snapDef1.Head.Visible || snapDef1.Head.FrontPath == "" || snapDef1.Head.FrontAlp != 1 {
		t.Fatalf("default rig head invalid after mount: %+v", snapDef1.Head)
	}
	if !hasLoaded(snapDef1.Head.FrontPath) {
		t.Fatalf("default head not loaded: %q", snapDef1.Head.FrontPath)
	}

	// 2. Rig -> Pose crossfade must keep head back-layer visible at p=0 (no decapitated frame),
	//    and settle cleanly to pose-full after FadePoseMS ticks.
	eDef1.TryIdlePose(poseReasonEntry)
	snapFade0 := eDef1.Snapshot()
	if !snapFade0.Head.Visible || !snapFade0.Head.BackVis || snapFade0.Head.BackAlpha < 0.99 {
		t.Fatalf("rig->pose p=0 dropped head layer before pose faded in: %+v", snapFade0.Head)
	}
	if !snapFade0.Body.BackVis || snapFade0.Body.FrontPath == "" {
		t.Fatalf("rig->pose p=0 missing body crossfade: %+v", snapFade0.Body)
	}
	eDef1.Tick(FadePoseMS + 20)
	snapPosed := eDef1.Snapshot()
	if snapPosed.Body.FrontAlp != 1 || snapPosed.Body.BackVis {
		t.Fatalf("rig->pose did not commit after FadePoseMS: %+v", snapPosed.Body)
	}
	if snapPosed.Head.Visible {
		t.Fatalf("posed steady state should hide empty head layer, got %+v", snapPosed.Head)
	}

	// 3. Switch to Christmas skin (mount new before destroying old).
	eXmas := NewEngine(EngineOptions{
		BaseURL:         xmasM.BaseURL,
		Manifest:        xmasM,
		DefaultManifest: defM,
		DefaultBaseURL:  defM.BaseURL,
		BottomInset:     114,
		Random:          func() float64 { return 0.0 },
		Loader:          loader,
		DisableTimers:   true,
	})
	if err := eXmas.Mount(430, 800); err != nil {
		t.Fatalf("eXmas.Mount: %v", err)
	}
	eDef1.Destroy()

	snapXmas := eXmas.Snapshot()
	if !snapXmas.Head.Visible || snapXmas.Head.FrontAlp != 1 {
		t.Fatalf("christmas head not visible after mount: %+v", snapXmas.Head)
	}
	if !hasLoaded(snapXmas.Head.FrontPath) || snapXmas.Head.FrontPath[:len(ChristmasSpritesBaseAsset)] != ChristmasSpritesBaseAsset {
		t.Fatalf("christmas head path wrong or unloaded: %q", snapXmas.Head.FrontPath)
	}
	eXmas.TryIdlePose(poseReasonEntry)
	if s := eXmas.Snapshot(); !s.Head.Visible || !s.Head.BackVis {
		t.Fatalf("christmas rig->pose p=0 dropped head: %+v", s.Head)
	}
	eXmas.Tick(FadePoseMS + 20)
	if s := eXmas.Snapshot(); s.Body.FrontAlp != 1 || s.Body.BackVis {
		t.Fatalf("christmas rig->pose failed to commit: %+v", s.Body)
	}
	// PreviewEmotion bypasses pose/motion throttle and immediately shows xmas_happy.
	if err := eXmas.PreviewEmotion(EmotionHappy); err != nil {
		t.Fatalf("PreviewEmotion(happy): %v", err)
	}
	if got := eXmas.CurrentExpression(); got != "xmas_happy" {
		t.Fatalf("PreviewEmotion(happy) expression = %q, want xmas_happy", got)
	}
	eXmas.Tick(FadeExpressionMS + 20)
	if s := eXmas.Snapshot(); !s.Head.Visible || s.Head.FrontAlp != 1 || s.Head.FrontPath == "" {
		t.Fatalf("christmas PreviewEmotion(happy) head invalid: %+v", s.Head)
	}

	// 4. Switch back to default skin (mount new before destroying old).
	eDef2 := NewEngine(EngineOptions{
		BaseURL:         defM.BaseURL,
		Manifest:        defM,
		DefaultManifest: defM,
		DefaultBaseURL:  defM.BaseURL,
		BottomInset:     114,
		Random:          func() float64 { return 0.0 },
		Loader:          loader,
		DisableTimers:   true,
	})
	if err := eDef2.Mount(430, 800); err != nil {
		t.Fatalf("eDef2.Mount: %v", err)
	}
	eXmas.Destroy()
	defer eDef2.Destroy()

	snapDef2 := eDef2.Snapshot()
	if !snapDef2.Head.Visible || snapDef2.Head.FrontAlp != 1 || snapDef2.Head.FrontPath == "" {
		t.Fatalf("default head broken after switching back from christmas: %+v", snapDef2.Head)
	}
	if rc := TextureRefCount(snapDef2.Head.FrontPath); rc != 1 {
		t.Fatalf("default head texture refcount = %d, want 1", rc)
	}

	// 5. Multiple AddOnDirty listeners do not clobber each other.
	var c1, c2 int
	unsub1 := eDef2.AddOnDirty(func() { c1++ })
	unsub2 := eDef2.AddOnDirty(func() { c2++ })
	eDef2.Resize(400, 700)
	if c1 == 0 || c2 == 0 {
		t.Fatalf("expected both dirty listeners to fire, got c1=%d c2=%d", c1, c2)
	}
	unsub2()
	prev1, prev2 := c1, c2
	eDef2.Resize(430, 800)
	if c1 <= prev1 || c2 != prev2 {
		t.Fatalf("unsubscribing listener 2 broke listener 1: c1=%d->%d c2=%d->%d", prev1, c1, prev2, c2)
	}
	unsub1()
}

func TestPreviewEmotionAll21DefaultAndChristmas(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, xmasM := loadRealManifests(t)

	for _, tc := range []struct {
		name     string
		manifest *SpriteManifest
	}{
		{"default", defM},
		{"christmas", xmasM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loader := &spyLoader{}
			eng := NewEngine(EngineOptions{
				BaseURL:         tc.manifest.BaseURL,
				Manifest:        tc.manifest,
				DefaultManifest: defM,
				DefaultBaseURL:  defM.BaseURL,
				BottomInset:     0,
				Random:          func() float64 { return 0.0 },
				Loader:          loader,
				DisableTimers:   true,
			})
			defer eng.Destroy()
			if err := eng.Mount(398, 260); err != nil {
				t.Fatalf("Mount: %v", err)
			}
			// Put engine into an idle pose so PreviewEmotion proves it bypasses pose/motion hold.
			eng.TryIdlePose(poseReasonEntry)
			eng.Tick(FadePoseMS + 20)

			for _, emo := range AllEmotions {
				if err := eng.PreviewEmotion(emo); err != nil {
					t.Fatalf("PreviewEmotion(%s): %v", emo, err)
				}
				wantList := tc.manifest.EmotionMap[emo]
				if len(wantList) == 0 {
					t.Fatalf("manifest missing emotionMap entry for %s", emo)
				}
				want := ResolveExpressionName(wantList[0])
				if got := eng.CurrentExpression(); got != want {
					t.Fatalf("PreviewEmotion(%s) expression = %q, want %q", emo, got, want)
				}
				eng.Tick(FadeExpressionMS + 20)
				snap := eng.Snapshot()
				if !snap.Head.Visible || snap.Head.FrontPath == "" || snap.Head.FrontAlp < 0.99 {
					t.Fatalf("PreviewEmotion(%s) head snapshot invalid after fade: %+v", emo, snap.Head)
				}
			}
		})
	}
}

func TestRigToPoseWhileClosedEyesKeepsFullHead(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		BottomInset:   114,
		Random:        func() float64 { return 0.0 },
		DisableTimers: true,
	})
	defer e.Destroy()

	if err := e.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if err := e.SetExpression("normal", "", false); err != nil {
		t.Fatalf("SetExpression(normal): %v", err)
	}
	e.Tick(300)
	if err := e.SetEye(EyeClosed); err != nil {
		t.Fatalf("SetEye(EyeClosed): %v", err)
	}
	if err := e.ApplyPose("normal", "pose-explain"); err != nil {
		t.Fatalf("ApplyPose(pose-explain): %v", err)
	}

	// p=0：淡出中的 rig 整头必须仍在 back 层，不得被 pose 闭眼局部补丁提前 Commit 清掉。
	snap0 := e.Snapshot()
	if !snap0.Head.Visible || !snap0.Head.BackVis || snap0.Head.BackAlpha < 0.99 || snap0.Head.BackPath == "" {
		t.Fatalf("rig->pose p=0 while closed eyes dropped full head: %+v", snap0.Head)
	}
	if strings.Contains(snap0.Head.FrontPath, "-eyesClosed") && snap0.Head.FrontAlp <= 0.5 {
		t.Fatalf("pose eyesClosed patch prematurely covered fading head at p=0: %+v", snap0.Head)
	}
	if snap0.Body.FrontAlp != 0 {
		t.Fatalf("expected body front alpha 0 at p=0, got %v", snap0.Body.FrontAlp)
	}

	// 模拟自动眨眼在淡入期间睁眼（约 110ms 后睁眼）：back 整头不可丢失，body 正常淡入。
	if err := e.SetEye(EyeOpen); err != nil {
		t.Fatalf("SetEye(EyeOpen): %v", err)
	}
	e.Tick(50)
	snap50 := e.Snapshot()
	if !snap50.Head.Visible || !snap50.Head.BackVis || snap50.Head.BackPath == "" {
		t.Fatalf("head back layer lost at 50ms after SetEye(EyeOpen): %+v", snap50.Head)
	}
	if snap50.Body.FrontAlp <= 0 {
		t.Fatalf("body should be fading in at 50ms, got %+v", snap50.Body)
	}

	// 完成淡入：pose 稳定、睁眼状态下 head 应隐藏，body 完全就位。
	e.Tick(FadePoseMS)
	snapEnd := e.Snapshot()
	if snapEnd.Head.Visible {
		t.Fatalf("settled open-eye pose should hide head layer, got %+v", snapEnd.Head)
	}
	if snapEnd.Body.FrontAlp != 1 || snapEnd.Body.BackVis {
		t.Fatalf("pose body did not settle cleanly: %+v", snapEnd.Body)
	}
}

func TestBlinkDuringRigPoseFade(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	loader := &spyLoader{}
	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		BottomInset:   114,
		Random:        func() float64 { return 0.0 },
		Loader:        loader,
		DisableTimers: true,
	})
	if err := e.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if err := e.SetExpression("normal", "", false); err != nil {
		t.Fatalf("SetExpression(normal): %v", err)
	}
	e.Tick(300)
	if err := e.SetEye(EyeClosed); err != nil {
		t.Fatalf("SetEye(EyeClosed): %v", err)
	}
	if err := e.ApplyPose("normal", "pose-explain"); err != nil {
		t.Fatalf("ApplyPose(pose-explain): %v", err)
	}

	// 保持闭眼直到淡入完成：淡入结束后自动补应用 pose 闭眼补丁。
	e.Tick(FadePoseMS + 20)
	snap := e.Snapshot()
	if !snap.Head.Visible || !strings.HasSuffix(snap.Head.FrontPath, "/pose-explain-eyesClosed.webp") ||
		snap.Head.FrontAlp != 1 || snap.Head.BackVis {
		t.Fatalf("expected settled pose closed-eyes patch, got %+v", snap.Head)
	}
	eyePath := snap.Head.FrontPath

	if err := e.SetEye(EyeOpen); err != nil {
		t.Fatalf("SetEye(EyeOpen): %v", err)
	}
	if s := e.Snapshot(); s.Head.Visible {
		t.Fatalf("SetEye(EyeOpen) should hide posed head patch, got %+v", s.Head)
	}

	e.Tick(50)
	e.Destroy()

	if rc := TextureRefCount(eyePath); rc != 0 {
		t.Fatalf("eye patch refcount = %d after Destroy, want 0", rc)
	}
	loader.mu.Lock()
	loadedCopy := append([]string(nil), loader.loaded...)
	unloadedCopy := append([]string(nil), loader.unloaded...)
	loader.mu.Unlock()
	for _, p := range loadedCopy {
		if rc := TextureRefCount(p); rc != 0 {
			t.Fatalf("leaked texture refcount for %q: %d", p, rc)
		}
	}
	foundUnload := false
	for _, p := range unloadedCopy {
		if p == eyePath {
			foundUnload = true
			break
		}
	}
	if !foundUnload {
		t.Fatalf("expected eyePath %q in unloaded list %v", eyePath, unloadedCopy)
	}
}

func TestPoseToPoseWhileClosedEyesAppliesPatchImmediately(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		BottomInset:   114,
		Random:        func() float64 { return 0.0 },
		DisableTimers: true,
	})
	defer e.Destroy()

	if err := e.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if err := e.SetExpression("normal", "", false); err != nil {
		t.Fatalf("SetExpression(normal): %v", err)
	}
	e.Tick(300)
	if err := e.ApplyPose("normal", "pose-explain"); err != nil {
		t.Fatalf("ApplyPose(pose-explain): %v", err)
	}
	e.Tick(FadePoseMS + 20)
	if err := e.SetEye(EyeClosed); err != nil {
		t.Fatalf("SetEye(EyeClosed): %v", err)
	}

	// 已处于 pose 稳定态且闭眼，切到同表情另一 pose（head 不参与淡出）：应立刻贴上新 pose 闭眼补丁。
	if err := e.ApplyPose("normal", "pose-folded-arms"); err != nil {
		t.Fatalf("ApplyPose(pose-folded-arms): %v", err)
	}
	snap := e.Snapshot()
	if !snap.Head.Visible || !strings.HasSuffix(snap.Head.FrontPath, "/pose-folded-arms-eyesClosed.webp") {
		t.Fatalf("pose->pose while closed eyes should apply new patch immediately, got %+v", snap.Head)
	}
}

func TestBreathingOnlyRunsAtLowFrameRate(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		Random:        func() float64 { return 0.0 },
		DisableTimers: true,
	})
	defer e.Destroy()

	if err := e.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if iv := e.AnimationIntervalMS(); iv <= 0 || iv > 60 {
		t.Fatalf("breathing-only AnimationIntervalMS() = %v, want (0, 60]", iv)
	}

	e.DriveMouth(0.6)
	e.Tick(16)
	if e.AnimationIntervalMS() != 0 {
		t.Fatalf("expected full frame rate while speaking/swaying, got %v", e.AnimationIntervalMS())
	}
	e.CloseMouth()
	e.SetBreathing(false)
	if e.NeedsAnimation() {
		t.Fatal("NeedsAnimation() should be false after CloseMouth + SetBreathing(false)")
	}
	e.mu.Lock()
	se := e.swayEnergy
	e.mu.Unlock()
	if se != 0 {
		t.Fatalf("swayEnergy = %v after SetBreathing(false), want 0", se)
	}

	e.SetBreathing(true)
	if !e.NeedsAnimation() {
		t.Fatal("NeedsAnimation() should be true after SetBreathing(true)")
	}
}

func TestFadeAndSwayUseFullFrameRate(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		Random:        func() float64 { return 0.0 },
		DisableTimers: true,
	})
	defer e.Destroy()

	if err := e.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	e.TryIdlePose(poseReasonEntry)
	if !e.NeedsAnimation() || e.AnimationIntervalMS() != 0 {
		t.Fatalf("pose fade should run at full frame rate: needs=%v interval=%v", e.NeedsAnimation(), e.AnimationIntervalMS())
	}
	e.Tick(FadePoseMS + 20)
	if !e.NeedsAnimation() || e.AnimationIntervalMS() <= 0 {
		t.Fatalf("settled breathing should return to low frame rate: needs=%v interval=%v", e.NeedsAnimation(), e.AnimationIntervalMS())
	}
}

func TestReducedMotionStopsBreathingRAF(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		Random:        func() float64 { return 0.0 },
		DisableTimers: true,
	})
	defer e.Destroy()

	if err := e.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	e.SetReducedMotion(true)
	if e.NeedsAnimation() {
		t.Fatal("NeedsAnimation() should be false when ReducedMotion is true and no fade active")
	}

	e.TryIdlePose(poseReasonEntry)
	if !e.NeedsAnimation() {
		t.Fatal("NeedsAnimation() should be true during pose fade even under ReducedMotion")
	}
	e.Tick(FadePoseMS + 20)
	if e.NeedsAnimation() {
		t.Fatal("NeedsAnimation() should return to false after fade completes under ReducedMotion")
	}
	if snap := e.Snapshot(); snap.Body.FrontAlp != 1 || snap.Body.BackVis {
		t.Fatalf("fade did not commit under ReducedMotion: %+v", snap.Body)
	}
}

func TestSwayEnergyDecaysAfterBreathingOff(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		Random:        func() float64 { return 0.0 },
		DisableTimers: true,
	})
	defer e.Destroy()

	if err := e.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	e.DriveMouth(1)
	e.Tick(16)
	e.CloseMouth()
	e.SetBreathing(false)
	e.Tick(5000)

	e.mu.Lock()
	se := e.swayEnergy
	e.mu.Unlock()
	if se != 0 {
		t.Fatalf("swayEnergy = %v, want 0", se)
	}
	if e.NeedsAnimation() {
		t.Fatal("NeedsAnimation() should be false after breathing off and sway decayed")
	}
}

type blockingSpyLoader struct {
	mu          sync.Mutex
	blockFirst  bool
	blockedPath string
	started     chan string
	release     chan struct{}
	events      []string
	unloaded    []string
}

func (b *blockingSpyLoader) Load(p string) error {
	b.mu.Lock()
	shouldBlock := b.blockFirst && b.blockedPath == ""
	if shouldBlock {
		b.blockedPath = p
	}
	b.mu.Unlock()

	if shouldBlock {
		b.started <- p
		<-b.release
	}

	b.mu.Lock()
	b.events = append(b.events, "load:"+p)
	b.mu.Unlock()
	return nil
}

func (b *blockingSpyLoader) Unload(p string) {
	b.mu.Lock()
	b.events = append(b.events, "unload:"+p)
	b.unloaded = append(b.unloaded, p)
	b.mu.Unlock()
}

func TestDestroyWhileTextureLoadPendingNoOrphanRefs(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	loader := &blockingSpyLoader{
		blockFirst: true,
		started:    make(chan string, 1),
		release:    make(chan struct{}),
	}
	e := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		Random:        func() float64 { return 0.0 },
		Loader:        loader,
		DisableTimers: true,
	})

	done := make(chan error, 1)
	go func() {
		done <- e.SetExpression("normal", "", false)
	}()

	var blockedPath string
	select {
	case blockedPath = <-loader.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for loader.Load to start")
	}

	// 主线程在纹理加载阻塞期间销毁引擎。
	e.Destroy()

	// 放行在途加载，并等待 SetExpression 返回。
	close(loader.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("SetExpression returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SetExpression to return")
	}

	if rc := TextureRefCount(blockedPath); rc != 0 {
		t.Fatalf("TextureRefCount(%q) = %d, want 0 (orphan ref leaked)", blockedPath, rc)
	}

	loader.mu.Lock()
	unloaded := append([]string(nil), loader.unloaded...)
	events := append([]string(nil), loader.events...)
	loader.mu.Unlock()

	foundUnload := false
	for _, p := range unloaded {
		if p == blockedPath {
			foundUnload = true
			break
		}
	}
	if !foundUnload {
		t.Fatalf("expected %q in loader.unloaded, got %v", blockedPath, unloaded)
	}

	// Unload 必须发生在迟到的 Load 完成之后，确保缓存不会留下无主 keeper。
	loadIdx, unloadIdx := -1, -1
	for i, ev := range events {
		if ev == "load:"+blockedPath && loadIdx == -1 {
			loadIdx = i
		}
		if ev == "unload:"+blockedPath {
			unloadIdx = i
		}
	}
	if loadIdx == -1 || unloadIdx == -1 || unloadIdx < loadIdx {
		t.Fatalf("expected unload after load for %q, events=%v", blockedPath, events)
	}
}
