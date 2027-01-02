package main

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

type QuoteProjection = host.QuoteProjection

type quoteState struct {
	profile         string
	redacted        bool
	bindingRevision uint64
	alarmRevision   uint64
	alarmOccurrence string
	input           uint64
	timer           *time.Timer
	authUntil       int64
	notification    string
	title           string
	owners          map[string]string
	retired         map[string]bool
}

func quoteText(s string) string {
	return truncateRunes(strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf) }), " "), 160)
}

func (s StageSnapshot) validQuote(now time.Time) bool {
	q := s.Quote
	return q.Subject != "" && q.Subject == s.Subject && q.Revision > 0 && q.OccurrenceID != "" && q.Text != "" && q.ExpiresAt > now.UnixMilli()
}

// Serialize all producers with StageStateHub. In particular, a stale timer
// cannot withdraw a replacement notification that reused its business ID.
func (h *StageStateHub) projectLocked(q QuoteProjection, notification string) {
	prev := h.snap.Quote
	if h.quotes.timer != nil {
		h.quotes.timer.Stop()
	}
	if id := h.quotes.notification; id != "" && h.cx != nil {
		h.cx.Post(func() { h.cx.CloseNotification(id) })
	}
	h.quotes.notification = ""
	h.quotes.title = ""
	if prev.Kind == "reminder" || prev.Kind == "call" {
		h.snap.ReminderText = ""
	}
	if prev.Kind == "subtitle" && prev.OccurrenceID != "" && prev.OccurrenceID != q.OccurrenceID {
		if h.quotes.retired == nil {
			h.quotes.retired = map[string]bool{}
		}
		h.quotes.retired[prev.OccurrenceID] = true
	}
	q.Subject = h.snap.Subject
	q.Revision = max(prev.Revision+1, uint64(h.now().UnixMicro()))
	if h.quotes.redacted {
		if q.Kind == "call" {
			q.Text = "有一通来电"
		} else {
			q.Text = ""
		}
		q.Redacted = true
	}
	q.Text = quoteText(q.Text)
	if q.ExpiresAt > h.quotes.authUntil {
		q.ExpiresAt = h.quotes.authUntil
	}
	if q.Subject == "" || q.Text == "" || q.OccurrenceID == "" || q.ExpiresAt <= h.now().UnixMilli() {
		q = QuoteProjection{Subject: q.Subject, Revision: q.Revision, Kind: "clear"}
	} else {
		h.quotes.notification = notification
		h.quotes.timer = time.AfterFunc(time.UnixMilli(q.ExpiresAt).Sub(h.now()), func() { h.clearQuote(q.Revision) })
	}
	h.snap.Quote = q
}

func (h *StageStateHub) quoteChangedLocked() QuoteProjection {
	next, listeners := h.snap, h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	if h.emit != nil {
		h.emit("quote.changed", next.Quote)
	}
	return next.Quote
}
func (h *StageStateHub) clearQuote(rev uint64) {
	h.mu.Lock()
	if h.snap.Quote.Revision != rev {
		h.mu.Unlock()
		return
	}
	if h.snap.Quote.Kind == "call" && h.onCall != nil {
		h.onCall(h.snap.Quote.OccurrenceID, false)
	}
	h.snap.ReminderText = ""
	h.snap.Subtitle = ""
	h.projectLocked(QuoteProjection{}, "")
	h.quoteChangedLocked()
}

func (h *StageStateHub) syncQuote(in QuoteProjection) QuoteProjection {
	h.mu.Lock()
	now := h.now().UnixMilli()
	if len(in.Profile) > 64 || in.Revision <= h.quotes.input || len(in.Subject) > 128 || len(in.OccurrenceID) > 160 || in.Kind != "bind" && in.Subject != h.snap.Subject {
		h.mu.Unlock()
		return QuoteProjection{}
	}
	h.quotes.input = in.Revision
	switch in.Kind {
	case "bind":
		if h.quotes.profile != in.Profile {
			h.snap.LastChatAt = time.Time{}
		}
		h.snap.TodayCard = false
		h.snap.Subject = in.Subject
		h.quotes.profile = in.Profile
		h.quotes.redacted = in.Redacted
		h.quotes.alarmRevision = 0
		h.quotes.alarmOccurrence = ""
		if in.ExpiresAt <= now {
			h.snap.Subject = ""
		}
		h.quotes.authUntil = in.ExpiresAt
		h.snap.Subtitle, h.snap.ReminderText = "", ""
		h.snap.clearDaily()
		h.snap.Focus = false
		h.snap.FocusSessions, h.snap.FocusMinutes, h.snap.FocusPhase = 0, 0, ""
		h.projectLocked(QuoteProjection{}, "")
		h.quotes.retired = map[string]bool{}
	case "clear":
		h.snap.Subtitle, h.snap.ReminderText = "", ""
		h.snap.clearDaily()
		h.projectLocked(QuoteProjection{}, "")
	case "subtitle":
		if h.quotes.redacted || (h.snap.Quote.Kind == "call" && h.snap.validQuote(h.now())) {
			h.mu.Unlock()
			return QuoteProjection{}
		}
		if h.quotes.retired[in.OccurrenceID] || in.ExpiresAt <= now || in.ExpiresAt > now+int64((20*time.Minute)/time.Millisecond) {
			h.mu.Unlock()
			return QuoteProjection{}
		}
		h.projectLocked(QuoteProjection{Kind: "subtitle", OccurrenceID: in.OccurrenceID, Text: in.Text, ExpiresAt: in.ExpiresAt}, "")
	default:
		h.mu.Unlock()
		return QuoteProjection{}
	}
	if in.Kind == "bind" || in.Kind == "clear" {
		h.quotes.bindingRevision = h.snap.Quote.Revision
	}
	return h.quoteChangedLocked()
}

func (h *StageStateHub) localQuote(kind, id, text string, ttl time.Duration) QuoteProjection {
	return h.localNotice(kind, id, "Amadeus", text, ttl)
}

func (h *StageStateHub) localNotice(kind, id, title, text string, ttl time.Duration) QuoteProjection {
	return h.contactNotice(kind, id, title, text, ttl, host.ContactIDs{})
}
func (h *StageStateHub) quoteAlarmID() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.quotes.alarmOccurrence
}
func (h *StageStateHub) contactNotice(kind, id, title, text string, ttl time.Duration, ids host.ContactIDs) QuoteProjection {
	h.mu.Lock()
	// Do not replace a ringing occurrence while the OS has yet to
	// acknowledge it. Its original notification ID must remain live.
	if h.snap.Quote.Kind == "call" && h.snap.validQuote(h.now()) {
		h.mu.Unlock()
		return QuoteProjection{}
	}
	if kind == "reminder" && strings.HasPrefix(id, "amadeus:reminder:") && h.quotes.owners[id] != h.snap.Subject {
		h.mu.Unlock()
		return QuoteProjection{}
	}
	occurrence := fmt.Sprintf("%d-%d", h.now().UnixMilli(), h.snap.Quote.Revision+1)
	q := QuoteProjection{Kind: kind, Text: text, OccurrenceID: occurrence, ExpiresAt: h.now().Add(ttl).UnixMilli()}
	if kind == "call" {
		q.InvitationID = occurrence
		q.ActionID = "answer-" + occurrence
	}
	if ids.OccurrenceID != "" {
		q.OccurrenceID = ids.OccurrenceID
		q.InvitationID = ids.InvitationID
		q.ActionID = ids.ActionID
	}
	h.projectLocked(q, id)
	if h.snap.validQuote(h.now()) {
		h.quotes.title = quoteText(title)
		if h.snap.Quote.Redacted {
			h.quotes.title = "Amadeus"
		}
		h.snap.ReminderText = h.snap.Quote.Text
		h.snap.ReminderAt = h.now()
	}
	return h.quoteChangedLocked()
}

func (h *ScopeHost) SyncQuote(in host.QuoteProjection) host.QuoteProjection {
	h.mu.RLock()
	hub := h.stageHub
	h.mu.RUnlock()
	if hub == nil {
		return QuoteProjection{}
	}
	q := hub.syncQuote(in)
	if q.Revision > 0 && (in.Kind == "bind" || in.Kind == "clear") {
		h.syncCurrentQuoteBinding()
		if in.Kind == "bind" && h.contacts != nil {
			_ = h.contacts.configure(q.Subject, in.Profile, host.ContactPrefs{}, false)
		}
	}
	return q
}

// Repeat only the last binding on a late Android handshake. A quote or
// invitation may already have a newer revision and must not be replayed.
func (h *StageStateHub) quoteBinding() QuoteProjection {
	h.mu.RLock()
	defer h.mu.RUnlock()
	b := QuoteProjection{Kind: "bind", Revision: h.quotes.bindingRevision, Redacted: true}
	if h.snap.Subject != "" && h.quotes.authUntil > h.now().UnixMilli() {
		b.Profile = h.quotes.profile
		b.Subject, b.ExpiresAt, b.Redacted = h.snap.Subject, h.quotes.authUntil, h.quotes.redacted
	}
	return b
}

func (h *ScopeHost) syncCurrentQuoteBinding() {
	hub := h.quoteHub()
	if hub == nil || !h.HasAndroidHost() {
		return
	}
	if b := hub.quoteBinding(); b.Revision != 0 {
		_ = h.callAndroidHost("quote.sync", b, nil)
	}
}

func (h *ScopeHost) revokeQuotes() {
	h.mu.RLock()
	hub := h.stageHub
	h.mu.RUnlock()
	if hub == nil {
		return
	}
	hub.mu.Lock()
	prev := hub.snap.Subject
	hub.snap.Subject = ""
	hub.snap.LastChatAt = time.Time{}
	hub.snap.Subtitle, hub.snap.ReminderText = "", ""
	hub.snap.clearDaily()
	hub.projectLocked(QuoteProjection{}, "")
	hub.quotes.bindingRevision = hub.snap.Quote.Revision
	q := hub.quoteChangedLocked()
	if prev != "" && hub.emit != nil {
		hub.emit("quote.revoked", QuoteProjection{Subject: prev, Revision: q.Revision, Kind: "clear"})
	}
	if h.HasAndroidHost() {
		go h.syncCurrentQuoteBinding()
	}
}

func (h *ScopeHost) quoteHub() *StageStateHub {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.stageHub
}
func (h *ScopeHost) quoteSubject() string {
	return h.quoteHub().Snapshot().Subject
}
func (h *ScopeHost) ownReminder(id, subject string) {
	hub := h.quoteHub()
	if hub == nil || subject == "" {
		return
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.quotes.owners == nil {
		hub.quotes.owners = map[string]string{}
	}
	if hub.snap.Subject == subject {
		hub.quotes.owners["amadeus:reminder:"+id] = subject
	}
}
func (h *ScopeHost) forgetReminder(id string) {
	hub := h.quoteHub()
	if hub == nil {
		return
	}
	hub.mu.Lock()
	key := "amadeus:reminder:" + id
	delete(hub.quotes.owners, key)
	if hub.quotes.notification == key {
		hub.projectLocked(QuoteProjection{}, "")
		hub.quoteChangedLocked()
		return
	}
	hub.mu.Unlock()
}

// AlarmManager can ring without a Go scheduler invocation. Bind its single
// native occurrence to a fresh host revision before the answer arrives.
func (h *StageStateHub) startAlarmInvitation(ev QuoteProjection, bindingRevision uint64) bool {
	h.mu.Lock()
	now := h.now().UnixMilli()
	if bindingRevision == 0 || bindingRevision != h.quotes.bindingRevision || ev.Subject == "" || ev.Subject != h.snap.Subject || ev.OccurrenceID == "" || ev.ActionID == "" || ev.InvitationID == "" ||
		ev.Revision <= h.quotes.alarmRevision || ev.ExpiresAt <= now || ev.ExpiresAt > now+60_000 ||
		ev.ExpiresAt > h.quotes.authUntil || quoteText(ev.Text) == "" {
		h.mu.Unlock()
		return false
	}
	h.quotes.alarmRevision, h.quotes.alarmOccurrence = ev.Revision, ev.OccurrenceID
	ev.Kind = "call"
	h.projectLocked(ev, "")
	h.quoteChangedLocked()
	return true
}

// The Android activity sends an affirmative answer only after keyguard dismissal.
// A route or a replayed public deep link carries no answering authority.
func (h *StageStateHub) finishInvitation(ev QuoteProjection, answer bool) bool {
	h.mu.Lock()
	q := h.snap.Quote
	expected := q.Revision
	if q.OccurrenceID == h.quotes.alarmOccurrence {
		expected = h.quotes.alarmRevision
	}
	if !h.snap.validQuote(h.now()) || q.Kind != "call" || ev.Subject != q.Subject || ev.OccurrenceID != q.OccurrenceID || ev.Revision != expected || ev.ActionID != q.ActionID || ev.InvitationID != q.InvitationID {
		h.mu.Unlock()
		return false
	}
	if h.onCall != nil {
		h.onCall(q.OccurrenceID, answer)
	}
	h.projectLocked(QuoteProjection{}, "")
	h.snap.ReminderText = ""
	next, listeners := h.snap, h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	if h.emit != nil {
		if answer {
			h.emit("quote.answered", q)
		}
		h.emit("quote.changed", next.Quote)
	}
	return true
}
