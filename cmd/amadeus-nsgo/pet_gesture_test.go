//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestPetGestureQuotesAndNoRepeat(t *testing.T) {
	for _, g := range []string{petGesturePet, petGesturePoke} {
		quotes := builtinPetGestureQuotes[g]
		if len(quotes) < 3 || len(quotes) > 5 {
			t.Fatalf("gesture %q has %d lines, want 3..5", g, len(quotes))
		}
		seen := map[string]bool{}
		for i, q := range quotes {
			if n := utf8.RuneCountInString(q); n == 0 || n > 40 {
				t.Errorf("gesture %q line %d has %d runes (must be 1..40): %q", g, i, n, q)
			}
			if seen[q] {
				t.Errorf("gesture %q repeats line %q", g, q)
			}
			seen[q] = true
		}
		if petGestureExpression(g) == "" {
			t.Errorf("gesture %q has no sprite expression", g)
		}
	}
	if petGestureExpression(petGesturePet) == petGestureExpression(petGesturePoke) {
		t.Fatal("pet and poke must use different sprite expressions")
	}
	if petGestureExpression("unknown") != "" {
		t.Fatal("unknown gesture must have no expression")
	}

	// pickPetGestureQuote never repeats lastText while another candidate exists.
	for _, g := range []string{petGesturePet, petGesturePoke} {
		quotes := builtinPetGestureQuotes[g]
		for i, last := range quotes {
			for _, pick := range []int{0, 1, 2, 3} {
				got := pickPetGestureQuote(g, last, func(n int) int { return pick % n })
				if got == last {
					t.Fatalf("gesture %q pick=%d repeated last line %q (idx %d)", g, pick, last, i)
				}
			}
		}
		// No last line: picks from the whole table.
		if got := pickPetGestureQuote(g, "", func(int) int { return 0 }); got != quotes[0] {
			t.Fatalf("gesture %q first pick = %q, want %q", g, got, quotes[0])
		}
	}

	// TriggerGesture twice in a row never repeats the bubble text.
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var mu sync.Mutex
	var events []map[string]any
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(ev string, data any) {
			mu.Lock()
			cp := map[string]any{"event": ev}
			for k, v := range data.(map[string]any) {
				cp[k] = v
			}
			events = append(events, cp)
			mu.Unlock()
		})
		return ctrl.renderPetContent(cx)
	}, nsgotest.Environment(core.Environment{
		OS: core.OSMacOS,
		WindowCapabilities: core.WindowCapabilities{
			Transparent: true, Place: true, Level: true, Workspaces: true, SkipTaskbar: true,
		},
	}), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	var first, second string
	var firstEmo string
	app.Post(func() {
		first = ctrl.triggerGestureOnEngine(petGesturePet)
		firstEmo = ctrl.localEmotionSig.GetUntracked()
		second = ctrl.triggerGestureOnEngine(petGesturePet)
	})
	app.Advance(50 * time.Millisecond)
	if first == "" || second == "" || first == second {
		t.Fatalf("consecutive pet gestures repeated or empty: %q then %q", first, second)
	}
	if firstEmo != petGesturePetExpression {
		t.Fatalf("pet gesture emotion = %q, want %q", firstEmo, petGesturePetExpression)
	}
	app.Find("text:" + second)

	mu.Lock()
	defer mu.Unlock()
	if len(events) < 2 {
		t.Fatalf("expected 2 pet.quickAction events, got %+v", events)
	}
	last := events[len(events)-1]
	if last["event"] != "pet.quickAction" || last["action"] != "gesture" || last["gesture"] != petGesturePet {
		t.Fatalf("unexpected gesture event: %+v", last)
	}
}

func TestPetGestureContextMenuItemsAndSwitch(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var funMu sync.Mutex
	fun := config.DefaultSystemCapabilities().Fun
	setGestures := func(on bool) {
		funMu.Lock()
		fun.PetGestures.Enabled = on
		funMu.Unlock()
	}
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		ctrl.funCaps = func() config.FunConfig {
			funMu.Lock()
			defer funMu.Unlock()
			return fun
		}
		return ctrl.renderPetContent(cx)
	}, nsgotest.Environment(core.Environment{
		OS: core.OSMacOS,
		WindowCapabilities: core.WindowCapabilities{
			Transparent: true, Place: true, Level: true, Workspaces: true, SkipTaskbar: true,
		},
	}), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	labels := func() []string {
		if app.PopupMenu == nil {
			t.Fatal("context menu did not open")
		}
		out := make([]string, 0, len(app.PopupMenu))
		for _, it := range app.PopupMenu {
			if !it.Separator {
				out = append(out, it.Label)
			}
		}
		return out
	}
	has := func(list []string, want string) bool {
		for _, l := range list {
			if l == want {
				return true
			}
		}
		return false
	}

	// Default on: both gesture items sit right under 「打开对话」.
	app.RightClick("id:pet-sprite-stage")
	got := labels()
	for _, want := range []string{"打开对话", "摸摸她", "戳一下", "打开主窗口", "隐藏桌宠"} {
		if !has(got, want) {
			t.Fatalf("context menu missing %q: %v", want, got)
		}
	}
	if got[0] != "打开对话" || got[1] != "摸摸她" || got[2] != "戳一下" {
		t.Fatalf("gesture items must follow the chat toggle: %v", got)
	}

	// Choosing 「摸摸她」 changes the sprite expression (not the StageEngine)
	// and shows a local bubble.
	app.ChoosePopup("摸摸她")
	app.Advance(50 * time.Millisecond)
	fr := ctrl.sprites.ResolveFrame("default", ctrl.localEmotionSig.GetUntracked(), false, 0)
	if fr.ExpressionKey != petGesturePetExpression {
		t.Fatalf("after 摸摸她 sprite expression = %q, want %q", fr.ExpressionKey, petGesturePetExpression)
	}
	if got := ctrl.localBubbleSig.GetUntracked(); !has(builtinPetGestureQuotes[petGesturePet], got) {
		t.Fatalf("after 摸摸她 bubble = %q, not a pet gesture line", got)
	}
	app.Find("id:pet-bubble")

	first := ctrl.localBubbleSig.GetUntracked()
	app.RightClick("id:pet-sprite-stage")
	app.ChoosePopup("摸摸她")
	app.Advance(50 * time.Millisecond)
	if got := ctrl.localBubbleSig.GetUntracked(); got != first {
		t.Fatalf("second menu gesture bypassed cooldown: %q -> %q", first, got)
	}

	// Choosing 「戳一下」 uses the poke expression.
	app.RightClick("id:pet-sprite-stage")
	app.ChoosePopup("戳一下")
	app.Advance(50 * time.Millisecond)
	if emo := ctrl.localEmotionSig.GetUntracked(); emo != petGesturePokeExpression {
		t.Fatalf("after 戳一下 emotion = %q, want %q", emo, petGesturePokeExpression)
	}
	fr = ctrl.sprites.ResolveFrame("default", ctrl.localEmotionSig.GetUntracked(), false, 0)
	wantPoke := ctrl.sprites.ResolveFrame("default", petGesturePokeExpression, false, 0).ExpressionKey
	if fr.ExpressionKey == "" || fr.ExpressionKey == petGesturePetExpression || fr.ExpressionKey != wantPoke {
		t.Fatalf("after 戳一下 sprite expression = %q, want %q (pet expression %q)", fr.ExpressionKey, wantPoke, petGesturePetExpression)
	}
	if got := ctrl.localBubbleSig.GetUntracked(); !has(builtinPetGestureQuotes[petGesturePoke], got) {
		t.Fatalf("after 戳一下 bubble = %q, not a poke gesture line", got)
	}

	// fun.petGestures.enabled=false: both items disappear (no other entry point).
	setGestures(false)
	app.RightClick("id:pet-sprite-stage")
	got = labels()
	if has(got, "摸摸她") || has(got, "戳一下") {
		t.Fatalf("disabled switch must hide gesture items: %v", got)
	}
	if !has(got, "打开对话") || !has(got, "隐藏桌宠") {
		t.Fatalf("other menu items must stay: %v", got)
	}
	app.ClosePopup()

	// Turned back on: items return.
	setGestures(true)
	app.RightClick("id:pet-sprite-stage")
	if got := labels(); !has(got, "摸摸她") || !has(got, "戳一下") {
		t.Fatalf("enabled switch must show gesture items: %v", got)
	}
	app.ClosePopup()

	// The gesture line is a Kurisu-voiced local bubble, never a reminder.
	if strings.HasPrefix(ctrl.localBubbleSig.GetUntracked(), "⏰") {
		t.Fatal("gesture bubble must not be a reminder")
	}
}

func TestPetGestureAggregatorCooldownAndSummary(t *testing.T) {
	agg := newPetGestureAggregator()
	base := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	// 第 1 下立刻触发，静默 1.5s 不补发额外汇总
	imm, cnt := agg.Record(petGesturePet, base)
	if !imm || cnt != 1 {
		t.Fatalf("first pet = (%v, %d), want (true, 1)", imm, cnt)
	}
	if _, ok := agg.FlushDue(base.Add(2 * time.Second)); ok {
		t.Fatal("single tap must not emit summary")
	}

	// 20s 冷却内连摸 3 下：不立即刷屏
	for i := 1; i <= 3; i++ {
		imm, cnt = agg.Record(petGesturePet, base.Add(time.Duration(i)*300*time.Millisecond))
		if imm {
			t.Fatalf("tap %d within cooldown must not fire immediately", i+1)
		}
	}
	if cnt != 4 {
		t.Fatalf("accumulated count = %d, want 4", cnt)
	}
	// 未满 1.5s 静默不触发汇总
	if _, ok := agg.FlushDue(base.Add(2 * time.Second)); ok {
		t.Fatal("summary fired before 1.5s silence")
	}
	// 满 1.5s 静默补发唯一一次汇总
	summary, ok := agg.FlushDue(base.Add(900*time.Millisecond + petGestureAggregateSilence))
	if !ok || summary.Gesture != petGesturePet || summary.Count != 4 || summary.Text == "" {
		t.Fatalf("unexpected summary: ok=%v summary=%+v", ok, summary)
	}
	// 同一个 20s 冷却内继续摸只累计不重复触发汇总
	imm, cnt = agg.Record(petGesturePet, base.Add(5*time.Second))
	if imm || cnt != 5 {
		t.Fatalf("post-summary tap within cooldown = (%v, %d), want (false, 5)", imm, cnt)
	}
	if _, ok := agg.FlushDue(base.Add(8 * time.Second)); ok {
		t.Fatal("must not emit second summary within same 20s cooldown")
	}

	// 另一手势（poke）冷却独立
	immPoke, _ := agg.Record(petGesturePoke, base.Add(6*time.Second))
	if !immPoke {
		t.Fatal("poke cooldown must be independent of pet")
	}

	// 越过 20s 冷却后恢复立即响应
	immAfter, cntAfter := agg.Record(petGesturePet, base.Add(petGestureAggregateCooldown+time.Second))
	if !immAfter || cntAfter != 1 {
		t.Fatalf("after 20s cooldown = (%v, %d), want (true, 1)", immAfter, cntAfter)
	}
}

func TestPetGestureExpiredOrRewound(t *testing.T) {
	agg := newPetGestureAggregator()
	base := time.Unix(0, 0)
	agg.Record(petGesturePoke, base)
	agg.Record(petGesturePoke, base.Add(time.Second))
	if _, ok := agg.FlushDue(base.Add(time.Minute)); ok {
		t.Fatal("late animation tick replayed a stale reaction")
	}
	if immediate, n := agg.Record(petGesturePoke, base.Add(-time.Hour)); !immediate || n != 1 {
		t.Fatal("rewound clock left poke cooling down")
	}
}
