package screens

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
)

func TestIsAndroidHost(t *testing.T) {
	if runtime.GOOS != "android" {
		if isAndroidHost(nil) {
			t.Fatal("nil deps should not be android host on desktop")
		}
		ctrl := appstate.NewAppController(appstate.ControllerOptions{
			KV:      &screenMemKV{},
			DataDir: t.TempDir(),
			Desktop: &appstate.DesktopHostHooks{PlatformName: "linux"},
		})
		defer ctrl.Close()
		if isAndroidHost(&Deps{Ctrl: ctrl}) {
			t.Fatal("linux desktop should not be android host")
		}
		ctrl.Desktop.PlatformName = "android"
		if !isAndroidHost(&Deps{Ctrl: ctrl}) {
			t.Fatal("PlatformName=android should be detected as android host")
		}
	}
}

func TestFormatMusicTotalSize(t *testing.T) {
	cases := map[string]string{
		"":        "0 B",
		"0":       "0 B",
		"invalid": "0 B",
		"512":     "512 B",
		"2048":    "2 KB",
	}
	for in, want := range cases {
		if got := formatMusicTotalSize(in); got != want {
			t.Errorf("formatMusicTotalSize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUsageHasMore(t *testing.T) {
	if usageHasMore(0, 0, 0, 30) {
		t.Fatal("empty list must not have more")
	}
	if usageHasMore(10, 10, 10, 30) {
		t.Fatal("loaded == total must not have more")
	}
	if !usageHasMore(30, 30, 65, 30) {
		t.Fatal("loaded < total must have more")
	}
	if !usageHasMore(30, 30, 0, 30) {
		t.Fatal("full page without total must have more")
	}
	if usageHasMore(12, 12, 0, 30) {
		t.Fatal("partial page without total must not have more")
	}
}

func TestFormatModelPricingSummary(t *testing.T) {
	f := func(v float64) *float64 { return &v }

	gotToken := formatModelPricingSummary(cloudapi.ModelPricing{
		InputTokenCreditPrice:  f(500),
		OutputTokenCreditPrice: f(1500),
	})
	if gotToken != "入 0.5 / 出 1.5 积分/千 tokens" {
		t.Fatalf("token pricing = %q", gotToken)
	}

	gotChars := formatModelPricingSummary(cloudapi.ModelPricing{
		CreditPerMillionChars: f(2000),
	})
	if gotChars != "2 积分/千字符" {
		t.Fatalf("char pricing = %q", gotChars)
	}

	gotReq := formatModelPricingSummary(cloudapi.ModelPricing{
		CreditCost: f(15),
	})
	if gotReq != "15 积分/次 ≈ 0.15 元" {
		t.Fatalf("per-request pricing = %q", gotReq)
	}

	if got := formatModelPricingSummary(cloudapi.ModelPricing{}); got != "未配置价格" {
		t.Fatalf("empty pricing = %q, want 未配置价格", got)
	}
}

func TestFormatReminderWhenAndFailureReason(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	if got := formatReminderWhen("2026-12-26T03:26:00Z", cst); got != "12-26 11:26 CST" {
		t.Fatalf("RFC3339 Z -> CST = %q, want 12-26 11:26 CST", got)
	}
	if got := formatReminderWhen("2026-12-26T03:26:00Z", time.UTC); got != "12-26 03:26 UTC" {
		t.Fatalf("RFC3339 Z -> UTC = %q, want 12-26 03:26 UTC", got)
	}
	if got := formatReminderWhen("2026-12-26 09:15:00", cst); got != "12-26 09:15 CST" {
		t.Fatalf("naive local -> CST = %q, want 12-26 09:15 CST", got)
	}
	if got := formatReminderWhen("bad-ts", cst); got != "bad-ts" {
		t.Fatalf("unparseable timestamp = %q, want bad-ts", got)
	}

	if got := reminderFailureReason("notification was not shown (system refused or notification service unavailable)"); !strings.Contains(got, "系统未显示通知") {
		t.Fatalf("failure reason for not shown = %q", got)
	}
	if got := reminderFailureReason("missed delivery window expired: timeout"); !strings.Contains(got, "补发窗口") {
		t.Fatalf("failure reason for missed window = %q", got)
	}
	if got := reminderFailureReason(""); !strings.Contains(got, "通知未能送达") {
		t.Fatalf("failure reason for empty = %q", got)
	}
}

func TestSortProductsByPrice(t *testing.T) {
	dp := func(v float64) *float64 { return &v }
	in := []cloudapi.Product{
		{ID: "1", Name: "基础", Price: 9.90, Credits: "120"},
		{ID: "2", Name: "高级", Price: 29.90, Credits: "500"},
		{ID: "3", Name: "标准", Price: 25.00, DisplayPrice: dp(19.90), Credits: "300"},
		{ID: "4", Name: "旗舰", Price: 39.90, Credits: "800"},
		{ID: "5", Name: "基础加量", Price: 9.90, Credits: "150"},
	}
	sorted := sortProductsByPrice(in)
	wantIDs := []string{"1", "5", "3", "2", "4"}
	for i, w := range wantIDs {
		if sorted[i].ID.String() != w {
			t.Fatalf("sorted[%d].ID = %s, want %s (full=%+v)", i, sorted[i].ID, w, sorted)
		}
	}
	// Verify input slice was not mutated.
	if in[1].ID.String() != "2" || in[2].ID.String() != "3" {
		t.Fatal("sortProductsByPrice must not mutate input slice")
	}
}
