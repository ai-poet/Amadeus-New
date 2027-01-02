package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/image/webp"
)

type petPublication struct {
	AutoLoad        *bool `json:"autoLoad,omitempty"`
	ProductionReady *bool `json:"productionReady,omitempty"`
}

func (p petPublication) offline() bool {
	return p.AutoLoad != nil && !*p.AutoLoad || p.ProductionReady != nil && !*p.ProductionReady
}

type petTier struct {
	petPublication
	TestOnly      bool   `json:"testOnly,omitempty"`
	Group         string `json:"group"`
	Skin          string `json:"skin"`
	Manifest      string `json:"manifest"`
	PackWidth     int    `json:"packWidth"`
	Bytes         int64  `json:"bytes"`
	SHA256        string `json:"sha256"`
	AssetRevision string `json:"assetRevision"`
	Source        string `json:"source"`
}
type petVariantIndex struct {
	petPublication
	Sample       bool      `json:"sample,omitempty"`
	TestOnly     bool      `json:"testOnly,omitempty"`
	Version      int       `json:"version"`
	LogicalWidth int       `json:"logicalWidth"`
	Tiers        []petTier `json:"tiers"`
}

func (t petTier) key(rel string) string {
	return fmt.Sprintf("%s/%s/%d/%s/%s", t.Skin, t.Group, t.PackWidth, t.AssetRevision, rel)
}

var assetName = regexp.MustCompile(`^[\w-][\w.-]*$`)
var assetDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func safeAsset(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if !assetName.MatchString(part) {
			return false
		}
	}
	return true
}
func parsePetVariants(data []byte) (petVariantIndex, error) {
	var idx petVariantIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return idx, err
	}
	if idx.Version != 1 || (idx.LogicalWidth != 1024 && idx.LogicalWidth != 2048) || idx.Tiers == nil {
		return idx, errors.New("invalid variant index")
	}
	seen := map[string]bool{}
	for _, t := range idx.Tiers {
		id := fmt.Sprintf("%s/%s/%d", t.Skin, t.Group, t.PackWidth)
		if seen[id] || !slices.Contains([]string{"rig", "gaze", "clips", "background", "transition"}, t.Group) ||
			!slices.Contains([]string{"original", "restored", "redrawn"}, t.Source) ||
			!assetName.MatchString(t.Skin) || !assetName.MatchString(t.AssetRevision) || !safeAsset(t.Manifest) ||
			!strings.HasSuffix(t.Manifest, ".json") || t.PackWidth <= 0 || t.PackWidth > 8192 || t.Bytes <= 0 || !assetDigest.MatchString(t.SHA256) {
			return idx, errors.New("invalid tier " + id)
		}
		seen[id] = true
	}
	return idx, nil
}

type petTierSelector struct {
	current, pending petTier
	since            time.Time
}

func (s *petTierSelector) choose(idx petVariantIndex, skin, group string, base int, pixels float64, budget int, now time.Time, playing, pressure bool) petTier {
	layers := 1
	if group == "rig" || group == "clips" {
		layers = 4
	}
	choices := map[int]petTier{base: {}}
	valid := s.current.PackWidth == 0
	for _, t := range idx.Tiers {
		if idx.offline() || t.offline() || idx.TestOnly || t.TestOnly || t.Group != group || t.Skin != skin || t.PackWidth*t.PackWidth*4*layers > budget {
			continue
		}
		if t == s.current {
			valid = true
		}
		choices[t.PackWidth] = t
	}
	if !valid || pressure {
		*s = petTierSelector{}
		return petTier{}
	}
	cur := s.current.PackWidth
	if cur == 0 {
		cur = base
	}
	widths := make([]int, 0, len(choices))
	for width := range choices {
		widths = append(widths, width)
	}
	slices.Sort(widths)
	w := widths[0]
	for _, width := range widths {
		if width >= 2048 && (pixels <= 1024 || (cur < 2048 && pixels <= 1280)) {
			break
		}
		w = width
		threshold := float64(w)
		if w >= cur {
			threshold *= 1.2
		}
		if pixels <= threshold {
			break
		}
	}
	if w < cur && pixels > float64(w)*.8 {
		w = cur
	}
	next := choices[w]
	if playing || next == s.current {
		s.since = time.Time{}
	} else if s.since.IsZero() || s.pending != next {
		s.pending, s.since = next, now
	} else if now.Sub(s.since) >= 2*time.Second {
		s.current = next
		s.since = time.Time{}
	}
	return s.current
}

// The host adapter owns a private, symlink-free staging directory. Commit
// atomically replaces only the active pointer. No adapter is enabled in alpha6.
type petPackStore interface {
	FreeBytes() int64
	Stage(index petVariantIndex) (fs.FS, func(), error)
	Commit(index petVariantIndex) error
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func installPetPack(store petPackStore, key ed25519.PublicKey, raw, signature []byte, logicalWidth int) error {
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, raw, signature) {
		return errors.New("untrusted index")
	}
	idx, err := parsePetVariants(raw)
	if err != nil || idx.LogicalWidth != logicalWidth || len(idx.Tiers) == 0 {
		return errors.New("incompatible pack")
	}
	var total int64
	for _, t := range idx.Tiers {
		if idx.offline() || t.offline() || idx.TestOnly || t.TestOnly || !slices.Contains([]string{"default", "christmas"}, t.Skin) || t.Bytes > 150<<20-total {
			return errors.New("oversize")
		}
		total += t.Bytes
	}
	if idx.Sample && total > 25<<20 {
		return errors.New("oversize sample")
	}
	if store == nil || store.FreeBytes() < total*2+1<<20 {
		return errors.New("insufficient storage")
	}
	files, cleanup, err := store.Stage(idx)
	if err != nil {
		return err
	}
	defer cleanup()
	for _, t := range idx.Tiers {
		if _, err := readPetGroup(files, t, logicalWidth); err != nil {
			return err
		}
	}
	return store.Commit(idx)
}

func readPetGroup(files fs.FS, t petTier, logical int) (petSpriteManifest, error) {
	var m petSpriteManifest
	data, err := fs.ReadFile(files, t.Manifest)
	if err != nil || digest(data) != t.SHA256 || json.Unmarshal(data, &m) != nil || m.Version != 3 || m.offline() || m.TestOnly || (m.Skin != "" && m.Skin != t.Skin) ||
		m.Canvas.Width != logical || m.Canvas.Height != logical || m.PackWidth != t.PackWidth || len(m.Files) == 0 {
		return m, errors.New("incompatible group")
	}
	if m.Group != t.Group || m.AssetRevision != t.AssetRevision || m.Skin != t.Skin ||
		m.Source != t.Source || m.LogicalWidth != logical || m.FileCount != len(m.Files) || m.Bytes != t.Bytes {
		return m, errors.New("group identity mismatch")
	}
	var total int64
	for name, f := range m.Files {
		if !safeAsset(name) || (!strings.HasSuffix(name, ".webp") && !strings.HasSuffix(name, ".webm")) || f.Width < 1 || f.Height < 1 {
			return m, errors.New("invalid media")
		}
		if t.Group != "background" && t.Group != "transition" && (f.Width != t.PackWidth || f.Height != t.PackWidth) {
			return m, errors.New("mixed resolution")
		}
		data, err := fs.ReadFile(files, path.Join(path.Dir(t.Manifest), name))
		if err != nil || int64(len(data)) != f.Bytes || digest(data) != f.SHA256 {
			return m, errors.New("media digest mismatch")
		}
		if strings.HasSuffix(name, ".webp") {
			cfg, err := webp.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Width != f.Width || cfg.Height != f.Height {
				return m, errors.New("media dimensions mismatch")
			}
		} else if t.Group != "transition" {
			return m, errors.New("invalid media type")
		}
		total += f.Bytes
	}
	if total != t.Bytes {
		return m, errors.New("size mismatch")
	}
	if t.Group == "rig" {
		if len(m.Expressions) == 0 {
			return m, errors.New("missing rig")
		}
		for name, e := range m.Expressions {
			layers := []string{e.Rig.Body, e.Rig.HeadOpen, e.Rig.HeadClosed, e.Rig.MouthClosed, e.Rig.MouthOpen, e.Rig.MouthSmall}
			if e.Underlay != "" {
				layers = append(layers, e.Underlay)
			}
			if strings.HasPrefix(name, "xmas_") != (t.Skin == "christmas") {
				return m, errors.New("wrong skin")
			}
			for _, pose := range e.Poses {
				if pose.Files["full"] == "" {
					return m, errors.New("missing pose")
				}
				for _, file := range pose.Files {
					if file != "" {
						layers = append(layers, file)
					}
				}
			}
			for _, f := range layers {
				if !assetName.MatchString(name) || !assetName.MatchString(f) || m.Files[path.Join("sprites", name, f)].Bytes <= 0 {
					return m, errors.New("missing rig layer")
				}
			}
		}
	}
	if t.Group == "gaze" {
		for _, f := range []string{m.Gaze.Left, m.Gaze.Center, m.Gaze.Right, m.Gaze.Up, m.Gaze.Down} {
			if m.Files[f].Bytes <= 0 {
				return m, errors.New("missing gaze")
			}
		}
	}
	if t.Group == "background" {
		for _, times := range m.Backgrounds {
			for _, file := range times {
				if m.Files[file].Bytes <= 0 {
					return m, errors.New("missing background")
				}
			}
		}
	}
	if t.Group == "clips" {
		if len(m.Clips) == 0 {
			return m, errors.New("missing clips")
		}
		for id, c := range m.Clips {
			if c.Skin != "" && c.Skin != t.Skin || c.PackWidth != t.PackWidth || len(c.Frames) < 8 || c.FPS <= 0 {
				return m, errors.New("invalid clip")
			}
			var size int64
			seen := make(map[string]bool)
			for _, frame := range c.Frames {
				if seen[frame] {
					return m, errors.New("duplicate frame")
				}
				seen[frame] = true
				size += m.Files[frame].Bytes
				if _, ok := m.Files[frame]; !ok {
					return m, errors.New("missing frame")
				}
			}
			if size > 6<<20 || t.PackWidth != 2048 && size > 1536<<10 {
				return m, errors.New("clip over budget")
			}
			m.Clips[id], _ = normalizePetClipSpec(c)
		}
	}
	if t.Group == "gaze" && m.Gaze.PackWidth != t.PackWidth {
		return m, errors.New("invalid gaze")
	}
	return m, nil
}

// A verified external FS is never merged into the embedded base. Groups are
// immutable and selected at frame boundaries. The installer is optional.
type petGroup struct {
	tier     petTier
	manifest petSpriteManifest
	media    fs.FS
}
type petVariants struct {
	index     petVariantIndex
	groups    map[petTier]*petGroup
	selectors map[string]*petTierSelector
}

func (l *petSpriteLibrary) mountVerified(files fs.FS, idx petVariantIndex) error {
	return l.mountGroups(files, idx, false)
}

// The immutable index can be shared across skins. Only selectGroups may
// activate a tier, against the skin and viewport current at that frame.
func (l *petSpriteLibrary) mountGroups(files fs.FS, idx petVariantIndex, builtin bool) error {
	if idx.Version != 1 || idx.LogicalWidth != 1024 || idx.offline() || idx.TestOnly {
		return errors.New("invalid variants")
	}
	v := &petVariants{index: idx, groups: map[petTier]*petGroup{}, selectors: map[string]*petTierSelector{}}
	v.index.Tiers = nil
	for _, t := range idx.Tiers {
		if t.offline() || t.TestOnly || !slices.Contains([]string{"default", "christmas"}, t.Skin) {
			return errors.New("offline artwork")
		}
		if builtin {
			base := l.packs[t.Skin]
			if (t.Group != "rig" && t.Group != "gaze" && t.Group != "clips") || base == nil || base.manifest.AssetRevision != t.AssetRevision || t.Manifest != t.key(t.Group+".json") {
				continue
			}
		}
		m, err := readPetGroup(files, t, idx.LogicalWidth)
		if err != nil {
			if builtin {
				continue
			}
			return err
		}
		media, err := fs.Sub(files, path.Dir(t.Manifest))
		if err != nil {
			return err
		}
		v.groups[t] = &petGroup{t, m, media}
		v.index.Tiers = append(v.index.Tiers, t)
		v.selectors[t.Group] = &petTierSelector{}
	}
	if len(v.groups) == 0 {
		return errors.New("no compatible tiers")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if builtin && l.variants != nil {
		return nil
	}
	l.variants = v
	l.selected = map[string]*petGroup{}
	l.revision++
	return nil
}

const builtinVariantDir = "sprites-hd"

func (l *petSpriteLibrary) ensureBuiltinVariants() {
	if l == nil {
		return
	}
	l.mu.RLock()
	if l.builtinTried || l.variants != nil || l.webFS == nil {
		l.mu.RUnlock()
		return
	}
	l.mu.RUnlock()
	l.mu.Lock()
	if l.builtinTried || l.variants != nil || l.webFS == nil {
		l.mu.Unlock()
		return
	}
	l.builtinTried = true
	done := make(chan struct{})
	l.builtinDone = done
	l.mu.Unlock()
	go func() { defer close(done); _ = l.mountBuiltinVariants() }()
}

// mountBuiltinVariants loads the embedded desktop HD pack lazily. Missing or
// corrupt tiers are skipped so every device falls back to the embedded 960 base.
func (l *petSpriteLibrary) mountBuiltinVariants() error {
	if l == nil || l.webFS == nil {
		return errors.New("no web fs")
	}
	raw, err := fs.ReadFile(l.webFS, path.Join(builtinVariantDir, "variants.v1.json"))
	if err != nil {
		return err
	}
	idx, err := parsePetVariants(raw)
	if err != nil || idx.offline() || idx.TestOnly || idx.LogicalWidth != 1024 {
		return errors.New("invalid builtin variants")
	}
	sub, err := fs.Sub(l.webFS, builtinVariantDir)
	if err != nil {
		return err
	}
	return l.mountGroups(sub, idx, true)
}

func baseClipsPackWidth(m petSpriteManifest) int {
	width := 0
	for _, clips := range []map[string]petClipSpec{m.Clips, m.Transitions} {
		for _, c := range clips {
			w := c.PackWidth
			if w <= 0 {
				w = m.PackWidth
			}
			if w > width {
				width = w
			}
		}
	}
	if width <= 0 {
		width = m.PackWidth
	}
	if width <= 0 {
		width = 960
	}
	return width
}

func (l *petSpriteLibrary) selectGroups(skin string, pixels float64, now time.Time, playing, pressure bool) {
	l.ensureBuiltinVariants()
	l.mu.Lock()
	defer l.mu.Unlock()
	v := l.variants
	if l.selectedSkin == "" {
		l.selectedSkin = skin
	} else if skin != l.selectedSkin {
		l.selectedSkin = skin
		l.cache.reset()
		l.clipCache.reset()
		clear(l.selected)
		l.revision++
		if v != nil {
			for _, sel := range v.selectors {
				*sel = petTierSelector{}
			}
		}
	}
	if v == nil {
		return
	}
	base := l.packs[skin]
	if base == nil || base.manifest.Canvas.Width != v.index.LogicalWidth {
		clear(l.selected)
		return
	}
	for _, group := range []string{"rig", "clips", "gaze"} {
		selector := v.selectors[group]
		if selector == nil {
			continue
		}
		width, budget := base.manifest.PackWidth, l.cache.limit
		if group == "clips" {
			width, budget = baseClipsPackWidth(base.manifest), l.clipCache.limit
		}
		if group == "gaze" {
			width = base.manifest.Gaze.PackWidth
		}
		if group != "clips" && l.target >= 1024 {
			budget = (192 << 20) - l.clipCache.limit
			other, layers, w := "gaze", 1, base.manifest.Gaze.PackWidth
			if group == "gaze" {
				other, layers, w = "rig", 4, base.manifest.PackWidth
			}
			if g := l.selected[other]; g != nil {
				w = g.tier.PackWidth
			}
			budget -= 4 * w * w * layers
		}
		if l.target > 0 && l.target < 1024 {
			budget = min(budget, (16<<20)-1)
		}
		next := v.groups[selector.choose(v.index, skin, group, width, pixels, budget, now, playing, pressure)]
		if l.selected[group] != next {
			l.selected[group] = next
			l.revision++
		}
	}
}
