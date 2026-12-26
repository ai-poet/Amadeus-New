package stage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMain(m *testing.M) {
	nsgotest.Main(m)
}

func stageResourceAssetReader() nsgotest.Option {
	resRoot := filepath.Join("..", "..", "cmd", "amadeus-nsgo", "resources")
	return nsgotest.AssetReader(func(_ context.Context, path string, _ func(loaded, total int64)) ([]byte, error) {
		clean := strings.TrimPrefix(path, "asset:")
		return os.ReadFile(filepath.Join(resRoot, filepath.FromSlash(clean)))
	})
}

func TestCanvasViewPausesWhenInactiveAndResumes(t *testing.T) {
	ResetEntryMemory()
	ResetTextureRefs()
	defM, _ := loadRealManifests(t)

	eng := NewEngine(EngineOptions{
		BaseURL:       defM.BaseURL,
		Manifest:      defM,
		BottomInset:   114,
		Random:        func() float64 { return 0.0 },
		DisableTimers: true,
	})
	defer eng.Destroy()
	if err := eng.Mount(430, 800); err != nil {
		t.Fatalf("Mount: %v", err)
	}

	var activeSig *core.Signal[bool]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		activeSig = core.NewSignal(cx, true)
		return CanvasView(cx, CanvasViewProps{
			Engine: func() *Engine { return eng },
			Active: func() bool { return activeSig.Get() },
			TestID: "am-test-stage-canvas",
		})
	}, nsgotest.Size(430, 800), stageResourceAssetReader())

	app.WaitFor("id:am-test-stage-canvas", 2*time.Second)

	// 活跃态推进 250ms：呼吸以 ~50ms 间隔节流推进（应有推进，且远低于 60Hz 的 ~15 帧）。
	app.Advance(250 * time.Millisecond)
	activeFrames := eng.FrameCount()
	if activeFrames == 0 {
		t.Fatal("expected CanvasView to tick engine while active")
	}
	if activeFrames > 8 {
		t.Fatalf("breathing-only mode ticked too frequently: %d frames in 250ms (want <= 8)", activeFrames)
	}

	// 切换为非活跃态（模拟导航栈底层页面）：不再排 RAF，也不应推进 engine.Tick。
	app.Post(func() { activeSig.Set(false) })
	app.Settle()
	pausedFrames := eng.FrameCount()

	// 非活跃期间即使触发 dirty 并推进多帧，FrameCount 必须保持不变。
	eng.Resize(410, 780)
	app.Advance(300 * time.Millisecond)
	app.FrameAt(app.Clock.Now().Add(50 * time.Millisecond))
	if got := eng.FrameCount(); got != pausedFrames {
		t.Fatalf("inactive CanvasView advanced engine ticks: before=%d after=%d", pausedFrames, got)
	}

	// 切回活跃态：应立即恢复调度，首个 FrameAt 即可推进并重绘。
	app.Post(func() { activeSig.Set(true) })
	app.Settle()
	app.FrameAt(time.Time{})
	if got := eng.FrameCount(); got <= pausedFrames {
		t.Fatalf("CanvasView did not resume immediately on first frame after becoming active: paused=%d after=%d", pausedFrames, got)
	}
	resumedFrames := eng.FrameCount()
	app.Advance(200 * time.Millisecond)
	if got := eng.FrameCount(); got <= resumedFrames {
		t.Fatalf("CanvasView did not continue ticking after becoming active: resumed=%d after=%d", resumedFrames, got)
	}
}

func TestAssetImageCacheTrimAllInvalidatesInFlightAndRePins(t *testing.T) {
	var cache *AssetImageCache
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cache = NewAssetImageCache(cx)
		return core.View{
			TestID: "am-cache-test",
			Style:  core.Style{Width: core.Pct(100), Height: core.Pct(100)},
		}
	}, nsgotest.Size(200, 200), stageResourceAssetReader())

	app.WaitFor("id:am-cache-test", 2*time.Second)

	path := "asset:sprites/sprites/normal/body.webp"
	// Load 已 Post KeepImage 回调但尚未执行时即触发 TrimAll：回调醒来后应因 gen 失效立即自我释放。
	if err := cache.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	cache.TrimAll()
	app.Settle()

	cache.mu.Lock()
	_, hasSrc := cache.sources[path]
	_, hasKeeper := cache.keepers[path]
	cache.mu.Unlock()
	if hasSrc || hasKeeper {
		t.Fatalf("TrimAll left stale entries after in-flight Load settled: hasSrc=%v hasKeeper=%v", hasSrc, hasKeeper)
	}

	// TrimAll 后再次 Load 应按需重新登记 sources 与 keeper。
	if err := cache.Load(path); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	app.Settle()

	cache.mu.Lock()
	_, hasSrc = cache.sources[path]
	_, hasKeeper = cache.keepers[path]
	cache.mu.Unlock()
	if !hasSrc || !hasKeeper {
		t.Fatalf("expected re-Load after TrimAll to re-pin source and keeper: hasSrc=%v hasKeeper=%v", hasSrc, hasKeeper)
	}

	// 再次 TrimAll 清空全部 sources 与 keepers。
	cache.TrimAll()
	app.Settle()
	cache.mu.Lock()
	srcLen := len(cache.sources)
	keeperLen := len(cache.keepers)
	cache.mu.Unlock()
	if srcLen != 0 || keeperLen != 0 {
		t.Fatalf("expected empty sources/keepers after TrimAll, got sources=%d keepers=%d", srcLen, keeperLen)
	}
}
