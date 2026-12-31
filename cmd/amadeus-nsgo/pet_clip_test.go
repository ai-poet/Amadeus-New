//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func makeFakePetClipWebP(tag byte) []byte {
	// Minimal valid RIFF/WEBP VP8X payload with a distinct trailing tag byte so
	// tests can assert exact frame-to-frame byte transitions.
	b := []byte{
		'R', 'I', 'F', 'F', 24, 0, 0, 0,
		'W', 'E', 'B', 'P',
		'V', 'P', '8', 'X', 10, 0, 0, 0,
		0x10, 0, 0, 0,
		0xff, 0x01, 0x00, // width = 512
		0xff, 0x01, 0x00, // height = 512
		tag, 0,
	}
	return b
}

func buildFakePetClipFS() (fstest.MapFS, [][]byte) {
	frames := make([][]byte, 8)
	framePaths := make([]string, 8)
	mfs := fstest.MapFS{
		"sprites/sprites/normal/body.webp":        {Data: makeFakePetClipWebP('B')},
		"sprites/sprites/normal/headOpen.webp":    {Data: makeFakePetClipWebP('H')},
		"sprites/sprites/normal/headClosed.webp":  {Data: makeFakePetClipWebP('C')},
		"sprites/sprites/normal/mouthClosed.webp": {Data: makeFakePetClipWebP('M')},
		"sprites/sprites/normal/mouthSmall.webp":  {Data: makeFakePetClipWebP('S')},
		"sprites/sprites/normal/mouthOpen.webp":   {Data: makeFakePetClipWebP('O')},
		"sprites/backgrounds/desk-noon.webp":      {Data: makeFakePetClipWebP('D')},
	}
	for i := 0; i < 8; i++ {
		frames[i] = makeFakePetClipWebP(byte('0' + i))
		rel := fmt.Sprintf("clips/wake_up/f%02d.webp", i)
		framePaths[i] = rel
		mfs["sprites/"+rel] = &fstest.MapFile{Data: frames[i]}
	}

	manifest := map[string]any{
		"version":   2,
		"packWidth": 768,
		"fallback":  map[string]any{"expression": "normal", "eye": "open", "mouth": "closed"},
		"emotionMap": map[string]any{
			"neutral": []string{"normal"},
			"happy":   []string{"normal"},
		},
		"expressions": map[string]any{
			"normal": map[string]any{
				"supportsBlink": true,
				"underlay":      "",
				"rig": map[string]any{
					"body":        "body.webp",
					"headOpen":    "headOpen.webp",
					"headClosed":  "headClosed.webp",
					"mouthClosed": "mouthClosed.webp",
					"mouthSmall":  "mouthSmall.webp",
					"mouthOpen":   "mouthOpen.webp",
				},
			},
		},
		"backgrounds": map[string]any{
			"desk": map[string]any{"noon": "backgrounds/desk-noon.webp"},
		},
		"clips": map[string]any{
			"wake_up": map[string]any{
				"kind":      "frames",
				"frames":    framePaths,
				"fps":       12,
				"loop":      false,
				"packWidth": 512,
				"to":        map[string]any{"expression": "normal"},
				"suppress":  []string{"mouth", "blink", "breath"},
			},
			"loop_demo": map[string]any{
				"kind":      "frames",
				"frames":    framePaths[:3],
				"fps":       10,
				"loop":      true,
				"packWidth": 512,
				"suppress":  []string{},
			},
		},
		"transitions": map[string]any{
			"legacy_clip": map[string]any{
				"kind":   "morph",
				"frames": framePaths[:2],
				"fps":    10,
				"loop":   false,
			},
		},
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		panic(err)
	}
	mfs["sprites/manifest.json"] = &fstest.MapFile{Data: rawManifest}
	return mfs, frames
}

func TestPetSpriteLibraryClipFrame(t *testing.T) {
	mfs, frames := buildFakePetClipFS()
	lib := newPetSpriteLibrary(mfs)

	// 12fps: frame 0 at t=0, frame 1 at t=84ms, frame 7 at t=585ms, Done at t=670ms.
	f0 := lib.ClipFrame("default", "wake_up", 0)
	if f0.Done || f0.FrameIndex != 0 || !bytes.Equal(f0.Image.Data, frames[0]) {
		t.Fatalf("t=0 frame invalid: done=%v idx=%d len=%d", f0.Done, f0.FrameIndex, len(f0.Image.Data))
	}
	if !f0.SuppressMouth || !f0.SuppressBlink || !f0.SuppressBreath {
		t.Fatalf("expected wake_up suppress all true, got mouth=%v blink=%v breath=%v",
			f0.SuppressMouth, f0.SuppressBlink, f0.SuppressBreath)
	}

	f1 := lib.ClipFrame("default", "wake_up", 84*time.Millisecond)
	if f1.Done || f1.FrameIndex != 1 || !bytes.Equal(f1.Image.Data, frames[1]) {
		t.Fatalf("t=84ms frame invalid: done=%v idx=%d", f1.Done, f1.FrameIndex)
	}

	f7 := lib.ClipFrame("default", "wake_up", 585*time.Millisecond)
	if f7.Done || f7.FrameIndex != 7 || !bytes.Equal(f7.Image.Data, frames[7]) {
		t.Fatalf("t=585ms frame invalid: done=%v idx=%d", f7.Done, f7.FrameIndex)
	}

	fEnd := lib.ClipFrame("default", "wake_up", 670*time.Millisecond)
	if !fEnd.Done || fEnd.ToExpr != "normal" {
		t.Fatalf("t=670ms expected Done=true to=normal, got done=%v to=%q", fEnd.Done, fEnd.ToExpr)
	}

	// Loop clip wraps cleanly and respects explicit empty suppress: [].
	loopWrap := lib.ClipFrame("default", "loop_demo", 350*time.Millisecond) // step=3 -> 3%3=0
	if loopWrap.Done || loopWrap.FrameIndex != 0 || !bytes.Equal(loopWrap.Image.Data, frames[0]) {
		t.Fatalf("loop_demo wrap invalid: done=%v idx=%d", loopWrap.Done, loopWrap.FrameIndex)
	}
	if loopWrap.SuppressMouth || loopWrap.SuppressBlink || loopWrap.SuppressBreath {
		t.Fatalf("expected loop_demo suppress=[] all false, got mouth=%v blink=%v breath=%v",
			loopWrap.SuppressMouth, loopWrap.SuppressBlink, loopWrap.SuppressBreath)
	}

	// Legacy transitions compatibility.
	leg := lib.ClipFrame("default", "legacy_clip", 110*time.Millisecond)
	if leg.Done || leg.FrameIndex != 1 || !bytes.Equal(leg.Image.Data, frames[1]) {
		t.Fatalf("legacy_clip invalid: done=%v idx=%d", leg.Done, leg.FrameIndex)
	}

	// No cross-skin fallback (christmas skin pack doesn't define wake_up).
	xmasMiss := lib.ClipFrame("christmas", "wake_up", 0)
	if !xmasMiss.Done {
		t.Fatalf("expected christmas missing clip to return Done=true, got %+v", xmasMiss)
	}

	// Unknown clip and nil library return Done=true without panicking.
	if unknown := lib.ClipFrame("default", "no_such_clip", 0); !unknown.Done {
		t.Fatalf("expected unknown clip Done=true, got %+v", unknown)
	}
	var nilLib *petSpriteLibrary
	if nilFr := nilLib.ClipFrame("default", "wake_up", 0); !nilFr.Done {
		t.Fatalf("expected nil lib Done=true")
	}

	lib.ClearClipCache()
}

func TestStageHubApplyPatchClipFields(t *testing.T) {
	hub := newStageStateHub(nil)

	if snap := hub.Snapshot(); snap.Clip != "" || snap.ClipSeq != 0 {
		t.Fatalf("initial clip = (%q, %d), want empty", snap.Clip, snap.ClipSeq)
	}

	hub.ApplyPatch(host.StageStatePayload{Clip: "wake_up"})
	snap := hub.Snapshot()
	if snap.Clip != "wake_up" || snap.ClipSeq != 1 {
		t.Fatalf("after clip=wake_up: (%q, %d)", snap.Clip, snap.ClipSeq)
	}

	// Unrelated patch must preserve Clip and ClipSeq.
	hub.ApplyPatch(host.StageStatePayload{Expression: "happy"})
	snap = hub.Snapshot()
	if snap.Clip != "wake_up" || snap.ClipSeq != 1 || snap.Expression != "happy" {
		t.Fatalf("unrelated patch clobbered clip: %+v", snap)
	}

	// Re-triggering the same clip bumps ClipSeq.
	hub.ApplyPatch(host.StageStatePayload{Clip: "wake_up"})
	if snap = hub.Snapshot(); snap.Clip != "wake_up" || snap.ClipSeq != 2 {
		t.Fatalf("re-trigger clip should bump seq: (%q, %d)", snap.Clip, snap.ClipSeq)
	}

	// Sentinel "none" clears active clip.
	hub.ApplyPatch(host.StageStatePayload{Clip: "none"})
	if snap = hub.Snapshot(); snap.Clip != "" || snap.ClipSeq != 3 {
		t.Fatalf("clip=none should clear clip: (%q, %d)", snap.Clip, snap.ClipSeq)
	}

	hub.ApplyPatch(host.StageStatePayload{Clip: "wake_up"})
	hub.ClearClip()
	if snap = hub.Snapshot(); snap.Clip != "" {
		t.Fatalf("ClearClip failed: %+v", snap)
	}
}

func TestPetClipOverlaySwitchesFramesAndRestoresLayered(t *testing.T) {
	mfs, frames := buildFakePetClipFS()

	var hub *StageStateHub
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, mfs, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	// Initially: layered sprite is shown; clip overlay is absent.
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("pet-clip-layer must not render before a clip starts")
	}

	// Trigger wake_up via Bridge -> ScopeHost -> StageStateHub.
	sh := newScopeHost(nil)
	sh.SetStageHub(hub)
	bridge := host.NewBridge(host.BridgeOptions{Host: sh})
	reply, ok := bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"clip-1","op":"stage.syncState","args":{"clip":"wake_up"}}`)
	if !ok {
		t.Fatal("bridge dropped stage.syncState clip")
	}
	var resp host.Response
	if err := json.Unmarshal(reply, &resp); err != nil || !resp.OK {
		t.Fatalf("stage.syncState clip failed: %s", reply)
	}
	app.Advance(10 * time.Millisecond)

	// Single-layer clip overlay covers pet-sprite-stage and layered sprite is hidden.
	clipNode := app.Find("id:pet-clip-layer")
	if len(app.Query("id:pet-layered-sprite")) != 0 {
		t.Fatal("pet-layered-sprite should be replaced while clip is playing")
	}
	if !bytes.Equal(clipNode.Image.Source.Data, frames[0]) {
		t.Fatalf("initial clip frame mismatch: got %v, want frame 0", clipNode.Image.Source.Data)
	}

	// Advance ~100ms (2 display-aligned 42ms ticks) -> 12fps reaches frame 1.
	app.Advance(100 * time.Millisecond)
	clipNode = app.Find("id:pet-clip-layer")
	if !bytes.Equal(clipNode.Image.Source.Data, frames[1]) {
		t.Fatalf("after 100ms expected frame 1, got tag=%q", clipNode.Image.Source.Data[len(clipNode.Image.Source.Data)-2])
	}

	// Advance another 100ms -> frame 2.
	app.Advance(100 * time.Millisecond)
	clipNode = app.Find("id:pet-clip-layer")
	if !bytes.Equal(clipNode.Image.Source.Data, frames[2]) {
		t.Fatalf("after 200ms expected frame 2, got tag=%q", clipNode.Image.Source.Data[len(clipNode.Image.Source.Data)-2])
	}

	// Advance past remaining clip duration -> finishes and restores layered sprite.
	app.Advance(800 * time.Millisecond)
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("pet-clip-layer should unmount once clip finishes")
	}

	// Start looping clip and verify explicit stop via clip="none" restores layered sprite.
	hub.ApplyPatch(host.StageStatePayload{Clip: "loop_demo"})
	app.Advance(10 * time.Millisecond)
	app.Find("id:pet-clip-layer")

	hub.ApplyPatch(host.StageStatePayload{Clip: "none"})
	app.Advance(10 * time.Millisecond)
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("pet-clip-layer should unmount on clip=none")
	}
}

func TestPetTriggerGesturePetPlaysPetReactClipAndRestoresLayered(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	// Embedded web/dist manifest exposes both wake_up and pet_react (~3.0s each).
	// Frames were upscaled to 1024px and thinned slightly (9-10fps) to stay in
	// the per-clip size budget, so read the exact totals from the embedded pack.
	lib := newPetSpriteLibrary(webFS)
	for _, tc := range []struct {
		clipID string
		total  int
	}{
		{"wake_up", 29},
		{"pet_react", 28},
	} {
		clipID := tc.clipID
		f0 := lib.ClipFrame("default", clipID, 0)
		if f0.Done || f0.Image.Empty() || f0.Total != tc.total {
			t.Fatalf("embedded clip %q frame 0 invalid: done=%v empty=%v total=%d want %d",
				clipID, f0.Done, f0.Image.Empty(), f0.Total, tc.total)
		}
		fLast := lib.ClipFrame("default", clipID, 2950*time.Millisecond)
		if fLast.Done || fLast.Image.Empty() || fLast.FrameIndex != tc.total-1 {
			t.Fatalf("embedded clip %q last frame invalid: done=%v idx=%d want %d", clipID, fLast.Done, fLast.FrameIndex, tc.total-1)
		}
		if fEnd := lib.ClipFrame("default", clipID, 3050*time.Millisecond); !fEnd.Done {
			t.Fatalf("embedded clip %q expected Done at 3050ms", clipID)
		}
	}

	var hub *StageStateHub
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	// Starts in layered sprite state.
	app.Find("id:pet-layered-sprite")

	// TriggerGesture("pet") plays pet_react on the desktop pet.
	ctrl.TriggerGesture(petGesturePet)
	app.Advance(20 * time.Millisecond)

	if snap := hub.Snapshot(); snap.Clip != petGesturePetClip {
		t.Fatalf("hub clip after TriggerGesture(pet) = %q, want %q", snap.Clip, petGesturePetClip)
	}
	clipNode0 := app.Find("id:pet-clip-layer")
	if len(app.Query("id:pet-layered-sprite")) != 0 {
		t.Fatal("pet-layered-sprite should hide while pet_react plays")
	}
	frame0Bytes := append([]byte(nil), clipNode0.Image.Source.Data...)

	frameIdxOf := func(data []byte) int {
		for i := 0; i < 36; i++ {
			fr := lib.ClipFrame("default", petGesturePetClip, time.Duration(i*84)*time.Millisecond)
			if bytes.Equal(fr.Image.Data, data) {
				return fr.FrameIndex
			}
		}
		return -1
	}
	if frameIdxOf(frame0Bytes) != 0 {
		t.Fatalf("initial pet_react frame = %d, want 0", frameIdxOf(frame0Bytes))
	}

	// Advance ~170ms: frame advances past 0, and a quick main-window echo
	// of stage.syncState({clip:"pet_react"}) within 500ms must NOT reset playback to frame 0.
	app.Advance(170 * time.Millisecond)
	clipNodeMid := app.Find("id:pet-clip-layer")
	midIdx := frameIdxOf(clipNodeMid.Image.Source.Data)
	if midIdx < 1 {
		t.Fatalf("pet_react frame should have advanced after 170ms, got %d", midIdx)
	}
	hub.ApplyPatch(host.StageStatePayload{Clip: petGesturePetClip})
	app.Advance(10 * time.Millisecond)
	clipNodeAfterEcho := app.Find("id:pet-clip-layer")
	afterEchoIdx := frameIdxOf(clipNodeAfterEcho.Image.Source.Data)
	if afterEchoIdx < midIdx {
		t.Fatalf("echoed pet_react sync within 500ms reset playback: mid=%d afterEcho=%d", midIdx, afterEchoIdx)
	}

	// Advance past the 3.0s clip duration (72 display-aligned 42ms ticks ~= 3.5s)
	// -> restores layered sprite and clears hub.Clip.
	app.Advance(3600 * time.Millisecond)
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("pet-clip-layer should unmount after pet_react finishes")
	}
	if snap := hub.Snapshot(); snap.Clip != "" {
		t.Fatalf("hub clip should clear after pet_react finishes, got %q", snap.Clip)
	}

	// TriggerGesture("poke") 播放 poke_react（manifest 已有）；等它播完恢复分层立绘。
	ctrl.TriggerGesture(petGesturePet)
	app.Advance(20 * time.Millisecond)
	app.Find("id:pet-clip-layer")

	ctrl.TriggerGesture(petGesturePoke)
	app.Advance(20 * time.Millisecond)
	if snap := hub.Snapshot(); snap.Clip != "poke_react" {
		t.Fatalf("hub clip after TriggerGesture(poke) = %q, want poke_react", snap.Clip)
	}
	app.Find("id:pet-clip-layer")
	app.Advance(3600 * time.Millisecond)
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("TriggerGesture(poke) should restore layered sprite after poke_react finishes")
	}

	// Christmas skin has no pet_react clip: TriggerGesture("pet") stays on layered sprite.
	app.Post(func() {
		ctrl.skinOverrideSig.Set("christmas")
	})
	app.Advance(10 * time.Millisecond)
	ctrl.TriggerGesture(petGesturePet)
	app.Advance(20 * time.Millisecond)
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("christmas skin should not mount pet-clip-layer when no pet_react clip exists")
	}
}

func TestPetTriggerGesturePokePlaysPokeReactClipAndSilentWhenMissing(t *testing.T) {
	if got := petGestureClip(petGesturePoke); got != petGesturePokeClip {
		t.Fatalf("petGestureClip(poke) = %q, want %q", got, petGesturePokeClip)
	}

	// 1. Manifest WITH poke_react: TriggerGesture("poke") plays poke_react frames
	//    on the desktop pet and restores the layered sprite when finished.
	mfs, baseFrames := buildFakePetClipFS()
	pokeFrames := make([][]byte, 8)
	pokePaths := make([]string, 8)
	for i := 0; i < 8; i++ {
		pokeFrames[i] = makeFakePetClipWebP(byte('A' + i))
		rel := fmt.Sprintf("clips/poke_react/f%02d.webp", i)
		pokePaths[i] = rel
		mfs["sprites/"+rel] = &fstest.MapFile{Data: pokeFrames[i]}
	}
	var manifest map[string]any
	if err := json.Unmarshal(mfs["sprites/manifest.json"].Data, &manifest); err != nil {
		t.Fatalf("unmarshal fake manifest: %v", err)
	}
	clips := manifest["clips"].(map[string]any)
	clips["poke_react"] = map[string]any{
		"kind":      "frames",
		"frames":    pokePaths,
		"fps":       12,
		"loop":      false,
		"packWidth": 512,
		"from":      map[string]any{"expression": "normal"},
		"to":        map[string]any{"expression": "annoyed"},
		"suppress":  []string{"mouth", "blink", "breath"},
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal fake manifest: %v", err)
	}
	mfs["sprites/manifest.json"] = &fstest.MapFile{Data: rawManifest}
	_ = baseFrames

	var hub *StageStateHub
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, mfs, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	app.Find("id:pet-layered-sprite")

	ctrl.TriggerGesture(petGesturePoke)
	app.Advance(20 * time.Millisecond)

	if snap := hub.Snapshot(); snap.Clip != petGesturePokeClip {
		t.Fatalf("hub clip after TriggerGesture(poke) = %q, want %q", snap.Clip, petGesturePokeClip)
	}
	clipNode := app.Find("id:pet-clip-layer")
	if len(app.Query("id:pet-layered-sprite")) != 0 {
		t.Fatal("pet-layered-sprite should hide while poke_react plays")
	}
	if !bytes.Equal(clipNode.Image.Source.Data, pokeFrames[0]) {
		t.Fatalf("initial poke_react frame mismatch: got tag=%q want 'A'",
			clipNode.Image.Source.Data[len(clipNode.Image.Source.Data)-2])
	}

	// Advance ~100ms -> frame 1, and echo within 500ms must not reset to frame 0.
	app.Advance(100 * time.Millisecond)
	clipNode = app.Find("id:pet-clip-layer")
	if !bytes.Equal(clipNode.Image.Source.Data, pokeFrames[1]) {
		t.Fatalf("after 100ms expected poke_react frame 1, got tag=%q",
			clipNode.Image.Source.Data[len(clipNode.Image.Source.Data)-2])
	}
	hub.ApplyPatch(host.StageStatePayload{Clip: petGesturePokeClip})
	app.Advance(10 * time.Millisecond)
	clipNode = app.Find("id:pet-clip-layer")
	if bytes.Equal(clipNode.Image.Source.Data, pokeFrames[0]) {
		t.Fatal("echoed poke_react sync within 500ms reset playback to frame 0")
	}

	// Advance past remaining duration -> finishes and restores layered sprite.
	app.Advance(800 * time.Millisecond)
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("pet-clip-layer should unmount after poke_react finishes")
	}
	if snap := hub.Snapshot(); snap.Clip != "" {
		t.Fatalf("hub clip should clear after poke_react finishes, got %q", snap.Clip)
	}

	// 2. Skin without poke_react (christmas): TriggerGesture("poke") stays silent on layered sprite.
	app.Post(func() {
		ctrl.skinOverrideSig.Set("christmas")
	})
	app.Advance(10 * time.Millisecond)
	ctrl.TriggerGesture(petGesturePoke)
	app.Advance(20 * time.Millisecond)
	app.Find("id:pet-layered-sprite")
	if len(app.Query("id:pet-clip-layer")) != 0 {
		t.Fatal("TriggerGesture(poke) without poke_react clip must stay on layered sprite")
	}
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGesturePokeExpression {
		t.Fatalf("poke emotion without clip = %q, want %q", emo, petGesturePokeExpression)
	}
}

func TestPetPokeStreakClipsAndFallback(t *testing.T) {
	if got := petGestureClipForStreak(petGesturePoke, 1); got != petGesturePokeClip {
		t.Fatalf("streak 1 = %q, want %q", got, petGesturePokeClip)
	}
	if got := petGestureClipForStreak(petGesturePoke, 2); got != petGesturePokeRepeatClip {
		t.Fatalf("streak 2 = %q, want %q", got, petGesturePokeRepeatClip)
	}
	if got := petGestureClipForStreak(petGesturePoke, 3); got != petGesturePokeAngryClip {
		t.Fatalf("streak 3 = %q, want %q", got, petGesturePokeAngryClip)
	}

	buildManifestWith := func(extraClips []string) fstest.MapFS {
		mfs, _ := buildFakePetClipFS()
		var manifest map[string]any
		if err := json.Unmarshal(mfs["sprites/manifest.json"].Data, &manifest); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		clips := manifest["clips"].(map[string]any)
		for _, id := range extraClips {
			paths := make([]string, 8)
			for i := 0; i < 8; i++ {
				rel := fmt.Sprintf("clips/%s/f%02d.webp", id, i)
				paths[i] = rel
				mfs["sprites/"+rel] = &fstest.MapFile{Data: makeFakePetClipWebP(byte('a' + i))}
			}
			clips[id] = map[string]any{
				"kind":      "frames",
				"frames":    paths,
				"fps":       12,
				"loop":      false,
				"packWidth": 512,
				"suppress":  []string{"mouth", "blink", "breath"},
			}
		}
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		mfs["sprites/manifest.json"] = &fstest.MapFile{Data: raw}
		return mfs
	}

	// Case 1: manifest has poke_react, arms_crossed, angry_react -> 1/2/3 streak plays all three, >20s resets.
	mfsFull := buildManifestWith([]string{"poke_react", "arms_crossed", "angry_react"})
	curNow := time.Date(2026, 12, 30, 14, 0, 0, 0, time.Local)
	var hub *StageStateHub
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, mfsFull, hub, func() {}, func(string) {}, func(string, any) {})
		ctrl.gestureNow = func() time.Time { return curNow }
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	app.Post(func() { ctrl.triggerGestureOnEngine(petGesturePoke) })
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "poke_react" {
		t.Fatalf("poke 1 clip = %q, want poke_react", got)
	}

	curNow = curNow.Add(5 * time.Second)
	app.Post(func() { ctrl.triggerGestureOnEngine(petGesturePoke) })
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "arms_crossed" {
		t.Fatalf("poke 2 clip = %q, want arms_crossed", got)
	}

	curNow = curNow.Add(5 * time.Second)
	app.Post(func() { ctrl.triggerGestureOnEngine(petGesturePoke) })
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "angry_react" {
		t.Fatalf("poke 3 clip = %q, want angry_react", got)
	}

	// Past 20s window resets back to poke_react.
	curNow = curNow.Add(25 * time.Second)
	app.Post(func() { ctrl.triggerGestureOnEngine(petGesturePoke) })
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "poke_react" {
		t.Fatalf("poke after window clip = %q, want poke_react", got)
	}

	// Case 2: angry_react missing from manifest -> 3rd poke gracefully falls back to arms_crossed.
	mfsNoAngry := buildManifestWith([]string{"poke_react", "arms_crossed"})
	curNow2 := time.Date(2026, 12, 30, 15, 0, 0, 0, time.Local)
	var hub2 *StageStateHub
	var ctrl2 *desktopPetController
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub2 = newStageStateHub(cx)
		ctrl2 = newDesktopPetController(cx, mfsNoAngry, hub2, func() {}, func(string) {}, func(string, any) {})
		ctrl2.gestureNow = func() time.Time { return curNow2 }
		return ctrl2.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	app2.Post(func() { ctrl2.triggerGestureOnEngine(petGesturePoke) })
	app2.Advance(10 * time.Millisecond)
	curNow2 = curNow2.Add(4 * time.Second)
	app2.Post(func() { ctrl2.triggerGestureOnEngine(petGesturePoke) })
	app2.Advance(10 * time.Millisecond)
	curNow2 = curNow2.Add(4 * time.Second)
	app2.Post(func() { ctrl2.triggerGestureOnEngine(petGesturePoke) })
	app2.Advance(10 * time.Millisecond)
	if got := hub2.Snapshot().Clip; got != "arms_crossed" {
		t.Fatalf("poke 3 without angry_react clip = %q, want arms_crossed fallback", got)
	}
}

func TestPetBubbleSlotClipSync(t *testing.T) {
	if got := petBubbleClipForSlot(petSlotMorning); got != "wave_hello" {
		t.Fatalf("morning clip = %q, want wave_hello", got)
	}
	if got := petBubbleClipForSlot(petSlotNoon); got != "stretch" {
		t.Fatalf("noon clip = %q, want stretch", got)
	}
	if got := petBubbleClipForSlot(petSlotLate); got != "yawn_tired" {
		t.Fatalf("late clip = %q, want yawn_tired", got)
	}
	if got := petBubbleClipForSlot(petSlotDay); got != "idle_glance" {
		t.Fatalf("day clip = %q, want idle_glance", got)
	}

	mfs, _ := buildFakePetClipFS()
	var manifest map[string]any
	if err := json.Unmarshal(mfs["sprites/manifest.json"].Data, &manifest); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	clips := manifest["clips"].(map[string]any)
	for _, id := range []string{"wave_hello", "stretch", "yawn_tired"} {
		paths := make([]string, 8)
		for i := 0; i < 8; i++ {
			rel := fmt.Sprintf("clips/%s/f%02d.webp", id, i)
			paths[i] = rel
			mfs["sprites/"+rel] = &fstest.MapFile{Data: makeFakePetClipWebP(byte('0' + i))}
		}
		clips[id] = map[string]any{
			"kind":      "frames",
			"frames":    paths,
			"fps":       12,
			"loop":      false,
			"packWidth": 512,
			"suppress":  []string{"mouth", "blink", "breath"},
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	mfs["sprites/manifest.json"] = &fstest.MapFile{Data: raw}

	var hub *StageStateHub
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, mfs, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	// Morning bubble pushes wave_hello clip to hub.
	app.Post(func() {
		ctrl.showLocalBubbleWithSlotOnEngine(petSlotMorning, "早安", "happy", 4*time.Second)
	})
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "wave_hello" {
		t.Fatalf("morning bubble clip = %q, want wave_hello", got)
	}

	// Clear clip, then day bubble (idle_glance missing) silently falls back to no clip.
	hub.ClearClip()
	app.Post(func() {
		ctrl.showLocalBubbleWithSlotOnEngine(petSlotDay, "盯了这么久屏幕", "happy", 4*time.Second)
	})
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "" {
		t.Fatalf("day bubble with missing idle_glance should leave clip empty, got %q", got)
	}

	// Busy state (speaking) skips pushing clip even for late slot.
	speaking := true
	hub.ApplyPatch(host.StageStatePayload{Speaking: &speaking})
	app.Post(func() {
		ctrl.showLocalBubbleWithSlotOnEngine(petSlotLate, "深夜了", "shy", 4*time.Second)
	})
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "" {
		t.Fatalf("busy speaking state should skip bubble clip, got %q", got)
	}

	// Christmas skin skips pushing clip.
	speaking = false
	hub.ApplyPatch(host.StageStatePayload{Speaking: &speaking})
	app.Post(func() {
		ctrl.skinOverrideSig.Set("christmas")
		ctrl.showLocalBubbleWithSlotOnEngine(petSlotNoon, "午安", "normal", 4*time.Second)
	})
	app.Advance(10 * time.Millisecond)
	if got := hub.Snapshot().Clip; got != "" {
		t.Fatalf("christmas skin should skip bubble clip, got %q", got)
	}
}
