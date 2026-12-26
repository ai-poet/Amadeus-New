package stage

import "math"

// LayerTransform captures a 2D affine node transform in logical/texture space.
type LayerTransform struct {
	PivotX   float64
	PivotY   float64
	X        float64
	Y        float64
	ScaleX   float64
	ScaleY   float64
	Rotation float64
}

func defaultTransform() LayerTransform {
	return LayerTransform{ScaleX: 1, ScaleY: 1}
}

// FadeLayer is a double-buffered sprite layer mirroring stage/FadeLayer.ts.
// Draw order is Back -> Front so the incoming sprite fades in on top of the
// outgoing sprite with non-linear alpha (p^0.6 / 1-p^3, >= 93.3% coverage).
type FadeLayer struct {
	Transform LayerTransform
	Visible   bool

	BackPath    string
	BackVisible bool
	BackAlpha   float64
	BackOffset  Vec2

	FrontPath  string
	FrontAlpha float64

	fading bool
}

// NewFadeLayer initializes a visible FadeLayer with unit transform.
func NewFadeLayer() *FadeLayer {
	return &FadeLayer{
		Transform:  defaultTransform(),
		Visible:    true,
		FrontAlpha: 1,
	}
}

// Texture returns the active front texture path (empty means Texture.EMPTY).
func (l *FadeLayer) Texture() string {
	return l.FrontPath
}

// IsFading reports whether this layer is currently crossfading.
func (l *FadeLayer) IsFading() bool {
	return l.fading
}

// FadeTo transitions from the current front texture to next.
// Returns false when no fade is needed (layer hidden, empty initial write, or identical texture).
func (l *FadeLayer) FadeTo(next string) bool {
	current := l.FrontPath
	if !l.Visible || current == "" || current == next {
		if l.fading {
			l.Commit()
		}
		l.SetTextureNow(next)
		return false
	}
	l.BackPath = current
	l.BackVisible = true
	l.BackAlpha = 1
	l.BackOffset = Vec2{}
	l.FrontPath = next
	l.FrontAlpha = 0
	l.fading = true
	return true
}

// SetTextureNow swaps the front texture immediately without starting a fade.
// If a fade is in flight, the back layer keeps fading out undisturbed.
func (l *FadeLayer) SetTextureNow(next string) {
	l.FrontPath = next
	if l.fading {
		return
	}
	l.FrontAlpha = 1
	l.BackVisible = false
}

// ApplyFade applies the anti-ghosting non-linear crossfade curve for p in [0, 1].
// Coverage = 1 - (1 - p^0.6) * p^3 >= 0.933 across the entire curve.
func (l *FadeLayer) ApplyFade(p float64) {
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}
	l.FrontAlpha = math.Pow(p, 0.6)
	l.BackAlpha = 1 - p*p*p
}

// Commit jumps immediately to the post-fade steady state.
func (l *FadeLayer) Commit() {
	l.fading = false
	l.FrontAlpha = 1
	l.BackVisible = false
	l.BackPath = ""
	l.BackOffset = Vec2{}
}
