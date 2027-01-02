package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func TestEvaluateAttentionRules(t *testing.T) {
	cst := time.FixedZone("UTC+8", 8*3600)
	baseNow := time.Date(2027, 1, 2, 15, 0, 0, 0, cst) // 15:00 UTC+8

	t.Run("安静档始终不允许且不产出文案", func(t *testing.T) {
		dec := evaluateAttention(attentionInput{
			Now:  baseNow,
			Mode: "quiet",
		})
		if dec.Allow || dec.Kind != "none" || dec.Reason != "" {
			t.Fatalf("quiet mode got %+v, want Allow=false Kind=none Reason=\"\"", dec)
		}
	})

	t.Run("深夜22点至次日8点不允许并给出次日08点延迟", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			now    time.Time
			expect bool
		}{
			{"21:59 UTC+8 允许", time.Date(2027, 1, 2, 21, 59, 0, 0, cst), true},
			{"22:00 UTC+8 禁止", time.Date(2027, 1, 2, 22, 0, 0, 0, cst), false},
			{"23:30 UTC+8 禁止", time.Date(2027, 1, 2, 23, 30, 0, 0, cst), false},
			{"00:00 跨天零点禁止", time.Date(2027, 1, 3, 0, 0, 0, 0, cst), false},
			{"07:59 UTC+8 禁止", time.Date(2027, 1, 3, 7, 59, 0, 0, cst), false},
			{"08:00 UTC+8 允许", time.Date(2027, 1, 3, 8, 0, 0, 0, cst), true},
		} {
			dec := evaluateAttention(attentionInput{Now: tc.now, Mode: "normal"})
			if dec.Allow != tc.expect {
				t.Fatalf("%s: got Allow=%v (%+v), want %v", tc.name, dec.Allow, dec, tc.expect)
			}
			if !dec.Allow && (dec.Kind != "none" || dec.Reason != "" || dec.DeferUntil <= 0) {
				t.Fatalf("%s: disallowed decision invalid: %+v", tc.name, dec)
			}
			if dec.Allow && (dec.Kind == "none" || strings.TrimSpace(dec.Reason) == "") {
				t.Fatalf("%s: allowed decision missing reason/kind: %+v", tc.name, dec)
			}
		}
	})

	t.Run("时区与跨天按UTC+8本地时间判定22至08点", func(t *testing.T) {
		// 14:00 UTC == 22:00 UTC+8 -> 静默
		utcLate := time.Date(2027, 1, 2, 14, 0, 0, 0, time.UTC)
		decLate := evaluateAttention(attentionInput{Now: utcLate, Mode: "normal"})
		if decLate.Allow || decLate.Kind != "none" || decLate.DeferUntil != 10*time.Hour {
			t.Fatalf("14:00 UTC (22:00 UTC+8) got %+v, want blocked with 10h defer", decLate)
		}
		// 23:59 UTC == 次日 07:59 UTC+8 -> 静默，距 08:00 仅 1 分钟
		utcEarly := time.Date(2027, 1, 2, 23, 59, 0, 0, time.UTC)
		decEarly := evaluateAttention(attentionInput{Now: utcEarly, Mode: "normal"})
		if decEarly.Allow || decEarly.Kind != "none" || decEarly.DeferUntil != time.Minute {
			t.Fatalf("23:59 UTC (07:59 UTC+8) got %+v, want blocked with 1m defer", decEarly)
		}
		// 00:00 UTC == 08:00 UTC+8 -> 允许
		utcOpen := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
		decOpen := evaluateAttention(attentionInput{Now: utcOpen, Mode: "normal"})
		if !decOpen.Allow || decOpen.Reason == "" {
			t.Fatalf("00:00 UTC (08:00 UTC+8) got %+v, want allowed", decOpen)
		}
	})

	t.Run("通话会议录音均不允许", func(t *testing.T) {
		for _, in := range []attentionInput{
			{Now: baseNow, Mode: "normal", InCall: true},
			{Now: baseNow, Mode: "normal", Meeting: true},
			{Now: baseNow, Mode: "active", Recording: true},
		} {
			dec := evaluateAttention(in)
			if dec.Allow || dec.Kind != "none" || dec.Reason != "" || dec.DeferUntil <= 0 {
				t.Fatalf("busy input %+v got %+v", in, dec)
			}
		}
	})

	t.Run("刚聊完不足20分钟不允许且返回剩余等待时长", func(t *testing.T) {
		dec := evaluateAttention(attentionInput{
			Now:        baseNow,
			Mode:       "normal",
			LastChatAt: baseNow.Add(-12 * time.Minute),
		})
		if dec.Allow || dec.Kind != "none" || dec.Reason != "" || dec.DeferUntil != 8*time.Minute {
			t.Fatalf("recent chat got %+v, want DeferUntil=8m", dec)
		}
		decOK := evaluateAttention(attentionInput{
			Now:        baseNow,
			Mode:       "normal",
			LastChatAt: baseNow.Add(-20 * time.Minute),
		})
		if !decOK.Allow || decOK.Reason == "" {
			t.Fatalf("chat >=20m ago should allow, got %+v", decOK)
		}
	})

	t.Run("上一次主动未回应时暂停不允许", func(t *testing.T) {
		dec := evaluateAttention(attentionInput{
			Now:                     baseNow,
			Mode:                    "active",
			LastProactiveUnanswered: true,
		})
		if dec.Allow || dec.Kind != "none" || dec.Reason != "" {
			t.Fatalf("unanswered proactive got %+v", dec)
		}
	})

	t.Run("上次主动不足4小时不允许", func(t *testing.T) {
		dec := evaluateAttention(attentionInput{
			Now:             baseNow,
			Mode:            "normal",
			LastProactiveAt: baseNow.Add(-3*time.Hour - 30*time.Minute),
		})
		if dec.Allow || dec.Kind != "none" || dec.DeferUntil != 30*time.Minute {
			t.Fatalf("proactive <4h got %+v, want DeferUntil=30m", dec)
		}
	})

	t.Run("当天已达2次上限不允许", func(t *testing.T) {
		dec := evaluateAttention(attentionInput{
			Now:            baseNow,
			Mode:           "active",
			TodayProactive: 2,
		})
		if dec.Allow || dec.Kind != "none" || dec.Reason != "" || dec.DeferUntil <= 0 {
			t.Fatalf("daily cap got %+v", dec)
		}
	})

	t.Run("深度专注满50分钟且空闲允许一次focus_care，其余专注保持安静", func(t *testing.T) {
		// 专注 30 分钟 -> 安静
		decShort := evaluateAttention(attentionInput{
			Now:          baseNow,
			Mode:         "normal",
			Focus:        true,
			FocusMinutes: 30,
			IdleMinutes:  3,
		})
		if decShort.Allow || decShort.Kind != "none" || decShort.Reason != "" {
			t.Fatalf("focus 30m should stay quiet, got %+v", decShort)
		}
		// 专注 50 分钟但正在活跃操作（IdleMinutes=0）-> 安静
		decActive := evaluateAttention(attentionInput{
			Now:          baseNow,
			Mode:         "normal",
			Focus:        true,
			FocusMinutes: 50,
			IdleMinutes:  0,
		})
		if decActive.Allow || decActive.Kind != "none" {
			t.Fatalf("focus 50m without idle should stay quiet, got %+v", decActive)
		}
		// 专注 50 分钟且空闲 -> 允许 focus_care
		decCare := evaluateAttention(attentionInput{
			Now:          baseNow,
			Mode:         "normal",
			Focus:        true,
			FocusMinutes: 50,
			IdleMinutes:  2,
		})
		if !decCare.Allow || decCare.Kind != "focus_care" || decCare.Reason != "你已经盯了很久了，喝口水？" {
			t.Fatalf("focus 50m + idle got %+v", decCare)
		}
	})

	t.Run("正常档有具体且非隐私推断由头", func(t *testing.T) {
		decEvening := evaluateAttention(attentionInput{
			Now:  time.Date(2027, 1, 2, 19, 30, 0, 0, cst),
			Mode: "normal",
		})
		if !decEvening.Allow || decEvening.Kind != "evening_check" || strings.TrimSpace(decEvening.Reason) == "" {
			t.Fatalf("evening check got %+v", decEvening)
		}
		// 确保不含隐私情绪猜测词
		for _, forbidden := range []string{"我猜你", "你在哭", "和别人聊天"} {
			if strings.Contains(decEvening.Reason, forbidden) {
				t.Fatalf("reason leaked forbidden phrase %q: %q", forbidden, decEvening.Reason)
			}
		}
		// 外部正忙提示应延后
		decBusy := evaluateAttention(attentionInput{
			Now:          baseNow,
			Mode:         "normal",
			UserBusyHint: true,
		})
		if decBusy.Allow || decBusy.Kind != "none" || decBusy.Reason != "" {
			t.Fatalf("UserBusyHint should defer, got %+v", decBusy)
		}
	})
}

func TestMapForegroundToAttentionHint(t *testing.T) {
	// nil / 不可用不猜测
	if busy, idle := mapForegroundToAttentionHint(nil); busy || idle != 0 {
		t.Fatalf("nil screen got busy=%v idle=%d", busy, idle)
	}
	if busy, idle := mapForegroundToAttentionHint(&host.ForegroundStatus{Available: false, Reason: "denied"}); busy || idle != 0 {
		t.Fatalf("unavailable screen got busy=%v idle=%d", busy, idle)
	}
	// 全屏活跃 -> 忙
	s10 := 10.0
	if busy, idle := mapForegroundToAttentionHint(&host.ForegroundStatus{Available: true, AppName: "Code", FullScreen: true, IdleSeconds: &s10}); !busy || idle != 0 {
		t.Fatalf("fullscreen active got busy=%v idle=%d", busy, idle)
	}
	// 非全屏空闲 6 分钟 -> 不忙且 idleMinutes=6
	s360 := 360.0
	if busy, idle := mapForegroundToAttentionHint(&host.ForegroundStatus{Available: true, AppName: "Code", FullScreen: false, IdleSeconds: &s360}); busy || idle != 6 {
		t.Fatalf("idle 6m got busy=%v idle=%d", busy, idle)
	}
	// 单次合并到 attentionInput 后，用户正忙会拦截，空闲则放行
	cst := time.FixedZone("UTC+8", 8*3600)
	base := attentionInput{Now: time.Date(2027, 1, 2, 15, 0, 0, 0, cst), Mode: "normal"}
	inBusy := applyForegroundHint(base, &host.ForegroundStatus{Available: true, AppName: "Code", FullScreen: true, IdleSeconds: &s10})
	if dec := evaluateAttention(inBusy); dec.Allow {
		t.Fatalf("fullscreen active hint should block attention: %+v", dec)
	}
	inIdle := applyForegroundHint(base, &host.ForegroundStatus{Available: true, AppName: "Code", FullScreen: false, IdleSeconds: &s360})
	if dec := evaluateAttention(inIdle); !dec.Allow || dec.Reason == "" {
		t.Fatalf("idle hint should allow attention: %+v", dec)
	}
}

func TestContactLedgerAttentionIntegration(t *testing.T) {
	cst := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2027, 1, 2, 15, 0, 0, 0, cst)
	l := &contactLedger{
		path: filepath.Join(t.TempDir(), "book.json"),
		now:  func() time.Time { return now },
	}
	if err := l.configure("session", "alice", activePrefs(), false); err != nil {
		t.Fatal(err)
	}

	// 1. 注入刚聊完 5 分钟的上下文：greeting 被 A1 拦截，不占额度、不写未读卡、记录下次可评估时间。
	lastChat := now.Add(-5 * time.Minute)
	l.attentionCtx = func() attentionContext {
		return attentionContext{LastChatAt: lastChat}
	}
	if _, ok := l.reserve("greeting", "g-recent-chat", "card"); ok {
		t.Fatal("greeting should be deferred when user just chatted 5m ago")
	}
	if nextAt := l.nextAttentionEvalAt(); nextAt != now.Add(15*time.Minute).UnixMilli() {
		t.Fatalf("nextAttentionEvalAt = %d, want %d", nextAt, now.Add(15*time.Minute).UnixMilli())
	}
	st, err := l.status()
	if err != nil || st.Unread != nil {
		t.Fatalf("deferred greeting must not create unread card: st=%+v err=%v", st, err)
	}

	// 2. 用户主动设定的 reminder 不受 A1 主动规则拦截。
	if _, ok := l.reserve("reminder", "user-rem-1", "notification"); !ok {
		t.Fatal("user-initiated reminder must not be blocked by proactive attention")
	}

	// 3. 20 分钟后再次触发新 occurrence：A1 放行且携带非空由头，且前次被拦未占今日额度。
	now = now.Add(20 * time.Minute)
	r, ok := l.reserve("greeting", "g-after-gap", "card")
	if !ok {
		t.Fatal("greeting after 20m chat gap should be allowed")
	}
	if dec := l.lastAttentionDecision(); !dec.Allow || dec.Reason == "" || dec.Kind == "none" {
		t.Fatalf("expected valid attention decision, got %+v", dec)
	}
	if !l.mark(r.ContactIDs, "posted") {
		t.Fatal("failed to mark allowed greeting posted")
	}

	// 4. 可注入自定义 attention 拦截主动 call，不占额度。
	customCalled := false
	l.attention = func(in attentionInput) attentionDecision {
		customCalled = true
		return attentionDecision{Allow: false, Kind: "none", DeferUntil: 45 * time.Minute}
	}
	now = now.Add(5 * time.Hour)
	l.mark(r.ContactIDs, "accepted")
	if _, ok := l.reserve("call", "c-custom-blocked", "card"); ok || !customCalled {
		t.Fatalf("custom attention should block proactive call (called=%v, ok=%v)", customCalled, ok)
	}
	if nextAt := l.nextAttentionEvalAt(); nextAt != now.Add(45*time.Minute).UnixMilli() {
		t.Fatalf("custom defer nextAttentionEvalAt = %d, want %d", nextAt, now.Add(45*time.Minute).UnixMilli())
	}
}

func TestContactLedgerAttentionRecheck(t *testing.T) {
	now := time.Date(2027, 1, 2, 21, 59, 45, 0, attentionDefaultZone)
	l := testLedger(t, &now)
	ctx := attentionContext{Focus: true, FocusMinutes: 55, IdleMinutes: 3}
	l.attentionCtx = func() attentionContext { return ctx }
	expectContact(t, l, "bubble", "focused", "overlay", false)
	ctx = attentionContext{}
	first := expectContact(t, l, "bubble", "before-chat", "overlay", true)
	ctx.LastChatAt = now
	if l.mark(first.ContactIDs, "posted") {
		t.Fatal("chat started between reservation and delivery")
	}
	ctx = attentionContext{}
	second := expectContact(t, l, "bubble", "before-quiet", "overlay", true)
	now = now.Add(15 * time.Second)
	if l.mark(second.ContactIDs, "posted") {
		t.Fatal("posted after quiet hours began")
	}
	rem := expectContact(t, l, "reminder", "explicit", "notification", true)
	if !l.mark(rem.ContactIDs, "posted") {
		t.Fatal("applied proactive policy to a user reminder")
	}
	now = now.Add(10 * time.Hour)
	l.attention = func(attentionInput) attentionDecision {
		return attentionDecision{Allow: true, Kind: "return_greeting", Reason: " "}
	}
	expectContact(t, l, "greeting", "empty", "card", false)
	l.attention = nil
	expectContact(t, l, "greeting", "morning", "card", true)
}
