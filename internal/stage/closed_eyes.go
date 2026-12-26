package stage

import "sort"

// ClosedEyesEnabled mirrors stage/closedEyes.ts (currently true).
var ClosedEyesEnabled = true

// ClosedEyeFallbackMap maps closed-eye expressions to their open-eye fallbacks
// when closed-eye art is temporarily disabled.
var ClosedEyeFallbackMap = map[string]string{
	"eyes_closed":       "normal",
	"sided_eyes_closed": "sided_pleasant",
}

// IsClosedEyesExpression reports whether name is a closed-eye-only expression
// that should be hidden when enabled is false.
func IsClosedEyesExpression(name string, enabled ...bool) bool {
	en := ClosedEyesEnabled
	if len(enabled) > 0 {
		en = enabled[0]
	}
	if en {
		return false
	}
	_, ok := ClosedEyeFallbackMap[name]
	return ok
}

// ResolveExpressionName normalizes a closed-eye expression name when enabled is false.
func ResolveExpressionName(name string, enabled ...bool) string {
	en := ClosedEyesEnabled
	if len(enabled) > 0 {
		en = enabled[0]
	}
	if en {
		return name
	}
	if fb, ok := ClosedEyeFallbackMap[name]; ok {
		return fb
	}
	return name
}

// EffectiveSupportsBlink combines manifest blink support with the closed-eyes flag.
func EffectiveSupportsBlink(supportsBlink bool, enabled ...bool) bool {
	en := ClosedEyesEnabled
	if len(enabled) > 0 {
		en = enabled[0]
	}
	return en && supportsBlink
}

// VisibleExpressionEntry pairs an expression name with its manifest entry.
type VisibleExpressionEntry struct {
	Name  string
	Entry ExpressionEntry
}

// VisibleExpressionEntries filters expressions for UI presentation in sorted order.
func VisibleExpressionEntries(expressions map[string]ExpressionEntry, enabled ...bool) []VisibleExpressionEntry {
	en := ClosedEyesEnabled
	if len(enabled) > 0 {
		en = enabled[0]
	}
	names := make([]string, 0, len(expressions))
	for name := range expressions {
		if !IsClosedEyesExpression(name, en) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]VisibleExpressionEntry, 0, len(names))
	for _, name := range names {
		out = append(out, VisibleExpressionEntry{Name: name, Entry: expressions[name]})
	}
	return out
}

// ExpressionBlinkTitle returns the tooltip copy for the stage settings screen.
func ExpressionBlinkTitle(supportsBlink bool, enabled ...bool) string {
	en := ClosedEyesEnabled
	if len(enabled) > 0 {
		en = enabled[0]
	}
	if en {
		if supportsBlink {
			return "支持眨眼"
		}
		return "该表情本身闭眼，只有一个眼态"
	}
	if supportsBlink {
		return "闭眼素材重做中，眨眼暂时停用"
	}
	return "该表情只有一个眼态"
}
