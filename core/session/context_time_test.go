package session

import (
	"strings"
	"testing"
	"time"
)

func TestCurrentTimePromptFixedDates(t *testing.T) {
	t.Run("2026-12-19 00:45 CST 与对应 UTC 一致", func(t *testing.T) {
		cst := time.Date(2026, 12, 19, 0, 45, 0, 0, beijingLocation)
		utc := time.Date(2026, 12, 18, 16, 45, 0, 0, time.UTC)

		gotCST := CurrentTimePrompt(cst)
		gotUTC := CurrentTimePrompt(utc)
		if gotCST != gotUTC {
			t.Fatalf("time prompts differ: %s vs %s", gotCST, gotUTC)
		}
		t.Logf("2026-12-19 sample:\n%s", gotCST)

		assertContains(t, gotCST, timeContextHeader)
		assertContains(t, gotCST, "当前时间：2026-12-19 00:45 星期六（北京时间 UTC+8）。")
		assertContains(t, gotCST, "今天没有节日或节气。")
		assertContains(t, gotCST, "农历：二〇二六年冬月十一。")
		assertContains(t, gotCST, "下一个节气：冬至（2026-12-22，还有 3 天）。")
		assertContains(t, gotCST, "下一个节日：冬至（2026-12-22，还有 3 天）。")
	})

	t.Run("2026-12-25 圣诞节", func(t *testing.T) {
		got := CurrentTimePrompt(time.Date(2026, 12, 25, 10, 30, 0, 0, beijingLocation))
		t.Logf("2026-12-25 sample:\n%s", got)

		assertContains(t, got, "当前时间：2026-12-25 10:30 星期五（北京时间 UTC+8）。")
		assertContains(t, got, "今天是节日：圣诞节。")
		assertContains(t, got, "农历：二〇二六年冬月十七。")
		assertContains(t, got, "下一个节气：小寒（2027-01-05，还有 11 天）。")
		assertContains(t, got, "下一个节日：元旦节（2027-01-01，还有 7 天）。")
	})

	t.Run("2026-02-17 春节", func(t *testing.T) {
		got := CurrentTimePrompt(time.Date(2026, 2, 17, 9, 0, 0, 0, beijingLocation))
		t.Logf("2026-02-17 sample:\n%s", got)

		assertContains(t, got, "当前时间：2026-02-17 09:00 星期二（北京时间 UTC+8）。")
		assertContains(t, got, "今天是节日：春节。")
		assertContains(t, got, "农历：二〇二六年正月初一。")
		assertContains(t, got, "下一个节气：雨水（2026-02-18，还有 1 天）。")
		assertContains(t, got, "下一个节日：雨水（2026-02-18，还有 1 天）。")
	})

	t.Run("2026-04-05 清明当天", func(t *testing.T) {
		// 2026 年清明在 4 月 5 日凌晨（02:39 CST），分别覆盖当天交节前与交节后。
		early := CurrentTimePrompt(time.Date(2026, 4, 5, 0, 30, 0, 0, beijingLocation))
		t.Logf("2026-04-05 early sample:\n%s", early)
		assertContains(t, early, "当前时间：2026-04-05 00:30 星期日（北京时间 UTC+8）。")
		assertContains(t, early, "今天是节气：清明。")
		assertContains(t, early, "下一个节气：清明（2026-04-05，就是今天）。")

		late := CurrentTimePrompt(time.Date(2026, 4, 5, 12, 0, 0, 0, beijingLocation))
		t.Logf("2026-04-05 late sample:\n%s", late)
		assertContains(t, late, "今天是节气：清明。")
		assertContains(t, late, "下一个节气：谷雨（2026-04-20，还有 15 天）。")
		assertContains(t, late, "下一个节日：谷雨（2026-04-20，还有 15 天）。")
	})
}

func assertContains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("%q does not contain %q", got, want)
	}
}
