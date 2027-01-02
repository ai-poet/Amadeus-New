package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestPetTextureBudgetAndDeadlines(t *testing.T) {
	c := petLRU{limit: 20}
	for _, k := range []string{"a", "b", "a", "c"} {
		if !c.put(petTexture{key: k, encoded: 2, decoded: 8}) {
			t.Fatal(k)
		}
	}
	if _, ok := c.get("b"); ok || c.decoded != 16 || c.encoded != 4 {
		t.Fatal("LRU or accounting")
	}
	if c.put(petTexture{key: "huge", decoded: 21}) {
		t.Fatal("oversized layer")
	}
	c.reset()
	if c.order.Len() != 0 || c.encoded+c.decoded != 0 {
		t.Fatal("cache retained")
	}
	a := petAnimState{}
	for _, ms := range []int{66, 132, 198, 264, 330, 396} {
		if a.missedDeadline(time.Duration(ms)*time.Millisecond) != (ms >= 375) {
			t.Fatal(ms)
		}
	}
}

func TestPetWorkerAndManifest(t *testing.T) {
	files, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	l := newPetSpriteLibrary(files)
	m := l.packs["default"].manifest
	if m.Version != 3 || m.PackWidth != 960 || m.Canvas.Width != 1024 || m.Gaze.Left == "" {
		t.Fatal("v3")
	}
	seq := l.packs["default"].clips["focus_write_loop"].sequence
	if len(seq) != 46 || seq[24] != 22 || seq[45] != 1 {
		t.Fatal(seq)
	}
	l.enableWorkers(true)
	f := l.ClipFrame("default", "focus_write_loop", 46*125*time.Millisecond)
	if !f.Pending || f.FrameIndex != 0 {
		t.Fatal("display thread must not decode")
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.Pending && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		f = l.ClipFrame("default", "focus_write_loop", 0)
	}
	if f.Image.Pixels == nil || !f.Image.Frozen || f.Image.Pixels.Bounds().Dx() != 512 {
		t.Fatal("worker failed")
	}
	l.clearTextures()
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.clipCache.decoded != 0 || l.clipCache.encoded != 0 || len(l.clipCache.items) != 0 {
		t.Fatal("late frame retained")
	}
}

func TestStageOwnerAndCueProgress(t *testing.T) {
	h := newStageStateHub(nil)
	now := time.Unix(3000, 0)
	h.now = func() time.Time { return now }
	yes, no := true, false
	h.presence(nil, &yes, nil, nil)
	var reply host.PlayCue
	h.emit = func(event string, data any) {
		if event != "stage.playCue" {
			t.Fatal(event)
		}
		reply = data.(map[string]any)["cue"].(host.PlayCue)
	}
	c := host.PlayCue{V: 1, ID: "idle_glance", Reason: "idle", Skin: "default", Action: "start", Seq: 1, OwnerEpoch: 1, ElapsedMs: 250, IssuedAtMs: 99999999, Seed: 15}
	h.ApplyPatch(host.StageStatePayload{Cue: &c, Clip: "idle_glance"})
	now = now.Add(375 * time.Millisecond)
	h.ApplyPatch(host.StageStatePayload{Cue: &c, Clip: "idle_glance", Pull: true})
	if reply.ElapsedMs != 625 || reply.Seq != 1 || h.Snapshot().Owner != "web" {
		t.Fatal(reply)
	}
	h.ApplyPatch(host.StageStatePayload{OwnerEpoch: 1, History: &host.IdleHistory{Seed: 21, Recent: []string{"idle_hum"}, Until: map[string]int64{"idle_hum": now.Add(time.Minute).UnixMilli()}}, MainVisible: &no})
	if h.Snapshot().Owner != "pet" || h.Snapshot().OwnerEpoch != 2 || h.history.Seed != 21 || h.history.Until["idle_glance"] != now.Add(15*time.Second).UnixMilli() {
		t.Fatal(h.Snapshot(), h.history)
	}
	c.Seq++
	h.ApplyPatch(host.StageStatePayload{Cue: &c, Clip: c.ID})
	if h.Snapshot().Clip != "" {
		t.Fatal("stale owner")
	}
	h.ApplyPatch(host.StageStatePayload{MainVisible: &yes})
	if h.Snapshot().Owner != "web" || h.Snapshot().OwnerEpoch != 3 {
		t.Fatal(h.Snapshot())
	}
	h.ApplyPatch(host.StageStatePayload{Speaking: &yes, Clip: "idle_hair"})
	if h.Snapshot().Clip != "" {
		t.Fatal("speech wins")
	}
}

func TestNativeIdleDay(t *testing.T) {
	files, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	lib := newPetSpriteLibrary(files)
	h := newStageStateHub(nil)
	now := time.Unix(10, 0)
	h.now = func() time.Time { return now }
	h.history.Seed = 12345
	yes, no := true, false
	h.presence(&no, &yes, nil, nil)
	count := 0
	for i := 0; i < 86400; i++ {
		now = now.Add(time.Second)
		h.petIdle(lib, "default", false)
		s := h.Snapshot()
		if s.Clip == "" {
			continue
		}
		for _, prev := range h.history.Recent[max(0, len(h.history.Recent)-2):] {
			if prev == s.Clip {
				t.Fatal(prev)
			}
		}
		if h.history.Until[s.Clip] > now.UnixMilli() {
			t.Fatal("cooldown")
		}
		h.finishPetClip(s.OwnerEpoch, s.ClipSeq, true, 2*time.Minute)
		count++
	}
	if count == 0 {
		t.Fatal("no idle beats")
	}
	h.presence(&yes, nil, nil, nil)
	for i := 0; i < 100; i++ {
		now = now.Add(time.Hour)
		h.petIdle(lib, "default", false)
	}
	if h.Snapshot().Clip != "" {
		t.Fatal("native lost ownership")
	}
}

type fakePackStore struct {
	space   int64
	files   fs.FS
	commits int
}

func (s *fakePackStore) FreeBytes() int64 { return s.space }
func (s *fakePackStore) Stage(petVariantIndex) (fs.FS, func(), error) {
	if s.files == nil {
		return nil, nil, errors.New("offline")
	}
	return s.files, func() {}, nil
}
func (s *fakePackStore) Commit(petVariantIndex) error { s.commits++; return nil }

func TestVerifiedPackAndSelection(t *testing.T) {
	files, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	img, err := fs.ReadFile(files, "sprites/gaze/left.webp")
	if err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{"width": 960, "height": 960, "bytes": len(img), "sha256": digest(img)}
	m, _ := json.Marshal(map[string]any{"version": 3, "skin": "default", "group": "background", "source": "restored", "assetRevision": "r1", "logicalWidth": 1024, "fileCount": 1, "bytes": len(img), "packWidth": 960, "canvas": map[string]int{"width": 1024, "height": 1024}, "files": map[string]any{"a.webp": meta}, "backgrounds": map[string]any{"desk": map[string]string{"noon": "a.webp"}}})
	tier := petTier{Group: "background", Skin: "default", Manifest: "m.json", PackWidth: 960, Bytes: int64(len(img)), SHA256: digest(m), AssetRevision: "r1", Source: "restored"}
	idx := petVariantIndex{Version: 1, LogicalWidth: 1024, Tiers: []petTier{tier}}
	raw, _ := json.Marshal(idx)
	if _, err := parsePetVariants([]byte(strings.Replace(string(raw), "m.json", "../m.json", 1))); err == nil {
		t.Fatal("traversal")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sig := ed25519.Sign(priv, raw)
	s := &fakePackStore{}
	if installPetPack(s, pub, raw, sig, 1024) == nil {
		t.Fatal("storage")
	}
	s.space = 10 << 20
	if installPetPack(s, pub, raw, sig, 1024) == nil {
		t.Fatal("offline")
	}
	s.files = fstest.MapFS{"m.json": {Data: m}, "a.webp": {Data: []byte("bad")}}
	if installPetPack(s, pub, raw, sig, 1024) == nil || s.commits != 0 {
		t.Fatal("bad digest")
	}
	s.files = fstest.MapFS{"m.json": {Data: m}, "a.webp": {Data: img}}
	if installPetPack(s, pub, raw, nil, 1024) == nil || installPetPack(s, pub, raw, sig, 2048) == nil {
		t.Fatal("signature or version")
	}
	if err := installPetPack(s, pub, raw, sig, 1024); err != nil || s.commits != 1 {
		t.Fatal(err)
	}
	lib := newPetSpriteLibrary(files)
	if err := lib.mountVerified(s.files, idx); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"autoLoad", "productionReady"} {
		offline := []byte(`{"` + key + `":false,` + string(raw[1:]))
		if installPetPack(s, pub, offline, ed25519.Sign(priv, offline), 1024) == nil || s.commits != 1 {
			t.Fatal("offline inventory reached active pointer")
		}
	}
	tier.Group = "rig"
	tier.PackWidth = 2048
	idx.Tiers[0] = tier
	var sel petTierSelector
	now := time.Now()
	choose := func(seconds int, playing bool, budget int) petTier {
		return sel.choose(idx, "default", "rig", 1024, 1600, budget, now.Add(time.Duration(seconds)*time.Second), playing, false)
	}
	if choose(0, false, 96<<20).PackWidth != 0 || choose(2, false, 96<<20) != tier || choose(3, true, 32<<20).PackWidth != 0 {
		t.Fatal("hysteresis")
	}
}

func TestBuiltinReleaseVariantsSelectAndResolve(t *testing.T) {
	files, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	lib := newPetSpriteLibrary(files)
	lib.enableWorkers(false)
	now := time.Now()
	lib.ensureBuiltinVariants()
	select {
	case <-lib.builtinDone:
	case <-time.After(5 * time.Second):
		t.Fatal("HD validation stalled")
	}
	lib.selectGroups("default", 1600, now, false, false)
	lib.selectGroups("default", 1600, now.Add(3*time.Second), false, false)
	lib.mu.RLock()
	v := lib.variants
	rig := lib.selected["rig"]
	lib.mu.RUnlock()
	if v == nil || len(v.index.Tiers) != 6 {
		t.Fatalf("builtin variants: %+v", v)
	}
	if rig == nil || rig.tier.Skin != "default" || rig.tier.PackWidth != 2048 ||
		rig.manifest.PackWidth != 2048 || rig.manifest.Version != 3 {
		t.Fatalf("default rig tier: %+v", rig)
	}
	fr := lib.ResolveFrame("default", "normal", false, 0)
	deadline := time.Now().Add(3 * time.Second)
	for (fr.Body.Empty() || fr.Head.Empty() || fr.Mouth.Empty()) && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
		fr = lib.ResolveFrame("default", "normal", false, 0)
	}
	if fr.Body.Empty() || fr.Head.Empty() || fr.Mouth.Empty() {
		t.Fatal("variant frame empty")
	}
	// Switching skin must reset the selector and only use christmas' own tiers.
	lib.selectGroups("christmas", 1600, now.Add(4*time.Second), false, false)
	lib.selectGroups("christmas", 1600, now.Add(7*time.Second), false, false)
	lib.selectGroups("christmas", 1600, now.Add(10*time.Second), false, false)
	lib.mu.RLock()
	rig = lib.selected["rig"]
	lib.mu.RUnlock()
	if rig == nil || rig.tier.Skin != "christmas" || rig.tier.PackWidth != 2048 {
		t.Fatalf("christmas rig tier: %+v", rig)
	}
	// Base 960 remains available even when the HD tier cannot fit the budget.
	lib.selectGroups("default", 200, now.Add(8*time.Second), false, true)
	if lib.variants == nil {
		t.Fatal("variants dropped")
	}
}

func TestBuiltinVariantsFallbackWhenMissing(t *testing.T) {
	lib := newPetSpriteLibrary(fstest.MapFS{})
	lib.selectGroups("default", 1600, time.Now(), false, false)
	if lib.variants != nil {
		t.Fatal("unexpected variants without sprites-hd")
	}
	if err := lib.mountBuiltinVariants(); err == nil {
		t.Fatal("missing pack should fail")
	}
	lib2 := &petSpriteLibrary{}
	lib2.selectGroups("default", 1600, time.Now(), false, false)
	if lib2.variants != nil {
		t.Fatal("nil library mounted variants")
	}
}

func TestPetDecodeQueueRestart(t *testing.T) {
	var q petDecodeQueue
	release, started := make(chan struct{}), make(chan struct{})
	done := make(chan string, 4)
	q.submit(1, "face", func() { close(started); <-release })
	<-started
	q.submit(1, "mouth", func() { done <- "obsolete" })
	q.submit(2, "face", func() { done <- "fresh" })
	q.submit(1, "body", func() { done <- "late" })
	q.submit(2, "body", func() { done <- "last" })
	close(release)
	for _, want := range []string{"fresh", "last"} {
		select {
		case got := <-done:
			if got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("cache restart blocked")
		}
	}
}

func TestPetDeliveryIsolation(t *testing.T) {
	root := os.Getenv("AMADEUS_ART_DELIVERY")
	if root == "" {
		t.Skip("offline artwork not supplied")
	}
	for dir, count := range map[string]int{"test-only": 3, "static": 9} {
		files := os.DirFS(filepath.Join(root, dir))
		raw, err := fs.ReadFile(files, "variants.v1.json")
		if err != nil {
			t.Fatal(err)
		}
		idx, err := parsePetVariants(raw)
		if err != nil || len(idx.Tiers) != count {
			t.Fatalf("bad %s index: %v", dir, err)
		}
		for _, tier := range idx.Tiers {
			data, err := fs.ReadFile(files, tier.Manifest)
			if err != nil || digest(data) != tier.SHA256 {
				t.Fatal(tier.Manifest)
			}
		}
		// Neither a restored inventory nor an isolated draft is a production v3 group.
		lib := &petSpriteLibrary{}
		if lib.mountVerified(files, idx) == nil || lib.variants != nil {
			t.Fatal("unexpected mount", dir)
		}
	}
}

type delayedVariants struct {
	fs.FS
	started, release chan struct{}
}

func (d delayedVariants) Open(name string) (fs.File, error) {
	if name == "sprites-hd/variants.v1.json" {
		close(d.started)
		<-d.release
	}
	return d.FS.Open(name)
}

func TestVariantColdFrameAndLateSkin(t *testing.T) {
	files, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	d := delayedVariants{files, make(chan struct{}), make(chan struct{})}
	l := newPetSpriteLibrary(d)
	now := time.Now()
	returned := make(chan struct{})
	go func() { l.selectGroups("default", 1700, now, false, false); close(returned) }()
	select {
	case <-d.started:
	case <-time.After(time.Second):
		t.Fatal("not scheduled")
	}
	select {
	case <-returned:
	case <-time.After(time.Second):
		close(d.release)
		t.Fatal("first frame blocked")
	}
	l.selectGroups("christmas", 1700, now, false, false)
	if f := l.ResolveFrame("christmas", "normal", false, 0); f.Body.Empty() || f.ExpressionKey != "xmas_normal" {
		t.Fatal("no same skin base")
	}
	if !l.ClipFrame("christmas", "idle_hair", 0).Done {
		t.Fatal("borrowed missing clip")
	}
	close(d.release)
	<-l.builtinDone
	if len(l.selected) != 0 {
		t.Fatal("late verification activated stale tier")
	}
	l.selectGroups("christmas", 1700, now, false, false)
	l.selectGroups("christmas", 1700, now.Add(3*time.Second), false, false)
	if rig := l.selected["rig"]; rig != nil && rig.tier.Skin != "christmas" {
		t.Fatal("wrong skin")
	}
	l.selectGroups("christmas", 300, now.Add(4*time.Second), true, true)
	if l.selected["rig"] != nil {
		t.Fatal("pressure failed to release tier")
	}
}

func TestVariantRejectIdentityAndMedia(t *testing.T) {
	files, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	hd, _ := fs.Sub(files, "sprites-hd")
	raw, _ := fs.ReadFile(hd, "variants.v1.json")
	idx, err := parsePetVariants(raw)
	if err != nil {
		t.Fatal(err)
	}
	tier := idx.Tiers[0]
	for _, key := range []string{"skin", "group", "assetRevision", "sha256", "pose"} {
		t.Run(key, func(t *testing.T) {
			bad := tier
			switch key {
			case "skin":
				bad.Skin = "default"
			case "group":
				bad.Group = "gaze"
			case "assetRevision":
				bad.AssetRevision = "old"
			case "sha256":
				bad.SHA256 = strings.Repeat("0", 64)
			case "pose":
				raw, _ := fs.ReadFile(hd, tier.Manifest)
				var m petSpriteManifest
				_ = json.Unmarshal(raw, &m)
				e := m.Expressions["xmas_normal"]
				e.Poses = map[string]struct{ Files map[string]string }{"bad": {map[string]string{"full": "missing.webp"}}}
				m.Expressions["xmas_normal"] = e
				data, _ := json.Marshal(m)
				bad.SHA256 = digest(data)
				hd = overrideManifest{hd, tier.Manifest, data}
			}
			if _, err := readPetGroup(hd, bad, 1024); err == nil {
				t.Fatal("bad group mounted")
			}
		})
	}
}

type overrideManifest struct {
	fs.FS
	name string
	data []byte
}

func (f overrideManifest) ReadFile(name string) ([]byte, error) {
	if name == f.name {
		return f.data, nil
	}
	return fs.ReadFile(f.FS, name)
}

func TestStageCueCallAndDragPreempt(t *testing.T) {
	for _, kind := range []string{"call", "drag", "power"} {
		h := newStageStateHub(nil)
		h.ApplyPatch(host.StageStatePayload{Clip: "idle_sigh"})
		before := h.Snapshot()
		yes := true
		switch kind {
		case "call":
			h.ApplyPatch(host.StageStatePayload{InCall: &yes})
		case "drag":
			h.presence(nil, nil, &yes, nil)
		case "power":
			h.presence(nil, nil, nil, &yes)
		}
		s := h.Snapshot()
		if s.Clip != "" || s.ClipSeq != before.ClipSeq+1 || s.Cue.Action != "stop" {
			t.Fatal(kind, s)
		}
		h.ApplyPatch(host.StageStatePayload{Cue: &before.Cue, Clip: before.Clip, Pull: true})
		if h.Snapshot().ClipSeq != s.ClipSeq {
			t.Fatal("duplicate start")
		}
	}
}

func TestBaseClipsPackWidthDerivation(t *testing.T) {
	var empty petSpriteManifest
	if got := baseClipsPackWidth(empty); got != 960 {
		t.Fatalf("empty manifest = %d, want 960", got)
	}
	manifestOnly := petSpriteManifest{PackWidth: 1024}
	if got := baseClipsPackWidth(manifestOnly); got != 1024 {
		t.Fatalf("manifest fallback = %d, want 1024", got)
	}
	mixed := petSpriteManifest{
		PackWidth: 960,
		Clips: map[string]petClipSpec{
			"legacy":   {PackWidth: 960},
			"hd_clip":  {PackWidth: 2048},
			"fallback": {},
		},
	}
	if got := baseClipsPackWidth(mixed); got != 2048 {
		t.Fatalf("max clip packWidth = %d, want 2048", got)
	}
}
