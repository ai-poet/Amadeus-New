package main

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

type petBubbleSlot string

const (
	petSlotMorning petBubbleSlot = "morning"
	petSlotNoon    petBubbleSlot = "noon"
	petSlotLate    petBubbleSlot = "late"
	petSlotDay     petBubbleSlot = "day"

	petBubbleShowDuration = 4 * time.Second
	petBubbleBusyRetry    = 30 * time.Minute

	// petBubbleDayStartHour is the hour at which one "bubble day" begins. A
	// bubble day D runs from D 02:00 to D+1 01:59 local time, so the 23:00 late
	// window (D 23:00–D+1 02:00) and the daily MaxPerDay counter share the same
	// day key.
	petBubbleDayStartHour = 2

	petControlBubbleDefaultDuration = 5 * time.Second
	petControlBubbleMinDuration     = 1500 * time.Millisecond
	petControlBubbleMaxDuration     = 15 * time.Second
)

func resolvePetBubbleDuration(durationMs, duration *int) time.Duration {
	ms := 0
	if durationMs != nil && *durationMs > 0 {
		ms = *durationMs
	} else if duration != nil && *duration > 0 {
		ms = *duration
	}
	if ms <= 0 {
		return petControlBubbleDefaultDuration
	}
	d := time.Duration(ms) * time.Millisecond
	if d < petControlBubbleMinDuration {
		return petControlBubbleMinDuration
	}
	if d > petControlBubbleMaxDuration {
		return petControlBubbleMaxDuration
	}
	return d
}

// Built-in Kurisu-voiced time-aware lines (each <= 40 runes, not user-editable).
var builtinPetBubbleQuotes = map[petBubbleSlot][]string{
	petSlotMorning: {
		"早安…醒了就先去喝杯水，别一早就盯着屏幕发呆。",
		"早上好。今天实验计划排好了吗？可别拖到下午。",
		"才、才不是特意等你起床的，只是刚好系统自检完了。",
		"新的一天开始了，记得吃早饭，低血糖会拉低判断力的。",
		"早安。状态恢复正常的话，今天也请多指教了，助手。",
	},
	petSlotNoon: {
		"到午休时间了，别拿咖啡当午饭，去吃点正经东西。",
		"中午了哦。就算实验再忙，也得让大脑休息十五分钟吧？",
		"午安…顺便问一句，今天有喝 Dr Pepper 吗？",
		"已经过十二点了。别总坐着不动，起来活动一下肩膀。",
	},
	petSlotLate: {
		"都这么晚了还不睡？熬夜会让海马体记忆巩固效率大跌的。",
		"已经深夜了…再不休息，明天我可不管你的黑眼圈。",
		"喂，还不打算收工吗？至少喝口温水再继续吧。",
		"深夜档的清醒都是错觉，差不多该去睡了，笨蛋。",
	},
	petSlotDay: {
		"盯了这么久屏幕，偶尔也眨眨眼、看看远处吧。",
		"实验进展顺利吗？卡壳的话，直接喊我出来聊聊也行。",
		"哼，我只是例行检查一下你有没有在偷懒而已。",
		"稍微伸个懒腰吧，保持同一个姿势太久对颈椎不好。",
		"El Psy Kongroo…咳，没什么，只是确认你还在。",
	},
}

func petBubbleEmotionForSlot(slot petBubbleSlot) string {
	switch slot {
	case petSlotMorning, petSlotDay:
		return "happy"
	case petSlotLate:
		return "shy"
	default:
		return "normal"
	}
}

// petBubbleClipForSlot maps a time-of-day pet bubble slot to an optional
// pre-rendered AI clip id (played on default skin when available in manifest;
// missing clips silently fall back to the static expression).
func petBubbleClipForSlot(slot petBubbleSlot) string {
	switch slot {
	case petSlotMorning:
		return "wave_hello"
	case petSlotNoon:
		return "stretch"
	case petSlotLate:
		return "yawn_tired"
	case petSlotDay:
		return "idle_glance"
	default:
		return ""
	}
}

// petBubbleSlotAt maps a local timestamp to its time-of-day slot:
//   - morning: 07:00–09:00
//   - noon:    12:00–13:00
//   - late:    23:00–02:00 (only 23:00–23:59 is a firing window; see
//     lateWindowOpen)
//   - day:     all other hours
func petBubbleSlotAt(t time.Time) petBubbleSlot {
	m := t.Hour()*60 + t.Minute()
	switch {
	case m >= 7*60 && m < 9*60:
		return petSlotMorning
	case m >= 12*60 && m < 13*60:
		return petSlotNoon
	case m >= 23*60 || m < 2*60:
		return petSlotLate
	default:
		return petSlotDay
	}
}

func isFixedPetBubbleSlot(slot petBubbleSlot) bool {
	return slot == petSlotMorning || slot == petSlotNoon || slot == petSlotLate
}

// petBubbleDayKey returns the logical "bubble day" ("YYYY-MM-DD") that owns
// local time t: a bubble day starts at 02:00 (petBubbleDayStartHour), so
// 00:00–01:59 belongs to the previous calendar day. Slot attribution
// (petBubbleSlotDateKey: late at 00:00–01:59 → start day of the 23:00 window),
// the daily MaxPerDay counter (CountDate / rollDayCountLocked) and the
// scheduler's day boundary (nextBubbleDayStart) all use this same key.
func petBubbleDayKey(t time.Time) string {
	if t.Hour() < petBubbleDayStartHour {
		return t.AddDate(0, 0, -1).Format("2006-01-02")
	}
	return t.Format("2006-01-02")
}

// petBubbleSlotDateKey returns the logical date ("YYYY-MM-DD") that owns this
// slot occurrence. For the cross-midnight late slot (23:00–02:00), times in
// 00:00–01:59 belong to the previous bubble day (the day that 23:00 started),
// so a single night never fires twice across midnight. This is exactly the
// bubble-day key of petBubbleDayKey.
func petBubbleSlotDateKey(slot petBubbleSlot, t time.Time) string {
	if slot == petSlotLate && t.Hour() < petBubbleDayStartHour {
		return petBubbleDayKey(t)
	}
	return t.Format("2006-01-02")
}

func isInQuietHours(t time.Time, quietHours string) bool {
	sm, em, ok := config.ParseQuietHours(quietHours)
	if !ok {
		sm, em = 0, 7*60
	}
	if sm == em {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	if sm < em {
		return m >= sm && m < em
	}
	return m >= sm || m < em
}

func nextQuietHoursEnd(t time.Time, quietHours string) time.Time {
	if !isInQuietHours(t, quietHours) {
		return t
	}
	_, em, ok := config.ParseQuietHours(quietHours)
	if !ok {
		em = 7 * 60
	}
	y, mo, d := t.Date()
	end := time.Date(y, mo, d, em/60, em%60, 0, 0, t.Location())
	if !end.After(t) {
		end = end.AddDate(0, 0, 1)
	}
	return end
}

// nextBubbleDayStart returns the start (02:00) of the bubble day that follows
// the one t belongs to. Bubble day D covers D 02:00–D+1 01:59, so the next
// day starts at today 02:00 when t < 02:00, otherwise at tomorrow 02:00.
func nextBubbleDayStart(t time.Time) time.Time {
	y, mo, d := t.Date()
	start := time.Date(y, mo, d, petBubbleDayStartHour, 0, 0, 0, t.Location())
	if t.Before(start) {
		return start
	}
	return start.AddDate(0, 0, 1)
}

func fixedWindowEnd(slot petBubbleSlot, t time.Time) time.Time {
	y, mo, d := t.Date()
	loc := t.Location()
	switch slot {
	case petSlotMorning:
		return time.Date(y, mo, d, 9, 0, 0, 0, loc)
	case petSlotNoon:
		return time.Date(y, mo, d, 13, 0, 0, 0, loc)
	case petSlotLate:
		end := time.Date(y, mo, d, 2, 0, 0, 0, loc)
		if t.Hour() >= 23 {
			end = end.AddDate(0, 0, 1)
		}
		return end
	default:
		return t
	}
}

// pickPetBubbleQuote randomly picks a quote from slot's built-in table without
// repeating lastText when more than one candidate exists.
func pickPetBubbleQuote(slot petBubbleSlot, lastText string, intN func(int) int) string {
	quotes := builtinPetBubbleQuotes[slot]
	if len(quotes) == 0 {
		return ""
	}
	if len(quotes) == 1 {
		return quotes[0]
	}
	if intN == nil {
		intN = rand.IntN
	}
	candidates := make([]string, 0, len(quotes))
	for _, q := range quotes {
		if q != lastText {
			candidates = append(candidates, q)
		}
	}
	if len(candidates) == 0 {
		candidates = quotes
	}
	idx := intN(len(candidates))
	if idx < 0 || idx >= len(candidates) {
		idx = 0
	}
	return candidates[idx]
}

type petBubbleState struct {
	LastFired map[string]string `json:"lastFired,omitempty"`
	LastText  map[string]string `json:"lastText,omitempty"`
	DayCount  int               `json:"dayCount,omitempty"`
	CountDate string            `json:"countDate,omitempty"`
	NextAt    string            `json:"nextAt,omitempty"`
}

type petBubbleRuntimeStatus struct {
	NextAt     string
	LastFired  map[string]string
	FiredToday int
}

// A queued UI job must still own its lease when the engine runs it.
// Only clear the bubble we actually painted, never a later user response.
type bubbleReceipt struct {
	context.Context
	settle func(string)
}

func (l *contactLedger) bubbleReceipt(r contactRecord) bubbleReceipt {
	if l == nil {
		return bubbleReceipt{context.Background(), func(string) {}}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), petBubbleShowDuration)
	if l.stopBubble != nil {
		l.stopBubble()
	}
	l.stopBubble = cancel
	if r.Owner != l.owner || !permits(l.prefs, "bubble", l.now()) || l.prefs.Meeting {
		cancel()
	}
	return bubbleReceipt{ctx, func(state string) { go l.mark(r.ContactIDs, state) }}
}

type petBubbleOptions struct {
	Ledger       *contactLedger
	StatePath    string
	Config       func() config.PetBubblesConfig
	Busy         func() bool
	Focus        func() bool
	Show         func(text, emotion string, dur time.Duration)
	ShowWithSlot func(slot petBubbleSlot, text, emotion string, dur time.Duration, receipt bubbleReceipt)
	Now          func() time.Time
	After        func(d time.Duration, fn func()) (stop func())
	IntN         func(n int) int
	InitialDelay time.Duration
	OnLog        func(reason string, _ ...any)
}

// petBubbleScheduler schedules time-aware desktop pet bubbles using a single
// timer and persists per-slot lastFired / daily counts so restarts do not
// duplicate greetings.
type petBubbleScheduler struct {
	ledger         *contactLedger
	statePath      string
	configFn       func() config.PetBubblesConfig
	busyFn         func() bool
	focusFn        func() bool
	showFn         func(text, emotion string, dur time.Duration)
	showWithSlotFn func(slot petBubbleSlot, text, emotion string, dur time.Duration, receipt bubbleReceipt)
	nowFn          func() time.Time
	afterFn        func(d time.Duration, fn func()) (stop func())
	intN           func(n int) int
	initialDelay   time.Duration
	onLog          func(reason string, _ ...any)

	mu       sync.Mutex
	state    petBubbleState
	loaded   bool
	started  bool
	closed   bool
	timerGen uint64
	stopFn   func()
}

func newPetBubbleScheduler(opts petBubbleOptions) *petBubbleScheduler {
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
	return &petBubbleScheduler{
		ledger:         opts.Ledger,
		statePath:      strings.TrimSpace(opts.StatePath),
		configFn:       opts.Config,
		busyFn:         opts.Busy,
		focusFn:        opts.Focus,
		showFn:         opts.Show,
		showWithSlotFn: opts.ShowWithSlot,
		nowFn:          nowFn,
		afterFn:        afterFn,
		intN:           intN,
		initialDelay:   opts.InitialDelay,
		onLog:          opts.OnLog,
		state: petBubbleState{
			LastFired: make(map[string]string),
			LastText:  make(map[string]string),
		},
	}
}

func (s *petBubbleScheduler) currentConfig() config.PetBubblesConfig {
	def := config.DefaultSystemCapabilities()
	if s.configFn == nil {
		return def.Fun.PetBubbles
	}
	sc := def
	sc.Fun.PetBubbles = s.configFn()
	if !s.ledger.enabled("bubble") {
		sc.Fun.PetBubbles.Enabled = false
	}
	return sc.Normalized().Fun.PetBubbles
}

func (s *petBubbleScheduler) resolvedPath() (string, error) {
	return expandUserHomePath(s.statePath)
}

func (s *petBubbleScheduler) Load() error {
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
	var st petBubbleState
	if err := json.Unmarshal(raw, &st); err != nil {
		if s.onLog != nil {
			s.onLog("state_invalid")
		}
		s.mu.Lock()
		s.loaded = true
		s.mu.Unlock()
		return nil
	}
	if st.LastFired == nil {
		st.LastFired = make(map[string]string)
	}
	if st.LastText == nil || s.ledger != nil {
		st.LastText = make(map[string]string)
	}
	s.mu.Lock()
	s.state = st
	s.loaded = true
	s.mu.Unlock()
	return nil
}

func (s *petBubbleScheduler) persistLocked() {
	path, err := s.resolvedPath()
	if err != nil || path == "" {
		return
	}
	st := s.state
	if s.ledger != nil {
		st.LastText = nil
	}
	_ = atomicWriteJSONFile(path, ".pet-bubbles-*", st)
}

func (s *petBubbleScheduler) Start() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	needLoad := !s.loaded
	s.mu.Unlock()

	if needLoad {
		if err := s.Load(); err != nil && s.onLog != nil {
			s.onLog("state_load_failed")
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

// ReloadConfig reapplies Fun.PetBubbles configuration live without restarting.
func (s *petBubbleScheduler) ReloadConfig() {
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

func (s *petBubbleScheduler) Close() {
	s.mu.Lock()
	s.closed = true
	s.started = false
	s.stopTimerLocked()
	s.mu.Unlock()
}

func (s *petBubbleScheduler) Snapshot() petBubbleRuntimeStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowFn()
	// firedToday counts the current bubble day (02:00–next 02:00, see
	// petBubbleDayKey); stale counts from an earlier bubble day read as 0.
	firedToday := s.state.DayCount
	if s.state.CountDate != petBubbleDayKey(now) {
		firedToday = 0
	}
	lf := make(map[string]string, len(s.state.LastFired))
	for k, v := range s.state.LastFired {
		lf[k] = v
	}
	return petBubbleRuntimeStatus{
		NextAt:     s.state.NextAt,
		LastFired:  lf,
		FiredToday: firedToday,
	}
}

func (s *petBubbleScheduler) stopTimerLocked() {
	s.timerGen++
	if s.stopFn != nil {
		s.stopFn()
		s.stopFn = nil
	}
}

func (s *petBubbleScheduler) armAtLocked(now, target time.Time) {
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

// rollDayCountLocked resets DayCount when now belongs to a new bubble day
// (petBubbleDayKey: 02:00–next 01:59). CountDate persists that bubble-day key
// in the state JSON (same "YYYY-MM-DD" format as before), so a count written
// by an older build under a calendar date simply rolls over once.
func (s *petBubbleScheduler) rollDayCountLocked(now time.Time) {
	if day := petBubbleDayKey(now); s.state.CountDate != day {
		s.state.CountDate = day
		s.state.DayCount = 0
	}
}

func (s *petBubbleScheduler) randomInterval(cfg config.PetBubblesConfig) time.Duration {
	minM := cfg.IntervalMinMinutes
	maxM := cfg.IntervalMaxMinutes
	if minM <= 0 {
		minM = 120
	}
	if maxM < minM {
		maxM = minM
	}
	if maxM == minM {
		return time.Duration(minM) * time.Minute
	}
	span := maxM - minM + 1
	return time.Duration(minM+s.intN(span)) * time.Minute
}

// lateWindowOpen reports whether the late fixed window can still fire at
// cand. The late slot only fires during its 23:00–23:59 opening hour: once
// clamping pushes a late candidate to midnight or later (00:00–01:59 is the
// hard no-bubble window), that night's late slot is skipped, never fired in
// the 00:00–01:59 tail.
func lateWindowOpen(cand time.Time) bool {
	return cand.Hour() == 23
}

// nextUnfiredFixedWindowStartLocked returns the earliest upcoming fixed-slot
// window start (morning 07:00, noon 12:00, late 23:00) that has not fired and
// can still fire. The late slot only fires in its 23:00–23:59 opening hour
// (lateWindowOpen), so a day whose 23:00 window is covered by quietHours has
// no late slot at all — it is skipped, not deferred to the end of quietHours.
func (s *petBubbleScheduler) nextUnfiredFixedWindowStartLocked(after time.Time, cfg config.PetBubblesConfig) time.Time {
	y, mo, d := after.Date()
	loc := after.Location()
	type windowDef struct {
		hour int
		slot petBubbleSlot
	}
	defs := []windowDef{
		{hour: 7, slot: petSlotMorning},
		{hour: 12, slot: petSlotNoon},
		{hour: 23, slot: petSlotLate},
	}
	var best time.Time
	// Look two days ahead so a day whose windows are all fired or quiet-covered
	// still yields the next day's window instead of a zero time.
	for dayOff := 0; dayOff <= 2; dayOff++ {
		for _, def := range defs {
			cand := time.Date(y, mo, d+dayOff, def.hour, 0, 0, 0, loc)
			if !cand.After(after) {
				continue
			}
			if def.slot == petSlotLate {
				// The late firing window (23:00–23:59) is the only chance for this
				// day's late slot: if quietHours covers (part of) the window, the
				// slot is abandoned for that day instead of firing after quiet ends.
				if isInQuietHours(cand, cfg.QuietHours) || isInQuietHours(cand.Add(time.Hour), cfg.QuietHours) {
					continue
				}
			}
			slotDate := petBubbleSlotDateKey(def.slot, cand)
			if s.state.LastFired[string(def.slot)] == slotDate {
				continue
			}
			if best.IsZero() || cand.Before(best) {
				best = cand
			}
		}
		if !best.IsZero() {
			break
		}
	}
	return best
}

// clampCandidateLocked moves a candidate forward until it is a time the
// scheduler is allowed to fire at:
//
//  1. Hard rule, independent of quietHours: 00:00–01:59 is never a firing
//     time (no late bubble, no day bubble). A candidate there is pushed to
//     02:00, the start of the bubble day.
//  2. quietHours: a candidate inside the user's quiet window is pushed to the
//     end of that window.
//  3. Fixed slots (morning / noon / late): if that slot occurrence already
//     fired, move past its window. For the late slot the firing window ends at
//     00:00 (not 02:00): once pushed past 23:59 by quietHours or an earlier
//     candidate, that night's late slot is skipped and the candidate continues
//     as a regular (unforced) candidate after 02:00 — it is never re-fired as
//     a fixed late bubble.
func (s *petBubbleScheduler) clampCandidateLocked(cand time.Time, cfg config.PetBubblesConfig) time.Time {
	for range 8 {
		if cand.Hour() < petBubbleDayStartHour {
			cand = nextBubbleDayStart(cand)
			continue
		}
		if isInQuietHours(cand, cfg.QuietHours) {
			next := nextQuietHoursEnd(cand, cfg.QuietHours)
			if !next.After(cand) {
				break
			}
			cand = next
			continue
		}
		slot := petBubbleSlotAt(cand)
		if isFixedPetBubbleSlot(slot) {
			lapsed := s.state.LastFired[string(slot)] == petBubbleSlotDateKey(slot, cand)
			if slot == petSlotLate && !lateWindowOpen(cand) {
				// 00:00–02:00 of a fired late slot, or an abandoned 23:00 window
				// that quietHours pushed past midnight.
				lapsed = true
			}
			if lapsed {
				end := fixedWindowEnd(slot, cand)
				if end.After(cand) {
					cand = end
					continue
				}
			}
		}
		break
	}
	return cand
}

func (s *petBubbleScheduler) computeNextWakeLocked(now time.Time, cfg config.PetBubblesConfig) time.Time {
	if s.state.DayCount >= cfg.MaxPerDay {
		// Daily cap reached: the next bubble day starts at 02:00
		// (nextBubbleDayStart), where DayCount rolls back to zero.
		return s.clampCandidateLocked(nextBubbleDayStart(now), cfg)
	}
	cand := now.Add(s.randomInterval(cfg))
	if nextWin := s.nextUnfiredFixedWindowStartLocked(now, cfg); !nextWin.IsZero() && nextWin.Before(cand) {
		cand = nextWin
	}
	return s.clampCandidateLocked(cand, cfg)
}

func (s *petBubbleScheduler) scheduleInitialLocked() {
	cfg := s.currentConfig()
	if !cfg.Enabled {
		s.state.NextAt = ""
		s.persistLocked()
		return
	}
	now := s.nowFn()
	s.rollDayCountLocked(now)

	// Hard rule: 00:00–01:59 never fires (startup, quiet disabled or not).
	if now.Hour() < petBubbleDayStartHour {
		s.armAtLocked(now, s.clampCandidateLocked(nextBubbleDayStart(now), cfg))
		return
	}
	if isInQuietHours(now, cfg.QuietHours) {
		s.armAtLocked(now, s.clampCandidateLocked(nextQuietHoursEnd(now, cfg.QuietHours), cfg))
		return
	}
	if s.state.DayCount >= cfg.MaxPerDay {
		s.armAtLocked(now, s.clampCandidateLocked(nextBubbleDayStart(now), cfg))
		return
	}

	slot := petBubbleSlotAt(now)
	if isFixedPetBubbleSlot(slot) && s.state.LastFired[string(slot)] != petBubbleSlotDateKey(slot, now) {
		s.armAtLocked(now, now.Add(s.initialDelay))
		return
	}

	// Reuse a persisted future nextAt across restarts when it still lies within
	// the configured interval and before the next unfired fixed window.
	if s.state.NextAt != "" {
		if saved, err := time.Parse(time.RFC3339, s.state.NextAt); err == nil && saved.After(now) {
			maxAllowed := now.Add(time.Duration(cfg.IntervalMaxMinutes) * time.Minute)
			nextWin := s.nextUnfiredFixedWindowStartLocked(now, cfg)
			if !saved.After(maxAllowed) && (nextWin.IsZero() || !saved.After(nextWin)) {
				s.armAtLocked(now, s.clampCandidateLocked(saved, cfg))
				return
			}
		}
	}

	s.armAtLocked(now, s.computeNextWakeLocked(now, cfg))
}

func (s *petBubbleScheduler) isBusy() bool {
	if s.busyFn != nil && s.busyFn() {
		return true
	}
	if s.focusFn != nil && s.focusFn() {
		return true
	}
	return false
}

func (s *petBubbleScheduler) onTimer(gen uint64) {
	// Check busy/focus status outside s.mu to keep lock ordering clean.
	busy := s.isBusy()

	contactBusy := s.ledger.isBusy()

	var ticket contactRecord
	var emitSlot petBubbleSlot
	var emitText, emitEmotion string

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
	case now.Hour() < petBubbleDayStartHour:
		// Hard rule: 00:00–01:59 never fires, whatever quietHours says.
		s.armAtLocked(now, s.clampCandidateLocked(nextBubbleDayStart(now), cfg))
	case isInQuietHours(now, cfg.QuietHours):
		s.armAtLocked(now, s.clampCandidateLocked(nextQuietHoursEnd(now, cfg.QuietHours), cfg))
	case s.state.DayCount >= cfg.MaxPerDay:
		s.armAtLocked(now, s.clampCandidateLocked(nextBubbleDayStart(now), cfg))
	case s.ledger != nil && (busy || !contactTimerDue(s.state.NextAt, now)):
		slot := petBubbleSlotAt(now)
		if isFixedPetBubbleSlot(slot) {
			s.state.LastFired[string(slot)] = petBubbleSlotDateKey(slot, now)
		}
		s.armAtLocked(now, s.computeNextWakeLocked(now, cfg))
	case busy:
		retryAt := s.clampCandidateLocked(now.Add(petBubbleBusyRetry), cfg)
		s.armAtLocked(now, retryAt)
	default:
		slot := petBubbleSlotAt(now)
		slotDate := petBubbleSlotDateKey(slot, now)
		if isFixedPetBubbleSlot(slot) && s.state.LastFired[string(slot)] == slotDate {
			afterWin := fixedWindowEnd(slot, now)
			if !afterWin.After(now) {
				afterWin = now.Add(time.Minute)
			}
			s.armAtLocked(now, s.clampCandidateLocked(afterWin, cfg))
		} else {
			var allowed bool
			ticket, allowed = s.ledger.reserveChecked("bubble", s.state.NextAt, "overlay", contactBusy)
			if !allowed {
				if isFixedPetBubbleSlot(slot) {
					s.state.LastFired[string(slot)] = slotDate
				}
				s.armAtLocked(now, s.computeNextWakeLocked(now, cfg))
				break
			}
			emitSlot = slot
			emitText = pickPetBubbleQuote(slot, s.state.LastText[string(slot)], s.intN)
			emitEmotion = petBubbleEmotionForSlot(slot)
			if emitText == "" || s.showWithSlotFn == nil && s.showFn == nil {
				s.ledger.mark(ticket.ContactIDs, "skipped")
				emitText = ""
			} else if !s.ledger.mark(ticket.ContactIDs, "posted") {
				emitText = ""
			} else {
				if isFixedPetBubbleSlot(slot) {
					s.state.LastFired[string(slot)] = slotDate
				}
				s.state.LastText[string(slot)] = emitText
				s.state.DayCount++
			}
			s.armAtLocked(now, s.computeNextWakeLocked(now, cfg))
		}
	}
	showFn := s.showFn
	showWithSlotFn := s.showWithSlotFn
	s.mu.Unlock()

	if emitText == "" {
		return
	}
	receipt := s.ledger.bubbleReceipt(ticket)
	if showWithSlotFn != nil {
		showWithSlotFn(emitSlot, emitText, emitEmotion, petBubbleShowDuration, receipt)
	} else if showFn != nil {
		showFn(emitText, emitEmotion, petBubbleShowDuration)
		s.ledger.mark(ticket.ContactIDs, "shown")
	}
}
