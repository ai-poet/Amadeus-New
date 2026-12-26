package stage

// MouthOffsetFor computes the mouth sprite offset (in texture/packWidth space)
// for the given expression, mouth state, and optional pose. Mirrors mouthOffsets.ts.
func MouthOffsetFor(manifest *SpriteManifest, expression string, state MouthState, pose string) Vec2 {
	if manifest == nil || state == MouthClosed {
		return Vec2{}
	}
	entry, ok := manifest.Expressions[expression]
	if !ok {
		return Vec2{}
	}
	var offset *Vec2
	if pose != "" {
		if posed, exists := entry.Poses[pose]; exists && posed.MouthOffsets != nil {
			offset = pickMouthOffset(posed.MouthOffsets, state)
		}
	}
	if offset == nil && entry.MouthOffsets != nil {
		offset = pickMouthOffset(entry.MouthOffsets, state)
	}
	if offset == nil {
		return Vec2{}
	}
	size := manifest.PackWidth
	if size <= 0 {
		size = manifest.Canvas.Width
	}
	return Vec2{X: offset.X * size, Y: offset.Y * size}
}

func pickMouthOffset(mo *MouthOffsets, state MouthState) *Vec2 {
	switch state {
	case MouthSmall:
		return mo.Small
	case MouthOpen:
		return mo.Open
	default:
		return nil
	}
}
