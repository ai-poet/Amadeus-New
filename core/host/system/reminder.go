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
	// started is true after Start() completed; Close() (or a Load error) cancels it.
	started bool
	// pendingMissed holds one-time reminders that were due while the service was
	// not running (or while notifications were unavailable) and have not been
	// delivered yet. It is memory-only: a failed delivery is retried until the
	// app exits.
	pendingMissed map[string]missedReminder
	retryTimer    *activeTimer
	retryTries    map[string]int
	// readOnly is set when Load found a file it could not parse: the file is
	// never overwritten until the process restarts with a repaired file.
	readOnly string
}

type missedReminder struct {
	dueAt time.Time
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
		pendingMissed: make(map[string]missedReminder),
		retryTries:    make(map[string]int),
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
// without error. Invalid JSON returns an error (wrapping ErrCorruptFile) and
// preserves the prior list. Any timers from a previous list are stopped first.
func (s *ReminderService) Load() error {
	path, err := s.ResolvedPath()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var list []Reminder
	if err := json.Unmarshal(raw, &list); err != nil {
		s.mu.Lock()
		s.readOnly = fmt.Sprintf("%v", err)
		s.mu.Unlock()
		return fmt.Errorf("%w: parse reminders file: %v", ErrCorruptFile, err)
	}
	loaded := make(map[string]Reminder, len(list))
	for _, r := range list {
		if strings.TrimSpace(r.ID) == "" {
			continue
		}
		loaded[r.ID] = withNextAt(r)
	}
	s.mu.Lock()
	// Invalidate every timer of the previous list: its generation must no longer
	// fire for an item that now has a different (or no) schedule.
	for id := range s.timers {
		s.stopTimerLocked(id)
	}
	s.nextGen++
	s.items = loaded
	s.pendingMissed = make(map[string]missedReminder)
	s.retryTries = make(map[string]int)
	s.stopRetryLocked()
	s.mu.Unlock()
	return nil
}

// Start reconciles loaded reminders against the current time, handles missed
// reminders according to MissedPolicy, and schedules all active timers.
//
// It must be called only once the notification host is ready (in the desktop
// shell: after the NSGo scope is attached), because missed one-time reminders
// are delivered here. A failed delivery is recorded on the reminder
// (DeliveryStatus="failed") and retried while the service runs; a one-time
// reminder whose delivery failed stays enabled instead of being consumed.
func (s *ReminderService) Start() {
	var toNotify []Notification
	changed := false

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	now := s.now()
	for id, r := range s.items {
		if !r.Enabled {
			s.stopTimerLocked(id)
			continue
		}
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
		if r.Enabled && r.Repeat == "once" && s.missedPolicy == "fireOnce" && now.Sub(at) <= missedFireWindow && s.isEnabled() {
			// The occurrence is at most 5 minutes late: deliver it now and keep the
			// reminder enabled until the delivery succeeds (see handleDeliveryResult).
			s.pendingMissed[id] = missedReminder{dueAt: at.Add(missedFireWindow)}
			toNotify = append(toNotify, s.notificationFor(r, id))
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
	s.started = true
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
func (s *ReminderService) notificationFor(r Reminder, id string) Notification {
	n := Notification{
		ID:        "amadeus:reminder:" + r.ID,
		Title:     r.Title,
		Body:      r.Body,
		Silent:    !s.isSound(),
		SoundName: "message-new-instant",
	}
	rid := id
	n.Result = func(err error) { s.handleDeliveryResult(rid, err) }
	return n
}

// deliver calls Host.Notify for n and hands the outcome to n.Result exactly once.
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
	err := s.host.Notify(n)
	finish(err)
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

// handleDeliveryResult records the outcome of a notification delivery.
// A failed delivery of a missed one-time reminder keeps it enabled and retries
// it (bounded by the retry schedule and the 5-minute window) instead of being
// silently consumed.
func (s *ReminderService) handleDeliveryResult(id string, err error) {
	now := s.now()
	status, msg := deliveryLabel(err)
	s.mu.Lock()
	changed := false
	if r, ok := s.items[id]; ok {
		if r.DeliveryStatus != status || r.DeliveryError != msg {
			r.DeliveryStatus = status
			r.DeliveryError = truncateErr(msg)
			changed = true
		}
		if pm, pending := s.pendingMissed[id]; pending {
			if err == nil {
				delete(s.pendingMissed, id)
				delete(s.retryTries, id)
				if r.Repeat == "once" {
					// The missed one-time reminder is now delivered: consume it.
					r.LastFiredAt = now.Format(time.RFC3339)
					r.Enabled = false
					r.NextAt = ""
					changed = true
				}
			} else {
				// Delivery failed: a one-time reminder stays enabled (not consumed)
				// while the missed occurrence is retried; the retry budget is 1 + len(retrySchedule).
				attempt := s.retryTries[id] + 1
				if attempt >= len(retrySchedule) || !now.Before(pm.dueAt) {
					delete(s.pendingMissed, id)
					delete(s.retryTries, id)
					if r.Repeat == "once" {
						r.Enabled = false
						r.NextAt = ""
					}
				} else {
					s.retryTries[id] = attempt
					delay := retrySchedule[attempt-1]
					if remaining := pm.dueAt.Sub(now); delay > remaining {
						delay = remaining
					}
					s.armRetryLocked(delay)
				}
				if r.Repeat == "once" {
					r.LastFiredAt = now.Format(time.RFC3339)
					changed = true
				}
			}
			s.items[id] = r
		} else if r.Repeat != "once" && err == nil && r.LastFiredAt == "" {
			r.LastFiredAt = now.Format(time.RFC3339)
			changed = true
		}
		if changed {
			s.items[id] = r
		}
	} else {
		delete(s.pendingMissed, id)
		delete(s.retryTries, id)
	}
	if changed {
		if perr := s.persistLocked(); perr != nil {
			s.logf("reminders: persist delivery status %s: %v", id, perr)
		}
	}
	onChange := s.onChange
	s.mu.Unlock()
	if err != nil {
		s.logf("reminders: notify %s failed: %v", id, err)
	}
	if changed && onChange != nil {
		onChange()
	}
}

// retrySchedule lists the delays between delivery retries of a missed reminder
// (first failure waits retrySchedule[0], the next retrySchedule[1], ...).
var retrySchedule = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}

// armRetryLocked schedules (or reschedules) the single retry timer (caller holds s.mu).
func (s *ReminderService) armRetryLocked(d time.Duration) {
	if d <= 0 || s.closed || !s.started {
		return
	}
	if s.retryTimer != nil {
		if s.retryTimer.stop != nil {
			s.retryTimer.stop()
		}
		s.retryTimer = nil
	}
	s.nextGen++
	gen := s.nextGen
	stop := s.after(d, func() {
		s.mu.Lock()
		if s.closed || !s.started || s.retryTimer == nil || s.retryTimer.gen != gen {
			s.mu.Unlock()
			return
		}
		s.retryTimer = nil
		jobs := s.collectRetryJobsLocked()
		s.mu.Unlock()
		for _, n := range jobs {
			s.deliver(n)
		}
	})
	s.retryTimer = &activeTimer{gen: gen, stop: stop}
}

// collectRetryJobsLocked re-attempts delivery of every pending missed reminder
// (caller holds s.mu). Each reminder's Result callback drives the next retry.
func (s *ReminderService) collectRetryJobsLocked() []Notification {
	now := s.now()
	var out []Notification
	if !s.isEnabled() {
		// Reminders were switched off: drop the pending missed occurrences.
		for id := range s.pendingMissed {
			delete(s.pendingMissed, id)
			delete(s.retryTries, id)
		}
		return out
	}
	for id, pm := range s.pendingMissed {
		r, ok := s.items[id]
		if !ok || !r.Enabled {
			delete(s.pendingMissed, id)
			delete(s.retryTries, id)
			continue
		}
		if !now.Before(pm.dueAt) {
			// Retry window exhausted: give up on this missed occurrence.
			delete(s.pendingMissed, id)
			delete(s.retryTries, id)
			if r.Repeat == "once" {
				r.Enabled = false
				r.NextAt = ""
				r.DeliveryStatus = "failed"
				r.DeliveryError = truncateErr("missed delivery window expired: " + r.DeliveryError)
				s.items[id] = r
				if perr := s.persistLocked(); perr != nil {
					s.logf("reminders: persist skipped missed %s: %v", id, perr)
				}
			}
			continue
		}
		out = append(out, s.notificationFor(r, id))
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
	if !s.closed {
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
		// Keeping an already-enabled reminder as-is must not drop a pending missed
		// delivery; any schedule change (at/repeat/weekday) reschedules it and
		// clears the pending delivery.
		_, pending := s.pendingMissed[id]
		unchanged := existing.Enabled && updated.At == existing.At && updated.Repeat == existing.Repeat && updated.Weekday == existing.Weekday
		if pending && unchanged {
			// keep the pending missed delivery as-is
		} else {
			s.scheduleLocked(updated, nextAt.Sub(now))
		}
	} else {
		s.stopTimerLocked(id)
		s.clearPendingLocked(id)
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
	delete(s.retryTries, id)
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
	if shouldNotify {
		n := s.notificationFor(r, id)
		notif = &n
		r.LastFiredAt = now.Format(time.RFC3339)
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
	default: // "once"
		// Whether or not the notification can be sent (master switch off suppresses it),
		// a one-time reminder is consumed when it fires so it does not spin.
		r.Enabled = false
		r.NextAt = ""
		s.items[id] = r
	}

	if err := s.persistLocked(); err != nil {
		s.logf("reminders: persist after fire %s: %v", id, err)
	}
	onChange := s.onChange
	s.mu.Unlock()

	if notif != nil {
		s.deliver(*notif)
	}
	if onChange != nil {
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
