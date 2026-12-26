package stage

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

const (
	SpritesBaseAsset          = "asset:sprites"
	ChristmasSpritesBaseAsset = "asset:sprites/christmas"
)

// SpritesBase returns the NSGo asset base URI for the requested skin.
func SpritesBase(skin SkinID) string {
	if skin == SkinChristmas {
		return ChristmasSpritesBaseAsset
	}
	return SpritesBaseAsset
}

// LegacyContent is the fallback calibration measured when an older manifest
// omits the content field (exact match to manifest.ts).
var LegacyContent = StageContent{
	WidthRatio:        0.637,
	HeightRatio:       0.993,
	CenterXRatio:      0.492,
	TopYRatio:         0.007,
	BottomYRatio:      1,
	MouthYRatio:       0.466,
	MouthOpenRatioMax: 0.196,
	HeightSpread:      0.098,
	HeadWidthSpread:   0.184,
	TopYSpread:        0.088,
	CenterXSpread:     0.038,
}

// ToExpressionList normalizes either a single string or a slice of strings into
// a trimmed non-empty []string. Mirrors toExpressionList in manifest.ts.
func ToExpressionList(v any) []string {
	switch x := v.(type) {
	case string:
		t := strings.TrimSpace(x)
		if t == "" {
			return nil
		}
		return []string{t}
	case []string:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if t := strings.TrimSpace(item); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					out = append(out, t)
				}
			}
		}
		return out
	default:
		return nil
	}
}

type rawManifest struct {
	Version     int                          `json:"version"`
	Canvas      *CanvasSize                  `json:"canvas"`
	PackWidth   float64                      `json:"packWidth"`
	LayerOrder  []string                     `json:"layerOrder"`
	Fallback    *FallbackSpec                `json:"fallback"`
	EmotionMap  map[string]any               `json:"emotionMap"`
	MotionMap   map[string]MotionSpec        `json:"motionMap"`
	Expressions map[string]ExpressionEntry   `json:"expressions"`
	Backgrounds map[string]map[string]string `json:"backgrounds"`
	Content     *StageContent                `json:"content"`
}

// ParseSpriteManifest parses and normalizes a manifest.json payload.
func ParseSpriteManifest(data []byte, baseURL string) (*SpriteManifest, error) {
	var raw rawManifest
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("stage: parse manifest: %w", err)
	}
	return normalizeRawManifest(&raw, baseURL), nil
}

func normalizeRawManifest(raw *rawManifest, baseURL string) *SpriteManifest {
	m := &SpriteManifest{
		Version:     raw.Version,
		PackWidth:   raw.PackWidth,
		LayerOrder:  raw.LayerOrder,
		EmotionMap:  make(map[Emotion][]string, len(raw.EmotionMap)),
		MotionMap:   raw.MotionMap,
		Expressions: raw.Expressions,
		Backgrounds: raw.Backgrounds,
		BaseURL:     strings.TrimRight(baseURL, "/"),
	}
	if m.Version == 0 {
		m.Version = 2
	}
	if raw.Canvas != nil && raw.Canvas.Width > 0 && raw.Canvas.Height > 0 {
		m.Canvas = *raw.Canvas
	} else {
		m.Canvas = CanvasSize{Width: 1024, Height: 1024}
	}
	if m.PackWidth <= 0 {
		m.PackWidth = 768
	}
	if len(m.LayerOrder) == 0 {
		m.LayerOrder = []string{"underlay", "body", "head", "mouth"}
	}
	if raw.Fallback != nil && raw.Fallback.Expression != "" {
		m.Fallback = *raw.Fallback
	} else {
		m.Fallback = FallbackSpec{Expression: "eyes_closed", Eye: EyeOpen, Mouth: MouthClosed}
	}
	for emo, val := range raw.EmotionMap {
		m.EmotionMap[Emotion(emo)] = ToExpressionList(val)
	}
	if m.MotionMap == nil {
		m.MotionMap = map[string]MotionSpec{}
	}
	if m.Expressions == nil {
		m.Expressions = map[string]ExpressionEntry{}
	}
	if m.Backgrounds == nil {
		m.Backgrounds = map[string]map[string]string{}
	}
	if raw.Content != nil {
		m.Content = *raw.Content
	} else {
		m.Content = LegacyContent
	}
	return m
}

// LoadManifestFromFS loads a skin manifest from an fs.FS rooted at sprites/.
// When skin is christmas and its manifest is missing/corrupt, falls back to default.
func LoadManifestFromFS(fsys fs.FS, skin SkinID, baseRoot string) (*SpriteManifest, error) {
	baseRoot = strings.TrimRight(baseRoot, "/")
	if skin == SkinChristmas {
		if data, err := fs.ReadFile(fsys, "christmas/manifest.json"); err == nil {
			if m, err := ParseSpriteManifest(data, path.Join(baseRoot, "christmas")); err == nil {
				return m, nil
			}
		}
		return LoadManifestFromFS(fsys, SkinDefault, baseRoot)
	}
	data, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("stage: read default manifest: %w", err)
	}
	return ParseSpriteManifest(data, baseRoot)
}
