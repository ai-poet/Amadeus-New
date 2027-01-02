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
	petGesturePet      = "pet"
	petGesturePoke     = "poke"
	petGestureWave     = "wave"
	petGestureHeart    = "heart"
	petGesturePalmStop = "palm_stop"

	// petGestureBubbleDuration is how long a gesture bubble stays on screen.
	petGestureBubbleDuration = 4 * time.Second

	// Sprite expressions reused from the manifest emotionMap (pet_sprite.go
	// ResolveFrame maps emotion -> expression per skin; christmas gets xmas_*).
	petGesturePetExpression      = "happy"
	petGesturePokeExpression     = "angry"
	petGestureWaveExpression     = "happy"
	petGestureHeartExpression    = "embarrassed"
	petGesturePalmStopExpression = "silly"

	// Pre-rendered AI clips played by the desktop pet on gestures (default skin).
	petGesturePetClip        = "pet_react"
	petGesturePokeClip       = "poke_react"
	petGesturePokeRepeatClip = "arms_crossed"
	petGesturePokeAngryClip  = "angry_react"
	petGestureWaveClip       = "wave_hello"
	petGestureHappyClip      = "happy_react"
	petGestureHeartClip      = "shy_react"
	petGesturePalmStopClip   = "arms_crossed"

	// petPokeStreakWindow matches the main stage's 20s consecutive poke window.
	petPokeStreakWindow = 20 * time.Second

	// petGestureAggregateSilence 与 petGestureAggregateCooldown 对齐舞台触摸聚合规则：
	// 连续摸/戳在 20s 冷却内只累计不刷屏，静默 1.5s 后补发一次汇总反应。
	petGestureAggregateSilence  = 1500 * time.Millisecond
	petGestureAggregateCooldown = 20 * time.Second
)

type petGestureSummary struct {
	Gesture    string
	Count      int
	StartedAt  time.Time
	Text       string
	Expression string
	ClipIDs    []string
}

type petGestureBucket struct {
	cooldownUntil time.Time
	summaryFired  bool
	count         int
	startedAt     time.Time
	lastAt        time.Time
}

// petGestureAggregator 为桌面桌宠提供分区 20s 冷却 + 1.5s 静默汇总，防止连点刷屏。
type petGestureAggregator struct {
	buckets map[string]*petGestureBucket
}

func newPetGestureAggregator() *petGestureAggregator {
	return &petGestureAggregator{buckets: map[string]*petGestureBucket{}}
}

func (a *petGestureAggregator) Record(gesture string, now time.Time) (immediate bool, count int) {
	if a == nil || petGestureExpression(gesture) == "" {
		return false, 0
	}
	if a.buckets == nil {
		a.buckets = map[string]*petGestureBucket{}
	}
	b := a.buckets[gesture]
	if b == nil {
		b = &petGestureBucket{}
		a.buckets[gesture] = b
	}
	if now.Before(b.lastAt) || b.cooldownUntil.IsZero() || !now.Before(b.cooldownUntil) {
		b.cooldownUntil = now.Add(petGestureAggregateCooldown)
		b.summaryFired = false
		b.count = 1
		b.startedAt = now
		b.lastAt = now
		return true, 1
	}
	b.count++
	b.lastAt = now
	return false, b.count
}

func (a *petGestureAggregator) FlushDue(now time.Time) (petGestureSummary, bool) {
	if a == nil || len(a.buckets) == 0 {
		return petGestureSummary{}, false
	}
	for _, g := range []string{petGesturePet, petGesturePoke} {
		b := a.buckets[g]
		if b == nil || b.summaryFired || b.count < 2 || !now.Before(b.cooldownUntil) || now.Before(b.lastAt) {
			continue
		}
		if now.Sub(b.lastAt) >= petGestureAggregateSilence {
			b.summaryFired = true
			return petGestureSummary{
				Gesture:    g,
				Count:      b.count,
				StartedAt:  b.startedAt,
				Text:       petGestureSummaryQuote(g, b.count),
				Expression: petGestureExpression(g),
				ClipIDs:    petGestureClipCandidates(g, b.count),
			}, true
		}
	}
	return petGestureSummary{}, false
}

func (a *petGestureAggregator) Reset() {
	if a != nil {
		a.buckets = map[string]*petGestureBucket{}
	}
}

func petGestureSummaryQuote(gesture string, count int) string {
	switch gesture {
	case petGesturePet:
		if count >= 4 {
			return "连着摸了这么多次…头发真的要乱掉了啦。"
		}
		return "喂喂，摸够了没有？下不为例哦。"
	case petGesturePoke:
		if count >= 4 {
			return "连着戳这么多下，再戳我可真要不理你了！"
		}
		return "好啦好啦我知道你在，别一直戳啦。"
	default:
		return ""
	}
}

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
	petGestureWave: {
		"哟，回来啦？实验可还没等你呢。",
		"嗯？挥什么手啦，我一直都在这里啊。",
		"哟，精神看起来不错嘛，助手。",
	},
	petGestureHeart: {
		"喂、喂！突然比什么心啊…真是拿你没办法。",
		"突、突然来这一套太犯规了吧！",
		"笨蛋…才、才没有因为这个脸红呢！",
	},
	petGesturePalmStop: {
		"好，我安静会儿。",
		"明白，先停下来，不打扰你了。",
		"行行行，我安静待着就是了。",
	},
}

// petGestureExpression returns the sprite expression for a gesture, or "" when
// gesture is unknown.
func petGestureExpression(gesture string) string {
	switch gesture {
	case petGesturePet:
		return petGesturePetExpression
	case petGesturePoke:
		return petGesturePokeExpression
	case petGestureWave:
		return petGestureWaveExpression
	case petGestureHeart:
		return petGestureHeartExpression
	case petGesturePalmStop:
		return petGesturePalmStopExpression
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
	case petGestureWave:
		return petGestureWaveClip
	case petGestureHeart:
		return petGestureHeartClip
	case petGesturePalmStop:
		return petGesturePalmStopClip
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
	case petGestureWave:
		return []string{petGestureWaveClip, petGestureHappyClip}
	case petGestureHeart:
		return []string{petGestureHeartClip}
	case petGesturePalmStop:
		return []string{petGesturePalmStopClip}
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
