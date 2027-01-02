package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

const day = 24 * time.Hour

var contactFileMu sync.Mutex
var errContact = errors.New("contact unavailable")

type contactRecord struct {
	host.ContactIDs
	Owner, Kind, Surface, State        string
	At, Expires                        int64
	Posted, Shown, Accepted, Connected int64
}
type contactBook struct {
	High int64
	// Invalidate stale producers when a different window changes policy.
	Policy     string
	Meeting    bool
	Rows       []contactRecord
	Unanswered int
	Cooldown   int64
}
type contactLedger struct {
	path            string
	now             func() time.Time
	busy            func() bool
	bound           func(string) bool
	attention       func(attentionInput) attentionDecision
	attentionCtx    func() attentionContext
	mu              sync.Mutex // protects live policy and scheduling leases
	subject, owner  string
	prefs           host.ContactPrefs
	wake            *time.Timer
	stopBubble      context.CancelFunc
	reload          func()
	revoke          func(kind string)
	nextAttentionAt int64
	lastDecision    attentionDecision
}

func contactKey(parts ...string) string {
	h := sha256.New()
	for _, v := range parts {
		fmt.Fprintf(h, "%d:%s", len(v), v)
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:16])
}

func contactIDs(kind, key string) host.ContactIDs {
	return host.ContactIDs{OccurrenceID: contactKey(kind, key), InvitationID: contactKey("invite", kind, key), ActionID: contactKey("action", kind, key)}
}

// Every window re-reads the same device book under a file lock. Never deliver
// after a lock, decode or atomic replacement failure. No text is persisted.
func (l *contactLedger) change(fn func(*contactBook, int64)) error {
	contactFileMu.Lock()
	defer contactFileMu.Unlock()
	path, err := expandUserHomePath(l.path)
	if err != nil || path == "" {
		return errContact
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = lockBootWriter(f); err != nil {
		return err
	}
	var b contactBook
	data, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &b) != nil || b.High <= 0 {
			return errContact
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	now := l.now().UnixMilli()
	keep := b.Rows[:0]
	for _, r := range b.Rows {
		if r.Expires <= now && (r.State == "shown" || r.State == "posted") {
			r.State = "expired"
			if r.Kind == "call" || r.Kind == "greeting" {
				b.unanswered(&r, r.Expires, false)
			}
		}
		if now-r.At < (8 * day).Milliseconds() {
			keep = append(keep, r)
		}
	}
	b.Rows = keep
	fn(&b, now)
	b.High = max(b.High, now)
	return atomicWriteJSONFile(path, ".contacts-*", &b)
}

func (b *contactBook) unanswered(r *contactRecord, now int64, decline bool) {
	b.Unanswered++
	if decline {
		r.State = "declined"
		b.Cooldown = max(b.Cooldown, now+(7*day).Milliseconds())
	} else if r.Kind == "call" {
		r.State = "missed"
		b.Cooldown = max(b.Cooldown, now+(2*day).Milliseconds())
	}
}

func permits(p host.ContactPrefs, kind string, now time.Time) bool {
	if !p.Enabled || p.Mode != "normal" && p.Mode != "active" || p.Until > now.UnixMilli() {
		return false
	}
	switch kind {
	case "call":
		return p.Calls
	case "bubble":
		return p.Bubbles
	case "greeting":
		return p.Greeting
	}
	return false
}

func (l *contactLedger) policyKey() string {
	data, _ := json.Marshal(l.prefs)
	return contactKey(l.subject, string(data))
}

func (l *contactLedger) enabled(kind string) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.subject != "" && permits(l.prefs, kind, l.now())
}

func (b *contactBook) allowed(p host.ContactPrefs, kind, surface string, t time.Time) bool {
	now := t.UnixMilli()
	m := t.Hour()*60 + t.Minute()
	if !permits(p, kind, t) || now < b.High || b.Unanswered >= 2 || now < b.Cooldown || m < 480 || m >= 1320 ||
		p.Start < 0 || p.End > 1440 || m < p.Start || m >= p.End || isInQuietHours(t, p.Quiet) {
		return false
	}
	if kind == "call" && (m < 600 || m >= 1260) {
		return false
	}
	if kind != "call" && surface != "card" && surface != "notification" && !(kind == "bubble" && surface == "overlay") {
		return false
	}
	count, calls := 0, 0
	for _, r := range b.Rows {
		if r.Kind == "reminder" || r.State == "skipped" || r.State == "cancelled" && r.Posted == 0 {
			continue
		}
		age := time.Duration(now-r.At) * time.Millisecond
		if age < 4*time.Hour {
			return false
		}
		if age < day {
			count++
			if count >= 2 || surface != "card" && r.Surface != "card" || kind == "call" && r.Kind == "call" {
				return false
			}
		}
		if kind == "call" && r.Kind == "call" && age < 7*day {
			calls++
			if calls >= 2 {
				return false
			}
		}
	}
	return true
}

// Old timers can wake after suspension or a wall-clock adjustment. A new
// slot needs its own occurrence, never a catch-up of the previously armed one.
func contactTimerDue(at string, now time.Time) bool {
	due, err := time.Parse(time.RFC3339, at)
	return err == nil && !now.Before(due) && now.Sub(due) < time.Minute
}

// Reserve before any side effect. A crash or timeout leaves a charged row.
// Busy and disallowed occurrences get tombstones but never consume quota.
func (l *contactLedger) reserve(kind, key, surface string) (contactRecord, bool) {
	if l == nil {
		return contactRecord{}, true
	}
	return l.reserveChecked(kind, key, surface, l.isBusy())
}

func (l *contactLedger) isBusy() bool {
	return l != nil && l.busy != nil && l.busy()
}

func (l *contactLedger) nextAttentionEvalAt() int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nextAttentionAt
}

func (l *contactLedger) lastAttentionDecision() attentionDecision {
	if l == nil {
		return attentionDecision{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastDecision
}

// buildAttentionInputLocked 汇总账本记录与当前宿主忙闲快照，构建 A1 判断输入。
func (l *contactLedger) buildAttentionInputLocked(b *contactBook, t time.Time) attentionInput {
	now := t.UnixMilli()
	loc := t.Location()
	todayKey := t.In(loc).Format("2006-01-02")
	in := attentionInput{
		Now:      t,
		Location: loc,
		Mode:     l.prefs.Mode,
		Meeting:  b.Meeting || l.prefs.Meeting,
	}
	if l.attentionCtx != nil {
		ctx := l.attentionCtx()
		in.InCall = ctx.InCall
		in.Recording = ctx.Recording
		in.Focus = ctx.Focus
		in.FocusMinutes = ctx.FocusMinutes
		in.LastChatAt = ctx.LastChatAt
		in.IdleMinutes = ctx.IdleMinutes
		in.UserBusyHint = ctx.UserBusyHint
	}
	var latestAt int64
	hasPendingProactive := false
	for _, old := range b.Rows {
		if old.Kind == "reminder" || old.State == "skipped" || (old.State == "cancelled" && old.Posted == 0) {
			continue
		}
		if old.At > latestAt {
			latestAt = old.At
		}
		if time.UnixMilli(old.At).In(loc).Format("2006-01-02") == todayKey {
			in.TodayProactive++
		}
		if (old.Kind == "greeting" || old.Kind == "call") && (old.State == "posted" || old.State == "shown") && now < old.Expires {
			hasPendingProactive = true
		}
	}
	if latestAt > 0 {
		in.LastProactiveAt = time.UnixMilli(latestAt).In(loc)
	}
	// 与现有 D10/D19 冷却机制保持一致：两次未回应或仍处于冷却/待回应期时视为未回应暂停。
	if b.Unanswered >= 2 || hasPendingProactive || (b.Unanswered > 0 && now < b.Cooldown) {
		in.LastProactiveUnanswered = true
	}
	return in
}

func (l *contactLedger) decide(in attentionInput) attentionDecision {
	eval := l.attention
	if eval == nil {
		eval = evaluateAttention
	}
	dec := eval(in)
	// 专注中的护眼提示只作候选，绝不绕过账本的专注静默。
	if dec.Allow && (in.Focus || dec.Kind == "" || dec.Kind == "none" || strings.TrimSpace(dec.Reason) == "") {
		return attentionDecision{Kind: "none"}
	}
	return dec
}

func (l *contactLedger) reserveChecked(kind, key, surface string, busy bool) (contactRecord, bool) {
	if l == nil {
		return contactRecord{}, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	r := contactRecord{ContactIDs: contactIDs(kind, key), Owner: l.owner, Kind: kind, Surface: surface, State: "reserved"}
	ok := false
	err := l.change(func(b *contactBook, now int64) {
		t := time.UnixMilli(now).In(l.now().Location())
		for _, old := range b.Rows {
			if old.OccurrenceID == r.OccurrenceID {
				return
			}
		}
		// Do not replace an outstanding card with another unread greeting.
		if kind == "greeting" {
			for _, old := range b.Rows {
				if old.Kind == "greeting" && old.Owner == r.Owner && (old.State == "posted" || old.State == "shown") && now < old.Expires {
					busy = true
					break
				}
			}
		}
		r.At = now
		r.Expires = now + 60000
		if kind == "greeting" {
			r.Expires = now + day.Milliseconds()
		}
		// 主动气泡也走 A1。显式提醒仍只走原有规则。
		attentionBlocked := false
		if kind == "greeting" || kind == "call" || kind == "bubble" {
			dec := l.decide(l.buildAttentionInputLocked(b, t))
			l.lastDecision = dec
			l.nextAttentionAt = 0
			if !dec.Allow {
				attentionBlocked = true
				if dec.DeferUntil > 0 {
					l.nextAttentionAt = now + dec.DeferUntil.Milliseconds()
				}
			}
		}
		if attentionBlocked || busy || b.Meeting || l.prefs.Meeting || kind != "reminder" && (b.Policy != l.policyKey() || l.subject == "" || l.bound != nil && !l.bound(l.subject) || !b.allowed(l.prefs, kind, surface, t)) {
			r.State = "skipped"
		} else {
			ok = true
		}
		b.Rows = append(b.Rows, r)
	})
	return r, ok && err == nil
}

func (l *contactLedger) mark(ids host.ContactIDs, state string) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ok := false
	err := l.change(func(b *contactBook, now int64) {
		for i := range b.Rows {
			r := &b.Rows[i]
			if r.ContactIDs != ids || r.Owner != l.owner {
				continue
			}
			if r.State == state && state != "posted" {
				ok = true
				return
			}
			switch state {
			case "posted":
				if r.State != "reserved" || now >= r.Expires {
					return
				}
				// 排队期间可能跨过静默边界或开始聊天。忽略本次预留，重新核验其余账本。
				t := time.UnixMilli(now).In(l.now().Location())
				before := *b
				before.Rows = append(append([]contactRecord(nil), b.Rows[:i]...), b.Rows[i+1:]...)
				if b.Meeting || r.Kind != "reminder" && (b.Policy != l.policyKey() ||
					l.bound != nil && !l.bound(l.subject) || !before.allowed(l.prefs, r.Kind, r.Surface, t) ||
					!l.decide(l.buildAttentionInputLocked(&before, t)).Allow) {
					r.State = "skipped"
					return
				}
				r.Posted = now
			case "unknown", "skipped":
				if r.State != "reserved" && r.State != "posted" {
					return
				}
			case "shown":
				if r.State != "posted" {
					return
				}
				r.Shown = now
			case "accepted", "declined", "missed":
				if (r.Kind != "call" && r.Kind != "greeting") || r.State != "posted" && r.State != "shown" {
					return
				}
				if state == "accepted" {
					r.Accepted = now
					b.Unanswered = 0
				} else {
					b.unanswered(r, now, state == "declined")
				}
			case "connected":
				if r.State != "accepted" {
					return
				}
				r.Connected = now
			default:
				return
			}
			r.State = state
			ok = true
		}
	})
	return ok && err == nil
}

func (l *contactLedger) configure(subject, profile string, p host.ContactPrefs, resume bool) error {
	if _, _, ok := config.ParseQuietHours(p.Quiet); !ok {
		p.Enabled = false
	}
	l.mu.Lock()
	prev := l.subject
	if prev != subject {
		l.lastDecision = attentionDecision{}
		l.nextAttentionAt = 0
	}
	l.subject = subject
	l.owner = contactKey(profile)
	l.prefs = p
	if l.stopBubble != nil && (prev != subject || !permits(p, "bubble", l.now()) || p.Meeting) {
		l.stopBubble()
		l.stopBubble = nil
	}
	if l.wake != nil {
		l.wake.Stop()
		l.wake = nil
	}
	if p.Until > l.now().UnixMilli() && l.reload != nil {
		l.wake = time.AfterFunc(time.UnixMilli(p.Until).Sub(l.now()), l.reload)
	}
	var revoke []string
	err := l.change(func(b *contactBook, now int64) {
		b.Policy = l.policyKey()
		if p.Mode != "" {
			b.Meeting = p.Meeting
		}
		if resume {
			b.Unanswered = 0
			b.Cooldown = 0
		}
		for i := range b.Rows {
			r := &b.Rows[i]
			// An empty bind revokes live leases, but a delivered call must
			// still settle as missed after process loss or a profile change.
			if r.Kind == "reminder" {
				continue
			}
			if (p.Mode == "" || r.Owner != l.owner) && r.Posted != 0 {
				if r.Kind != "greeting" && (r.State == "posted" || r.State == "shown" || r.State == "unknown") {
					revoke = append(revoke, r.Kind)
				}
				continue
			}
			if prev == subject && permits(p, r.Kind, l.now()) && (!p.Meeting || r.Kind == "greeting") {
				continue
			}
			if r.State == "posted" || r.State == "shown" || r.State == "reserved" || r.State == "unknown" {
				r.State = "cancelled"
				revoke = append(revoke, r.Kind)
			}
		}
	})
	l.mu.Unlock()
	if l.revoke != nil {
		for _, k := range revoke {
			l.revoke(k)
		}
	}
	if l.reload != nil {
		l.reload()
	}
	return err
}

func (l *contactLedger) status() (out host.ContactStatus, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	err = l.change(func(b *contactBook, now int64) {
		out.Paused = b.Unanswered >= 2
		out.Cooldown = b.Cooldown
		if b.Policy != l.policyKey() || b.Meeting || !permits(l.prefs, "greeting", l.now()) {
			return
		}
		for _, r := range b.Rows {
			if r.Owner == l.owner && r.Kind == "greeting" && (r.State == "posted" || r.State == "shown") && now < r.Expires {
				out.Unread = &r.ContactIDs
				out.ExpiresAt = r.Expires
			}
		}
	})
	return
}

func (h *ScopeHost) contactAttentionContext() attentionContext {
	if h == nil {
		return attentionContext{}
	}
	snap := h.quoteHub().Snapshot()
	return attentionContext{
		InCall:       snap.InCall,
		Recording:    snap.Recording,
		Focus:        snap.Focus,
		LastChatAt:   snap.LastChatAt,
		UserBusyHint: snap.Speaking || snap.StageBusy || snap.PetBusy || h.dialogs.Load() > 0,
	}
}

func (h *ScopeHost) contactBusy() bool {
	if h.dialogs.Load() > 0 || h.quoteHub().Snapshot().IsBusyForProactive() {
		return true
	}
	for _, key := range []string{"mic", "camera"} {
		if l, _ := h.media.Current(key); l.Owner != "" {
			return true
		}
	}
	h.mu.RLock()
	c := h.mobileScreenCtrl
	h.mu.RUnlock()
	if c != nil {
		c.mu.Lock()
		busy := c.busy || c.sessionActive || c.pendingFrame != nil || c.ack != nil
		c.mu.Unlock()
		if busy {
			return true
		}
	}
	if h.HasAndroidHost() {
		var result struct {
			Busy bool `json:"busy"`
		}
		return h.callAndroidHost("alarm.capabilities", nil, &result) != nil || result.Busy
	}
	return false
}

func (h *ScopeHost) Contact(cmd host.ContactCommand) (host.ContactStatus, error) {
	l := h.contacts
	hub := h.quoteHub()
	if hub == nil {
		return host.ContactStatus{}, errContact
	}
	binding := hub.quoteBinding()
	if l == nil || cmd.Subject == "" || cmd.Subject != binding.Subject || binding.Profile == "" {
		return host.ContactStatus{}, errContact
	}
	switch cmd.Op {
	case "policy", "resume":
		if cmd.Prefs == nil {
			return host.ContactStatus{}, errContact
		}
		if err := l.configure(cmd.Subject, binding.Profile, *cmd.Prefs, cmd.Op == "resume"); err != nil {
			return host.ContactStatus{}, err
		}
		h.syncContactBusy()
	case "invite":
		if cmd.OccurrenceID == "" || len(cmd.OccurrenceID) > 128 {
			return host.ContactStatus{}, errContact
		}
		if r, ok := l.reserve("greeting", cmd.OccurrenceID, "card"); ok {
			l.mark(r.ContactIDs, "posted")
		}
	case "shown", "accepted", "declined", "connected":
		if !l.mark(cmd.ContactIDs, cmd.Op) {
			return host.ContactStatus{}, errContact
		}
	case "status":
	default:
		return host.ContactStatus{}, errContact
	}
	return l.status()
}

func (h *ScopeHost) syncContactBusy() {
	if h.contacts == nil || !h.HasAndroidHost() {
		return
	}
	h.contactSync.Lock()
	defer h.contactSync.Unlock()
	snap := h.quoteHub().Snapshot()
	h.contacts.mu.Lock()
	meeting := h.contacts.prefs.Meeting
	h.contacts.mu.Unlock()
	mic, _ := h.media.Current("mic")
	camera, _ := h.media.Current("camera")
	busy := snap.Focus || snap.InCall || snap.Recording || meeting || h.dialogs.Load() > 0 || mic.Owner == "web" || camera.Owner == "web"
	_ = h.callAndroidHost("quote.sync", map[string]any{"contactBusy": busy, "subject": snap.Subject}, nil)
}
