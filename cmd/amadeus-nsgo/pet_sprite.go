package main

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

type petSpriteManifest struct {
	EmotionMap  map[string]json.RawMessage   `json:"emotionMap"`
	Expressions map[string]petExpressionSpec `json:"expressions"`
	Backgrounds map[string]map[string]string `json:"backgrounds"`
	Clips       map[string]petClipSpec       `json:"clips"`
	Transitions map[string]petClipSpec       `json:"transitions"`
	Content     petSpriteContent             `json:"content"`
	Fallback    struct {
		Expression string `json:"expression"`
	} `json:"fallback"`
}

// petSpriteContent mirrors the manifest's content bounding box. The artwork
// canvas is square (1024x1024) with transparent margins around the character;
// mobile overlay windows use these ratios to fit the visible character (not
// the transparent canvas) proportionally and centered inside the window.
type petSpriteContent struct {
	WidthRatio   float64 `json:"widthRatio"`
	HeightRatio  float64 `json:"heightRatio"`
	CenterXRatio float64 `json:"centerXRatio"`
	TopYRatio    float64 `json:"topYRatio"`
	BottomYRatio float64 `json:"bottomYRatio"`
}

func (c petSpriteContent) normalized() petSpriteContent {
	if c.WidthRatio <= 0 {
		c.WidthRatio = 0.577
	}
	if c.HeightRatio <= 0 {
		c.HeightRatio = 0.956
	}
	if c.CenterXRatio <= 0 {
		c.CenterXRatio = 0.501
	}
	if c.TopYRatio <= 0 {
		c.TopYRatio = 0.013
	}
	if c.BottomYRatio <= 0 {
		c.BottomYRatio = 0.969
	}
	if c.BottomYRatio <= c.TopYRatio {
		c.BottomYRatio = c.TopYRatio + 0.956
	}
	return c
}

type petClipEndpoint struct {
	Expression string `json:"expression"`
	Pose       string `json:"pose"`
}

type petClipSpec struct {
	Kind       string          `json:"kind"`
	Frames     []string        `json:"frames"`
	FPS        float64         `json:"fps"`
	Loop       bool            `json:"loop"`
	PingPong   bool            `json:"pingpong"`
	PackWidth  int             `json:"packWidth"`
	From       petClipEndpoint `json:"from"`
	To         petClipEndpoint `json:"to"`
	Suppress   []string        `json:"suppress"`
	EnterFade  int             `json:"enterFadeMs"`
	ExitFade   int             `json:"exitFadeMs"`
	CooldownMs int             `json:"cooldownMs"`
}

// petClipFrame holds one sampled full-frame WebP image for a pre-rendered clip.
type petClipFrame struct {
	Image          core.ImageSource
	ClipID         string
	FrameIndex     int
	Total          int
	Done           bool
	Loop           bool
	ToExpr         string
	SuppressMouth  bool
	SuppressBlink  bool
	SuppressBreath bool
}

type petExpressionSpec struct {
	SupportsBlink bool                      `json:"supportsBlink"`
	Underlay      string                    `json:"underlay"`
	MouthOffsets  map[string]petMouthOffset `json:"mouthOffsets"`
	Rig           struct {
		Body        string `json:"body"`
		HeadOpen    string `json:"headOpen"`
		HeadClosed  string `json:"headClosed"`
		MouthClosed string `json:"mouthClosed"`
		MouthSmall  string `json:"mouthSmall"`
		MouthOpen   string `json:"mouthOpen"`
	} `json:"rig"`
}

type petMouthOffset struct {
	X float32 `json:"x"`
	Y float32 `json:"y"`
}

type petSkinPack struct {
	baseDir     string // "sprites" or "sprites/christmas"
	manifest    petSpriteManifest
	emotionExpr map[string]string
	clips       map[string]petClipSpec
}

// petSpriteFrame holds the zero-copy ImageSource layers for one frame of the pet.
type petSpriteFrame struct {
	Underlay      core.ImageSource
	Body          core.ImageSource
	Head          core.ImageSource
	Mouth         core.ImageSource
	MouthOffsetX  float32
	MouthOffsetY  float32
	SupportsBlink bool
	ExpressionKey string
}

// petSpriteLibrary loads and caches WebP sprite layers directly from the
// embedded web/dist filesystem (zero extra binary size).
type petSpriteLibrary struct {
	webFS fs.FS

	mu           sync.RWMutex
	packs        map[string]*petSkinPack
	cache        map[string]core.ImageSource
	clipCacheKey string
	clipCache    map[string]core.ImageSource
}

func newPetSpriteLibrary(webFS fs.FS) *petSpriteLibrary {
	lib := &petSpriteLibrary{
		webFS:     webFS,
		packs:     make(map[string]*petSkinPack),
		cache:     make(map[string]core.ImageSource),
		clipCache: make(map[string]core.ImageSource),
	}
	if webFS != nil {
		lib.loadPack("default", "sprites")
		lib.loadPack("christmas", "sprites/christmas")
	}
	return lib
}

func normalizePetClipSpec(raw petClipSpec) (petClipSpec, bool) {
	frames := make([]string, 0, len(raw.Frames))
	for _, f := range raw.Frames {
		if trimmed := strings.TrimSpace(f); trimmed != "" {
			frames = append(frames, trimmed)
		}
	}
	if len(frames) == 0 {
		return petClipSpec{}, false
	}
	out := raw
	out.Frames = frames
	if out.FPS <= 0 {
		out.FPS = 12
	}
	if out.Kind == "" {
		out.Kind = "frames"
	}
	return out, true
}

func (l *petSpriteLibrary) loadPack(skin, baseDir string) {
	raw, err := fs.ReadFile(l.webFS, path.Join(baseDir, "manifest.json"))
	if err != nil {
		return
	}
	var m petSpriteManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return
	}
	em := make(map[string]string, len(m.EmotionMap))
	for k, v := range m.EmotionMap {
		var list []string
		if json.Unmarshal(v, &list) == nil && len(list) > 0 {
			em[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(list[0])
			continue
		}
		var single string
		if json.Unmarshal(v, &single) == nil && strings.TrimSpace(single) != "" {
			em[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(single)
		}
	}
	clips := make(map[string]petClipSpec)
	for rawID, spec := range m.Transitions {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if norm, ok := normalizePetClipSpec(spec); ok {
			clips[id] = norm
		}
	}
	for rawID, spec := range m.Clips {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if norm, ok := normalizePetClipSpec(spec); ok {
			clips[id] = norm
		}
	}
	l.mu.Lock()
	l.packs[skin] = &petSkinPack{
		baseDir:     baseDir,
		manifest:    m,
		emotionExpr: em,
		clips:       clips,
	}
	l.mu.Unlock()
}

func (l *petSpriteLibrary) imageFor(relPath string) core.ImageSource {
	if relPath == "" || l.webFS == nil {
		return core.ImageSource{}
	}
	l.mu.RLock()
	if src, ok := l.cache[relPath]; ok {
		l.mu.RUnlock()
		return src
	}
	l.mu.RUnlock()

	data, err := fs.ReadFile(l.webFS, relPath)
	if err != nil || len(data) == 0 {
		return core.ImageSource{}
	}
	src := core.ImageSource{Data: data}
	l.mu.Lock()
	l.cache[relPath] = src
	l.mu.Unlock()
	return src
}

// BackgroundFor resolves the stage background image for (skin, place, timeOfDay),
// matching StageEngine.setScene: try the skin pack's manifest.backgrounds first,
// then fall back to the default pack, and finally default to desk/noon when
// place or timeOfDay is empty or unknown.
func (l *petSpriteLibrary) BackgroundFor(skin, place, timeOfDay string) core.ImageSource {
	if l == nil {
		return core.ImageSource{}
	}
	skin = strings.ToLower(strings.TrimSpace(skin))
	if skin != "christmas" {
		skin = "default"
	}
	place = strings.ToLower(strings.TrimSpace(place))
	if place == "" {
		place = "desk"
	}
	timeOfDay = strings.ToLower(strings.TrimSpace(timeOfDay))
	if timeOfDay == "" {
		timeOfDay = "noon"
	}

	l.mu.RLock()
	primary := l.packs[skin]
	fallback := l.packs["default"]
	l.mu.RUnlock()

	lookup := func(pack *petSkinPack, p, t string) core.ImageSource {
		if pack == nil {
			return core.ImageSource{}
		}
		rel := strings.TrimSpace(pack.manifest.Backgrounds[p][t])
		if rel == "" {
			return core.ImageSource{}
		}
		return l.imageFor(path.Join(pack.baseDir, rel))
	}

	if src := lookup(primary, place, timeOfDay); !src.Empty() {
		return src
	}
	if fallback != primary {
		if src := lookup(fallback, place, timeOfDay); !src.Empty() {
			return src
		}
	}
	if place != "desk" || timeOfDay != "noon" {
		if src := lookup(fallback, "desk", "noon"); !src.Empty() {
			return src
		}
	}
	return core.ImageSource{}
}

// ContentForSkin returns the normalized content bounding box of the skin's
// sprite canvas, falling back to the default pack and built-in ratios.
func (l *petSpriteLibrary) ContentForSkin(skin string) petSpriteContent {
	if l == nil {
		return petSpriteContent{}.normalized()
	}
	skin = strings.ToLower(strings.TrimSpace(skin))
	if skin != "christmas" {
		skin = "default"
	}
	l.mu.RLock()
	primary := l.packs[skin]
	fallback := l.packs["default"]
	l.mu.RUnlock()
	if primary != nil {
		return primary.manifest.Content.normalized()
	}
	if fallback != nil {
		return fallback.manifest.Content.normalized()
	}
	return petSpriteContent{}.normalized()
}

// ResolveFrame maps (skin, emotion/expression, blinking, mouthLevel) to cached
// WebP ImageSource layers ready for NSGo core.Image rendering.
func (l *petSpriteLibrary) ResolveFrame(skin, emotionOrExpr string, blinking bool, mouthLevel float32) petSpriteFrame {
	if l == nil {
		return petSpriteFrame{}
	}
	skin = strings.ToLower(strings.TrimSpace(skin))
	if skin != "christmas" {
		skin = "default"
	}

	l.mu.RLock()
	pack := l.packs[skin]
	if pack == nil {
		pack = l.packs["default"]
	}
	l.mu.RUnlock()
	if pack == nil {
		return petSpriteFrame{}
	}

	key := strings.ToLower(strings.TrimSpace(emotionOrExpr))
	if key == "shy" {
		// "shy" is a motion key (expression "blush"/"xmas_blush") rather than an
		// emotionMap entry; map it to "embarrassed" so it never falls back to eyes_closed.
		key = "embarrassed"
	}
	exprKey := ""

	// Prefer friendly open-eyed neutral expression for idle desktop pet.
	if key == "" || key == "neutral" || key == "normal" {
		if skin == "christmas" {
			if _, ok := pack.manifest.Expressions["xmas_normal"]; ok {
				exprKey = "xmas_normal"
			}
		} else if _, ok := pack.manifest.Expressions["normal"]; ok {
			exprKey = "normal"
		}
	}
	if exprKey == "" {
		if mapped, ok := pack.emotionExpr[key]; ok {
			if _, exists := pack.manifest.Expressions[mapped]; exists {
				exprKey = mapped
			}
		}
	}
	if exprKey == "" {
		if _, exists := pack.manifest.Expressions[key]; exists {
			exprKey = key
		} else if skin == "christmas" {
			if _, exists := pack.manifest.Expressions["xmas_"+key]; exists {
				exprKey = "xmas_" + key
			}
		}
	}
	if exprKey == "" {
		exprKey = pack.manifest.Fallback.Expression
		if _, exists := pack.manifest.Expressions[exprKey]; !exists {
			for k := range pack.manifest.Expressions {
				exprKey = k
				break
			}
		}
	}

	spec, ok := pack.manifest.Expressions[exprKey]
	if !ok {
		return petSpriteFrame{}
	}

	exprDir := path.Join(pack.baseDir, "sprites", exprKey)
	loadLayer := func(file string) core.ImageSource {
		if strings.TrimSpace(file) == "" {
			return core.ImageSource{}
		}
		return l.imageFor(path.Join(exprDir, file))
	}

	headFile := spec.Rig.HeadOpen
	if blinking && spec.SupportsBlink && spec.Rig.HeadClosed != "" {
		headFile = spec.Rig.HeadClosed
	}

	mouthFile := spec.Rig.MouthClosed
	var offX, offY float32
	switch {
	case mouthLevel >= 0.42:
		if spec.Rig.MouthOpen != "" {
			mouthFile = spec.Rig.MouthOpen
		}
		if o, ok := spec.MouthOffsets["open"]; ok {
			offX, offY = o.X, o.Y
		}
	case mouthLevel >= 0.12:
		if spec.Rig.MouthSmall != "" {
			mouthFile = spec.Rig.MouthSmall
		}
		if o, ok := spec.MouthOffsets["small"]; ok {
			offX, offY = o.X, o.Y
		}
	}

	return petSpriteFrame{
		Underlay:      loadLayer(spec.Underlay),
		Body:          loadLayer(spec.Rig.Body),
		Head:          loadLayer(headFile),
		Mouth:         loadLayer(mouthFile),
		MouthOffsetX:  offX,
		MouthOffsetY:  offY,
		SupportsBlink: spec.SupportsBlink,
		ExpressionKey: exprKey,
	}
}

// ClearClipCache releases cached frames for the previously played clip so
// clip memory stays bounded to a single active clip.
func (l *petSpriteLibrary) ClearClipCache() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.clipCacheKey = ""
	clear(l.clipCache)
	l.mu.Unlock()
}

func (l *petSpriteLibrary) clipImageFor(cacheKey, relPath string) core.ImageSource {
	if relPath == "" || l.webFS == nil {
		return core.ImageSource{}
	}
	l.mu.RLock()
	if l.clipCacheKey == cacheKey {
		if src, ok := l.clipCache[relPath]; ok {
			l.mu.RUnlock()
			return src
		}
	}
	l.mu.RUnlock()

	data, err := fs.ReadFile(l.webFS, relPath)
	if err != nil || len(data) == 0 {
		return core.ImageSource{}
	}
	src := core.ImageSource{Data: data}
	l.mu.Lock()
	if l.clipCacheKey != cacheKey {
		l.clipCacheKey = cacheKey
		l.clipCache = make(map[string]core.ImageSource)
	}
	l.clipCache[relPath] = src
	l.mu.Unlock()
	return src
}

// ClipFrame resolves the WebP frame for (skin, clipID) at elapsed playback time t
// from the skin pack's manifest.clips (or legacy manifest.transitions) and webFS.
// It never falls back across skins so outfit frames stay visually consistent.
func (l *petSpriteLibrary) ClipFrame(skin, clipID string, elapsed time.Duration) petClipFrame {
	if l == nil {
		return petClipFrame{Done: true}
	}
	clipID = strings.TrimSpace(clipID)
	if clipID == "" {
		return petClipFrame{Done: true}
	}
	skin = strings.ToLower(strings.TrimSpace(skin))
	if skin != "christmas" {
		skin = "default"
	}

	l.mu.RLock()
	pack := l.packs[skin]
	l.mu.RUnlock()
	if pack == nil {
		return petClipFrame{Done: true}
	}

	spec, ok := pack.clips[clipID]
	if !ok || len(spec.Frames) == 0 {
		return petClipFrame{Done: true}
	}

	n := len(spec.Frames)
	seq := make([]int, 0, n*2)
	for i := 0; i < n; i++ {
		seq = append(seq, i)
	}
	if spec.Loop && spec.PingPong && n > 2 {
		for i := n - 2; i >= 1; i-- {
			seq = append(seq, i)
		}
	}

	fps := spec.FPS
	if fps <= 0 {
		fps = 12
	}
	if elapsed < 0 {
		elapsed = 0
	}
	step := int(elapsed.Seconds() * fps)
	toExpr := strings.TrimSpace(spec.To.Expression)

	if !spec.Loop && step >= len(seq) {
		return petClipFrame{
			ClipID: clipID,
			Total:  len(seq),
			Done:   true,
			Loop:   false,
			ToExpr: toExpr,
		}
	}

	seqPos := step
	if spec.Loop {
		seqPos = step % len(seq)
	}
	frameIdx := seq[seqPos]
	relPath := path.Join(pack.baseDir, strings.TrimLeft(spec.Frames[frameIdx], "/"))
	img := l.clipImageFor(skin+":"+clipID, relPath)
	if img.Empty() {
		return petClipFrame{
			ClipID: clipID,
			Total:  len(seq),
			Done:   true,
			Loop:   spec.Loop,
			ToExpr: toExpr,
		}
	}

	supMouth, supBlink, supBreath := true, true, true
	if spec.Suppress != nil {
		supMouth, supBlink, supBreath = false, false, false
		for _, s := range spec.Suppress {
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "mouth":
				supMouth = true
			case "blink":
				supBlink = true
			case "breath":
				supBreath = true
			}
		}
	}

	return petClipFrame{
		Image:          img,
		ClipID:         clipID,
		FrameIndex:     frameIdx,
		Total:          len(seq),
		Done:           false,
		Loop:           spec.Loop,
		ToExpr:         toExpr,
		SuppressMouth:  supMouth,
		SuppressBlink:  supBlink,
		SuppressBreath: supBreath,
	}
}
