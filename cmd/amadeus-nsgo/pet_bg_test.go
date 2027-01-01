//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func mustReadWebAsset(t *testing.T, webFS fs.FS, rel string) []byte {
	t.Helper()
	b, err := fs.ReadFile(webFS, rel)
	if err != nil || len(b) == 0 {
		t.Fatalf("read %s: err=%v len=%d", rel, err, len(b))
	}
	return b
}

func TestPetSpriteLibraryBackgroundFor(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	lib := newPetSpriteLibrary(webFS)

	deskNoon := mustReadWebAsset(t, webFS, "sprites/backgrounds/desk-noon.webp")
	deskNight := mustReadWebAsset(t, webFS, "sprites/backgrounds/desk-night.webp")
	loungeNoon := mustReadWebAsset(t, webFS, "sprites/backgrounds/lounge-noon.webp")
	loungeNight := mustReadWebAsset(t, webFS, "sprites/backgrounds/lounge-night.webp")
	xmasDeskNight := mustReadWebAsset(t, webFS, "sprites/christmas/backgrounds/desk-night.webp")
	xmasLoungeNight := mustReadWebAsset(t, webFS, "sprites/christmas/backgrounds/lounge-night.webp")

	if bytes.Equal(xmasDeskNight, deskNight) {
		t.Fatal("expected christmas desk-night background to differ from default desk-night")
	}

	cases := []struct {
		name  string
		skin  string
		place string
		time  string
		want  []byte
	}{
		{"default desk noon", "default", "desk", "noon", deskNoon},
		{"default desk night", "default", "desk", "night", deskNight},
		{"default lounge noon", "default", "lounge", "noon", loungeNoon},
		{"default lounge night", "default", "lounge", "night", loungeNight},
		{"christmas desk night uses skin pack", "christmas", "desk", "night", xmasDeskNight},
		{"christmas desk noon falls back to default", "christmas", "desk", "noon", deskNoon},
		{"christmas lounge noon falls back to default", "christmas", "lounge", "noon", loungeNoon},
		{"christmas lounge night uses skin pack", "christmas", "lounge", "night", xmasLoungeNight},
		{"empty place and time default to desk noon", "default", "", "", deskNoon},
		{"empty skin place time default to desk noon", "", "", "", deskNoon},
		{"unknown place and time fall back to default desk noon", "default", "unknown", "midnight", deskNoon},
		{"christmas unknown place and time fall back to default desk noon", "christmas", "rooftop", "dusk", deskNoon},
		{"unknown skin falls back to default pack", "summer", "lounge", "night", loungeNight},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := lib.BackgroundFor(tc.skin, tc.place, tc.time)
			if !bytes.Equal(got.Data, tc.want) {
				t.Fatalf("BackgroundFor(%q, %q, %q) returned %d bytes, want %d bytes",
					tc.skin, tc.place, tc.time, len(got.Data), len(tc.want))
			}
		})
	}

	// Missing FS or empty library returns empty ImageSource without panicking.
	emptyLib := newPetSpriteLibrary(fstest.MapFS{})
	if got := emptyLib.BackgroundFor("default", "desk", "noon"); !got.Empty() {
		t.Fatalf("expected empty ImageSource for empty FS, got %d bytes", len(got.Data))
	}
	var nilLib *petSpriteLibrary
	if got := nilLib.BackgroundFor("default", "desk", "noon"); !got.Empty() {
		t.Fatalf("expected empty ImageSource for nil library, got %d bytes", len(got.Data))
	}
}

func TestStageHubApplyPatchSceneFields(t *testing.T) {
	hub := newStageStateHub(nil)

	// Default scene is desk/noon.
	snap := hub.Snapshot()
	if snap.ScenePlace != "desk" || snap.SceneTime != "noon" {
		t.Fatalf("initial scene = (%q, %q), want (desk, noon)", snap.ScenePlace, snap.SceneTime)
	}

	// Update via ApplyPatch.
	hub.ApplyPatch(host.StageStatePayload{
		ScenePlace: "lounge",
		SceneTime:  "night",
	})
	snap = hub.Snapshot()
	if snap.ScenePlace != "lounge" || snap.SceneTime != "night" {
		t.Fatalf("after lounge/night patch: (%q, %q)", snap.ScenePlace, snap.SceneTime)
	}

	// Unrelated patch must preserve scene fields.
	hub.ApplyPatch(host.StageStatePayload{Expression: "happy"})
	snap = hub.Snapshot()
	if snap.ScenePlace != "lounge" || snap.SceneTime != "night" || snap.Expression != "happy" {
		t.Fatalf("unrelated patch clobbered scene: %+v", snap)
	}

	// Unknown scene values must be ignored instead of clobbering valid scene.
	hub.ApplyPatch(host.StageStatePayload{ScenePlace: "unknown", SceneTime: "midnight"})
	snap = hub.Snapshot()
	if snap.ScenePlace != "lounge" || snap.SceneTime != "night" {
		t.Fatalf("invalid patch clobbered scene: %+v", snap)
	}

	// Bridge -> ScopeHost -> StageStateHub passthrough for stage.syncState scene fields.
	sh := newScopeHost(nil)
	sh.SetStageHub(hub)
	bridge := host.NewBridge(host.BridgeOptions{Host: sh})

	reply, ok := bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"sc1","op":"stage.syncState","args":{"skin":"christmas","scenePlace":" DESK ","sceneTime":" NIGHT "}}`)
	if !ok {
		t.Fatal("bridge dropped stage.syncState scene patch")
	}
	var resp host.Response
	if err := json.Unmarshal(reply, &resp); err != nil || !resp.OK {
		t.Fatalf("stage.syncState scene patch failed: %s", reply)
	}
	snap = hub.Snapshot()
	if snap.Skin != "christmas" || snap.ScenePlace != "desk" || snap.SceneTime != "night" {
		t.Fatalf("after bridge syncState: skin=%q place=%q time=%q", snap.Skin, snap.ScenePlace, snap.SceneTime)
	}
}

func TestPetPhoneBackgroundRendersBelowSpriteAndSyncsWithHub(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	deskNoon := mustReadWebAsset(t, webFS, "sprites/backgrounds/desk-noon.webp")
	loungeNight := mustReadWebAsset(t, webFS, "sprites/backgrounds/lounge-night.webp")
	xmasDeskNight := mustReadWebAsset(t, webFS, "sprites/christmas/backgrounds/desk-night.webp")

	var hub *StageStateHub
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	screen := app.Find("id:pet-phone-screen")
	bg := app.Find("id:pet-phone-bg")
	sprite := app.Find("id:pet-sprite-stage")

	// pet-phone-bg must live directly inside pet-phone-screen, before pet-sprite-stage.
	if bg.Parent != screen {
		t.Fatalf("pet-phone-bg parent = %v, want pet-phone-screen", bg.Parent)
	}
	bgIdx, spriteIdx := -1, -1
	for i, child := range screen.Children {
		switch child.Props.TestID {
		case "pet-phone-bg":
			bgIdx = i
		case "pet-sprite-stage":
			spriteIdx = i
		}
	}
	if bgIdx != 0 {
		t.Fatalf("pet-phone-bg child index = %d, want 0 (bottom-most layer inside pet-phone-screen)", bgIdx)
	}
	if spriteIdx <= bgIdx {
		t.Fatalf("pet-sprite-stage child index = %d, want > pet-phone-bg index (%d)", spriteIdx, bgIdx)
	}

	// Cover fill, non-blocking pointer events, fills the full phone screen cutout.
	if bg.Image.ResizeMode != core.Cover {
		t.Fatalf("pet-phone-bg ResizeMode = %v, want Cover", bg.Image.ResizeMode)
	}
	if bg.Props.PointerEvents != core.PointerEventsNone {
		t.Fatalf("pet-phone-bg PointerEvents = %v, want PointerEventsNone", bg.Props.PointerEvents)
	}
	petTestPhoneNear(t, "bg x", float32(bg.Bounds().Origin.X), float32(screen.Bounds().Origin.X))
	petTestPhoneNear(t, "bg y", float32(bg.Bounds().Origin.Y), float32(screen.Bounds().Origin.Y))
	petTestPhoneNear(t, "bg width", float32(bg.Bounds().Size.Width), float32(screen.Bounds().Size.Width))
	petTestPhoneNear(t, "bg height", float32(bg.Bounds().Size.Height), float32(screen.Bounds().Size.Height))

	// Initial background is default desk/noon.
	if !bytes.Equal(bg.Image.Source.Data, deskNoon) {
		t.Fatalf("initial pet-phone-bg bytes = %d, want desk-noon (%d)", len(bg.Image.Source.Data), len(deskNoon))
	}

	// Scene change updates pet-phone-bg to lounge/night.
	hub.ApplyPatch(host.StageStatePayload{ScenePlace: "lounge", SceneTime: "night"})
	app.Advance(20 * time.Millisecond)
	bg = app.Find("id:pet-phone-bg")
	if !bytes.Equal(bg.Image.Source.Data, loungeNight) {
		t.Fatalf("lounge/night pet-phone-bg bytes = %d, want lounge-night (%d)", len(bg.Image.Source.Data), len(loungeNight))
	}

	// Christmas skin + desk/night switches to christmas desk-night.
	hub.ApplyPatch(host.StageStatePayload{Skin: "christmas", ScenePlace: "desk", SceneTime: "night"})
	app.Advance(20 * time.Millisecond)
	bg = app.Find("id:pet-phone-bg")
	if !bytes.Equal(bg.Image.Source.Data, xmasDeskNight) {
		t.Fatalf("christmas desk/night pet-phone-bg bytes = %d, want christmas desk-night (%d)", len(bg.Image.Source.Data), len(xmasDeskNight))
	}

	// Christmas skin + desk/noon falls back to default desk-noon.
	hub.ApplyPatch(host.StageStatePayload{SceneTime: "noon"})
	app.Advance(20 * time.Millisecond)
	bg = app.Find("id:pet-phone-bg")
	if ctrl.Status().Skin != "christmas" {
		t.Fatal("portrait and background skin diverged")
	}
	if !bytes.Equal(bg.Image.Source.Data, deskNoon) {
		t.Fatalf("christmas desk/noon pet-phone-bg bytes = %d, want fallback desk-noon (%d)", len(bg.Image.Source.Data), len(deskNoon))
	}

	// Background does not block sprite clicks / quick capsule.
	if sprite == nil {
		t.Fatal("sprite missing")
	}
	app.Press("id:pet-sprite-stage")
	app.Advance(20 * time.Millisecond)
	app.Find("id:pet-quick-capsule")
}

func TestPetPhoneBackgroundBridgeEndToEnd(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	loungeNoon := mustReadWebAsset(t, webFS, "sprites/backgrounds/lounge-noon.webp")
	xmasDeskNight := mustReadWebAsset(t, webFS, "sprites/christmas/backgrounds/desk-night.webp")

	var hub *StageStateHub
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return core.View{TestID: "main-root"}
	}, petTestEnv(), nsgotest.Size(800, 600))

	sh := newScopeHost(nil)
	sh.SetStageHub(hub)
	sh.SetPetController(ctrl.Control)
	bridge := host.NewBridge(host.BridgeOptions{Host: sh})

	callBridge := func(msg string) ([]byte, bool) {
		type res struct {
			raw []byte
			ok  bool
		}
		ch := make(chan res, 1)
		go func() {
			raw, ok := bridge.HandleMessage("http://127.0.0.1:39200", msg)
			ch <- res{raw: raw, ok: ok}
		}()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			app.Advance(10 * time.Millisecond)
			select {
			case r := <-ch:
				return r.raw, r.ok
			default:
			}
		}
		t.Fatalf("bridge call timed out: %s", msg)
		return nil, false
	}

	// Open the secondary transparent pet window through pet.control bridge op.
	if _, ok := callBridge(`{"id":"e2e-show","op":"pet.control","args":{"action":"show"}}`); !ok {
		t.Fatal("bridge dropped pet.control show")
	}
	app.Advance(30 * time.Millisecond)

	petSurf := app.Surface("title:Amadeus Pet")
	bg := petSurf.Find("id:pet-phone-bg")
	if len(bg.Image.Source.Data) == 0 {
		t.Fatal("pet window pet-phone-bg initial source is empty")
	}

	// Sync lounge/noon via bridge stage.syncState.
	if _, ok := callBridge(`{"id":"e2e-s1","op":"stage.syncState","args":{"scenePlace":"lounge","sceneTime":"noon"}}`); !ok {
		t.Fatal("bridge dropped stage.syncState lounge/noon")
	}
	app.Advance(30 * time.Millisecond)
	bg = petSurf.Find("id:pet-phone-bg")
	if !bytes.Equal(bg.Image.Source.Data, loungeNoon) {
		t.Fatalf("pet window bg bytes = %d, want lounge-noon (%d)", len(bg.Image.Source.Data), len(loungeNoon))
	}

	// Switch to christmas + desk/night via bridge stage.syncState.
	if _, ok := callBridge(`{"id":"e2e-s2","op":"stage.syncState","args":{"skin":"christmas","scenePlace":"desk","sceneTime":"night"}}`); !ok {
		t.Fatal("bridge dropped stage.syncState christmas desk/night")
	}
	app.Advance(30 * time.Millisecond)
	bg = petSurf.Find("id:pet-phone-bg")
	if !bytes.Equal(bg.Image.Source.Data, xmasDeskNight) {
		t.Fatalf("pet window bg bytes = %d, want christmas desk-night (%d)", len(bg.Image.Source.Data), len(xmasDeskNight))
	}
}

func TestPetPhoneBackgroundEmptySourceDoesNotPanic(t *testing.T) {
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl := newDesktopPetController(cx, fstest.MapFS{}, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	bg := app.Find("id:pet-phone-bg")
	if len(bg.Image.Source.Data) != 0 {
		t.Fatalf("expected empty background data for missing assets, got %d bytes", len(bg.Image.Source.Data))
	}
}
