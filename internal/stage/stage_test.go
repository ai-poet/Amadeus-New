package stage

import (
	"math"
	"os"
	"path/filepath"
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
