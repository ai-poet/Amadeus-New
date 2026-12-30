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
	notifyVoice      func() bool
	agentName        func() string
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

// errLoadSuperseded is returned by Load when the file could not be read
// consistently within its bounded retries: a write committed or the file was
// rewritten while it was being read. A running service keeps its in-memory
// state; a service that never loaded anything becomes read-only (no write may
// start from a list that does not reflect the file) until a later Load
// succeeds.
var errLoadSuperseded = errors.New("reminders: reload superseded by concurrent writes")

// ErrStorageUnready is returned by reminder writes while the store has no
// trustworthy view of its file: the first Load could not complete (a
// concurrent write kept changing the file while it was being read). The file
// is intact — it is left untouched until a later Load succeeds. Unlike
// ErrCorruptFile it does NOT ask the user to repair anything.
var ErrStorageUnready = errors.New("reminders: cannot load reminder data reliably, please reload or restart the app")

// Load reads reminders from disk. A missing file initializes an empty list
// (any previous list and its timers are replaced). Invalid JSON or an
// unreadable existing file returns an error (wrapping ErrCorruptFile) and keeps
// the service read-only (refusing later writes) until a later Load succeeds;
// the previously loaded list stays in memory. A successful Load clears the
// read-only state and stops every timer of the previous list.
//
// Ownership (review-r6 B1): the file is read WITHOUT holding s.mu (Notify /
// OnChange callbacks must never be taken, and a slow disk must not block
// reads). The read is a speculative snapshot: before committing it, Load
// verifies that nothing changed while it was reading — the file identity
// (inode/size/mtime) and the in-memory persist generation. A concurrent
// Create/Update/Delete, a timer fire or a delivery result bumps the persist
// generation; a manual file rewrite changes the file identity. On either the
// read is discarded and retried, so a stale read can never overwrite a write
// that committed meanwhile. After a bounded number of attempts Load returns
// an error and leaves the current state untouched.
//
// Hot reload contract (review-r5 S2): on a started service a successful Load
// reconciles the new list exactly like Start does (see reconcileLocked) —
// future items get timers, overdue daily/weekly items advance to their next
// occurrence (never left stranded in the past), and missed one-time items are
// caught up or skipped per MissedPolicy, except that a missed occurrence
// already being delivered/retried for the SAME schedule keeps its pending
// identity, attempt budget and deadline (see commitLoadLocked). The catch-up
// deliveries run outside the lock before Load returns; the OnChange signal is
// emitted first. Callers that load at startup must still call Start
// afterwards.
func (s *ReminderService) Load() error {
	path, err := s.ResolvedPath()
	if err != nil {
		return err
	}
	const maxLoadAttempts = 3
	for attempt := 0; attempt < maxLoadAttempts; attempt++ {
		s.mu.Lock()
		genBefore := s.persistGen
		hook := s.afterLoadCapture
		s.mu.Unlock()
		if hook != nil {
			hook()
		}

		// Snapshot the file identity BEFORE reading: a replacement racing
		// with ReadFile is detected by comparing with a fresh stat after it.
		stBefore, statErr := os.Stat(path)
		raw, readErr := os.ReadFile(path)
		if readErr == nil || os.IsNotExist(readErr) {
			if statErr == nil && stBefore != nil && !identicalFile(stBefore, path) {
				// The file was replaced/re-written while it was read: retry
				// with a fresh identity / content.
				continue
			}
			if readErr == nil && (statErr != nil || stBefore == nil) {
				continue
			}
		}
		s.mu.Lock()
		afterRead := s.afterLoadRead
		s.mu.Unlock()
		if afterRead != nil {
			afterRead()
		}
		s.mu.Lock()
		if s.persistGen != genBefore {
			// A write (CRUD, timer fire, delivery result) committed while the
			// file was being read: the bytes may predate it. Retry.
			s.mu.Unlock()
			continue
		}
		if readErr != nil && !os.IsNotExist(readErr) {
			// The file exists (or cannot be inspected): never overwrite what
			// could not be read.
			s.readOnlyErr = fmt.Errorf("%w: read reminders file: %v", ErrCorruptFile, readErr)
			s.mu.Unlock()
			return s.readOnlyErr
		}
		loaded := make(map[string]Reminder)
		if readErr == nil {
			var list []Reminder
			if parseErr := json.Unmarshal(raw, &list); parseErr != nil {
				s.readOnlyErr = fmt.Errorf("%w: parse reminders file: %v", ErrCorruptFile, parseErr)
				s.mu.Unlock()
				return s.readOnlyErr
			}
			for _, r := range list {
				if strings.TrimSpace(r.ID) == "" {
					continue
				}
				loaded[r.ID] = withNextAt(r)
			}
		}
		return s.commitLoadLocked(loaded)
	}
	// Every speculative read conflicted with a concurrent write or a file
	// rewrite. A running service keeps its (healthy) in-memory snapshot and
	// simply retries later. A service that never loaded anything has NO
	// trustworthy view of the file: make it read-only so a Create cannot write
	// an empty list over reminders that were never read (review-r7 B1).
	s.mu.Lock()
	if !s.loadedOnce {
		s.readOnlyErr = ErrStorageUnready
	}
	s.mu.Unlock()
	return fmt.Errorf("%w (%s)", errLoadSuperseded, path)
}

// identicalFile reports whether path still refers to the same file version as
// before (same inode, size and modification time). A replaced/rewritten file
// fails the check.
func identicalFile(before os.FileInfo, path string) bool {
	after, err := os.Stat(path)
	if err != nil {
		return false
	}
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

// commitLoadLocked installs a loaded list (caller holds s.mu and has verified
// that no write committed since the read started) and, on a started service,
// reconciles it like Start. It releases s.mu before running the OnChange and
// the catch-up deliveries.
func (s *ReminderService) commitLoadLocked(loaded map[string]Reminder) error {
	// Invalidate every timer of the previous list: its generation must no longer
	// fire for an item that now has a different (or no) schedule.
	for id := range s.timers {
		s.stopTimerLocked(id)
	}
	// A missed one-time occurrence that is still being delivered or retried
	// (pendingMissed) and whose schedule is unchanged in the reloaded file
	// keeps its pending entry: inFlight, deadline, attempts and nextRetryAt
	// survive the reload, and the same occurrence is not sent a second time.
	// Anything else drops its pending entry.
	kept := make(map[string]*missedReminder)
	for id, pm := range s.pendingMissed {
		r, ok := loaded[id]
		if !ok || !r.Enabled || r.Repeat != "once" {
			continue
		}
		at, perr := time.Parse(time.RFC3339, r.At)
		if perr != nil || !at.Equal(pm.at) {
			continue
		}
		kept[id] = pm
	}
	s.nextGen++
	s.items = loaded
	s.pendingMissed = kept
	s.stopRetryLocked()
	s.readOnlyErr = nil
	s.loadedOnce = true
	// Hot reload: a started service reconciles the freshly loaded list exactly
	// like Start (timers for future items, overdue daily/weekly advanced to
	// their next occurrence, missed one-time items per MissedPolicy; the
	// kept pending entries are not reconciled again). The catch-up deliveries
	// run after s.mu is released, before commitLoadLocked returns.
	var toNotify []deliveryJob
	changed := false
	if s.started && !s.closed {
		toNotify, changed = s.reconcileLocked(kept)
		if changed {
			if perr := s.persistLocked(); perr != nil {
				s.logf("reminders: persist on reload: %v", perr)
			}
		}
		s.armRetryLocked()
	}
	live := !s.closed
	onChange := s.onChange
	s.mu.Unlock()
	if changed && live && onChange != nil {
		onChange()
	}
	for _, job := range toNotify {
		s.deliverJob(job)
	}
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
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	toNotify, changed := s.reconcileLocked(nil)
	if changed {
		if err := s.persistLocked(); err != nil {
			s.logf("reminders: persist on start: %v", err)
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

// errRemindersDisabled is the recorded delivery error when the reminders
// master switch is off at delivery time.
var errRemindersDisabled = errors.New("reminders are disabled")

// errRemindersMasterOff is returned by RetryDelivery when the reminders master
// switch is turned off.
var errRemindersMasterOff = errors.New("提醒总开关已关闭")

// deliveryJob identifies one notification to deliver. The notification content
// is re-read from the reminder at delivery time (under s.mu) so a reminder
// deleted, disabled or edited while queued is honoured or skipped.
type deliveryJob struct {
	id      string
	pending *missedReminder // nil for a scheduled (timer) or manual retry delivery
	// gen is the occurrence generation (pending.gen for catch-up, s.nextGen for
	// scheduled deliveries) — a result for a superseded occurrence is ignored.
	gen uint64
	// retry marks a one-off manual catch-up delivery for a repeated reminder
	// (daily/weekly): skips occGen/pendingMissed checks and never mutates the
	// reminder's schedule or timers.
	retry bool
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

// notificationFor builds the platform notification payload for reminder r.
// The delivery outcome is Host.Notify's return value (synchronous contract).
func (s *ReminderService) notificationFor(r Reminder) Notification {
	title, body := FormatReminderNotification(r, s.isNotifyVoice(), s.resolveAgentName())
	return Notification{
		ID:     "amadeus:reminder:" + r.ID,
		Title:  title,
		Body:   body,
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
func (s *ReminderService) deliverJob(job deliveryJob) error {
	s.mu.Lock()
	if s.closed {
		if job.retry {
			delete(s.retryInFlight, job.id)
		}
		// Closed: queued work must not be delivered any more.
		s.mu.Unlock()
		return ErrClosed
	}
	r, ok := s.items[job.id]
	if !ok {
		if job.retry {
			delete(s.retryInFlight, job.id)
		}
		// Deleted while queued: drop its pending entry too.
		if job.pending != nil {
			if pm, has := s.pendingMissed[job.id]; has && pm == job.pending {
				delete(s.pendingMissed, job.id)
				s.armRetryLocked()
			}
		}
		s.mu.Unlock()
		return ErrNotFound
	}
	if job.retry {
		// 周期提醒的手动重试补发：跳过 occGen 与 pendingMissed 校验，直接发送一次通知，
		// 不修改现有计划与定时器。
	} else if job.pending != nil {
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
			return nil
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
			return nil
		}
	} else {
		// A scheduled firing: the timer already consumed (once) or advanced
		// (daily/weekly) the reminder, so Enabled may be false now. Skip only if
		// the occurrence was superseded (reload/re-fire/update changed occGen)
		// or the reminder was deleted (handled above).
		if job.gen != 0 && r.occGen != job.gen {
			s.mu.Unlock()
			return nil
		}
	}
	if !s.isEnabled() {
		if job.retry {
			delete(s.retryInFlight, job.id)
			s.mu.Unlock()
			return errRemindersMasterOff
		}
		if job.pending != nil {
			// Master switch off: the catch-up delivery is held (paused) until
			// the switch is back on (ReconcileEnabled re-arms it).
			pm := s.pendingMissed[job.id]
			if pm != nil {
				pm.inFlight = false
				s.armRetryLocked()
			}
			s.mu.Unlock()
			return errRemindersDisabled
		}
		// A scheduled firing consumed the occurrence when its timer fired; with
		// the master switch off the notification is suppressed and the status
		// recorded as failed.
		s.mu.Unlock()
		s.handleDeliveryResult(job, errRemindersDisabled)
		return errRemindersDisabled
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
	return err
}

func deliveryLabel(err error) (status, msg string) {
	if err == nil {
		return "delivered", ""
	}
	return "failed", err.Error()
}

// truncateErr bounds a recorded delivery error to maxErrBytes bytes without
// splitting a UTF-8 sequence (cuts back to the last rune boundary).
func truncateErr(msg string) string {
	const maxErrBytes = 300
	if len(msg) <= maxErrBytes {
		return msg
	}
	cut := maxErrBytes
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

// handleDeliveryResult applies the outcome of one delivery attempt under s.mu
// in a single critical section: the in-flight flag, attempt count, next retry
// time (or consumption/skip) and the retry timer are committed together, so
// no timer can observe a half-applied state and re-send the same occurrence.
//
// The Host adapter is synchronous (ScopeHost.Notify waits for NSGo's done
// callback), so this runs on the caller's goroutine right after Notify
// returns; the Go-side result application cannot start after Close without
// seeing s.closed under the lock and discarding it (the OS-side notification
// itself is not recalled).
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
	if job.retry {
		delete(s.retryInFlight, job.id)
	}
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
		// Scheduled (timer) delivery or manual retry delivery for a repeated
		// reminder: the reminder was already advanced (daily/weekly) or
		// consumed (once) when the timer fired (or kept untouched for retry).
		// A successful delivery records the success time; either way the status
		// is recorded. A result for a superseded scheduled occurrence is ignored.
		if !job.retry && job.gen != 0 && r.occGen != job.gen {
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
// after Close, when the master switch is off (ReconcileEnabled re-arms the
// timer when the switch is turned back on), or when nothing is pending.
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

// persistLocked writes the current list atomically (temp file + rename).
// Caller holds s.mu. On success it advances s.persistGen (the Load ownership
// token: see Load).
func (s *ReminderService) persistLocked() error {
	if s.readOnlyErr != nil {
		// The refusal keeps its cause: a corrupt file (repair it) vs. a
		// store whose data was not loaded reliably (reload / restart).
		return s.readOnlyErr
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
	// Advance the ownership token: a Load that started reading before this
	// write must not commit its (stale) snapshot over it.
	s.persistGen++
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
