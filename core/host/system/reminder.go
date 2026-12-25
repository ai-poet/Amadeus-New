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
// The delivery outcome is Notify's return value (nil = the OS took it, an
// error = it refused or the call failed); the desktop adapter waits for NSGo's
// done callback before returning, so the contract is synchronous.
type Notification struct {
	ID        string
	Title     string
	Body      string
	Silent    bool
	SoundName string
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
	// occGen is the in-memory generation of the current scheduled occurrence
	// (not persisted): a timer-delivery result only applies while it still
	// matches, so a result arriving after the reminder was reloaded, re-armed
	// or re-created with the same ID cannot pollute the new occurrence.
	occGen uint64 `json:"-"`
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
	// OnDeliveryFailed, when set, is called (outside the lock) when a
	// notification delivery result is recorded as failed. It carries only the
	// reminder ID (no title/body): callers use it to show a generic "a reminder
	// notification could not be shown" hint (§5.1 fallback) without exposing
	// reminder content to the WebView.
	OnDeliveryFailed func(id string)
	OnLog            func(format string, args ...any)
}

type activeTimer struct {
	gen  uint64
	stop func()
}

// ReminderService manages reminder persistence and in-process scheduling.
type ReminderService struct {
	host             Host
	path             string
	enabled          func() bool
	sound            func() bool
	now              func() time.Time
	after            func(d time.Duration, fn func()) (stop func())
	missedPolicy     string
	onChange         func()
	onDeliveryFailed func(id string)
	onLog            func(format string, args ...any)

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
	// skippedSinceArm lists missed occurrences skipped (window exhausted) by
	// the last timer run and not yet persisted/announced.
	skippedSinceArm []string
	// readOnly is set when Load found a file it could not read or parse: the
	// file is never overwritten until a later Load succeeds (repaired file).
	readOnly string
}

// missedReminder is one pending catch-up delivery of a missed one-time
// reminder. All fields are guarded by ReminderService.mu.
type missedReminder struct {
	// gen identifies this pending entry (s.nextGen); a delivery result only
	// applies when it still carries the entry's generation.
	gen uint64
	// dueAt is the end of the missed catch-up window (immutable after creation).
	dueAt time.Time
	// nextRetryAt is when this entry may be attempted again (zero = now).
	nextRetryAt time.Time
	// attempts counts delivery attempts made so far for this occurrence; the
	// first attempt happens when the entry is created (Start), the following
	// ones per retrySchedule.
	attempts int
	// inFlight is true from the moment a delivery is started until its result
	// has been applied under the lock (never cleared before the commit).
	inFlight bool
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
		host:             opts.Host,
		path:             path,
		enabled:          opts.Enabled,
		sound:            opts.Sound,
		now:              nowFn,
		after:            afterFn,
		missedPolicy:     policy,
		onChange:         opts.OnChange,
		onDeliveryFailed: opts.OnDeliveryFailed,
		onLog:            opts.OnLog,
		items:            make(map[string]Reminder),
		timers:           make(map[string]activeTimer),
		pendingMissed:    make(map[string]*missedReminder),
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
	// Hot reload contract: Load replaces the list but does not (re)start
	// scheduling. A started service gets its new list re-armed right away
	// (future items -> timers; overdue items follow the missed policy like
	// Start does not here — they stay scheduled-free until Start). Callers that
	// load at startup call Start afterwards; a running service keeps its timers
	// by re-arming the future items below.
	if s.started && !s.closed {
		now := s.now()
		for _, r := range s.items {
			if !r.Enabled {
				continue
			}
			at, perr := time.Parse(time.RFC3339, r.At)
			if perr != nil {
				continue
			}
			if at.After(now) {
				s.scheduleLocked(r, at.Sub(now))
			}
		}
	}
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
	var toNotify []deliveryJob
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
			entry := &missedReminder{gen: s.nextGen, dueAt: at.Add(missedFireWindow), inFlight: true}
			s.pendingMissed[id] = entry
			toNotify = append(toNotify, deliveryJob{id: id, pending: entry, gen: entry.gen})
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

	for _, job := range toNotify {
		s.deliverJob(job)
	}
	if changed && onChange != nil {
		onChange()
	}
}

// errRemindersDisabled is the recorded delivery error when the reminders
// master switch is off at delivery time.
var errRemindersDisabled = errors.New("reminders are disabled")

// deliveryJob identifies one notification to deliver. The notification content
// is re-read from the reminder at delivery time (under s.mu) so a reminder
// deleted, disabled or edited while queued is honoured or skipped.
type deliveryJob struct {
	id      string
	pending *missedReminder // nil for a scheduled (timer) delivery
	// gen is the occurrence generation (pending.gen for catch-up, s.nextGen for
	// scheduled deliveries) — a result for a superseded occurrence is ignored.
	gen uint64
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
// The delivery outcome is Host.Notify's return value (synchronous contract).
func (s *ReminderService) notificationFor(r Reminder) Notification {
	return Notification{
		ID:     "amadeus:reminder:" + r.ID,
		Title:  r.Title,
		Body:   r.Body,
		Silent: !s.isSound(),
		// SoundName stays empty: the platform host picks its own default sound
		// (Linux: message-new-instant freedesktop hint; others: system default).
	}
}

// deliverJob delivers one queued notification (caller must NOT hold s.mu).
//
// The notification content is read fresh from the reminder under s.mu right
// before Notify, so a reminder that was deleted, disabled or edited while the
// job was queued is honoured at delivery time. A failed Notify return is the
// outcome (the Host interface is synchronous; the desktop ScopeHost adapter
// waits for NSGo's done callback and returns an error when the notification was
// not shown).
func (s *ReminderService) deliverJob(job deliveryJob) {
	s.mu.Lock()
	if s.closed {
		// Closed: queued work must not be delivered any more.
		s.mu.Unlock()
		return
	}
	r, ok := s.items[job.id]
	if !ok {
		// Deleted while queued: drop its pending entry too.
		if job.pending != nil {
			if pm, has := s.pendingMissed[job.id]; has && pm == job.pending {
				delete(s.pendingMissed, job.id)
				s.armRetryLocked()
			}
		}
		s.mu.Unlock()
		return
	}
	if job.pending != nil {
		// A catch-up delivery needs the reminder still enabled and the pending
		// entry unchanged (same occurrence); one deleted/disabled/edited while
		// queued is dropped here, not sent.
		pm, has := s.pendingMissed[job.id]
		if !has || pm != job.pending || pm.gen != job.gen || !r.Enabled {
			if has && pm == job.pending {
				delete(s.pendingMissed, job.id)
				s.armRetryLocked()
			}
			s.mu.Unlock()
			return
		}
		// Deadline re-check at delivery time: a queued catch-up whose window
		// expired while earlier deliveries were blocking is skipped (not sent).
		if !s.now().Before(pm.dueAt) {
			delete(s.pendingMissed, job.id)
			if r.Repeat == "once" {
				r.Enabled = false
				r.NextAt = ""
				r.DeliveryStatus = "failed"
				r.DeliveryError = truncateErr("missed delivery window expired: " + r.DeliveryError)
			}
			s.items[job.id] = r
			if perr := s.persistLocked(); perr != nil {
				s.logf("reminders: persist skipped missed %s: %v", job.id, perr)
			}
			s.armRetryLocked()
			onChange := s.onChange
			onFailed := s.onDeliveryFailed
			s.mu.Unlock()
			if onChange != nil {
				onChange()
			}
			if onFailed != nil {
				onFailed(job.id)
			}
			return
		}
	} else {
		// A scheduled firing: the timer already consumed (once) or advanced
		// (daily/weekly) the reminder, so Enabled may be false now. Skip only if
		// the occurrence was superseded (reload/re-fire/update changed occGen)
		// or the reminder was deleted (handled above).
		if job.gen != 0 && r.occGen != job.gen {
			s.mu.Unlock()
			return
		}
	}
	if !s.isEnabled() {
		if job.pending != nil {
			// Master switch off: the catch-up delivery is held (paused) until
			// the switch is back on (ReconcileEnabled re-arms it).
			pm := s.pendingMissed[job.id]
			if pm != nil {
				pm.inFlight = false
				s.armRetryLocked()
			}
			s.mu.Unlock()
			return
		}
		// A scheduled firing consumed the occurrence when its timer fired; with
		// the master switch off the notification is suppressed and the status
		// recorded as failed.
		s.mu.Unlock()
		s.handleDeliveryResult(job, errRemindersDisabled)
		return
	}
	n := s.notificationFor(r)
	s.mu.Unlock()

	err := func() (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("reminder host panic: %v", rec)
			}
		}()
		if s.host == nil {
			return errors.New("reminder host unavailable")
		}
		return s.host.Notify(n)
	}()
	s.handleDeliveryResult(job, err)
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

// handleDeliveryResult applies the outcome of one delivery attempt under s.mu
// in a single critical section: the in-flight flag, attempt count, next retry
// time (or consumption/skip) and the retry timer are committed together, so
// no timer can observe a half-applied state and re-send the same occurrence.
//
// The Host adapter is synchronous (ScopeHost.Notify waits for NSGo's done
// callback), so this runs on the caller's goroutine right after Notify
// returns; there is no background work that could outlive Close.
func (s *ReminderService) handleDeliveryResult(job deliveryJob, err error) {
	now := s.now()
	status, msg := deliveryLabel(err)
	msg = truncateErr(msg)
	changed := false
	notifyChange := false
	// failedSignal is set when this occurrence ended in a recorded failure that
	// the caller should surface (a consumed scheduled occurrence whose delivery
	// failed, or a missed catch-up occurrence that was skipped); it never
	// carries reminder content beyond the ID.
	failedSignal := false
	s.mu.Lock()
	if s.closed {
		// Closed: a late result must not mutate or persist the state any more
		// (another instance may own the file by now).
		s.mu.Unlock()
		if err != nil {
			s.logf("reminders: notify %s failed after close: %v", job.id, err)
		}
		return
	}
	r, ok := s.items[job.id]
	if !ok {
		s.mu.Unlock()
		if err != nil {
			s.logf("reminders: notify %s failed: %v", job.id, err)
		}
		return
	}
	if job.pending == nil {
		// Scheduled (timer) delivery: the reminder was already advanced
		// (daily/weekly) or consumed (once) when the timer fired. A successful
		// delivery records the success time; either way the status is recorded.
		// A result for a superseded occurrence (a newer fire/reload) is ignored.
		if job.gen != 0 && r.occGen != job.gen {
			s.mu.Unlock()
			return
		}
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
			s.items[job.id] = r
			if perr := s.persistLocked(); perr != nil {
				s.logf("reminders: persist delivery status %s: %v", job.id, perr)
			}
		}
		// Each scheduled occurrence is a separate event: always notify and
		// signal a failure even when the status text did not change (e.g. a
		// daily reminder refused twice with the same error).
		notifyChange = true
		failedSignal = err != nil
		onChange := s.onChange
		onFailed := s.onDeliveryFailed
		s.mu.Unlock()
		if err != nil {
			s.logf("reminders: notify %s failed: %v", job.id, err)
		}
		if notifyChange && onChange != nil {
			onChange()
		}
		if failedSignal && onFailed != nil {
			onFailed(job.id)
		}
		return
	}
	pm, stillPending := s.pendingMissed[job.id]
	if !stillPending || pm != job.pending || pm.gen != job.gen {
		// Stale result for a settled / superseded occurrence: ignore.
		s.mu.Unlock()
		if err != nil {
			s.logf("reminders: notify %s failed: %v", job.id, err)
		}
		return
	}
	pm.inFlight = false
	switch {
	case err == nil:
		// Catch-up delivered: consume the one-time reminder.
		delete(s.pendingMissed, job.id)
		if r.Repeat == "once" {
			r.LastFiredAt = now.Format(time.RFC3339)
			r.Enabled = false
			r.NextAt = ""
		}
		r.DeliveryStatus = status
		r.DeliveryError = ""
		changed = true
		notifyChange = true
	default:
		// A real (attempted) delivery failed: count it now.
		pm.attempts++
		if pm.attempts >= len(retrySchedule) || !now.Before(pm.dueAt) {
			// Retry budget or the catch-up window exhausted: skip the missed
			// occurrence (no success timestamp).
			delete(s.pendingMissed, job.id)
			if r.Repeat == "once" {
				r.Enabled = false
				r.NextAt = ""
				r.DeliveryStatus = "failed"
				r.DeliveryError = truncateErr("missed delivery window expired: " + msg)
			}
			changed = true
			notifyChange = true
			failedSignal = true
		} else {
			// Intermediate retry failure: this entry gets its own next retry
			// time (bounded by the 5-minute window). Only a status change is a
			// logical change worth an invalidation event.
			delay := retrySchedule[pm.attempts-1]
			if remaining := pm.dueAt.Sub(now); delay > remaining {
				delay = remaining
			}
			pm.nextRetryAt = now.Add(delay)
			if r.DeliveryStatus != status || r.DeliveryError != msg {
				r.DeliveryStatus = status
				r.DeliveryError = msg
				changed = true
			}
			if changed {
				notifyChange = true
			}
		}
	}
	if changed {
		s.items[job.id] = r
		if perr := s.persistLocked(); perr != nil {
			s.logf("reminders: persist delivery status %s: %v", job.id, perr)
		}
	}
	s.armRetryLocked()
	onChange := s.onChange
	onFailed := s.onDeliveryFailed
	s.mu.Unlock()
	if err != nil {
		s.logf("reminders: notify %s failed: %v", job.id, err)
	}
	if notifyChange && onChange != nil {
		onChange()
	}
	if failedSignal && onFailed != nil {
		onFailed(job.id)
	}
}

// retrySchedule lists the delays between delivery retries of a missed reminder
// (after the first failed attempt waits retrySchedule[0], after the second
// retrySchedule[1], ...).
var retrySchedule = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}

// armRetryLocked (re)arms the single retry timer for the earliest next retry
// of all pending missed reminders (caller holds s.mu). A no-op before Start,
// after Close, when the master switch is off (the timer is re-armed by
// SetEnabled when it is switched back on), or when nothing is pending.
func (s *ReminderService) armRetryLocked() {
	if s.closed || !s.started {
		return
	}
	if !s.isEnabled() {
		s.stopRetryLocked()
		return
	}
	var earliest time.Time
	for _, pm := range s.pendingMissed {
		if pm.inFlight {
			continue
		}
		next := pm.nextRetryAt
		if next.IsZero() {
			next = s.now()
		}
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
		jobs := s.collectDueRetryJobsLocked()
		s.armRetryLocked()
		skippedIDs := s.skippedSinceArm
		if len(skippedIDs) > 0 {
			if perr := s.persistLocked(); perr != nil {
				s.logf("reminders: persist skipped missed: %v", perr)
			}
			s.skippedSinceArm = nil
		}
		onChange := s.onChange
		onFailed := s.onDeliveryFailed
		s.mu.Unlock()
		if len(skippedIDs) > 0 && onChange != nil {
			onChange()
		}
		if onFailed != nil {
			for _, id := range skippedIDs {
				onFailed(id)
			}
		}
		for _, job := range jobs {
			s.deliverJob(job)
		}
	})
	s.retryTimer = &activeTimer{gen: gen, stop: stop}
}

// ReconcileEnabled re-reads the reminders master switch (the Enabled
// callback reflects the atomically published capabilities) and reconciles the
// retry timer with it. Callers pass no boolean: a stale argument could arrive
// out of order after a newer switch state was published. With the switch off
// the retry timer is stopped (pending entries stay pending); with it on the
// timer is re-armed per each entry's own nextRetryAt (overdue entries are
// tried immediately; entries whose window expired are skipped when due).
func (s *ReminderService) ReconcileEnabled() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if !s.isEnabled() {
		s.stopRetryLocked()
		return
	}
	s.armRetryLocked()
}

// collectDueRetryJobsLocked starts delivery of every pending missed reminder
// whose next retry is due (caller holds s.mu). Each entry's own result drives
// its next retry; entries retry independently.
func (s *ReminderService) collectDueRetryJobsLocked() []deliveryJob {
	now := s.now()
	var out []deliveryJob
	for id, pm := range s.pendingMissed {
		if pm.inFlight || now.Before(pm.nextRetryAt) {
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
			s.skippedSinceArm = append(s.skippedSinceArm, id)
			continue
		}
		pm.inFlight = true
		out = append(out, deliveryJob{id: id, pending: pm, gen: pm.gen})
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

	// A user schedule change (at/repeat/weekday) or a disable invalidates the
	// current occurrence: a result from a delivery started before this update
	// must no longer apply to the (re)scheduled occurrence.
	scheduleChanged := !unchangedSchedule
	if scheduleChanged || !updated.Enabled {
		s.nextGen++
		updated.occGen = s.nextGen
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
	// New occurrence generation for this firing: a late result from an earlier
	// occurrence of the same ID (before a reload/re-arm) no longer matches.
	s.nextGen++
	occ := s.nextGen
	r.occGen = occ
	changed := false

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

	if shouldNotify {
		// deliverJob emits OnChange once the delivery status is known (a single
		// event per firing).
		s.deliverJob(deliveryJob{id: id, gen: occ})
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
