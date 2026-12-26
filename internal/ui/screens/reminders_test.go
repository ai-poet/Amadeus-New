package screens

import (
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

func TestReminderHelpers(t *testing.T) {
	ts := "2026-12-26T03:26:00Z"
	wantWhen := time.Date(2026, 12, 26, 3, 26, 0, 0, time.UTC).In(time.Local).Format("01-02 15:04 MST")

	rWaiting := system.Reminder{ID: "1", At: ts, Enabled: true}
	if got := reminderWhen(rWaiting); got != wantWhen {
		t.Fatalf("reminderWhen(At fallback) = %q, want %q", got, wantWhen)
	}
	if got := reminderStatus(rWaiting); got != "待触发" {
		t.Fatalf("reminderStatus(waiting) = %q, want 待触发", got)
	}
	if got := reminderStatusColor(rWaiting); got != theme.Amber {
		t.Fatalf("reminderStatusColor(waiting) = %v, want Amber", got)
	}

	nextTS := "2026-12-27T03:26:00Z"
	wantNext := time.Date(2026, 12, 27, 3, 26, 0, 0, time.UTC).In(time.Local).Format("01-02 15:04 MST")
	rFailed := system.Reminder{ID: "2", At: ts, NextAt: nextTS, DeliveryStatus: "failed"}
	if got := reminderWhen(rFailed); got != wantNext {
		t.Fatalf("reminderWhen(NextAt priority) = %q, want %q", got, wantNext)
	}
	if got := reminderStatus(rFailed); got != "送达失败" {
		t.Fatalf("reminderStatus(failed) = %q, want 送达失败", got)
	}
	if got := reminderStatusColor(rFailed); got != theme.Crimson {
		t.Fatalf("reminderStatusColor(failed) = %v, want Crimson", got)
	}

	rFired := system.Reminder{ID: "3", At: ts, LastFiredAt: ts, DeliveryStatus: "delivered"}
	if got := reminderStatus(rFired); got != "已触发" {
		t.Fatalf("reminderStatus(fired) = %q, want 已触发", got)
	}
}

func TestFormatModelPricingSubtitle(t *testing.T) {
	if got := formatModelPricingSubtitle(cloudapi.ModelPricing{ProviderName: "OpenAI", Description: "快速模型"}); got != "OpenAI · 快速模型" {
		t.Fatalf("subtitle both = %q", got)
	}
	if got := formatModelPricingSubtitle(cloudapi.ModelPricing{ProviderName: "OpenAI"}); got != "OpenAI" {
		t.Fatalf("subtitle provider only = %q", got)
	}
	if got := formatModelPricingSubtitle(cloudapi.ModelPricing{Description: "仅描述"}); got != "仅描述" {
		t.Fatalf("subtitle desc only = %q", got)
	}
	if got := formatModelPricingSubtitle(cloudapi.ModelPricing{}); got != "" {
		t.Fatalf("subtitle empty = %q", got)
	}
}
