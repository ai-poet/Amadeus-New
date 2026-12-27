package system

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFormatReminderNotificationVoiceTemplate(t *testing.T) {
	// Voiced mode enabled with default agent name and generic reminder title.
	title, body := FormatReminderNotification(Reminder{Title: "提醒", Body: "记得喝水"}, true, "")
	if title != "牧濑红莉栖" {
		t.Fatalf("default voiced title = %q, want 牧濑红莉栖", title)
	}
	if body != "「约定的时间到了哦：记得喝水」" {
		t.Fatalf("voiced body = %q", body)
	}

	// Custom agent name + distinct custom reminder title.
	title, body = FormatReminderNotification(Reminder{Title: "实验室例会", Body: "准备汇报资料"}, true, "红莉栖")
	if title != "红莉栖" {
		t.Fatalf("custom agent title = %q, want 红莉栖", title)
	}
	if !strings.Contains(body, "约定的时间到了哦") || !strings.Contains(body, "实验室例会") || !strings.Contains(body, "准备汇报资料") {
		t.Fatalf("voiced body with custom title = %q", body)
	}

	// Custom title already embedded in body is not duplicated.
	_, body = FormatReminderNotification(Reminder{Title: "喝水", Body: "记得喝水"}, true, "牧濑红莉栖")
	if body != "「约定的时间到了哦：记得喝水」" {
		t.Fatalf("duplicate title should not repeat: %q", body)
	}

	// Voiced mode disabled restores generic original title & body verbatim.
	title, body = FormatReminderNotification(Reminder{Title: "提醒", Body: "记得喝水"}, false, "牧濑红莉栖")
	if title != "提醒" || body != "记得喝水" {
		t.Fatalf("disabled voice = (%q, %q), want (提醒, 记得喝水)", title, body)
	}
}

func TestReminderServiceNotifyVoiceToggle(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	host := &fakeHost{}
	var voiceOn atomic.Bool
	voiceOn.Store(true)

	svc := NewReminderService(ReminderOptions{
		Host:        host,
		Path:        filepath.Join(t.TempDir(), "reminders.json"),
		Now:         clock.Now,
		After:       clock.After,
		NotifyVoice: voiceOn.Load,
		AgentName:   func() string { return "牧濑红莉栖" },
	})
	defer svc.Close()
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start()

	if _, err := svc.Create(CreateInput{Body: "喝 Dr Pepper", InMinutes: intPtr(5)}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(5 * time.Minute)
	notifs := host.list()
	if len(notifs) != 1 || notifs[0].Title != "牧濑红莉栖" || !strings.Contains(notifs[0].Body, "约定的时间到了哦") || !strings.Contains(notifs[0].Body, "喝 Dr Pepper") {
		t.Fatalf("expected voiced notification, got %+v", notifs)
	}

	// Turning notifyVoice off immediately restores plain reminder text.
	voiceOn.Store(false)
	if _, err := svc.Create(CreateInput{Title: "提醒", Body: "休息眼睛", InMinutes: intPtr(5)}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(5 * time.Minute)
	notifs = host.list()
	if len(notifs) != 2 || notifs[1].Title != "提醒" || notifs[1].Body != "休息眼睛" {
		t.Fatalf("expected plain notification after disabling notifyVoice, got %+v", notifs)
	}
}

func TestFormatReminderNotificationRespectsBodyLimit(t *testing.T) {
	// A max-length title plus max-length body must not exceed maxBodyRunes once
	// wrapped in 「…」; Android caps a notification text at 400 chars.
	longTitle := strings.Repeat("实", maxTitleRunes)
	longBody := strings.Repeat("验", maxBodyRunes)
	_, body := FormatReminderNotification(Reminder{Title: longTitle, Body: longBody}, true, "")
	if n := utf8.RuneCountInString(body); n > maxBodyRunes {
		t.Fatalf("voiced body has %d runes, want <= %d", n, maxBodyRunes)
	}
	if !strings.HasPrefix(body, "「约定的时间到了哦：") || !strings.HasSuffix(body, "」") {
		t.Fatalf("voiced body lost its template: %q", body)
	}

	// Title-only reminder whose title is max length also stays bounded.
	_, body = FormatReminderNotification(Reminder{Title: longTitle, Body: ""}, true, "")
	if n := utf8.RuneCountInString(body); n > maxBodyRunes || !strings.HasSuffix(body, "」") {
		t.Fatalf("title-only voiced body = %d runes (%q)", n, body)
	}

	// Title that already fits: full title is preserved and the body is clipped
	// with rune boundaries intact.
	_, body = FormatReminderNotification(Reminder{Title: "喝水", Body: longBody}, true, "")
	if n := utf8.RuneCountInString(body); n > maxBodyRunes || !strings.Contains(body, "喝水") || !strings.HasSuffix(body, "」") {
		t.Fatalf("clipped voiced body = %d runes", n)
	}

	// Empty title and body falls back to the short reminder line.
	_, body = FormatReminderNotification(Reminder{Title: "提醒", Body: ""}, true, "")
	if body != "「约定的时间到了哦，别忘了。」" {
		t.Fatalf("empty reminder voiced body = %q", body)
	}
}
