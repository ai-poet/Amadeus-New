package main

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

// 2-1 她主动来电（she reaches out first）.
//
// Once a day, at a random moment inside the configurable waking window
// (fun.callMe.wakingHours, default 10:00–21:00), she "calls": a system
// notification titled with her name (ID amadeus:callme, body in her voice)
// goes out, and pressing it opens the main window on the stage with a call
// card. Disruptive, so fun.callMe.enabled defaults to false.
//
// Rules:
//   - one call per calendar day ("call day", 00:00–23:59) capped at maxPerDay
//     (default 1);
//   - at least minGapHours (default 6h) since the last actual call;
//   - never fires inside the bubble quiet hours (fun.petBubbles.quietHours,
//     default 00:00–07:00) — the quiet window is shared with pet bubbles;
//   - never fires inside 00:00–01:59 (the shared bubble-day boundary,
//     petBubbleDayStartHour) — a waking window that crosses midnight is
//     callable up to 23:59 and again from 02:00 (see callableSegments);
//   - when the moment arrives while a call/recording/speaking is in progress
//     (Busy) or the app is muted (skipNow, e.g. inCall reported without busy),
//     the call is skipped and re-scheduled: after the busy state, or to a later
//     random moment still inside the waking window (or the next day's).
//
// No "long time since we talked" heuristics: only the daily random moment.
//
// Waking windows cross midnight when start > end (e.g. 23:00–02:00), the same
// semantics as config.ParseQuietHours: start <= end is same-day [start, end),
// start > end is [start, 24:00) ∪ [00:00, end). start == end is not a window
// (ParseQuietHours treats it as empty; Normalized rejects it in YAML/JSON and
// falls back to 10:00–21:00 here).
const (
	// petCallNotificationID is the OS notification ID for her proactive call.
	// Pressing it is routed by resolveNotificationPress to the stage.
	petCallNotificationID = "amadeus:callme"
	// petCallEvent is pushed to the main window when the call notice is shown
	// (notification press or stage-only delivery when the app is in front).
	petCallEvent = "pet.callNotice"

	// petCallBusyRetry is how long to wait before retrying after the app was
	// busy (in a call / recording / speaking) at the call time.
	petCallBusyRetry = 10 * time.Minute
	// petCallMaxDefer skips past idle days (off for days, cap already hit)
	// straight to the next day's window instead of one day at a time.
	petCallMaxDeferDays = 60
)

// petCallNotice is the call copy: title = her name, body = her voice.
type petCallNotice struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Built-in Kurisu-voiced call lines (each <= 40 runes, not user-editable).
var builtinPetCallQuotes = []string{
	"喂？方便说两句吗。",
	"喂，是我。现在有空吗？有点想听听你的声音。",
	"突然有点想问你，实验进度怎么样了？",
	"咳…没什么特别的事，就是想打给你而已。",
	"喂？别装作没看到啊，接一下。",
}

// pickPetCallQuote randomly picks a call line, avoiding lastText when more
// than one candidate exists.
func pickPetCallQuote(lastText string, intN func(int) int) string {
	if len(builtinPetCallQuotes) == 0 {
		return ""
	}
	if len(builtinPetCallQuotes) == 1 {
		return builtinPetCallQuotes[0]
	}
	if intN == nil {
		intN = rand.IntN
	}
	candidates := make([]string, 0, len(builtinPetCallQuotes))
	for _, q := range builtinPetCallQuotes {
		if q != lastText {
			candidates = append(candidates, q)
		}
	}
	if len(candidates) == 0 {
		candidates = builtinPetCallQuotes
	}
	idx := intN(len(candidates))
	if idx < 0 || idx >= len(candidates) {
		idx = 0
	}
	return candidates[idx]
}

// defaultPetCallNotice builds the notification copy: title = role name
// (agentName, falling back to the default Kurisu persona), body = one of the
// built-in lines.
func defaultPetCallNotice(agentName string) (title, body string) {
	title = strings.TrimSpace(agentName)
	if title == "" {
		title = config.DefaultRole().Name
	}
	return title, pickPetCallQuote("", nil)
}

// petCallLogLine is one recorded call.
type petCallLogLine struct {
	At    string `json:"at,omitempty"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
}

// petCallState is persisted at ~/.amadeus/pet-calls.json.
//
// One "call day" is a calendar day (00:00–23:59 local): the waking window
// (default 10:00–21:00) always lies inside a single calendar day, so a
// calendar-day key lets both today's call and tomorrow's be scheduled within
// the same 02:00–next-01:59 bubble day (a bubble-day key would have counted
// tomorrow's 10:00 call as today's). DayCount / CountDate record the daily cap
// for that calendar day; minGapHours uses LastFired directly.
type petCallState struct {
	// DayCount is how many calls went out on CountDate (calendar day).
	DayCount int `json:"dayCount,omitempty"`
	// CountDate is the YYYY-MM-DD calendar day DayCount belongs to.
	CountDate string `json:"countDate,omitempty"`
	// LastFired is the RFC3339 time of the last call that actually went out.
	LastFired string `json:"lastFired,omitempty"`
	// LastText is the last call line, so the next call does not repeat it.
	LastText string `json:"lastText,omitempty"`
	// NextAt is the RFC3339 time the scheduler is currently armed for.
	NextAt string `json:"nextAt,omitempty"`
	// PendingText is the pre-picked call line shared with OS-level offline alarms
	// (e.g. Android AlarmScheduler) so scheduled and live deliveries stay consistent.
	PendingText string `json:"pendingText,omitempty"`
	// History keeps the last few calls (newest last) for debugging.
	History []petCallLogLine `json:"history,omitempty"`
}

// petCallRuntimeStatus is the live status exposed via capabilities.fun.callMe.
type petCallRuntimeStatus struct {
	NextAt     string
	LastFired  string
	FiredToday int
}

type petCallOptions struct {
	StatePath string
	Config    func() config.CallMeConfig
	// QuietHours returns the bubble quiet hours shared with pet bubbles.
	QuietHours func() string
	// Busy reports an in-call / recording / speaking / focus state: the call is
	// skipped and re-scheduled.
	Busy func() bool
	// Focus reports E3 focus-companion DND mode (optional; when true the call
	// is skipped and re-scheduled without mutating user settings).
	Focus func() bool
	// SkipNow reports another reason the call must not go out right now
	// (optional; e.g. stage.inCall while Busy is false).
	SkipNow func() bool
	// AgentName returns the role name shown as the notification title.
	AgentName func() string
	// Fire delivers the call: title/body built here, sent by the shell.
	Fire func(n petCallNotice) error
	// OnSchedule is optionally invoked whenever the scheduler arms a future
	// moment (non-zero nextAt) or cancels scheduling when disabled (zero nextAt).
	// Used on mobile (Android android-host) to mirror the next call into OS
	// AlarmManager for offline / Doze wake-up. Not called on Close() so OS
	// alarms survive background process kills.
	OnSchedule func(nextAt time.Time, n petCallNotice)
	Now        func() time.Time
	// After arms the scheduler timer. stop cancels it; tests use a fake clock.
	After        func(d time.Duration, fn func()) (stop func())
	IntN         func(n int) int
	InitialDelay time.Duration
	OnLog        func(format string, args ...any)
}

// petCallScheduler arms one timer for the next random call moment inside the
// waking window and persists its state so restarts keep the same schedule.
type petCallScheduler struct {
	statePath  string
	configFn   func() config.CallMeConfig
	quietFn    func() string
	busyFn     func() bool
	focusFn    func() bool
	skipNowFn  func() bool
	agentName  func() string
	fireFn     func(n petCallNotice) error
	onSchedule func(nextAt time.Time, n petCallNotice)
	nowFn      func() time.Time
	afterFn    func(d time.Duration, fn func()) (stop func())
	intN       func(n int) int
	initialDly time.Duration
	onLog      func(format string, args ...any)

	loadMu   sync.Mutex
	mu       sync.Mutex
	state    petCallState
	loaded   bool
	started  bool
	closed   bool
	timerGen uint64
	stopFn   func()
}

func newPetCallScheduler(opts petCallOptions) *petCallScheduler {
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
	intN := opts.IntN
	if intN == nil {
		intN = rand.IntN
	}
	return &petCallScheduler{
		statePath:  strings.TrimSpace(opts.StatePath),
		configFn:   opts.Config,
		quietFn:    opts.QuietHours,
		busyFn:     opts.Busy,
		focusFn:    opts.Focus,
		skipNowFn:  opts.SkipNow,
		agentName:  opts.AgentName,
		fireFn:     opts.Fire,
		onSchedule: opts.OnSchedule,
		nowFn:      nowFn,
		afterFn:    afterFn,
		intN:       intN,
		initialDly: opts.InitialDelay,
		onLog:      opts.OnLog,
	}
}

func (s *petCallScheduler) currentConfig() config.CallMeConfig {
	def := config.DefaultSystemCapabilities()
	if s.configFn != nil {
		sc := def
		sc.Fun.CallMe = s.configFn()
		return sc.Normalized().Fun.CallMe
	}
	return def.Fun.CallMe
}

func (s *petCallScheduler) currentQuietHours() string {
	if s.quietFn != nil {
		return s.quietFn()
	}
	return config.DefaultSystemCapabilities().Fun.PetBubbles.QuietHours
}

func (s *petCallScheduler) resolvedPath() (string, error) {
	p := strings.TrimSpace(s.statePath)
	if p == "" {
		return "", nil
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

func (s *petCallScheduler) Load() error {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	return s.loadUnlocked()
}

// ensureLoaded loads persisted state at most once under loadMu so concurrent
// cold-start Start() and RecordExternalDelivery() callers never race to load
// and overwrite newer in-memory DayCount/LastFired updates with stale disk data.
func (s *petCallScheduler) ensureLoaded() error {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	s.mu.Lock()
	alreadyLoaded := s.loaded
	s.mu.Unlock()
	if alreadyLoaded {
		return nil
	}
	return s.loadUnlocked()
}

func (s *petCallScheduler) loadUnlocked() error {
	path, err := s.resolvedPath()
	if err != nil || path == "" {
		s.mu.Lock()
		s.loaded = true
		s.mu.Unlock()
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			s.mu.Lock()
			s.loaded = true
			s.mu.Unlock()
			return nil
		}
		return err
	}
	var st petCallState
	if err := json.Unmarshal(raw, &st); err != nil {
		if s.onLog != nil {
			s.onLog("amadeus-nsgo: pet calls state parse warning (resetting): %v", err)
		}
		s.mu.Lock()
		s.loaded = true
		s.mu.Unlock()
		return nil
	}
	s.mu.Lock()
	s.state = st
	s.loaded = true
	s.mu.Unlock()
	return nil
}

func (s *petCallScheduler) persistLocked() {
	path, err := s.resolvedPath()
	if err != nil || path == "" {
		return
	}
	encoded, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return
	}
	encoded = append(encoded, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".pet-calls-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		return
	}
	cleanup = false
}

type petCallScheduleUpdate struct {
	send   bool
	nextAt time.Time
	notice petCallNotice
}

func (s *petCallScheduler) dispatchScheduleUpdate(upd petCallScheduleUpdate) {
	if !upd.send || s.onSchedule == nil {
		return
	}
	s.onSchedule(upd.nextAt, upd.notice)
}

func (s *petCallScheduler) resolvedTitleLocked() string {
	title := ""
	if s.agentName != nil {
		title = strings.TrimSpace(s.agentName())
	}
	if title == "" {
		title = config.DefaultRole().Name
	}
	return title
}

// Start loads the persisted state and arms the first timer.
func (s *petCallScheduler) Start() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	if err := s.ensureLoaded(); err != nil && s.onLog != nil {
		s.onLog("amadeus-nsgo: pet calls state load warning: %v", err)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	upd := s.scheduleInitialLocked()
	s.mu.Unlock()
	s.dispatchScheduleUpdate(upd)
}

// ReloadConfig reapplies fun.callMe configuration live without restarting.
func (s *petCallScheduler) ReloadConfig() {
	s.mu.Lock()
	if s.closed || !s.started {
		s.mu.Unlock()
		return
	}
	s.stopTimerLocked()
	cfg := s.currentConfig()
	if !cfg.Enabled {
		s.state.NextAt = ""
		s.state.PendingText = ""
		s.persistLocked()
		s.mu.Unlock()
		s.dispatchScheduleUpdate(petCallScheduleUpdate{send: true})
		return
	}
	upd := s.scheduleInitialLocked()
	s.mu.Unlock()
	s.dispatchScheduleUpdate(upd)
}

// RecordExternalDelivery records a proactive call that was delivered offline
// by an OS alarm (e.g. Android AlarmReceiver while the Go process was stopped)
// and re-arms the next eligible slot. Calls within petCallDedupeWindow of
// LastFired are ignored so live deliveries are never double-counted.
func (s *petCallScheduler) RecordExternalDelivery(body string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	_ = s.ensureLoaded()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	cfg := s.currentConfig()
	now := s.nowFn()
	if s.state.LastFired != "" {
		if last, err := time.Parse(time.RFC3339, s.state.LastFired); err == nil {
			if diff := now.Sub(last); diff >= -petCallDedupeWindow && diff < petCallDedupeWindow {
				s.mu.Unlock()
				return
			}
		}
	}
	s.rollDayCountLocked(now)
	msg := strings.TrimSpace(body)
	if msg == "" {
		msg = strings.TrimSpace(s.state.PendingText)
	}
	if msg == "" {
		msg = pickPetCallQuote(s.state.LastText, s.intN)
	}
	title := s.resolvedTitleLocked()
	s.state.LastText = msg
	s.state.PendingText = ""
	s.state.DayCount++
	s.state.LastFired = now.Format(time.RFC3339)
	line := petCallLogLine{At: s.state.LastFired, Title: title, Body: msg}
	s.state.History = append(s.state.History, line)
	if len(s.state.History) > 10 {
		s.state.History = s.state.History[len(s.state.History)-10:]
	}
	var upd petCallScheduleUpdate
	if cfg.Enabled && s.started {
		upd = s.armAtLocked(now, s.afterMoment(now, cfg, false))
	} else {
		s.state.NextAt = ""
		s.persistLocked()
	}
	s.mu.Unlock()
	s.dispatchScheduleUpdate(upd)
}

func (s *petCallScheduler) Close() {
	s.mu.Lock()
	s.closed = true
	s.started = false
	s.stopTimerLocked()
	s.mu.Unlock()
}

func (s *petCallScheduler) Snapshot() petCallRuntimeStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	firedToday := s.state.DayCount
	if s.state.CountDate != petCallDayKey(s.nowFn()) {
		firedToday = 0
	}
	return petCallRuntimeStatus{
		NextAt:     s.state.NextAt,
		LastFired:  s.state.LastFired,
		FiredToday: firedToday,
	}
}

func (s *petCallScheduler) stopTimerLocked() {
	s.timerGen++
	if s.stopFn != nil {
		s.stopFn()
		s.stopFn = nil
	}
}

func (s *petCallScheduler) armAtLocked(now, target time.Time) petCallScheduleUpdate {
	s.stopTimerLocked()
	delay := target.Sub(now)
	if delay < 0 {
		delay = 0
	}
	s.state.NextAt = target.Format(time.RFC3339)
	var upd petCallScheduleUpdate
	if s.onSchedule != nil {
		if strings.TrimSpace(s.state.PendingText) == "" || s.state.PendingText == s.state.LastText {
			s.state.PendingText = pickPetCallQuote(s.state.LastText, s.intN)
		}
		upd = petCallScheduleUpdate{
			send:   true,
			nextAt: target,
			notice: petCallNotice{
				Title: s.resolvedTitleLocked(),
				Body:  s.state.PendingText,
			},
		}
	}
	s.persistLocked()
	gen := s.timerGen
	s.stopFn = s.afterFn(delay, func() {
		s.onTimer(gen)
	})
	return upd
}

// petCallDayKey is the calendar day ("YYYY-MM-DD", local time) that owns t
// for the daily call cap. Unlike petBubbleDayKey (02:00 start) it does not
// fold 00:00–01:59 into the previous day: a call day is 00:00–23:59 so the
// waking window's next-day call is counted on the next day.
func petCallDayKey(t time.Time) string {
	return t.Format("2006-01-02")
}

// rollDayCountLocked resets DayCount when now belongs to a new call day.
func (s *petCallScheduler) rollDayCountLocked(now time.Time) {
	if day := petCallDayKey(now); s.state.CountDate != day {
		s.state.CountDate = day
		s.state.DayCount = 0
	}
}

// parseCallWindow parses the waking window into minute-of-day bounds.
func parseCallWindow(wakingHours string) (startMin, endMin int, ok bool) {
	sm, em, valid := config.ParseQuietHours(wakingHours)
	if !valid || sm == em {
		sm, em, valid = config.ParseQuietHours(config.DefaultSystemCapabilities().Fun.CallMe.WakingHours)
	}
	return sm, em, valid
}

// inCallWindow reports whether t lies inside the waking window [start, end)
// in local minutes (crossing midnight is supported).
func inCallWindow(t time.Time, startMin, endMin int) bool {
	m := t.Hour()*60 + t.Minute()
	if startMin < endMin {
		return m >= startMin && m < endMin
	}
	return m >= startMin || m < endMin
}

// eligibleOn reports whether a call may go out on the bubble day of t.
func (s *petCallScheduler) eligibleOn(t time.Time, cfg config.CallMeConfig) bool {
	day := petCallDayKey(t)
	today := petCallDayKey(s.nowFn())
	count := s.state.DayCount
	if s.state.CountDate != day {
		switch day {
		case today:
			// CountDate may still name an earlier day (midnight has not been
			// rolled yet): that day owns no calls, so the count is 0.
			count = 0
		default:
			// Tomorrow (or later) never carries today's count: the daily cap
			// resets at midnight, so a future day always starts at 0.
			count = 0
		}
	}
	if count >= cfg.MaxPerDay {
		return false
	}
	if cfg.MinGapHours > 0 && s.state.LastFired != "" {
		if last, err := time.Parse(time.RFC3339, s.state.LastFired); err == nil {
			if t.Before(last.Add(time.Duration(cfg.MinGapHours) * time.Hour)) {
				return false
			}
		}
	}
	return true
}

// nextEligibleAt returns the earliest time >= from at which a call is
// possible: inside the waking window (and the bubble quiet hours are
// respected), past the min gap since the last call, and never in 00:00–01:59
// (the shared hard rule with pet bubbles). The daily cap is checked by the
// caller against the day the chosen moment falls on.
func (s *petCallScheduler) nextEligibleAt(from time.Time, cfg config.CallMeConfig) time.Time {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	quiet := s.currentQuietHours()
	cand := from
	if cfg.MinGapHours > 0 && s.state.LastFired != "" {
		if last, err := time.Parse(time.RFC3339, s.state.LastFired); err == nil {
			if gapEnd := last.Add(time.Duration(cfg.MinGapHours) * time.Hour); gapEnd.After(cand) {
				cand = gapEnd
			}
		}
	}
	if cand.Hour() < petBubbleDayStartHour {
		cand = nextBubbleDayStart(cand)
	}
	for range 8 {
		occ, ok := firstCallableAfter(cand, sm, em)
		if !ok {
			return cand
		}
		if cand.Before(occ.lo) {
			cand = occ.lo
		}
		if cand.Hour() < petBubbleDayStartHour {
			cand = nextBubbleDayStart(cand)
			continue
		}
		if isInQuietHours(cand, quiet) {
			next := nextQuietHoursEnd(cand, quiet)
			if next.After(cand) {
				if next.Before(occ.hi) {
					cand = next
					continue
				}
				// The quiet hours run over this segment's end: try the next
				// segment (not the quiet end, which may be days away).
				if later, ok := firstCallableAfter(occ.hi, sm, em); ok && later.lo.After(cand) {
					cand = later.lo
					continue
				}
				cand = next
				continue
			}
		}
		if !cand.Before(occ.hi) {
			if later, ok := firstCallableAfter(occ.hi, sm, em); ok && later.lo.After(cand) {
				cand = later.lo
				continue
			}
			return cand
		}
		return cand
	}
	return cand
}

// callOccurrence is one dated occurrence of the waking window: [start, end)
// is the configured window on one night or day, and [lo, hi) is its callable
// part. The shared hard rule (petBubbleDayStartHour, the bubble day boundary:
// nothing fires at 00:00–01:59) splits a window that runs through the small
// hours into segments: the part before midnight, and the part at or after
// 02:00 — the same occurrence when it is continuous there (22:00–06:00 is
// callable 22:00–23:59 and 02:00–05:59), or a second segment of the same
// night (23:00–05:00 is callable 23:00–23:59 and 02:00–04:59).
type callOccurrence struct {
	start time.Time
	end   time.Time
	lo    time.Time
	hi    time.Time
}

// occurrenceOn returns the window occurrence anchored on t's calendar day
// (the window that starts on t's date; end on the next day when it crosses
// midnight). Equal start/end is an empty window (start == end).
func occurrenceOn(t time.Time, startMin, endMin int) callOccurrence {
	loc := t.Location()
	y, mo, d := t.Date()
	start := time.Date(y, mo, d, startMin/60, startMin%60, 0, 0, loc)
	end := start
	if startMin != endMin {
		end = time.Date(y, mo, d, endMin/60, endMin%60, 0, 0, loc)
		if endMin < startMin {
			end = end.AddDate(0, 0, 1)
		}
	}
	return callOccurrence{start: start, end: end, lo: start, hi: end}
}

// callableSegments returns the callable segments (lo < hi) of occ's window
// occurrence, in time order:
//   - the part before 00:00 is callable in full (00:00 itself is not);
//   - the part after 00:00 is callable from 02:00 on.
//
// A window that ends before 02:00 (23:00–02:00, 00:30–01:30) therefore has no
// callable tail; a window wholly inside 00:00–01:59 has no callable segment
// at all and the caller moves on to the next one.
func callableSegments(occ callOccurrence, startMin, endMin int) []callOccurrence {
	if !occ.start.Before(occ.end) {
		return nil
	}
	y, mo, d := occ.start.Date()
	loc := occ.start.Location()
	midnight := time.Date(y, mo, d+1, 0, 0, 0, 0, loc)
	resume := time.Date(y, mo, d+1, petBubbleDayStartHour, 0, 0, 0, loc)
	var out []callOccurrence
	if !occ.end.After(midnight) {
		// Ends at or before midnight: one same-day segment.
		lo, hi := occ.start, occ.end
		if ds := time.Date(y, mo, d, petBubbleDayStartHour, 0, 0, 0, loc); lo.Before(ds) {
			lo = ds
		}
		if lo.Before(hi) {
			out = append(out, callOccurrence{start: occ.start, end: occ.end, lo: lo, hi: hi})
		}
		return out
	}
	// Crosses midnight: the part before midnight…
	if occ.start.Before(midnight) {
		out = append(out, callOccurrence{start: occ.start, end: occ.end, lo: occ.start, hi: midnight})
	}
	// …and the part at or after 02:00.
	lo := resume
	if occ.start.After(lo) {
		lo = occ.start
	}
	if lo.Before(occ.end) {
		out = append(out, callOccurrence{start: occ.start, end: occ.end, lo: lo, hi: occ.end})
	}
	return out
}

// occurrencesFrom returns the callable segments of every window occurrence
// anchored on t's date or the three days after it — far enough for a window
// to reach past any quiet hours that could push a moment out of it.
func occurrencesFrom(t time.Time, startMin, endMin int) []callOccurrence {
	loc := t.Location()
	y, mo, d := t.Date()
	base := time.Date(y, mo, d, 0, 0, 0, 0, loc)
	out := make([]callOccurrence, 0, 8)
	for k := 0; k < 4; k++ {
		occ := occurrenceOn(base.AddDate(0, 0, k), startMin, endMin)
		out = append(out, callableSegments(occ, startMin, endMin)...)
	}
	return out
}

// firstCallableAfter returns the callable segment with the earliest callable
// time in [from, ...), or ok=false when none exists.
func firstCallableAfter(from time.Time, startMin, endMin int) (callOccurrence, bool) {
	// Start one anchor day early: a cross-midnight occurrence anchored on
	// the previous day can still have a callable tail after its 02:00.
	for _, occ := range occurrencesFrom(from.AddDate(0, 0, -1), startMin, endMin) {
		if !occ.lo.Before(occ.hi) || !occ.hi.After(from) {
			continue
		}
		if occ.lo.Before(from) {
			occ.lo = from
		}
		return occ, true
	}
	return callOccurrence{}, false
}

// earliestStartFrom returns the early bound for picking a random moment at or
// after day: day itself, pushed forward by the min gap since the last call
// when it falls after day. (The 00:00–01:59 hard rule is applied by the
// callable segments themselves.)
func (s *petCallScheduler) earliestStartFrom(day time.Time, cfg config.CallMeConfig) time.Time {
	if cfg.MinGapHours > 0 && s.state.LastFired != "" {
		if last, err := time.Parse(time.RFC3339, s.state.LastFired); err == nil {
			if gapEnd := last.Add(time.Duration(cfg.MinGapHours) * time.Hour); gapEnd.After(day) {
				day = gapEnd
			}
		}
	}
	return day
}

// randomCallTimeIn picks a random minute inside the callable part [lo, hi)
// of a window occurrence: the picked minute is min(next whole minute >= lo,
// hi-1m) — i.e. lo itself when it is already on a whole minute, and lo never
// lands past hi-1m. ok is false when [lo, hi) holds no whole minute.
func (s *petCallScheduler) randomCallTimeIn(lo, hi time.Time) (time.Time, bool) {
	last := hi.Add(-time.Minute)
	if last.Before(lo) {
		return time.Time{}, false
	}
	first := lo
	if first.Minute()%1 != 0 || first.Second() != 0 || first.Nanosecond() != 0 {
		// Not on a whole minute: the first pickable minute.
		first = first.Truncate(time.Minute).Add(time.Minute)
	}
	if first.After(last) {
		return time.Time{}, false
	}
	span := int(last.Sub(first)/time.Minute) + 1
	idx := s.intN(span)
	if idx < 0 || idx >= span {
		idx = 0
	}
	return first.Add(time.Duration(idx) * time.Minute), true
}

// randomCallTime picks a random moment inside the callable part of the first
// window occurrence at or after day that is wide enough (no earlier than
// max(window start, earliestStartFrom(day))). Returns the zero time when no
// window has a callable minute after day.
func (s *petCallScheduler) randomCallTime(day time.Time, cfg config.CallMeConfig) time.Time {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	lo := s.earliestStartFrom(day, cfg)
	for _, occ := range occurrencesFrom(day, sm, em) {
		a := occ.lo
		if lo.After(a) {
			a = lo
		}
		if a.Before(occ.hi) {
			if t, ok := s.randomCallTimeIn(a, occ.hi); ok {
				return t
			}
		}
	}
	return time.Time{}
}

// computeNextWakeLocked picks the next call moment: a random moment in the
// first callable window segment (never inside 00:00–01:59, the shared hard
// rule) where the daily cap for the call's calendar day allows a call and the
// min gap since the last call has passed. A segment that is crossed by the
// quiet hours or the min gap is skipped, at most petCallMaxDeferDays days
// ahead (off for days → straight to the next day's window).
func (s *petCallScheduler) computeNextWakeLocked(now time.Time, cfg config.CallMeConfig) time.Time {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	quiet := s.currentQuietHours()
	segs := occurrencesFrom(now, sm, em)
	if len(segs) == 0 {
		return windowOnDay(now, sm)
	}
	// rest is a lower bound for every pick: the min gap since the last call
	// (the 00:00–01:59 hard rule is already applied by the segments).
	rest := s.earliestStartFrom(now, cfg)
	for range petCallMaxDeferDays {
		if len(segs) == 0 {
			break
		}
		seg := segs[0]
		a := seg.lo
		if rest.After(a) {
			a = rest
		}
		if !a.Before(seg.hi) {
			// rest is at or past this segment's callable end: drop it.
			segs = segs[1:]
			continue
		}
		// The daily cap is only ever hit by the segment that contains a (the
		// call day of now): later segments belong to later days whose count
		// starts at 0, so they are still drawn for.
		if isInQuietHours(a, quiet) || !s.eligibleOn(a, cfg) {
			segs = s.segmentsAfter(seg, sm, em)
			continue
		}
		end := seg.hi
		t, ok := s.randomCallTimeIn(a, end)
		if !ok {
			segs = s.segmentsAfter(seg, sm, em)
			continue
		}
		if !isInQuietHours(t, quiet) && s.eligibleOn(t, cfg) {
			return t
		}
		// The pick landed in quiet hours: try once more from the quiet
		// window's end before giving up on the segment.
		if q := nextQuietHoursEnd(t, quiet); q.After(t) && q.Before(end) && !isInQuietHours(q, quiet) {
			if t2, ok := s.randomCallTimeIn(q, end); ok &&
				!isInQuietHours(t2, quiet) && s.eligibleOn(t2, cfg) {
				return t2
			}
		}
		// This segment is exhausted (daily cap / min gap / quiet hours):
		// skip the idle days straight to the segments after its end.
		next := s.segmentsAfter(seg, sm, em)
		if len(next) == 0 {
			break
		}
		segs = next
	}
	// Nothing eligible inside the defer horizon (the daily cap is hit for
	// today, a min gap crosses the whole window, or quiet hours cover it):
	// arm the next moment the hard rule allows, so the scheduler wakes up
	// there (and re-plans) instead of spinning on an unchanged target.
	if v, ok := s.nextAllowedMoment(now, sm, em); ok {
		return v
	}
	return windowOnDay(now, sm)
}

// nextAllowedMoment returns the first moment strictly after t that the hard
// rule allows: inside a callable window segment and not in quiet hours (the
// daily cap and min gap are not consulted). ok is false when no window ahead
// has one (a window wholly inside 00:00–01:59).
func (s *petCallScheduler) nextAllowedMoment(t time.Time, startMin, endMin int) (time.Time, bool) {
	quiet := s.currentQuietHours()
	for _, seg := range occurrencesFrom(t, startMin, endMin) {
		if !seg.hi.After(t) {
			continue
		}
		at := seg.lo.Truncate(time.Minute)
		if at.Before(seg.lo) {
			at = at.Add(time.Minute)
		}
		if !at.After(t) {
			at = t.Truncate(time.Minute).Add(time.Minute)
		}
		for tries := 0; tries < 4 && at.Before(seg.hi); tries++ {
			if !isInQuietHours(at, quiet) {
				return at, true
			}
			q := nextQuietHoursEnd(at, quiet)
			if !q.After(at) {
				break
			}
			at = q
		}
	}
	return time.Time{}, false
}

// afterMoment returns the next call moment for a timer that fired at t —
// the shared post-fire planner. It lands on the current window's moment (the
// draw from t, kept when it is still valid: the daily cap and the min gap
// decide that); when the window is used up, it falls through to the next
// callable one.
//
// strict = true guarantees the result is strictly after t: the timer fired
// without delivering (busy / late / not eligible) and must never re-fire for
// the same instant. strict = false is used after a call went out at t, where
// the result may still be t (nothing else is eligible today).
//
// A window wholly inside 00:00–01:59 has no callable moment at all: the
// answer is then the end of that (uncallable) window — a single wake-up that
// moves past it — so the scheduler never re-arms every minute.
func (s *petCallScheduler) afterMoment(t time.Time, cfg config.CallMeConfig, strict bool) time.Time {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	quiet := s.currentQuietHours()
	// computeNextWakeLocked is the full planner (defer horizon, daily cap):
	// a drawing answer is final. Its answer can only be non-valid when
	// nothing is eligible inside the horizon, and then the scheduler must
	// wake up at the first moment the hard rule allows, never at an invalid
	// or past moment.
	if next := s.computeNextWakeLocked(t, cfg); (next.After(t) || (!strict && next.Equal(t))) && s.validCallMoment(next, cfg) {
		return next
	}
	// Redraw in what is left of the CURRENT window occurrence (the one that
	// holds t). A window wholly inside 00:00–01:59 has no callable segment,
	// and t itself is in that gap, so nothing of it can be drawn at all.
	floor := t.Truncate(time.Minute)
	if strict {
		floor = floor.Add(time.Minute)
	}
	for _, seg := range callableSegments(occurrenceOn(t, sm, em), sm, em) {
		if !seg.hi.After(t) {
			continue
		}
		a := seg.lo
		if floor.After(a) {
			a = floor
		}
		for tries := 0; tries < 3 && a.Before(seg.hi); tries++ {
			if isInQuietHours(a, quiet) {
				// Quiet hours cover the rest of the segment: nothing to draw.
				break
			}
			if t2, ok := s.randomCallTimeIn(a, seg.hi); ok &&
				!isInQuietHours(t2, quiet) && s.eligibleOn(t2, cfg) {
				return t2
			}
			// The draw landed in quiet hours (the segment has some quiet
			// minutes): try from the quiet end.
			q := nextQuietHoursEnd(a, quiet)
			if !q.After(a) || !q.Before(seg.hi) {
				break
			}
			a = q
		}
	}
	// Used up (daily cap / min gap / quiet hours): the first moment the hard
	// rule allows after t.
	if v, ok := s.nextAllowedMoment(t, sm, em); ok {
		return v
	}
	// No callable minute anywhere ahead: wake up once at the end of the
	// current window (t is inside it) or of the next window occurrence.
	cur := occurrenceOn(t, sm, em)
	if cur.end.After(t) {
		return cur.end
	}
	loc := t.Location()
	y, mo, d := t.Date()
	base := time.Date(y, mo, d, 0, 0, 0, 0, loc)
	for k := 1; k <= 3; k++ {
		occ := occurrenceOn(base.AddDate(0, 0, k), sm, em)
		if occ.end.After(t) {
			return occ.end
		}
	}
	if strict {
		return t.Truncate(time.Minute).Add(time.Minute)
	}
	return t
}

// windowOnDay returns the configured start of the waking window on t's
// calendar day.
func windowOnDay(t time.Time, startMin int) time.Time {
	y, mo, d := t.Date()
	return time.Date(y, mo, d, startMin/60, startMin%60, 0, 0, t.Location())
}

// segmentsAfter returns the callable segments of the window occurrences that
// follow seg (anchored after seg.end), or nil when there are none.
func (s *petCallScheduler) segmentsAfter(seg callOccurrence, startMin, endMin int) []callOccurrence {
	after := seg.end
	next := occurrencesFrom(after.AddDate(0, 0, -1), startMin, endMin)
	for len(next) > 0 && !next[0].end.After(after) {
		next = next[1:]
	}
	return next
}

func (s *petCallScheduler) scheduleInitialLocked() petCallScheduleUpdate {
	cfg := s.currentConfig()
	if !cfg.Enabled {
		s.state.NextAt = ""
		s.state.PendingText = ""
		s.persistLocked()
		return petCallScheduleUpdate{send: s.onSchedule != nil}
	}
	now := s.nowFn()
	s.rollDayCountLocked(now)

	// Reuse a persisted future nextAt across restarts when it is still a
	// valid moment (inside the waking window, outside quiet hours and the
	// 00:00–01:59 gap) for a call still allowed by the daily cap and the min
	// gap. A kept nextAt is never re-checked by eligibleOn here: after a call
	// today it points at tomorrow's moment, whose call day's cap is 0.
	if s.state.NextAt != "" {
		if saved, err := time.Parse(time.RFC3339, s.state.NextAt); err == nil && saved.After(now) {
			if s.validCallMoment(saved, cfg) && s.eligibleOn(saved, cfg) {
				return s.armAtLocked(now, saved)
			}
		}
	}

	next := s.computeNextWakeLocked(now, cfg)
	// On first enable mid-day the random pick already lies inside today's
	// window; the initial delay only keeps a startup burst from firing in the
	// first seconds (and only when that still stays inside the window).
	if s.initialDly > 0 && next.Before(now.Add(s.initialDly)) {
		if delayed := now.Add(s.initialDly); s.validCallMoment(delayed, cfg) {
			next = delayed
		}
	}
	return s.armAtLocked(now, next)
}

// validCallMoment reports whether t is a moment a call may be armed for:
// inside the waking window (cross-midnight windows included: the part after
// 02:00 is still the same window), outside the shared quiet hours, and not in
// the 00:00–01:59 gap. The daily cap / min gap are checked separately by
// eligibleOn (which would compare against the armed moment's own call day).
func (s *petCallScheduler) validCallMoment(t time.Time, cfg config.CallMeConfig) bool {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	return inCallWindow(t, sm, em) &&
		t.Hour() >= petBubbleDayStartHour &&
		!isInQuietHours(t, s.currentQuietHours())
}

func (s *petCallScheduler) onTimer(gen uint64) {
	busy := s.busyFn != nil && s.busyFn()
	focus := s.focusFn != nil && s.focusFn()
	skipNow := s.skipNowFn != nil && s.skipNowFn()

	var fire *petCallNotice
	var schedUpd petCallScheduleUpdate

	s.mu.Lock()
	if s.closed || !s.started || gen != s.timerGen {
		s.mu.Unlock()
		return
	}
	cfg := s.currentConfig()
	if !cfg.Enabled {
		s.state.NextAt = ""
		s.state.PendingText = ""
		s.persistLocked()
		s.mu.Unlock()
		s.dispatchScheduleUpdate(petCallScheduleUpdate{send: s.onSchedule != nil})
		return
	}
	now := s.nowFn()
	s.rollDayCountLocked(now)

	switch {
	case busy || focus || skipNow:
		// 不打断：通话中 / 说话中 / 录着音 / 专注模式中：跳过这次并重排（这段可打扰时段里稍后随机，时段已过则跳过去）。
		sm, em, _ := parseCallWindow(cfg.WakingHours)
		hi := now
		if seg, ok := firstCallableAfter(now, sm, em); ok {
			hi = seg.hi
		}
		retry := now.Add(petCallBusyRetry)
		if retry.Before(hi) {
			if next := s.randomCallTime(retry, cfg); !next.IsZero() && s.eligibleOn(next, cfg) &&
				!isInQuietHours(next, s.currentQuietHours()) {
				schedUpd = s.armAtLocked(now, next)
				break
			}
		}
		// This window segment is over: move on to the next one.
		schedUpd = s.armAtLocked(now, s.afterMoment(hi, cfg, true))
		break
	default:
		// The timer may fire a little late (system sleep): still deliver when
		// the moment is still allowed, otherwise re-plan.
		if !s.validCallMoment(now, cfg) || !s.eligibleOn(now, cfg) {
			schedUpd = s.armAtLocked(now, s.afterMoment(now, cfg, true))
			break
		}
		title := s.resolvedTitleLocked()
		body := strings.TrimSpace(s.state.PendingText)
		if body == "" || body == s.state.LastText {
			body = pickPetCallQuote(s.state.LastText, s.intN)
		}
		s.state.PendingText = ""
		if body != "" {
			n := petCallNotice{Title: title, Body: body}
			fire = &n
			s.state.LastText = body
			s.state.DayCount++
			s.state.LastFired = now.Format(time.RFC3339)
			line := petCallLogLine{At: s.state.LastFired, Title: title, Body: body}
			s.state.History = append(s.state.History, line)
			if len(s.state.History) > 10 {
				s.state.History = s.state.History[len(s.state.History)-10:]
			}
		}
		// Re-arm: the next draw is the first eligible moment after the call
		// just delivered (the daily cap / min gap decide what that is).
		schedUpd = s.armAtLocked(now, s.afterMoment(now, cfg, false))
	}
	fireFn := s.fireFn
	s.mu.Unlock()

	s.dispatchScheduleUpdate(schedUpd)

	if fire != nil && fireFn != nil {
		if err := fireFn(*fire); err != nil && s.onLog != nil {
			s.onLog("amadeus-nsgo: pet call notification failed: %v", err)
		}
	}
}

// petCallBodyWithinLimit guards the built-in copy stays short for the pet
// bubble (<= 40 runes), same limit as bubble quotes.
func petCallBodyWithinLimit(body string) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(body))
	return n > 0 && n <= 40
}
