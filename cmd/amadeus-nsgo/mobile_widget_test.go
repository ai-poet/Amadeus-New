package main

import (
	"errors"
	"strings"
	"sync/atomic"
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

func TestWidgetTodaySummarySanitizationRevokeAndRetry(t *testing.T) {
	now := time.Date(2027, 1, 2, 15, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))

	// 1. 脱敏与清洗：敏感内容（验证码/密码/链接/长数字）必须过滤为空，普通日记一句正常保留。
	for _, sensitive := range []string{
		"你的验证码是 482910 请勿泄露",
		"登录密码是 Abc12345",
		"https://example.com/secret",
		"联系邮箱 alice@example.com",
		"卡号 1234567890123456",
	} {
		if got := sanitizeWidgetDailySummary(sensitive); got != "" {
			t.Fatalf("sensitive input %q leaked into widget summary: %q", sensitive, got)
		}
	}
	if got := sanitizeWidgetDailySummary("我今天陪你稳稳专注了 25 分钟，真不错。"); !strings.Contains(got, "专注") {
		t.Fatalf("clean diary summary rejected: %q", got)
	}

	// 2. D15 脱敏与换号/撤权/过期即清。
	hub := newStageStateHub(nil)
	hub.now = func() time.Time { return now }
	h := newScopeHost(nil)
	h.SetStageHub(hub)

	// 默认脱敏（Redacted=true）时不写入今日日记一句，仅可显示待办计数
	h.SyncQuote(QuoteProjection{
		Subject:   "sub-a",
		Profile:   "alice",
		Kind:      "bind",
		Revision:  1,
		Redacted:  true,
		ExpiresAt: now.Add(2 * time.Hour).UnixMilli(),
	})
	line := "我今天陪你听完了一段歌。"
	todo := 2
	hub.ApplyPatch(host.StageStatePayload{DailySummary: &line, TodoCount: &todo})
	if snap := hub.Snapshot(); snap.DailySummary != "" || snap.TodoCount != 2 {
		t.Fatalf("redacted bind should suppress diary line while keeping todo count: %+v", snap)
	}
	if q := widgetTodaySummary(hub.Snapshot(), petSlotDay, now); !strings.Contains(q, "2 件待办") {
		t.Fatalf("expected todo count fallback when redacted, got %q", q)
	}

	// 授权开启（Redacted=false）后可写入最小今日摘要
	h.SyncQuote(QuoteProjection{
		Subject:   "sub-a",
		Profile:   "alice",
		Kind:      "bind",
		Revision:  2,
		Redacted:  false,
		ExpiresAt: now.Add(2 * time.Hour).UnixMilli(),
	})
	hub.ApplyPatch(host.StageStatePayload{DailySummary: &line, TodoCount: &todo})
	if q := widgetTodaySummary(hub.Snapshot(), petSlotDay, now); q != line {
		t.Fatalf("unredacted summary = %q, want %q", q, line)
	}

	// 过期后立即失效回落默认状态
	if q := widgetTodaySummary(hub.Snapshot(), petSlotDay, now.Add(3*time.Hour)); q == line {
		t.Fatalf("expired daily summary still displayed: %q", q)
	}

	// 换号即清
	h.SyncQuote(QuoteProjection{
		Subject:   "sub-b",
		Profile:   "bob",
		Kind:      "bind",
		Revision:  3,
		Redacted:  false,
		ExpiresAt: now.Add(2 * time.Hour).UnixMilli(),
	})
	if snap := hub.Snapshot(); snap.DailySummary != "" || snap.TodoCount != 0 {
		t.Fatalf("account switch must clear daily summary & todo count: %+v", snap)
	}

	// 撤权即清
	hub.ApplyPatch(host.StageStatePayload{DailySummary: &line, TodoCount: &todo})
	h.revokeQuotes()
	if snap := hub.Snapshot(); snap.DailySummary != "" || snap.TodoCount != 0 {
		t.Fatalf("revokeQuotes must clear daily summary & todo count: %+v", snap)
	}

	// 3. 组件刷新成功才更新 digest：失败不推进 lastDigest，重试成功才更新。
	h.SyncQuote(QuoteProjection{
		Subject:   "sub-c",
		Profile:   "carol",
		Kind:      "bind",
		Revision:  4,
		Redacted:  false,
		ExpiresAt: now.Add(2 * time.Hour).UnixMilli(),
	})
	hub.ApplyPatch(host.StageStatePayload{DailySummary: &line})
	attempts := 0
	var shouldFail atomic.Bool
	shouldFail.Store(true)
	ctrl := newMobileWidgetController(mobileWidgetControllerOptions{
		Hub:         hub,
		Now:         func() time.Time { return now },
		AvailableFn: func() bool { return true },
		UpdateFn: func(kind string, entries ...widget.Entry) error {
			attempts++
			if shouldFail.Load() {
				return errors.New("launcher busy")
			}
			return nil
		},
	})
	defer ctrl.Close()

	// 等待初始化异步 Refresh 完成后再做确定性同步断言
	resFail := ctrl.RefreshNow()
	if resFail.OK || resFail.Updated {
		t.Fatalf("failed refresh must report OK=false Updated=false: %+v", resFail)
	}
	ctrl.mu.Lock()
	hasDigestAfterFail := ctrl.hasDigest
	ctrl.mu.Unlock()
	if hasDigestAfterFail {
		t.Fatal("failed refresh must not advance lastDigest")
	}

	shouldFail.Store(false)
	resOK := ctrl.RefreshNow()
	if !resOK.OK || !resOK.Updated {
		t.Fatalf("retry refresh after recovery must succeed: %+v", resOK)
	}
	ctrl.mu.Lock()
	gotDigest := ctrl.lastDigest
	hasDigestAfterOK := ctrl.hasDigest
	ctrl.mu.Unlock()
	if !hasDigestAfterOK || gotDigest.dailySummary != line {
		t.Fatalf("successful refresh should persist digest with dailySummary: has=%v digest=%+v", hasDigestAfterOK, gotDigest)
	}
}

func TestWidgetBoundDayAndChatActivity(t *testing.T) {
	now := time.Date(2027, 1, 2, 23, 59, 59, 0, attentionDefaultZone)
	hub := newStageStateHub(nil)
	hub.now = func() time.Time { return now }
	h := newScopeHost(nil)
	h.SetStageHub(hub)
	h.SyncQuote(QuoteProjection{Subject: "sub-a", Profile: "alice", Kind: "bind", Revision: 1, ExpiresAt: now.Add(24 * time.Hour).UnixMilli()})
	count, private := 3, "周三去小林家开会"
	p := host.StageStatePayload{StateSubject: "old", SummaryDay: "2027-01-02", TodoCount: &count, DailySummary: &private, ChatActivity: true}
	if hub.applyPatch(p) || !hub.Snapshot().LastChatAt.IsZero() {
		t.Fatal("accepted retired subject")
	}
	p.StateSubject = "sub-a"
	if !hub.applyPatch(p) {
		t.Fatal("rejected current day")
	}
	s := hub.Snapshot()
	if s.DailySummary != "" || !s.LastChatAt.Equal(now) || s.TodoCount != 3 || s.DailySummaryExpires != now.Add(time.Second).UnixMilli() {
		t.Fatalf("unsafe card or wrong deadline: %+v", s)
	}
	s.Quote = QuoteProjection{Subject: "sub-a", Kind: "subtitle", OccurrenceID: "message", Revision: 2, Text: private, ExpiresAt: now.Add(time.Hour).UnixMilli()}
	if !s.validQuote(now) {
		t.Fatal("test needs a live D15 quote")
	}
	empty := s
	empty.clearDaily()
	if widgetSnapshot(empty, now).Quote.Text != "" || widgetEffectiveQuote(empty, petSlotDay, now) == private {
		t.Fatal("empty card fell back to a message")
	}
	if widgetSnapshot(s, now).Quote.Text != "" || strings.Contains(widgetTodaySummary(s, petSlotDay, now), private) {
		t.Fatal("subtitle copied into card")
	}
	now = now.Add(time.Second)
	if hub.applyPatch(p) || hub.Snapshot().TodoCount != 0 {
		t.Fatal("stale day accepted")
	}
	now = now.Add(-time.Second)
	if hub.Snapshot().TodoCount != 0 {
		t.Fatal("expired count restored on clock rollback")
	}
}
