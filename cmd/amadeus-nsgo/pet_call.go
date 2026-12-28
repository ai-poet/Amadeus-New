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
//   - once per "bubble day" (petBubbleDayKey: 02:00–next 01:59, same day key
//     as pet bubbles; see petBubbleDayKey) capped at maxPerDay (default 1);
//   - at least minGapHours (default 6h) since the last actual call;
//   - never fires inside the bubble quiet hours (fun.petBubbles.quietHours,
//     default 00:00–07:00) — the quiet window is shared with pet bubbles;
//   - when the moment arrives while a call/recording/speaking is in progress
//     (Busy) or the app is muted (skipNow, e.g. inCall reported without busy),
//     the call is skipped and re-scheduled: after the busy state, or to a later
//     random moment still inside the waking window (or the next day's).
//
// No "long time since we talked" heuristics: only the daily random moment.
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
	// Busy reports an in-call / recording / speaking state: the call is
	// skipped and re-scheduled.
	Busy func() bool
	// SkipNow reports another reason the call must not go out right now
	// (optional; e.g. stage.inCall while Busy is false).
	SkipNow func() bool
	// AgentName returns the role name shown as the notification title.
	AgentName func() string
	// Fire delivers the call: title/body built here, sent by the shell.
	Fire func(n petCallNotice) error
	Now  func() time.Time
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
	skipNowFn  func() bool
	agentName  func() string
	fireFn     func(n petCallNotice) error
	nowFn      func() time.Time
	afterFn    func(d time.Duration, fn func()) (stop func())
	intN       func(n int) int
	initialDly time.Duration
	onLog      func(format string, args ...any)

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
		skipNowFn:  opts.SkipNow,
		agentName:  opts.AgentName,
		fireFn:     opts.Fire,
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

// Start loads the persisted state and arms the first timer.
func (s *petCallScheduler) Start() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	needLoad := !s.loaded
	s.mu.Unlock()

	if needLoad {
		if err := s.Load(); err != nil && s.onLog != nil {
			s.onLog("amadeus-nsgo: pet calls state load warning: %v", err)
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.scheduleInitialLocked()
	s.mu.Unlock()
}

// ReloadConfig reapplies fun.callMe configuration live without restarting.
func (s *petCallScheduler) ReloadConfig() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.started {
		return
	}
	s.stopTimerLocked()
	cfg := s.currentConfig()
	if !cfg.Enabled {
		s.state.NextAt = ""
		s.persistLocked()
		return
	}
	s.scheduleInitialLocked()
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

func (s *petCallScheduler) armAtLocked(now, target time.Time) {
	s.stopTimerLocked()
	delay := target.Sub(now)
	if delay < 0 {
		delay = 0
	}
	s.state.NextAt = target.Format(time.RFC3339)
	s.persistLocked()
	gen := s.timerGen
	s.stopFn = s.afterFn(delay, func() {
		s.onTimer(gen)
	})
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

// windowStartOn returns the start of the waking window on t's calendar day
// (invalid for a window crossing midnight, which windowStartFor handles).
func windowStartOn(t time.Time, startMin int) time.Time {
	y, mo, d := t.Date()
	return time.Date(y, mo, d, startMin/60, startMin%60, 0, 0, t.Location())
}

// windowBoundsFor returns the [start, end) of the waking window occurrence
// that contains t when t is inside it; otherwise the next occurrence that
// starts at or after t.
func windowBoundsFor(t time.Time, startMin, endMin int) (start, end time.Time) {
	if inCallWindow(t, startMin, endMin) {
		start = windowStartOn(t, startMin)
		if startMin >= endMin {
			// Cross-midnight window: t is inside it, so it started yesterday
			// (or earlier, for the pre-dawn tail).
			if t.Hour()*60+t.Minute() < endMin {
				start = start.AddDate(0, 0, -1)
			}
		}
		end = windowEndFrom(start, startMin, endMin)
		return start, end
	}
	start = windowStartOn(t, startMin)
	if start.Before(t) {
		start = start.AddDate(0, 0, 1)
	}
	return start, windowEndFrom(start, startMin, endMin)
}

// windowEndFrom returns the end of the window that starts at start: its end
// minute on the same calendar day, or the next day when the window crosses
// midnight.
func windowEndFrom(start time.Time, startMin, endMin int) time.Time {
	y, mo, d := start.Date()
	end := time.Date(y, mo, d, endMin/60, endMin%60, 0, 0, start.Location())
	if endMin <= startMin {
		end = end.AddDate(0, 0, 1)
	}
	return end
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
		start, end := windowBoundsFor(cand, sm, em)
		if cand.Before(start) {
			cand = start
		}
		if isInQuietHours(cand, quiet) {
			next := nextQuietHoursEnd(cand, quiet)
			if next.After(cand) {
				cand = next
				continue
			}
		}
		if cand.Hour() < petBubbleDayStartHour {
			cand = nextBubbleDayStart(cand)
			continue
		}
		if !cand.Before(end) {
			cand = windowStartOn(cand.AddDate(0, 0, 1), sm)
			continue
		}
		return cand
	}
	return cand
}

// nextWindowStart returns the window occurrence that starts strictly after t
// (cross-midnight aware): its start and end.
func nextWindowStart(t time.Time, startMin, endMin int) (start, end time.Time) {
	start = windowStartOn(t, startMin)
	if !start.After(t) {
		start = start.AddDate(0, 0, 1)
	}
	return start, windowEndFrom(start, startMin, endMin)
}

// startOrNextDay returns start when the window starting there has width, else
// the start of the following day's window.
func startOrNextDay(start, end time.Time, startMin, endMin int) time.Time {
	if start.Before(end) {
		return start
	}
	return windowStartOn(start.AddDate(0, 0, 1), startMin)
}

// earliestStartFrom returns the early bound for picking a random moment on
// the day of day: day itself, pushed forward by the min gap when it falls
// inside the day, and never inside 00:00–01:59.
func (s *petCallScheduler) earliestStartFrom(day time.Time, cfg config.CallMeConfig) time.Time {
	if cfg.MinGapHours > 0 && s.state.LastFired != "" {
		if last, err := time.Parse(time.RFC3339, s.state.LastFired); err == nil {
			if gapEnd := last.Add(time.Duration(cfg.MinGapHours) * time.Hour); gapEnd.After(day) {
				day = gapEnd
			}
		}
	}
	if day.Hour() < petBubbleDayStartHour {
		day = nextBubbleDayStart(day)
	}
	return day
}

// randomCallTime picks a random moment inside the waking window of day's
// calendar day, no earlier than max(window start, earliestStartFrom(day)).
// Returns the zero time when the day's window is already over.
func (s *petCallScheduler) randomCallTime(day time.Time, cfg config.CallMeConfig) time.Time {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	start := windowStartOn(day, sm)
	end := windowEndFrom(start, sm, em)
	lo := s.earliestStartFrom(day, cfg)
	if lo.After(start) {
		start = lo
	}
	if start.Minute()%1 != 0 || start.Second() != 0 || start.Nanosecond() != 0 {
		// Round up to the next whole minute so the pick stays inside the window.
		start = start.Truncate(time.Minute).Add(time.Minute)
	}
	// Keep the window end unavailable so a pick never lands on it (or past it).
	span := int(end.Sub(start) / time.Minute)
	if span <= 0 {
		return time.Time{}
	}
	idx := s.intN(span)
	if idx < 0 || idx >= span {
		idx = 0
	}
	return start.Add(time.Duration(idx) * time.Minute)
}

// computeNextWakeLocked picks the next call moment: a random moment in the
// first eligible day's waking window (respecting the min gap since the last
// call and the daily cap, whose day is the bubble day of the picked moment).
func (s *petCallScheduler) computeNextWakeLocked(now time.Time, cfg config.CallMeConfig) time.Time {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	t := now
	for range petCallMaxDeferDays {
		cand := s.randomCallTime(t, cfg)
		if !cand.IsZero() {
			if !isInQuietHours(cand, s.currentQuietHours()) && s.eligibleOn(cand, cfg) {
				return cand
			}
			// The random pick landed in quiet hours: try once more from the
			// quiet window's end before giving up on the day.
			if shifted := s.randomCallTime(nextQuietHoursEnd(cand, s.currentQuietHours()), cfg); !shifted.IsZero() &&
				!isInQuietHours(shifted, s.currentQuietHours()) && s.eligibleOn(shifted, cfg) {
				return shifted
			}
		}
		// This day is exhausted (cap hit / gap crosses the whole window /
		// window over / quiet): try the next window occurrence's start.
		start, end := nextWindowStart(t, sm, em)
		t = startOrNextDay(start, end, sm, em)
	}
	return windowStartOn(t, sm)
}

func (s *petCallScheduler) scheduleInitialLocked() {
	cfg := s.currentConfig()
	if !cfg.Enabled {
		s.state.NextAt = ""
		s.persistLocked()
		return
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
				s.armAtLocked(now, saved)
				return
			}
		}
	}

	next := s.computeNextWakeLocked(now, cfg)
	// On first enable mid-day the random pick already lies inside today's
	// window; the initial delay only keeps a startup burst from firing in the
	// first seconds (and only when that still stays inside the window).
	if s.initialDly > 0 && next.Before(now.Add(s.initialDly)) {
		sm, em, _ := parseCallWindow(cfg.WakingHours)
		_, end := windowBoundsFor(now, sm, em)
		if delayed := now.Add(s.initialDly); delayed.Before(end) && !isInQuietHours(delayed, s.currentQuietHours()) {
			next = delayed
		}
	}
	s.armAtLocked(now, next)
}

// validCallMoment reports whether t is a moment a call may be armed for:
// inside the waking window, outside the shared quiet hours, and not in the
// 00:00–01:59 gap. The daily cap / min gap are checked separately by
// eligibleOn (which would compare against the armed moment's own call day).
func (s *petCallScheduler) validCallMoment(t time.Time, cfg config.CallMeConfig) bool {
	sm, em, _ := parseCallWindow(cfg.WakingHours)
	start, end := windowBoundsFor(t, sm, em)
	if t.Before(start) || !t.Before(end) {
		return false
	}
	if t.Hour() < petBubbleDayStartHour {
		return false
	}
	if isInQuietHours(t, s.currentQuietHours()) {
		return false
	}
	return true
}

func (s *petCallScheduler) onTimer(gen uint64) {
	busy := s.busyFn != nil && s.busyFn()
	skipNow := s.skipNowFn != nil && s.skipNowFn()

	var fire *petCallNotice

	s.mu.Lock()
	if s.closed || !s.started || gen != s.timerGen {
		s.mu.Unlock()
		return
	}
	cfg := s.currentConfig()
	if !cfg.Enabled {
		s.state.NextAt = ""
		s.persistLocked()
		s.mu.Unlock()
		return
	}
	now := s.nowFn()
	s.rollDayCountLocked(now)

	switch {
	case busy || skipNow:
		// 不打断：通话中 / 说话中 / 录着音：跳过这次并重排（窗口内稍后随机，窗口已过则今天不再打）。
		sm, em, _ := parseCallWindow(cfg.WakingHours)
		_, end := windowBoundsFor(now, sm, em)
		retry := now.Add(petCallBusyRetry)
		if retry.Before(end) {
			if next := s.randomCallTime(retry, cfg); !next.IsZero() && s.eligibleOn(next, cfg) {
				s.armAtLocked(now, next)
				break
			}
		}
		// Today's window is over: skip the rest of the day.
		s.armAtLocked(now, s.computeNextWakeLocked(end, cfg))
	default:
		// The timer may fire a little late (system sleep): still deliver when
		// the moment is still allowed, otherwise re-plan.
		if !s.eligibleOn(now, cfg) || now.Hour() < petBubbleDayStartHour || isInQuietHours(now, s.currentQuietHours()) {
			s.armAtLocked(now, s.computeNextWakeLocked(now, cfg))
			break
		}
		title := ""
		if s.agentName != nil {
			title = strings.TrimSpace(s.agentName())
		}
		if title == "" {
			title = config.DefaultRole().Name
		}
		body := pickPetCallQuote(s.state.LastText, s.intN)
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
		s.armAtLocked(now, s.computeNextWakeLocked(now, cfg))
	}
	fireFn := s.fireFn
	s.mu.Unlock()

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
