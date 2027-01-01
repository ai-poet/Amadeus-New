// Package system implements pure-Go system services (such as local reminders)
// independent of any GUI toolkit so they can be unit tested headlessly.
package system

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	defaultReminderTitle  = "提醒"
	defaultVoiceAgentName = "牧濑红莉栖"
	maxTitleRunes         = 80
	maxBodyRunes          = 400
	maxInMinutes          = 525600
	missedFireWindow      = 5 * time.Minute
	idempotencyWindow     = 2 * time.Minute
)

// ErrNotFound is returned when a reminder ID does not exist.
var ErrNotFound = errors.New("reminder not found")

// ErrClosed is returned by reminder writes (Create/Update/Delete) once Close
// has ended the service lifecycle: a closed service hands the persistence file
// back and must never modify it again (another instance may own it).
var ErrClosed = errors.New("reminder service is closed")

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
	Occurrence string
	ID         string
	Title      string
	Body       string
	Silent     bool
	SoundName  string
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
		"screenRecording", "accessibility", "inputMonitoring", "overlay", "usageStats":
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
	NotifyVoice  func() bool
	AgentName    func() string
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
	OnLog            func(reason string, _ ...any)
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
	notifyVoice      func() bool
	agentName        func() string
	now              func() time.Time
	after            func(d time.Duration, fn func()) (stop func())
	missedPolicy     string
	onChange         func()
	onDeliveryFailed func(id string)
	onLog            func(reason string, _ ...any)

	mu      sync.Mutex
	items   map[string]Reminder
	timers  map[string]activeTimer
	nextGen uint64
	closed  bool
	// persistGen is bumped on every successful persistLocked. Load reads the
	// file WITHOUT holding s.mu (Notify callbacks may take seconds); comparing
	// persistGen before and after the read lets it refuse a stale read that
	// would otherwise overwrite a write committed in the meantime. It is also
	// the token a deterministic Load test uses as its read/commit barrier.
	persistGen uint64
	// started is true after Start() completed; Close() cancels it.
	started bool
	// pendingMissed holds missed one-time reminders that are being delivered
	// or retried. Each entry owns its deadline, next retry time, attempt count
	// and in-flight flag; a single retry timer wakes for the earliest one. The
	// table is memory-only: a failed delivery is retried within the 5-minute
	// window (or until the app exits).
	pendingMissed map[string]*missedReminder
	retryTimer    *activeTimer
	// retryInFlight records reminder IDs that currently have an explicit
	// RetryDelivery one-off notification in flight (for daily/weekly reminders),
	// preventing duplicate concurrent deliveries while allowing sequential retries.
	retryInFlight map[string]bool
	// skippedSinceArm lists missed occurrences skipped (window exhausted) by
	// the last timer run and not yet persisted/announced.
	skippedSinceArm []string
	// readOnlyErr, when non-nil, explains why the store refuses to persist:
	// ErrCorruptFile (Load found a file it could not read or parse: the file
	// is never overwritten until a later Load succeeds) or ErrStorageUnready
	// (the first Load could not obtain a consistent snapshot: no write may
	// start from a list that does not reflect the file). A later successful
	// Load clears it.
	readOnlyErr error
	// afterLoadCapture / afterLoadRead are test hooks (see export_test.go):
	// called right after Load captured the persist generation and right after
	// it finished reading + validating the file (before the commit lock),
	// both outside s.mu.
	afterLoadCapture func()
	afterLoadRead    func()
	// loadedOnce records whether this service ever had a trustworthy view of
	// its file: when it did not, a Load that exhausts its retries makes the
	// store read-only with ErrStorageUnready (review-r7 B1) so a Create can
	// never write an empty list over reminders that were never read.
	loadedOnce bool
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
	// at is the parsed reminder time of the occurrence this entry delivers:
	// a reloaded copy of the same reminder with an equivalent instant (even
	// written as a different RFC3339 spelling) keeps the entry; a different
	// instant is a different occurrence and drops it.
	at time.Time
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
		notifyVoice:      opts.NotifyVoice,
		agentName:        opts.AgentName,
		now:              nowFn,
		after:            afterFn,
		missedPolicy:     policy,
		onChange:         opts.OnChange,
		onDeliveryFailed: opts.OnDeliveryFailed,
		onLog:            opts.OnLog,
		items:            make(map[string]Reminder),
		timers:           make(map[string]activeTimer),
		pendingMissed:    make(map[string]*missedReminder),
		retryInFlight:    make(map[string]bool),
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

func (s *ReminderService) isNotifyVoice() bool {
	if s.notifyVoice == nil {
		return false
	}
	return s.notifyVoice()
}

func (s *ReminderService) resolveAgentName() string {
	if s.agentName == nil {
		return ""
	}
	return s.agentName()
}

// FormatReminderNotification builds the notification title and body for r.
// When voiceEnabled is true, it formats the copy in the persona's voice (using
// agentName as title, defaulting to "牧濑红莉栖"); when false, the original
// reminder title and body are preserved verbatim.
func FormatReminderNotification(r Reminder, voiceEnabled bool, agentName string) (title, body string) {
	if !voiceEnabled {
		return r.Title, r.Body
	}
	title = strings.TrimSpace(agentName)
	if title == "" {
		title = defaultVoiceAgentName
	}
	rawBody := strings.TrimSpace(r.Body)
	rawTitle := strings.TrimSpace(r.Title)
	content := rawBody
	if rawTitle != "" && rawTitle != defaultReminderTitle && rawTitle != rawBody && !strings.Contains(rawBody, rawTitle) {
		// Keep the user's reminder title visible in the voiced body, bounded so
		// the notification never overflows platform body limits.
		prefix := rawTitle + " — "
		rest := truncateRunes(rawBody, maxBodyRunes-utf8.RuneCountInString(prefix))
		if rawBody == "" || rest == "" {
			content = rawTitle
		} else {
			content = prefix + rest
		}
	}
	if content == "" {
		return title, voicedNotificationBody("约定的时间到了哦，别忘了。")
	}
	return title, voicedNotificationBody("约定的时间到了哦：" + content)
}

// voicedNotificationBody wraps inner in 「」, clipping it when the wrapped body
// would exceed maxBodyRunes.
func voicedNotificationBody(inner string) string {
	const wrapRunes = 2 // 「 and 」
	inner = truncateRunes(inner, maxBodyRunes-wrapRunes)
	return "「" + inner + "」"
}

// truncateRunes returns s cut to at most max runes (never splitting UTF-8).
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	count := 0
	for i := range s {
		if count == max {
			return s[:i]
		}
		count++
	}
	return s
}

func (s *ReminderService) logReason(reason string) {
	if s.onLog != nil {
		s.onLog(reason)
	}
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
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	toNotify, changed := s.reconcileLocked(nil)
	if changed {
		if err := s.persistLocked(); err != nil {
			s.logReason("persist_failed")
		}
	}
	onChange := s.onChange
	s.mu.Unlock()

	// Deliver the missed one-time catch-ups first: a caller (or the
	// notification itself) may Close the service while they run.
	delivered := len(toNotify) > 0
	for _, job := range toNotify {
		s.deliverJob(job)
	}
	if changed && onChange != nil {
		if delivered {
			// Only announce the reconciliation while the service is still
			// live: a Close during the catch-up deliveries above ends the
			// lifecycle, and a stale "reminders changed" signal must not reach
			// the page afterwards.
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return
			}
		}
		onChange()
	}
}

// reconcileLocked reconciles every loaded reminder against the current time
// (caller holds s.mu, s.started is true and the service is not closed). It is
// shared by Start and the hot reload path (Load on a started service):
//
//   - disabled items get no timer;
//   - future items get a fresh timer (any pre-existing timer is replaced);
//   - overdue one-time items use the 5-minute fireOnce catch-up (or are skipped:
//     policy skip, window passed, reminders master switch off) — the catch-up
//     deliveries are returned for the caller to run after unlocking;
//   - overdue daily/weekly items advance to their next occurrence and get a
//     timer (a missed repeated occurrence is skipped, never caught up).
//
// keepPending names pending missed occurrences that must be left alone (a
// hot reload kept them for the same schedule): their item stays in
// pendingMissed with its attempt budget and deadline.
//
// changed reports whether any item was consumed, advanced or dropped.
func (s *ReminderService) reconcileLocked(keepPending map[string]*missedReminder) (toNotify []deliveryJob, changed bool) {
	now := s.now()
	for id, r := range s.items {
		if !r.Enabled {
			s.stopTimerLocked(id)
			continue
		}
		if _, kept := keepPending[id]; kept {
			// The occurrence is already being delivered/retried: leave it to
			// its pending entry (do not re-arm, do not create a second job).
			continue
		}
		// A timer armed before Start/reload (the desktop host attaches the
		// notification scope after HTTP starts) must not fire ahead of this
		// reconciliation: stop it and let the reconcile decide (future -> fresh
		// timer, just missed -> catch-up or skip).
		s.stopTimerLocked(id)
		at, err := time.Parse(time.RFC3339, r.At)
		if err != nil {
			r.Enabled = false
			r.NextAt = ""
			s.items[id] = r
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
		if r.Repeat == "once" && s.missedPolicy == "fireOnce" && now.Sub(at) <= missedFireWindow {
			if !s.isEnabled() {
				// Master switch off: the occurrence is skipped, not deferred.
				r.Enabled = false
				r.NextAt = ""
				s.items[id] = r
				changed = true
				continue
			}
			s.nextGen++
			entry := &missedReminder{gen: s.nextGen, dueAt: at.Add(missedFireWindow), inFlight: true, at: at}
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
			changed = true
		}
	}
	return toNotify, changed
}

// Close ends the service lifecycle: all pending timers are stopped, retries
// cancelled, queued deliveries dropped, late delivery results discarded, and
// every later write (Create/Update/Delete) is refused with ErrClosed so the
// persistence file is handed back untouched (another instance may own it).
func (s *ReminderService) Close() {
	s.mu.Lock()
	s.closed = true
	s.started = false
	s.stopRetryLocked()
	clear(s.retryInFlight)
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

// Create validates and persists a new reminder, returning an existing entry
// when ClientRequestID matches within the 2-minute idempotency window.
func (s *ReminderService) Create(in CreateInput) (Reminder, error) {
	return s.create(in, true)
}

// CreateLocal saves a visible disabled item in the same transaction when
// delivery is unavailable. Never arm and then race to cancel a timer.
func (s *ReminderService) CreateLocal(in CreateInput, granted bool) (Reminder, error) {
	return s.create(in, granted && s.isEnabled())
}

func (s *ReminderService) create(in CreateInput, enabled bool) (Reminder, error) {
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
	if s.closed {
		s.mu.Unlock()
		return Reminder{}, ErrClosed
	}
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
		Enabled:         enabled,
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
	if r.Enabled && !s.closed && s.started {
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
	if s.closed {
		s.mu.Unlock()
		return Reminder{}, ErrClosed
	}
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

	// Schedule fields (at/repeat/weekday) unchanged by this update, regardless
	// of the Enabled flag or the current time: only these comparisons decide
	// whether the user changed (or disabled/re-enabled) the schedule.
	scheduleFieldsUnchanged := updated.At == existing.At && updated.Repeat == existing.Repeat && updated.Weekday == existing.Weekday
	explicitEnable := patch.Enabled != nil && updated.Enabled
	explicitDisable := patch.Enabled != nil && !updated.Enabled

	// A pending missed delivery keeps an already-enabled one-time reminder
	// "due in the past": it stays enabled (and pending) unless this update
	// changes its schedule (at/repeat/weekday) or disables it; a title/body
	// edit keeps the pending delivery (it re-reads the text when it notifies).
	// Otherwise an unchanged pending reminder needs no past-time validation.
	_, pending := s.pendingMissed[id]
	if updated.Enabled && updated.Repeat == "once" && pending && existing.Enabled && scheduleFieldsUnchanged {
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

	// A user schedule change (at/repeat/weekday), an explicit disable or an
	// explicit re-enable invalidates the current occurrence: a result from a
	// delivery started before this update must no longer apply to the new (or
	// re-armed) occurrence. NOT invalidated (the occurrence keeps its occGen):
	//   - a title/body edit, including on a once reminder already consumed by
	//     its firing (existing.Enabled=false, enabled stayed false: the in-flight
	//     delivery result is still the valid result of that occurrence);
	//   - a title/body edit while a daily/weekly is being delivered.
	// The decision uses SETTINGS (the explicit Enabled patch plus the schedule
	// fields), never the current time: a once reminder consumed by its firing
	// therefore keeps its occurrence through a title/body edit.
	// Invalidating operations (by SETTINGS, never by the clock):
	//   - schedule fields changed;
	//   - an explicit disable (even for an already-consumed once: the user
	//     turned it off while its notification was in flight, so that result
	//     no longer applies);
	//   - an explicit re-enable of a disabled reminder (a fresh occurrence).
	// A title/body edit, including on a once already consumed by its firing,
	// keeps the occurrence (the in-flight result is still its valid result).
	if !scheduleFieldsUnchanged || explicitDisable || (explicitEnable && !existing.Enabled) {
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
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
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

// RetryDelivery re-delivers a reminder whose last delivery failed without
// changing its schedule. A repeated (daily/weekly) reminder keeps its ID,
// Repeat, Weekday and NextAt: the catch-up delivery is a one-off notification
// (no Advance/consume of the schedule timer). A one-time (once) reminder that
// is still enabled and pending inside the missed delivery window gets its
// pending catch-up entry re-armed immediately (nextRetryAt = now, attempts
// reset within budget, deadline refreshed to now+missedFireWindow); a one-time
// reminder that was already consumed (Enabled=false, NextAt="") is re-armed:
//   - if its last occurrence is within missedFireWindow of now (use At as the
//     occurrence time), it gets a fresh pendingMissed entry due now+missedFireWindow;
//   - otherwise it is rescheduled to now+1min (a true reschedule for a one-shot
//     reminder only, same ID) and its DeliveryStatus cleared so the next firing
//     records a fresh result.
//
// Returns the reminder after the call. Must be called on a started service.
func (s *ReminderService) RetryDelivery(id string) (Reminder, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Reminder{}, ErrClosed
	}
	r, ok := s.items[id]
	if !ok {
		s.mu.Unlock()
		return Reminder{}, ErrNotFound
	}
	if !s.isEnabled() {
		s.mu.Unlock()
		return Reminder{}, errRemindersMasterOff
	}
	now := s.now()

	switch r.Repeat {
	case "daily", "weekly":
		// 周期提醒：保持 At/NextAt/Repeat/Weekday/Enabled/ID 及现有定时器不变，
		// 仅执行一次独立补发；若当前已在补发中，直接返回现状态避免重复通知。
		if s.retryInFlight[id] {
			cur := withNextAt(r)
			s.mu.Unlock()
			return cur, nil
		}
		s.retryInFlight[id] = true
		s.mu.Unlock()

		err := s.deliverJob(deliveryJob{id: id, retry: true})
		updated, exists := s.Get(id)
		if !exists {
			updated = withNextAt(r)
		}
		return updated, err

	default: // "once"（或未填重复模式）
		if r.Enabled {
			// 仍在启用态：优先复用并重置已有的 pendingMissed 条目；若无条目则新建并立即补发。
			if pm, has := s.pendingMissed[id]; has {
				if pm.inFlight {
					cur := withNextAt(r)
					s.mu.Unlock()
					return cur, nil
				}
				s.nextGen++
				pm.gen = s.nextGen
				pm.attempts = 0
				pm.nextRetryAt = time.Time{}
				pm.dueAt = now.Add(missedFireWindow)
				pm.inFlight = true
				job := deliveryJob{id: id, pending: pm, gen: pm.gen}
				s.mu.Unlock()

				err := s.deliverJob(job)
				updated, exists := s.Get(id)
				if !exists {
					updated = withNextAt(r)
				}
				return updated, err
			}

			at, perr := time.Parse(time.RFC3339, r.At)
			if perr != nil {
				at = now
			}
			s.stopTimerLocked(id)
			s.nextGen++
			entry := &missedReminder{
				gen:      s.nextGen,
				dueAt:    now.Add(missedFireWindow),
				inFlight: true,
				at:       at,
			}
			s.pendingMissed[id] = entry
			job := deliveryJob{id: id, pending: entry, gen: entry.gen}
			s.mu.Unlock()

			err := s.deliverJob(job)
			updated, exists := s.Get(id)
			if !exists {
				updated = withNextAt(r)
			}
			return updated, err
		}

		// 已消费的一次性提醒：若原触发时间仍在补发窗口内，则保留 At、重新启用并立即补发；
		// 否则按同一 ID 重排至 now+1min 并清空投递状态等待重新触发。
		at, perr := time.Parse(time.RFC3339, r.At)
		if perr == nil && !at.After(now) && now.Sub(at) <= missedFireWindow {
			existing := r
			r.Enabled = true
			r = withNextAt(r)
			s.nextGen++
			r.occGen = s.nextGen
			s.items[id] = r
			if err := s.persistLocked(); err != nil {
				s.items[id] = existing
				s.mu.Unlock()
				return Reminder{}, err
			}
			s.stopTimerLocked(id)
			s.nextGen++
			entry := &missedReminder{
				gen:      s.nextGen,
				dueAt:    now.Add(missedFireWindow),
				inFlight: true,
				at:       at,
			}
			s.pendingMissed[id] = entry
			job := deliveryJob{id: id, pending: entry, gen: entry.gen}
			onChange := s.onChange
			s.mu.Unlock()

			err := s.deliverJob(job)
			if err != nil && onChange != nil && existing.DeliveryStatus == "failed" && truncateErr(err.Error()) == existing.DeliveryError {
				// Enabled 已从 false 变为 true，但 DeliveryError 文案未变时补发一次变更通知。
				onChange()
			}
			updated, exists := s.Get(id)
			if !exists {
				updated = withNextAt(r)
			}
			return updated, err
		}

		existing := r
		next := now.Add(time.Minute)
		r.At = next.Format(time.RFC3339)
		r.Enabled = true
		r.NextAt = r.At
		r.DeliveryStatus = ""
		r.DeliveryError = ""
		s.nextGen++
		r.occGen = s.nextGen
		s.items[id] = r
		if err := s.persistLocked(); err != nil {
			s.items[id] = existing
			s.mu.Unlock()
			return Reminder{}, err
		}
		s.clearPendingLocked(id)
		if !s.closed && s.started {
			s.scheduleLocked(r, time.Minute)
		}
		onChange := s.onChange
		res := withNextAt(r)
		s.mu.Unlock()
		if onChange != nil {
			onChange()
		}
		return res, nil
	}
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
	scheduledAt := r.At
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
			s.logReason("persist_failed")
		}
	}
	onChange := s.onChange
	s.mu.Unlock()

	if shouldNotify {
		// deliverJob emits OnChange once the delivery status is known (a single
		// event per firing).
		s.deliverJob(deliveryJob{id: id, gen: occ, scheduledAt: scheduledAt})
		return
	}
	if changed && onChange != nil {
		onChange()
	}
}
