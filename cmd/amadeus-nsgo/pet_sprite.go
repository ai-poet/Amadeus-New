//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

type petSpriteManifest struct {
	EmotionMap  map[string]json.RawMessage   `json:"emotionMap"`
	Expressions map[string]petExpressionSpec `json:"expressions"`
	Backgrounds map[string]map[string]string `json:"backgrounds"`
	Fallback    struct {
		Expression string `json:"expression"`
	} `json:"fallback"`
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

	mu    sync.RWMutex
	packs map[string]*petSkinPack
	cache map[string]core.ImageSource
}

func newPetSpriteLibrary(webFS fs.FS) *petSpriteLibrary {
	lib := &petSpriteLibrary{
		webFS: webFS,
		packs: make(map[string]*petSkinPack),
		cache: make(map[string]core.ImageSource),
	}
	if webFS != nil {
		lib.loadPack("default", "sprites")
		lib.loadPack("christmas", "sprites/christmas")
	}
	return lib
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
	l.mu.Lock()
	l.packs[skin] = &petSkinPack{
		baseDir:     baseDir,
		manifest:    m,
		emotionExpr: em,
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
