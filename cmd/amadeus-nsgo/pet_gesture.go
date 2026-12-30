//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"math/rand/v2"
	"time"
)

// Pet gesture quick actions (2-3 桌宠互动手势): right-click「摸摸她」/「戳一下」.
// Pure local, zero cost: the pet window swaps its sprite expression (via
// pet_sprite.go ResolveFrame, not the StageEngine), shows a short local bubble
// in Kurisu's voice and emits pet.quickAction{action:"gesture"} so the main
// window can, when the stage is mounted, play a matching motion.
const (
	petGesturePet  = "pet"
	petGesturePoke = "poke"

	// petGestureBubbleDuration is how long a gesture bubble stays on screen.
	petGestureBubbleDuration = 4 * time.Second

	// Sprite expressions reused from the manifest emotionMap (pet_sprite.go
	// ResolveFrame maps emotion -> expression per skin; christmas gets xmas_*).
	petGesturePetExpression  = "happy"
	petGesturePokeExpression = "angry"

	// Pre-rendered AI clips played by the desktop pet on gestures (default skin).
	petGesturePetClip        = "pet_react"
	petGesturePokeClip       = "poke_react"
	petGesturePokeRepeatClip = "arms_crossed"
	petGesturePokeAngryClip  = "angry_react"

	// petPokeStreakWindow matches the main stage's 20s consecutive poke window.
	petPokeStreakWindow = 20 * time.Second
)

// Built-in Kurisu-voiced gesture lines (3-5 per gesture, not user-editable).
var builtinPetGestureQuotes = map[string][]string{
	petGesturePet: {
		"喂、喂…别随便摸头啊，发型会乱的。",
		"哼…就这一次哦，下不为例。",
		"…手很暖和嘛。才、才不是想让你多摸一会儿。",
		"摸头这种幼稚的动作，居然还挺舒服的…咳，当我没说。",
	},
	petGesturePoke: {
		"喂！戳哪里呢，很痒的啦！",
		"别、别老戳我！再戳我可要生气了。",
		"啊——你这个人，好歹先打声招呼吧！",
		"戳一下就想让我理你？…算了，算你赢。",
	},
}

// petGestureTrigger is one resolved gesture: which expression, which gesture
// kind and the bubble line picked for this invocation.
type petGestureTrigger struct {
	Gesture    string
	Expression string
	Text       string
}

// petGestureExpression returns the sprite expression for a gesture, or "" when
// gesture is unknown.
func petGestureExpression(gesture string) string {
	switch gesture {
	case petGesturePet:
		return petGesturePetExpression
	case petGesturePoke:
		return petGesturePokeExpression
	default:
		return ""
	}
}

// petGestureClip returns the primary pre-rendered clip id to play on the
// desktop pet for a single gesture invocation, or "" for unknown gestures.
func petGestureClip(gesture string) string {
	return petGestureClipForStreak(gesture, 1)
}

// petGestureClipForStreak resolves the primary clip for gesture given a 20s
// consecutive poke count (1 -> poke_react, 2 -> arms_crossed, >=3 -> angry_react).
func petGestureClipForStreak(gesture string, pokeStreak int) string {
	switch gesture {
	case petGesturePet:
		return petGesturePetClip
	case petGesturePoke:
		if pokeStreak >= 3 {
			return petGesturePokeAngryClip
		}
		if pokeStreak == 2 {
			return petGesturePokeRepeatClip
		}
		return petGesturePokeClip
	default:
		return ""
	}
}

// petGestureClipCandidates returns prioritized clip candidates for a gesture
// and poke streak so missing future clips (e.g. angry_react) fall back cleanly
// to existing clips before static expressions.
func petGestureClipCandidates(gesture string, pokeStreak int) []string {
	switch gesture {
	case petGesturePet:
		return []string{petGesturePetClip}
	case petGesturePoke:
		if pokeStreak >= 3 {
			return []string{petGesturePokeAngryClip, petGesturePokeRepeatClip, petGesturePokeClip}
		}
		if pokeStreak == 2 {
			return []string{petGesturePokeRepeatClip, petGesturePokeClip}
		}
		return []string{petGesturePokeClip}
	default:
		return nil
	}
}

// pickPetGestureQuote randomly picks one line for gesture, avoiding lastText
// when more than one candidate exists (same no-repeat rule as pet bubbles).
func pickPetGestureQuote(gesture, lastText string, intN func(int) int) string {
	quotes := builtinPetGestureQuotes[gesture]
	if len(quotes) == 0 {
		return ""
	}
	if len(quotes) == 1 {
		return quotes[0]
	}
	if intN == nil {
		intN = rand.IntN
	}
	candidates := make([]string, 0, len(quotes))
	for _, q := range quotes {
		if q != lastText {
			candidates = append(candidates, q)
		}
	}
	if len(candidates) == 0 {
		candidates = quotes
	}
	idx := intN(len(candidates))
	if idx < 0 || idx >= len(candidates) {
		idx = 0
	}
	return candidates[idx]
}
