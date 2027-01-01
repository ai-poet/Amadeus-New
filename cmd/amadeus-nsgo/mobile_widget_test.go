package main

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/widget"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestWidgetSlotDefaultsAndEffectiveContent(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cases := []struct {
		name     string
		hour     int
		wantSlot petBubbleSlot
		wantExpr string
		wantBdg  string
	}{
		{"morning", 8, petSlotMorning, "happy", "早安"},
		{"noon", 12, petSlotNoon, "normal", "午安"},
		{"day", 16, petSlotDay, "normal", "在线"},
		{"late", 23, petSlotLate, "shy", "深夜"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := time.Date(2026, 12, 30, tc.hour, 15, 0, 0, loc)
			slot := petBubbleSlotAt(at)
			if slot != tc.wantSlot {
				t.Fatalf("slot(%02d:15) = %q, want %q", tc.hour, slot, tc.wantSlot)
			}
			def := widgetSlotDefaults(slot)
			if def.Badge != tc.wantBdg || def.Expression != tc.wantExpr || def.Quote == "" {
				t.Fatalf("widgetSlotDefaults(%q) = %+v", slot, def)
			}
			if got := widgetEffectiveExpression(StageSnapshot{}, slot); got != tc.wantExpr {
				t.Fatalf("effectiveExpr = %q, want %q", got, tc.wantExpr)
			}
		})
	}
}

func TestWidgetFocusMappingAndQuotes(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)

	// Idle with zero focus minutes.
	badge, compact, footer := widgetFocusTexts(StageSnapshot{})
	if badge != "" || compact != "待命中" || !strings.Contains(footer, "点击进入对话") {
		t.Fatalf("idle zero focus = (%q, %q, %q)", badge, compact, footer)
	}

	// Active focus with accumulated minutes & sessions.
	activeSnap := StageSnapshot{
		Focus:         true,
		FocusPhase:    "focus",
		FocusMinutes:  25,
		FocusSessions: 1,
	}
	badge, compact, footer = widgetFocusTexts(activeSnap)
	if badge != "专注中" || compact != "专注 25m" || !strings.Contains(footer, "25 分钟") || !strings.Contains(footer, "1 轮") {
		t.Fatalf("active focus = (%q, %q, %q)", badge, compact, footer)
	}
	if q := widgetEffectiveQuote(activeSnap, petSlotDay, now); !strings.Contains(q, "专心") {
		t.Fatalf("focus quote = %q", q)
	}
	if expr := widgetEffectiveExpression(activeSnap, petSlotLate); expr != "normal" {
		t.Fatalf("focus expression = %q, want normal", expr)
	}

	// Completed focus sessions in idle state.
	doneSnap := StageSnapshot{
		FocusPhase:    "idle",
		FocusMinutes:  50,
		FocusSessions: 2,
		Subtitle:      "实验报告写得很棒嘛，助手！",
		SubtitleAt:    now.Add(-2 * time.Minute),
	}
	badge, compact, footer = widgetFocusTexts(doneSnap)
	if badge != "" || compact != "今日 50m" || !strings.Contains(footer, "50 分钟") || !strings.Contains(footer, "2 轮") {
		t.Fatalf("done focus = (%q, %q, %q)", badge, compact, footer)
	}
	if q := widgetEffectiveQuote(doneSnap, petSlotDay, now); q == doneSnap.Subtitle {
		t.Fatal("unbound subtitle reached the home screen")
	}
	doneSnap.Subject = "current"
	doneSnap.Quote = QuoteProjection{Subject: "current", OccurrenceID: "line", Kind: "subtitle", Revision: 1, Text: doneSnap.Subtitle, ExpiresAt: now.Add(time.Minute).UnixMilli()}
	if q := widgetEffectiveQuote(doneSnap, petSlotDay, now); q != doneSnap.Subtitle {
		t.Fatalf("recent subtitle should win quote: got %q", q)
	}
}

func TestBuildCompanionWidgetTimelineAndFallback(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	sprites := newPetSpriteLibrary(webFS)
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 8, 30, 0, 0, loc)

	snap := StageSnapshot{
		Skin:          "default",
		Expression:    "happy",
		ScenePlace:    "desk",
		SceneTime:     "noon",
		FocusMinutes:  25,
		FocusSessions: 1,
	}
	entries := buildCompanionWidgetTimeline(sprites, snap, now)
	if len(entries) < 3 {
		t.Fatalf("expected live + upcoming slot entries, got %d", len(entries))
	}
	first := entries[0]
	if first.URL != amadeusWidgetDeepLink {
		t.Fatalf("entry URL = %q, want %q", first.URL, amadeusWidgetDeepLink)
	}
	if first.Background == nil || first.View == nil {
		t.Fatal("entry missing background or default view")
	}
	if first.Families[widget.Small] == nil || first.Families[widget.Medium] == nil {
		t.Fatalf("expected Small and Medium family views, got %+v", first.Families)
	}

	// Missing sprites (nil library) degrades gracefully without panic.
	fallback := buildCompanionWidgetEntry(nil, snap, now)
	if fallback.View == nil || fallback.Families[widget.Medium] == nil {
		t.Fatal("fallback entry should still render without sprites")
	}

	// C13: Offline timeline covers 09:00, 00:00, 02:00 boundaries AND transient expiry.
	snapWithTransient := StageSnapshot{
		Skin:          "default",
		Expression:    "happy",
		ScenePlace:    "desk",
		SceneTime:     "noon",
		FocusMinutes:  25,
		FocusSessions: 1,
		Subtitle:      "刚说了一句临时台词",
		SubtitleAt:    now,
		ReminderText:  "喝水",
		ReminderAt:    now,
	}
	full := buildCompanionWidgetTimeline(sprites, snapWithTransient, now)
	hasHour := map[int]bool{}
	hasSubExpiry := false
	hasRemExpiry := false
	for _, e := range full[1:] {
		if e.Date.Minute() == 0 {
			hasHour[e.Date.Hour()] = true
		}
		if e.Date.Equal(now.Add(20 * time.Minute)) {
			hasSubExpiry = true
		}
		if e.Date.Equal(now.Add(30 * time.Minute)) {
			hasRemExpiry = true
		}
	}
	for _, wantH := range []int{9, 12, 13, 23, 0, 2, 7} {
		if !hasHour[wantH] {
			t.Fatalf("C13: widget offline timeline missing %02d:00 boundary (got hours=%v)", wantH, hasHour)
		}
	}
	if !hasSubExpiry || !hasRemExpiry {
		t.Fatalf("C13: widget offline timeline missing transient expiry entries (sub=%v rem=%v)", hasSubExpiry, hasRemExpiry)
	}
}

func TestMobileWidgetControllerPublishesWithNsgoTest(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var hub *StageStateHub
	var ctrl *mobileWidgetController
	fixedNow := time.Date(2026, 12, 30, 12, 10, 0, 0, time.FixedZone("CST", 8*3600))

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newMobileWidgetController(mobileWidgetControllerOptions{
			Scope: cx,
			WebFS: webFS,
			Hub:   hub,
			Now:   func() time.Time { return fixedNow },
			CanPinFn: func(string) bool {
				return true
			},
			PinFn: func(kind string) (host.WidgetPinResult, error) {
				return host.WidgetPinResult{Supported: true, Requested: true, Kind: kind}, nil
			},
		})
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Widgets(true))

	// Explicit refresh publishes immediately to nsgotest widget store.
	res := ctrl.RefreshNow()
	if !res.OK || !res.Updated || res.Kind != amadeusWidgetKind {
		t.Fatalf("RefreshNow() = %+v", res)
	}
	published := app.Widgets()
	entries := published[amadeusWidgetKind]
	if len(entries) == 0 {
		t.Fatalf("expected published widget entries for %q, got %+v", amadeusWidgetKind, published)
	}
	if entries[0].URL != amadeusWidgetDeepLink {
		t.Fatalf("published URL = %q, want %q", entries[0].URL, amadeusWidgetDeepLink)
	}

	st := ctrl.Status()
	if !st.Available || !st.CanPin || st.LastUpdatedAt == "" {
		t.Fatalf("Status() = %+v", st)
	}

	pinRes, err := ctrl.Pin("")
	if err != nil || !pinRes.Supported || !pinRes.Requested || pinRes.Kind != amadeusWidgetKind {
		t.Fatalf("Pin() = %+v, err=%v", pinRes, err)
	}
}
