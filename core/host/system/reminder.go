// Package system implements pure-Go system services (such as local reminders)
// independent of any GUI toolkit so they can be unit tested headlessly.
package system

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	defaultReminderTitle = "提醒"
	maxTitleRunes        = 80
	maxBodyRunes         = 400
	maxInMinutes         = 525600
	missedFireWindow     = 5 * time.Minute
	idempotencyWindow    = 2 * time.Minute
)

// ErrNotFound is returned when a reminder ID does not exist.
var ErrNotFound = errors.New("reminder not found")

// ValidationError marks caller input validation failures (mapped to HTTP 400).
type ValidationError struct {
	Msg string
}

func (e ValidationError) Error() string { return e.Msg }

// Notification is a platform notification request delivered through Host.
type Notification struct {
	ID        string
	Title     string
	Body      string
	Silent    bool
	SoundName string
	// Result, when set, receives the delivery outcome of this notification
	// (nil when the OS took it, an error when it refused or the call failed).
	// It lets the scheduler record delivery failures instead of silently
	// treating them as fired.
	Result func(err error)
}

// Host abstracts OS-level capabilities required by system services.
type Host interface {
	Notify(n Notification) error
	NotificationPermission() (string, error)
	RequestNotificationPermission() (string, error)
	PermissionStatus(name string) (string, error)
	RequestPermission(name string) (string, error)
	OpenPermissionSettings(name string) (bool, error)
	OpenURL(url string) error
	ClipboardRead() (string, error)
	ClipboardWrite(text string) error
}

// ValidPermissionName reports whether name is one of the recognized cross-platform
// permission identifiers.
func ValidPermissionName(name string) bool {
	switch name {
	case "microphone", "camera", "notifications", "location",
		"screenRecording", "accessibility", "inputMonitoring":
		return true
	default:
		return false
	}
}

// Reminder is one persisted scheduled reminder.
type Reminder struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Body            string `json:"body"`
	At              string `json:"at"`                // RFC3339
	Repeat          string `json:"repeat"`            // once | daily | weekly
	Weekday         int    `json:"weekday,omitempty"` // 1..7 (ISO Mon..Sun)
	Enabled         bool   `json:"enabled"`
	CreatedAt       string `json:"createdAt"`
	LastFiredAt     string `json:"lastFiredAt,omitempty"`
	LastClientReqID string `json:"lastClientReqId,omitempty"`
	NextAt          string `json:"nextAt,omitempty"`
	// DeliveryStatus / DeliveryError describe the last notification delivery attempt
	// ("delivered" | "failed"; empty until the first attempt). A missed one-time
	// reminder whose delivery failed stays enabled until delivered.
	DeliveryStatus string `json:"deliveryStatus,omitempty"`
	DeliveryError  string `json:"deliveryError,omitempty"`
}

// CreateInput holds parameters for creating a new reminder.
type CreateInput struct {
	Title           string `json:"title,omitempty"`
	Body            string `json:"body"`
	At              string `json:"at,omitempty"`
	Repeat          string `json:"repeat,omitempty"`
	Weekday         int    `json:"weekday,omitempty"`
	InMinutes       *int   `json:"in_minutes,omitempty"`
	Time            string `json:"time,omitempty"` // "HH:MM"
	ClientRequestID string `json:"client_request_id,omitempty"`
}

// ReminderPatch holds optional fields to update on an existing reminder.
type ReminderPatch struct {
	Title   *string `json:"title,omitempty"`
	Body    *string `json:"body,omitempty"`
	At      *string `json:"at,omitempty"`
	Repeat  *string `json:"repeat,omitempty"`
	Weekday *int    `json:"weekday,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

// ReminderOptions configures a ReminderService.
type ReminderOptions struct {
	Host         Host
	Path         string
	Enabled      func() bool
	Sound        func() bool
	Now          func() time.Time
	After        func(d time.Duration, fn func()) (stop func())
	MissedPolicy string // "fireOnce" | "skip"
	OnChange     func()
	OnLog        func(format string, args ...any)
}

type activeTimer struct {
	gen  uint64
	stop func()
}

// ReminderService manages reminder persistence and in-process scheduling.
type ReminderService struct {
	host         Host
	path         string
	enabled      func() bool
	sound        func() bool
	now          func() time.Time
	after        func(d time.Duration, fn func()) (stop func())
	missedPolicy string
	onChange     func()
	onLog        func(format string, args ...any)

	mu      sync.Mutex
	items   map[string]Reminder
	timers  map[string]activeTimer
	nextGen uint64
	closed  bool
	// started is true after Start() completed; Close() cancels it.
	started bool
	// pendingMissed holds missed one-time reminders that are being delivered
	// or retried. Each entry owns its deadline, next retry time, attempt count
	// and in-flight flag; a single retry timer wakes for the earliest one. The
	// table is memory-only: a failed delivery is retried within the 5-minute
	// window (or until the app exits).
	pendingMissed map[string]*missedReminder
	retryTimer    *activeTimer
	// skippedSinceArm counts missed occurrences skipped (window exhausted) by
	// the last timer run and not yet persisted/announced.
	skippedSinceArm int
	// pendingNotify carries the OnChange decision from applyDeliveryResultLocked
	// to outcomeWorker (both under s.mu).
	pendingNotify bool
	// outCh/outWG own the goroutine that applies delivery outcomes in callback
	// order (see handleDeliveryResult). outQueued counts outcomes enqueued but
	// not applied yet.
	outMu     sync.Mutex
	outCh     chan deliveryOutcome
	outWG     sync.WaitGroup
	outQueued atomic.Int64
	// readOnly is set when Load found a file it could not read or parse: the
	// file is never overwritten until a later Load succeeds (repaired file).
	readOnly string
}

type missedReminder struct {
	// gen identifies this pending entry (s.nextGen); a delayed delivery result
	// only applies when it still carries the entry's generation.
	gen uint64
	// dueAt is the end of the missed catch-up window (immutable after creation).
	dueAt time.Time
	// nextRetryAt is when this entry may be attempted again (nil = now). It is
	// published lock-free by the delivery result callback, which must not take
	// s.mu (the host may run it synchronously from Notify).
	nextRetryAt atomic.Pointer[time.Time]
	// attempts counts failed retry deliveries; inFlight is set while a retry
	// delivery is outstanding. Both are lock-free for the same reason.
	attempts atomic.Int32
	inFlight atomic.Bool
}

// nextRetry returns when this entry may next be delivered (zero time = now).
func (pm *missedReminder) nextRetry() time.Time {
	if t := pm.nextRetryAt.Load(); t != nil {
		return *t
	}
	return time.Time{}
}

// NewReminderService constructs a ReminderService with defaults applied.
func NewReminderService(opts ReminderOptions) *ReminderService {
	path := strings.TrimSpace(opts.Path)
	if path == "" {
		path = "~/.amadeus/reminders.json"
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	afterFn := opts.After
	if afterFn == nil {
		afterFn = func(d time.Duration, fn func()) func() {
			t := time.AfterFunc(d, fn)
			return func() { t.Stop() }
		}
	}
	policy := strings.TrimSpace(opts.MissedPolicy)
	if policy != "skip" {
		policy = "fireOnce"
	}
	return &ReminderService{
		host:          opts.Host,
		path:          path,
		enabled:       opts.Enabled,
		sound:         opts.Sound,
		now:           nowFn,
		after:         afterFn,
		missedPolicy:  policy,
		onChange:      opts.OnChange,
		onLog:         opts.OnLog,
		items:         make(map[string]Reminder),
		timers:        make(map[string]activeTimer),
		pendingMissed: make(map[string]*missedReminder),
	}
}

func (s *ReminderService) isEnabled() bool {
	if s.enabled == nil {
		return true
	}
	return s.enabled()
}

func (s *ReminderService) isSound() bool {
	if s.sound == nil {
		return true
	}
	return s.sound()
}

func (s *ReminderService) logf(format string, args ...any) {
	if s.onLog != nil {
		s.onLog(format, args...)
	}
}

// ResolvedPath expands a leading ~/ in the persistence file path.
func (s *ReminderService) ResolvedPath() (string, error) {
	return expandHomePath(s.path)
}

func expandHomePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		p = "~/.amadeus/reminders.json"
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

// ErrCorruptFile is returned by Load when the reminders file exists but cannot
// be parsed. The service then refuses to overwrite the file until it is repaired
// or the file is replaced.
var ErrCorruptFile = errors.New("reminders file is corrupt")

// Load reads reminders from disk. A missing file initializes an empty list
// (any previous list and its timers are replaced). Invalid JSON or an
// unreadable existing file returns an error (wrapping ErrCorruptFile) and keeps
// the service read-only (refusing later writes) until a later Load succeeds;
// the previously loaded list stays in memory. A successful Load clears the
// read-only state and stops every timer of the previous list.
func (s *ReminderService) Load() error {
	path, err := s.ResolvedPath()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		// The file exists (or cannot be inspected): never overwrite what could
		// not be read.
		s.mu.Lock()
		s.readOnly = fmt.Sprintf("%v", err)
		s.mu.Unlock()
		return fmt.Errorf("%w: read reminders file: %v", ErrCorruptFile, err)
	}
	loaded := make(map[string]Reminder)
	if err == nil {
		var list []Reminder
		if parseErr := json.Unmarshal(raw, &list); parseErr != nil {
			s.mu.Lock()
			s.readOnly = fmt.Sprintf("%v", parseErr)
			s.mu.Unlock()
			return fmt.Errorf("%w: parse reminders file: %v", ErrCorruptFile, parseErr)
		}
		for _, r := range list {
			if strings.TrimSpace(r.ID) == "" {
				continue
			}
			loaded[r.ID] = withNextAt(r)
		}
	}
	s.mu.Lock()
	// Invalidate every timer of the previous list: its generation must no longer
	// fire for an item that now has a different (or no) schedule.
	for id := range s.timers {
		s.stopTimerLocked(id)
	}
	s.nextGen++
	s.items = loaded
	s.pendingMissed = make(map[string]*missedReminder)
	s.stopRetryLocked()
	s.readOnly = ""
	s.mu.Unlock()
	return nil
}

// Start reconciles loaded reminders against the current time, handles missed
// reminders according to MissedPolicy, and schedules all active timers.
//
// It must be called only once the notification host is ready (in the desktop
// shell: after the NSGo scope is attached), because missed one-time reminders
// are delivered here. A failed delivery is recorded on the reminder
// (DeliveryStatus="failed") and retried per entry within the 5-minute window;
// a one-time reminder whose delivery failed stays enabled instead of being
// consumed.
func (s *ReminderService) Start() {
	var toNotify []Notification
	changed := false

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	now := s.now()
	for id, r := range s.items {
		if !r.Enabled {
			s.stopTimerLocked(id)
			continue
		}
		// A timer armed by a Create/Update that happened before Start (the
		// desktop host attaches the notification scope after HTTP starts) must
		// not fire ahead of the Start reconciliation: stop it and let Start
		// decide (future -> fresh timer, just missed -> catch-up or skip).
		s.stopTimerLocked(id)
		at, err := time.Parse(time.RFC3339, r.At)
		if err != nil {
			r.Enabled = false
			r.NextAt = ""
			s.items[id] = r
			s.stopTimerLocked(id)
			changed = true
			continue
		}
		if at.After(now) {
			s.scheduleLocked(r, at.Sub(now))
			continue
		}
		// Missed occurrence. One-time reminders use the 5-minute fireOnce catch-up
		// policy; daily/weekly reminders always advance to their next occurrence
		// (they are not caught up: a missed repeated occurrence is skipped).
		if r.Enabled && r.Repeat == "once" && s.missedPolicy == "fireOnce" && now.Sub(at) <= missedFireWindow {
			if !s.isEnabled() {
				// Master switch off: the occurrence is skipped, not deferred.
				r.Enabled = false
				r.NextAt = ""
				s.items[id] = r
				s.stopTimerLocked(id)
				changed = true
				continue
			}
			s.nextGen++
			entry := &missedReminder{gen: s.nextGen, dueAt: at.Add(missedFireWindow)}
			entry.inFlight.Store(true)
			s.pendingMissed[id] = entry
			toNotify = append(toNotify, s.notificationFor(r, id, entry))
			continue
		}
		switch r.Repeat {
		case "daily", "weekly":
			next := advanceRepeat(at, r.Repeat, r.Weekday, now)
			r.At = next.Format(time.RFC3339)
			r.NextAt = r.At
			s.items[id] = r
			s.scheduleLocked(r, next.Sub(now))
			changed = true
		default: // "once": skipped (too late, policy skip, or reminders disabled)
			r.Enabled = false
			r.NextAt = ""
			s.items[id] = r
			s.stopTimerLocked(id)
			changed = true
		}
	}
	if changed {
		if err := s.persistLocked(); err != nil {
			s.logf("reminders: persist on start: %v", err)
		}
	}
	onChange := s.onChange
	s.mu.Unlock()

	for _, n := range toNotify {
		s.deliver(n)
	}
	if changed && onChange != nil {
		onChange()
	}
}

// Close stops all pending timers and cancels retries.
func (s *ReminderService) Close() {
	s.mu.Lock()
	s.closed = true
	s.started = false
	s.stopRetryLocked()
	for id := range s.timers {
		s.stopTimerLocked(id)
	}
	s.mu.Unlock()
	// Delivery outcomes already received are applied before Close returns so a
	// closed service leaves its reminders file consistent.
	s.waitOutcomes()
}

// stopRetryLocked cancels a scheduled retry timer (caller holds s.mu).
func (s *ReminderService) stopRetryLocked() {
	if s.retryTimer != nil {
		if s.retryTimer.stop != nil {
			s.retryTimer.stop()
		}
		s.retryTimer = nil
	}
}

// notificationFor builds the platform notification payload for reminder r.
// gen is 0 for a scheduled (timer) delivery and the pending-missed generation
// for a catch-up delivery; the result callback carries it back so a stale
// result cannot touch a newer occurrence.
func (s *ReminderService) notificationFor(r Reminder, id string, pending *missedReminder) Notification {
	n := Notification{
		ID:        "amadeus:reminder:" + r.ID,
		Title:     r.Title,
		Body:      r.Body,
		Silent:    !s.isSound(),
		SoundName: "message-new-instant",
	}
	rid := id
	var gen uint64
	if pending != nil {
		gen = pending.gen
	}
	n.Result = func(err error) {
		s.handleDeliveryResult(rid, pending, gen, err)
	}
	return n
}

// deliver calls Host.Notify for n and reports the outcome exactly once.
//
// The Host interface is synchronous (Notify's error is the outcome). An async
// host that reports the real outcome later through n.Result must return nil
// from Notify; handleDeliveryResult ignores the duplicate nil outcome once a
// pending entry is already settled, and a duplicate result for a settled entry
// is a no-op.
func (s *ReminderService) deliver(n Notification) {
	finish := func(err error) {
		if n.Result != nil {
			n.Result(err)
		}
	}
	if s.host == nil {
		finish(errors.New("reminder host unavailable"))
		return
	}
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("reminder host panic: %v", r)
			}
		}()
		return s.host.Notify(n)
	}()
	finish(err)
}

// deliveryOutcome is the result of one notification delivery attempt.
type deliveryOutcome struct {
	id      string
	pending *missedReminder // nil for a scheduled (timer) delivery
	gen     uint64
	at      time.Time
	status  string
	msg     string
	err     error
	// done, when set, is closed instead of applying an outcome (flush marker).
	done chan struct{}
}

func deliveryLabel(err error) (status, msg string) {
	if err == nil {
		return "delivered", ""
	}
	return "failed", err.Error()
}

func truncateErr(msg string) string {
	const max = 300
	if len(msg) <= max {
		return msg
	}
	return msg[:max]
}

// handleDeliveryResult is called by the delivery callback of a notification.
// The host may call it synchronously from Notify — possibly while the delivery
// caller still holds s.mu (deliver from a timer callback or a host that waits
// for the result) — or asynchronously from another goroutine.
//
// It never blocks on s.mu: the per-pending bookkeeping it needs is recorded
// with atomics (on the entry), and the state change itself is applied on the
// service-owned worker goroutine (or inline when s.mu happens to be free).
func (s *ReminderService) handleDeliveryResult(id string, pending *missedReminder, gen uint64, err error) {
	if pending != nil {
		pending.inFlight.Store(false)
		if err != nil {
			pending.attempts.Add(1)
		}
	}
	o := deliveryOutcome{id: id, pending: pending, gen: gen, at: s.now(), err: err}
	o.status, o.msg = deliveryLabel(err)
	o.msg = truncateErr(o.msg)
	// Fast path: s.mu free right now → apply inline so a caller that reads
	// state immediately after Notify/Result returns sees the result.
	if s.mu.TryLock() {
		s.applyDeliveryResultLocked(o)
		s.finishOutcomeLocked()
		return
	}
	s.outQueued.Add(1)
	s.enqueueOutcome(o)
}

// finishOutcomeLocked emits OnChange when the just-applied outcome is a
// logical change; caller holds s.mu (released here).
func (s *ReminderService) finishOutcomeLocked() {
	onChange := s.onChange
	notify := s.pendingNotify
	s.pendingNotify = false
	s.mu.Unlock()
	if notify && onChange != nil {
		onChange()
	}
}

// enqueueOutcome hands the outcome to the single worker goroutine that applies
// delivery results in callback order.
func (s *ReminderService) enqueueOutcome(o deliveryOutcome) {
	s.outMu.Lock()
	if s.outCh == nil {
		s.outCh = make(chan deliveryOutcome, 256)
		s.outWG.Add(1)
		go s.outcomeWorker()
	}
	ch := s.outCh
	s.outMu.Unlock()
	ch <- o
}

func (s *ReminderService) outcomeWorker() {
	defer s.outWG.Done()
	for o := range s.outCh {
		if o.done != nil {
			close(o.done)
			continue
		}
		s.mu.Lock()
		s.applyDeliveryResultLocked(o)
		s.outQueued.Add(-1)
		s.finishOutcomeLocked()
	}
}

// waitOutcomes blocks until every delivery outcome received so far has been
// applied (used by Close and tests; never called with s.mu held).
func (s *ReminderService) waitOutcomes() {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.outQueued.Load() <= 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// applyDeliveryResultLocked applies one delivery outcome; caller holds s.mu.
func (s *ReminderService) applyDeliveryResultLocked(o deliveryOutcome) {
	id, pending, gen, now, status, msg, err := o.id, o.pending, o.gen, o.at, o.status, o.msg, o.err
	changed := false
	persist := false
	notifyChange := false
	defer func() {
		s.pendingNotify = notifyChange
		if err != nil {
			s.logf("reminders: notify %s failed: %v", id, err)
		}
	}()
	r, ok := s.items[id]
	if !ok {
		return
	}
	if pending == nil {
		// Scheduled (timer) delivery: the reminder was already advanced
		// (daily/weekly) or consumed (once) when the timer fired. A successful
		// delivery records the success time; either way the status is recorded.
		if r.DeliveryStatus != status || r.DeliveryError != msg {
			r.DeliveryStatus = status
			r.DeliveryError = msg
			changed = true
		}
		if err == nil {
			r.LastFiredAt = now.Format(time.RFC3339)
			changed = true
		}
		if changed {
			s.items[id] = r
			persist = true
		}
		notifyChange = true
	} else {
		pm, stillPending := s.pendingMissed[id]
		switch {
		case !stillPending || pm != pending || pm.gen != gen:
			// Stale result for a settled / superseded occurrence: ignore.
		case err == nil:
			// Catch-up delivered: consume the one-time reminder.
			delete(s.pendingMissed, id)
			if r.Repeat == "once" {
				r.LastFiredAt = now.Format(time.RFC3339)
				r.Enabled = false
				r.NextAt = ""
			}
			r.DeliveryStatus = status
			r.DeliveryError = msg
			changed = true
			notifyChange = true
			s.items[id] = r
			persist = true
			s.armRetryLocked()
		case pm.attempts.Load() >= int32(len(retrySchedule)) || !now.Before(pm.dueAt):
			// Retry budget or the catch-up window exhausted: skip the missed
			// occurrence (no success timestamp).
			delete(s.pendingMissed, id)
			if r.Repeat == "once" {
				r.Enabled = false
				r.NextAt = ""
				r.DeliveryStatus = "failed"
				r.DeliveryError = truncateErr("missed delivery window expired: " + msg)
			}
			changed = true
			notifyChange = true
			s.items[id] = r
			persist = true
			s.armRetryLocked()
		default:
			// Intermediate retry failure: this entry gets its own next retry
			// time (bounded by the 5-minute window); record the status and
			// re-arm the shared timer for the earliest pending entry.
			attempt := int(pm.attempts.Load())
			if attempt < 1 {
				attempt = 1
			}
			delay := retrySchedule[min(attempt, len(retrySchedule))-1]
			if remaining := pm.dueAt.Sub(now); delay > remaining {
				delay = remaining
			}
			next := now.Add(delay)
			pm.nextRetryAt.Store(&next)
			if r.DeliveryStatus != status || r.DeliveryError != msg {
				r.DeliveryStatus = status
				r.DeliveryError = msg
				changed = true
			}
			notifyChange = true
			if changed {
				s.items[id] = r
				persist = true
			}
			s.armRetryLocked()
		}
	}
	if persist {
		if perr := s.persistLocked(); perr != nil {
			s.logf("reminders: persist delivery status %s: %v", id, perr)
		}
	}
}

// retrySchedule lists the delays between delivery retries of a missed reminder
// (first failure waits retrySchedule[0], the second retrySchedule[1], ...).
var retrySchedule = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}

// armRetryLocked (re)arms the single retry timer for the earliest next retry
// of all pending missed reminders (caller holds s.mu). A no-op before Start,
// after Close, or when nothing is pending.
func (s *ReminderService) armRetryLocked() {
	if s.closed || !s.started {
		return
	}
	var earliest time.Time
	for _, pm := range s.pendingMissed {
		if pm.inFlight.Load() {
			continue
		}
		next := pm.nextRetry()
		if earliest.IsZero() || next.Before(earliest) {
			earliest = next
		}
	}
	if earliest.IsZero() {
		s.stopRetryLocked()
		return
	}
	delay := earliest.Sub(s.now())
	if delay < 0 {
		delay = 0
	}
	s.stopRetryLocked()
	s.nextGen++
	gen := s.nextGen
	stop := s.after(delay, func() {
		s.mu.Lock()
		if s.closed || !s.started || s.retryTimer == nil || s.retryTimer.gen != gen {
			s.mu.Unlock()
			return
		}
		s.retryTimer = nil
		if !s.isEnabled() {
			// Reminders were switched off: pending missed occurrences are held
			// (paused, not lost) until the switch is back on; the timer is
			// re-armed when it is.
			s.mu.Unlock()
			return
		}
		jobs := s.collectDueRetryJobsLocked()
		s.armRetryLocked()
		skipped := s.skippedSinceArm > 0
		if skipped {
			if perr := s.persistLocked(); perr != nil {
				s.logf("reminders: persist skipped missed: %v", perr)
			}
			s.skippedSinceArm = 0
		}
		onChange := s.onChange
		s.mu.Unlock()
		if skipped && onChange != nil {
			onChange()
		}
		for _, n := range jobs {
			s.deliver(n)
		}
	})
	s.retryTimer = &activeTimer{gen: gen, stop: stop}
}

// restorePendingLocked re-arms delivery of pending missed occurrences held while
// the master switch was off (caller holds s.mu).
func (s *ReminderService) restorePendingLocked() {
	if !s.started || s.closed || len(s.pendingMissed) == 0 || !s.isEnabled() {
		return
	}
	now := s.now()
	for _, pm := range s.pendingMissed {
		if pm.inFlight.Load() {
			continue
		}
		pm.nextRetryAt.Store(&now)
	}
	s.armRetryLocked()
	// If the earliest wake-up was in the past, armRetryLocked clamps to 0 so the
	// retry callback fires on the next timer tick.
}

// collectDueRetryJobsLocked starts delivery of every pending missed reminder
// whose next retry is due (caller holds s.mu). Each entry's own Result drives
// its next retry; entries retry independently.
func (s *ReminderService) collectDueRetryJobsLocked() []Notification {
	now := s.now()
	var out []Notification
	for id, pm := range s.pendingMissed {
		if pm.inFlight.Load() || now.Before(pm.nextRetry()) {
			continue
		}
		r, ok := s.items[id]
		if !ok || !r.Enabled || r.Repeat != "once" {
			delete(s.pendingMissed, id)
			continue
		}
		if !now.Before(pm.dueAt) {
			// Catch-up window exhausted: skip the missed occurrence.
			delete(s.pendingMissed, id)
			r.Enabled = false
			r.NextAt = ""
			r.DeliveryStatus = "failed"
			r.DeliveryError = truncateErr("missed delivery window expired: " + r.DeliveryError)
			s.items[id] = r
			s.skippedSinceArm++
			continue
		}
		pm.inFlight.Store(true)
		out = append(out, s.notificationFor(r, id, pm))
	}
	return out
}

// Create validates and persists a new reminder, returning an existing entry
// when ClientRequestID matches within the 2-minute idempotency window.
func (s *ReminderService) Create(in CreateInput) (Reminder, error) {
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return Reminder{}, ValidationError{Msg: "body is required"}
	}
	if utf8.RuneCountInString(body) > maxBodyRunes {
		return Reminder{}, ValidationError{Msg: fmt.Sprintf("body exceeds %d characters", maxBodyRunes)}
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = defaultReminderTitle
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return Reminder{}, ValidationError{Msg: fmt.Sprintf("title exceeds %d characters", maxTitleRunes)}
	}
	repeat := strings.ToLower(strings.TrimSpace(in.Repeat))
	if repeat == "" {
		repeat = "once"
	}
	if repeat != "once" && repeat != "daily" && repeat != "weekly" {
		return Reminder{}, ValidationError{Msg: fmt.Sprintf("invalid repeat %q: use once, daily, or weekly", in.Repeat)}
	}

	s.mu.Lock()
	now := s.now()
	reqID := strings.TrimSpace(in.ClientRequestID)
	if reqID != "" {
		for _, existing := range s.items {
			if existing.LastClientReqID == reqID {
				created, err := time.Parse(time.RFC3339, existing.CreatedAt)
				if err == nil && now.Sub(created) <= idempotencyWindow {
					s.mu.Unlock()
					return withNextAt(existing), nil
				}
			}
		}
	}

	atTime, weekday, err := resolveReminderTime(in, repeat, now)
	if err != nil {
		s.mu.Unlock()
		return Reminder{}, err
	}

	r := Reminder{
		ID:              "r-" + uuid.NewString(),
		Title:           title,
		Body:            body,
		At:              atTime.Format(time.RFC3339),
		Repeat:          repeat,
		Weekday:         weekday,
		Enabled:         true,
		CreatedAt:       now.Format(time.RFC3339),
		LastClientReqID: reqID,
	}
	r = withNextAt(r)
	s.items[r.ID] = r
	if err := s.persistLocked(); err != nil {
		delete(s.items, r.ID)
		s.mu.Unlock()
		return Reminder{}, err
	}
	s.clearPendingLocked(r.ID)
	// Only arm a timer once Start() attached the notification host: a reminder
	// created before Start is reconciled by Start (future -> timer, just missed
	// -> catch-up/skip). A timer armed before Start would consume the item
	// while Notify cannot reach the desktop host.
	if !s.closed && s.started {
		s.scheduleLocked(r, atTime.Sub(now))
		s.restorePendingLocked()
	}
	onChange := s.onChange
	s.mu.Unlock()

	if onChange != nil {
		onChange()
	}
	return r, nil
}

// List returns all reminders sorted deterministically by At then ID.
func (s *ReminderService) List() []Reminder {
	s.mu.Lock()
	out := make([]Reminder, 0, len(s.items))
	for _, r := range s.items {
		out = append(out, withNextAt(r))
	}
	s.mu.Unlock()
	sortReminders(out)
	return out
}

// Get returns one reminder by ID.
func (s *ReminderService) Get(id string) (Reminder, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[id]
	if !ok {
		return Reminder{}, false
	}
	return withNextAt(r), true
}

// NextTriggerAt returns the earliest RFC3339 trigger timestamp among enabled
// reminders, or "" when none are enabled.
func (s *ReminderService) NextTriggerAt() string {
	list := s.List()
	for _, r := range list {
		if r.Enabled && r.NextAt != "" {
			return r.NextAt
		}
	}
	return ""
}

// Update modifies an existing reminder and reschedules or cancels its timer.
func (s *ReminderService) Update(id string, patch ReminderPatch) (Reminder, error) {
	s.mu.Lock()
	existing, ok := s.items[id]
	if !ok {
		s.mu.Unlock()
		return Reminder{}, ErrNotFound
	}
	now := s.now()
	updated := existing

	if patch.Title != nil {
		title := strings.TrimSpace(*patch.Title)
		if title == "" {
			title = defaultReminderTitle
		}
		if utf8.RuneCountInString(title) > maxTitleRunes {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: fmt.Sprintf("title exceeds %d characters", maxTitleRunes)}
		}
		updated.Title = title
	}
	if patch.Body != nil {
		body := strings.TrimSpace(*patch.Body)
		if body == "" {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: "body is required"}
		}
		if utf8.RuneCountInString(body) > maxBodyRunes {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: fmt.Sprintf("body exceeds %d characters", maxBodyRunes)}
		}
		updated.Body = body
	}
	if patch.Repeat != nil {
		rep := strings.ToLower(strings.TrimSpace(*patch.Repeat))
		if rep != "once" && rep != "daily" && rep != "weekly" {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: fmt.Sprintf("invalid repeat %q", *patch.Repeat)}
		}
		updated.Repeat = rep
	}
	if patch.At != nil {
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(*patch.At))
		if err != nil {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: "invalid RFC3339 at timestamp"}
		}
		if !at.After(now) {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: "reminder time is in the past"}
		}
		updated.At = at.Format(time.RFC3339)
	}
	if patch.Weekday != nil {
		updated.Weekday = *patch.Weekday
	}
	if updated.Repeat == "weekly" {
		if updated.Weekday == 0 {
			if at, err := time.Parse(time.RFC3339, updated.At); err == nil {
				updated.Weekday = isoWeekday(at)
			}
		}
		if updated.Weekday < 1 || updated.Weekday > 7 {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: "weekday must be between 1 and 7"}
		}
		// Keep at aligned with the effective weekday when the schedule changed.
		if patch.At != nil || patch.Weekday != nil || patch.Repeat != nil || patch.Enabled != nil {
			if at, err := time.Parse(time.RFC3339, updated.At); err == nil && isoWeekday(at) != updated.Weekday {
				if shifted := nextWeekdayAt(at, updated.Weekday); shifted.After(now) {
					updated.At = shifted.Format(time.RFC3339)
				}
			}
		}
	} else {
		updated.Weekday = 0
	}
	if patch.Enabled != nil {
		updated.Enabled = *patch.Enabled
	}

	// A pending missed delivery keeps an already-enabled one-time reminder
	// "due in the past": it stays enabled (and pending) unless this update
	// changes its schedule (at/repeat/weekday) or disables it or the title/body
	// are changed (the pending delivery then re-reads them). Otherwise an
	// unchanged pending reminder needs no past-time validation.
	_, pending := s.pendingMissed[id]
	unchangedSchedule := existing.Enabled && updated.At == existing.At && updated.Repeat == existing.Repeat && updated.Weekday == existing.Weekday
	if updated.Enabled && updated.Repeat == "once" && pending && unchangedSchedule && patch.At == nil && patch.Repeat == nil && patch.Weekday == nil {
		// Keep the pending missed delivery; no rescheduling.
		updated = withNextAt(updated)
		s.items[id] = updated
		if err := s.persistLocked(); err != nil {
			s.items[id] = existing
			s.mu.Unlock()
			return Reminder{}, err
		}
		s.restorePendingLocked()
		onChange := s.onChange
		s.mu.Unlock()
		if onChange != nil {
			onChange()
		}
		return updated, nil
	}

	var nextAt time.Time
	if updated.Enabled {
		parsed, err := time.Parse(time.RFC3339, updated.At)
		if err != nil {
			s.mu.Unlock()
			return Reminder{}, ValidationError{Msg: "invalid RFC3339 at timestamp"}
		}
		if !parsed.After(now) {
			if updated.Repeat == "daily" || updated.Repeat == "weekly" {
				parsed = advanceRepeat(parsed, updated.Repeat, updated.Weekday, now)
				updated.At = parsed.Format(time.RFC3339)
			} else {
				s.mu.Unlock()
				return Reminder{}, ValidationError{Msg: "cannot enable a past one-time reminder without updating at"}
			}
		}
		nextAt = parsed
	}

	updated = withNextAt(updated)
	s.items[id] = updated
	if err := s.persistLocked(); err != nil {
		s.items[id] = existing
		s.mu.Unlock()
		return Reminder{}, err
	}
	if updated.Enabled && !s.closed {
		// Any schedule change (at/repeat/weekday) reschedules and clears the
		// pending missed delivery. Before Start (host not attached) the change
		// is persisted only; Start reconciles it.
		if s.started {
			s.scheduleLocked(updated, nextAt.Sub(now))
			s.restorePendingLocked()
		}
	} else {
		s.stopTimerLocked(id)
		s.clearPendingLocked(id)
		if pending {
			s.armRetryLocked()
		}
	}
	onChange := s.onChange
	s.mu.Unlock()

	if onChange != nil {
		onChange()
	}
	return updated, nil
}

// Delete removes a reminder and cancels any pending timer.
func (s *ReminderService) Delete(id string) error {
	s.mu.Lock()
	existing, ok := s.items[id]
	if !ok {
		s.mu.Unlock()
		return ErrNotFound
	}
	delete(s.items, id)
	if err := s.persistLocked(); err != nil {
		s.items[id] = existing
		s.mu.Unlock()
		return err
	}
	s.stopTimerLocked(id)
	s.clearPendingLocked(id)
	onChange := s.onChange
	s.mu.Unlock()

	if onChange != nil {
		onChange()
	}
	return nil
}

// clearPendingLocked forgets a pending missed delivery for id (caller holds s.mu).
func (s *ReminderService) clearPendingLocked(id string) {
	delete(s.pendingMissed, id)
}

// Fire immediately triggers reminder id (primarily for testing).
func (s *ReminderService) Fire(id string) error {
	s.mu.Lock()
	if _, ok := s.items[id]; !ok {
		s.mu.Unlock()
		return ErrNotFound
	}
	s.mu.Unlock()
	s.fireLockedOrDirect(id, 0, true)
	return nil
}

func (s *ReminderService) scheduleLocked(r Reminder, d time.Duration) {
	s.stopTimerLocked(r.ID)
	// An explicitly (re)scheduled reminder is no longer a pending missed occurrence.
	s.clearPendingLocked(r.ID)
	if d < 0 {
		d = 0
	}
	s.nextGen++
	gen := s.nextGen
	id := r.ID
	stop := s.after(d, func() {
		s.fireLockedOrDirect(id, gen, false)
	})
	s.timers[id] = activeTimer{gen: gen, stop: stop}
}

func (s *ReminderService) stopTimerLocked(id string) {
	if t, ok := s.timers[id]; ok {
		delete(s.timers, id)
		if t.stop != nil {
			t.stop()
		}
	}
}

func (s *ReminderService) fireLockedOrDirect(id string, expectedGen uint64, forced bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if !forced {
		t, ok := s.timers[id]
		if !ok || t.gen != expectedGen {
			s.mu.Unlock()
			return
		}
		delete(s.timers, id)
	} else {
		s.stopTimerLocked(id)
	}
	r, ok := s.items[id]
	if !ok || !r.Enabled {
		s.mu.Unlock()
		return
	}

	now := s.now()
	shouldNotify := s.isEnabled()
	var notif *Notification
	changed := false
	if shouldNotify {
		n := s.notificationFor(r, id, nil)
		notif = &n
	}

	switch r.Repeat {
	case "daily", "weekly":
		base, err := time.Parse(time.RFC3339, r.At)
		if err != nil {
			base = now
		}
		next := advanceRepeat(base, r.Repeat, r.Weekday, now)
		r.At = next.Format(time.RFC3339)
		r = withNextAt(r)
		s.items[id] = r
		s.scheduleLocked(r, next.Sub(now))
		changed = true
	default: // "once"
		// Whether or not the notification can be sent (master switch off suppresses it),
		// a one-time reminder is consumed when it fires so it does not spin.
		r.Enabled = false
		r.NextAt = ""
		s.items[id] = r
		changed = true
	}

	if changed {
		if err := s.persistLocked(); err != nil {
			s.logf("reminders: persist after fire %s: %v", id, err)
		}
	}
	onChange := s.onChange
	s.mu.Unlock()

	if notif != nil {
		// The delivery result handler emits OnChange once the status is known.
		s.deliver(*notif)
		return
	}
	if changed && onChange != nil {
		onChange()
	}
}

func (s *ReminderService) persistLocked() error {
	if s.readOnly != "" {
		return fmt.Errorf("%w: refusing to overwrite %s until it is repaired", ErrCorruptFile, s.path)
	}
	path, err := s.ResolvedPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	list := make([]Reminder, 0, len(s.items))
	for _, r := range s.items {
		list = append(list, withNextAt(r))
	}
	sortReminders(list)
	encoded, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dir, ".reminders-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func withNextAt(r Reminder) Reminder {
	if r.Enabled {
		r.NextAt = r.At
	} else {
		r.NextAt = ""
	}
	return r
}

func sortReminders(list []Reminder) {
	sort.Slice(list, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339, list[i].At)
		tj, ej := time.Parse(time.RFC3339, list[j].At)
		if ei == nil && ej == nil && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if list[i].At != list[j].At {
			return list[i].At < list[j].At
		}
		return list[i].ID < list[j].ID
	})
}

func resolveReminderTime(in CreateInput, repeat string, now time.Time) (time.Time, int, error) {
	atStr := strings.TrimSpace(in.At)
	timeStr := strings.TrimSpace(in.Time)
	hasInMin := in.InMinutes != nil

	if repeat == "weekly" && in.Weekday != 0 && (in.Weekday < 1 || in.Weekday > 7) {
		return time.Time{}, 0, ValidationError{Msg: "weekday must be between 1 and 7"}
	}

	var at time.Time
	switch {
	case atStr != "":
		parsed, err := time.Parse(time.RFC3339, atStr)
		if err != nil {
			return time.Time{}, 0, ValidationError{Msg: "invalid at: expected RFC3339 timestamp"}
		}
		if !parsed.After(now) {
			return time.Time{}, 0, ValidationError{Msg: "reminder time is in the past"}
		}
		at = parsed
	case timeStr != "":
		h, m, err := parseHHMM(timeStr)
		if err != nil {
			return time.Time{}, 0, ValidationError{Msg: err.Error()}
		}
		candidate := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
		if !candidate.After(now) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		at = candidate
	case hasInMin:
		mins := *in.InMinutes
		if mins < 1 || mins > maxInMinutes {
			return time.Time{}, 0, ValidationError{Msg: fmt.Sprintf("in_minutes must be between 1 and %d", maxInMinutes)}
		}
		at = now.Add(time.Duration(mins) * time.Minute)
	default:
		return time.Time{}, 0, ValidationError{Msg: "one of at, time, or in_minutes is required"}
	}

	weekday := 0
	if repeat == "weekly" {
		if in.Weekday == 0 {
			weekday = isoWeekday(at)
		} else {
			weekday = in.Weekday
			// Keep the first occurrence on the requested weekday: an explicit `at`
			// on another day is pushed to the next matching weekday (same clock
			// time), keeping one rule for first and subsequent occurrences.
			if isoWeekday(at) != weekday {
				at = nextWeekdayAt(at, weekday)
			}
		}
	}
	return at, weekday, nil
}

// nextWeekdayAt returns the first time strictly after t that falls on ISO
// weekday wd (1=Mon..7=Sun), at t's clock time and location.
func nextWeekdayAt(t time.Time, wd int) time.Time {
	for i := 0; i < 8 && isoWeekday(t) != wd; i++ {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

func parseHHMM(s string) (int, int, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, 0, errors.New("invalid time: expected HH:MM")
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, errors.New("invalid time: expected HH:MM")
	}
	return h, m, nil
}

func isoWeekday(t time.Time) int {
	wd := int(t.Weekday())
	if wd == 0 {
		return 7
	}
	return wd
}

func advanceRepeat(base time.Time, repeat string, weekday int, now time.Time) time.Time {
	next := base
	switch repeat {
	case "daily":
		for !next.After(now) {
			next = next.AddDate(0, 0, 1)
		}
	case "weekly":
		if weekday >= 1 && weekday <= 7 {
			for isoWeekday(next) != weekday {
				next = next.AddDate(0, 0, 1)
			}
		}
		for !next.After(now) {
			next = next.AddDate(0, 0, 7)
		}
	}
	return next
}
