package main

import (
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// StageSnapshot is the shared real-time state synchronized between the main
// WebView window and the native desktop pet window via NSGo Signals.
type StageSnapshot struct {
	CompanionRevision   uint64          `json:"-"`
	CompanionStep       string          `json:"-"`
	Subject             string          `json:"-"`
	Quote               QuoteProjection `json:"-"`
	LastChatAt          time.Time       `json:"-"`
	DailySummary        string          `json:"-"`
	TodayCard           bool            `json:"-"`
	DailySummarySubject string          `json:"-"`
	DailySummaryExpires int64           `json:"-"`
	TodoCount           int             `json:"-"`
	webAuthored         bool
	subtitleGreeting    bool
	Owner               string       `json:"owner"`
	OwnerEpoch          uint64       `json:"ownerEpoch"`
	Cue                 host.PlayCue `json:"cue"`
	StageBusy           bool         `json:"stageBusy"`
	LowPower            bool         `json:"lowPower"`
	PetBusy             bool         `json:"petBusy"`
	Skin                string       `json:"skin"`       // "default" | "christmas"
	Expression          string       `json:"expression"` // "normal" | "happy" | "blush" | ...
	Pose                string       `json:"pose"`       // optional pose key
	Clip                string       `json:"clip"`       // active pre-rendered clip id ("" when idle)
	ClipSeq             uint64       `json:"clipSeq,omitempty"`
	Speaking            bool         `json:"speaking"`
	Recording           bool         `json:"recording"`
	InCall              bool         `json:"inCall"`
	Focus               bool         `json:"focus"`
	FocusMinutes        int          `json:"focusMinutes,omitempty"`
	FocusSessions       int          `json:"focusSessions,omitempty"`
	FocusPhase          string       `json:"focusPhase,omitempty"` // "idle" | "focus" | "break" | "paused"
	MouthLevel          float32      `json:"mouthLevel"`           // 0.0 ~ 1.0
	Subtitle            string       `json:"subtitle"`             // current spoken line for pet bubble
	SubtitleAt          time.Time    `json:"subtitleAt"`
	ReminderText        string       `json:"reminderText"`
	ReminderAt          time.Time    `json:"reminderAt"`
	Connection          string       `json:"connection"`  // "connected" | "connecting" | "offline"
	BackendName         string       `json:"backendName"` // active Provider name
	ScenePlace          string       `json:"scenePlace"`  // "desk" | "lounge"
	SceneTime           string       `json:"sceneTime"`   // "noon" | "night"
}

// IsBusyForProactive reports whether proactive desktop pet interruptions
// (time-aware bubbles and proactive incoming calls) must be temporarily
// suppressed and deferred. Covers Speaking, Recording, InCall, and E3 Focus.
func (s StageSnapshot) IsBusyForProactive() bool {
	return s.Speaking || s.Recording || s.InCall || s.Focus || s.StageBusy || s.PetBusy
}

type stageListenerEntry struct {
	id uint64
	fn func(StageSnapshot)
}

// StageStateHub holds a cross-window reactive NSGo Signal alongside a
// concurrency-safe mirror so background goroutines can publish updates cleanly.
type StageStateHub struct {
	quotes quoteState
	onCall func(string, bool)
	cx     *core.Scope
	sig    *core.Signal[StageSnapshot]

	mainVisible, foreground, petVisible, idleEnabled bool
	cueAt, quietSince, nextIdle                      time.Time
	history                                          host.IdleHistory
	emit                                             func(string, any)
	now                                              func() time.Time
	mu                                               sync.RWMutex
	snap                                             StageSnapshot
	nextListID                                       uint64
	listeners                                        []stageListenerEntry
}

func newStageStateHub(cx *core.Scope) *StageStateHub {
	initial := StageSnapshot{
		Skin:       "default",
		Owner:      "web",
		OwnerEpoch: 1,
		Expression: "normal",
		Connection: "offline",
		ScenePlace: "desk",
		SceneTime:  "noon",
	}
	var sig *core.Signal[StageSnapshot]
	if cx != nil {
		sig = core.NewSignal(cx, initial)
	}
	return &StageStateHub{
		cx:          cx,
		now:         time.Now,
		mainVisible: true,
		foreground:  true,
		idleEnabled: true,
		history:     host.IdleHistory{Seed: uint32(time.Now().UnixNano()), Recent: []string{}, Until: map[string]int64{}},
		sig:         sig,
		snap:        initial,
	}
}

// Signal returns the reactive NSGo signal for engine-goroutine UI bindings.
func (h *StageStateHub) Signal() *core.Signal[StageSnapshot] {
	if h == nil {
		return nil
	}
	return h.sig
}

// Snapshot returns the latest state copy safe for reading from any goroutine.
func (h *StageStateHub) Snapshot() StageSnapshot {
	if h == nil {
		return StageSnapshot{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.snap.DailySummaryExpires > 0 && h.now().UnixMilli() >= h.snap.DailySummaryExpires {
		h.snap.clearDaily()
	}
	return h.progressLocked()
}

// AddListener registers a callback invoked after every state update on the hub.
// Returns an unsubscribe function.
func (h *StageStateHub) AddListener(fn func(StageSnapshot)) func() {
	if h == nil || fn == nil {
		return func() {}
	}
	h.mu.Lock()
	h.nextListID++
	id := h.nextListID
	h.listeners = append(h.listeners, stageListenerEntry{id: id, fn: fn})
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		for i, e := range h.listeners {
			if e.id == id {
				h.listeners = append(h.listeners[:i], h.listeners[i+1:]...)
				break
			}
		}
		h.mu.Unlock()
	}
}

func (h *StageStateHub) publishAndNotify(next StageSnapshot, listeners []stageListenerEntry) {
	if h.sig != nil && h.cx != nil && !h.cx.Disposed() {
		h.cx.Post(func() {
			if !h.cx.Disposed() {
				h.sig.Set(h.Snapshot())
			}
		})
	}
	for _, l := range listeners {
		l.fn(next)
	}
}

func (h *StageStateHub) snapshotListenersLocked() []stageListenerEntry {
	if len(h.listeners) == 0 {
		return nil
	}
	out := make([]stageListenerEntry, len(h.listeners))
	copy(out, h.listeners)
	return out
}

// ApplyPatch merges a frontend stage.syncState update into the hub.
func (h *StageStateHub) ApplyPatch(p host.StageStatePayload) {
	h.applyPatch(p)
}

func (s *StageSnapshot) clearDaily() {
	s.DailySummary, s.DailySummarySubject, s.DailySummaryExpires, s.TodoCount = "", "", 0, 0
}

func (h *StageStateHub) applyPatch(p host.StageStatePayload) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	now := h.now()
	if p.StateSubject != "" && (p.StateSubject != h.snap.Subject || h.quotes.authUntil <= now.UnixMilli() ||
		(p.DailySummary != nil || p.TodoCount != nil) && p.SummaryDay != now.Format("2006-01-02")) {
		h.mu.Unlock()
		return false
	}
	if p.ChatActivity && p.StateSubject != "" {
		h.snap.LastChatAt = now
	}
	prev := h.snap
	if skin := strings.TrimSpace(p.Skin); skin == "default" || skin == "christmas" {
		h.snap.Skin = skin
	}
	if expr := strings.TrimSpace(p.Expression); expr != "" {
		h.snap.Expression = expr
	}
	if p.Pose != "" {
		h.snap.Pose = strings.TrimSpace(p.Pose)
	}
	if p.Speaking != nil {
		h.snap.Speaking = *p.Speaking
	}
	if p.Recording != nil {
		h.snap.Recording = *p.Recording
	}
	if p.InCall != nil {
		h.snap.InCall = *p.InCall
	}
	if p.Focus != nil {
		h.snap.Focus = *p.Focus
	}
	if p.FocusMinutes != nil {
		m := *p.FocusMinutes
		if m < 0 {
			m = 0
		}
		h.snap.FocusMinutes = m
	}
	if p.FocusSessions != nil {
		s := *p.FocusSessions
		if s < 0 {
			s = 0
		}
		h.snap.FocusSessions = s
	}
	if ph := strings.ToLower(strings.TrimSpace(p.FocusPhase)); ph == "idle" || ph == "focus" || ph == "break" || ph == "paused" {
		h.snap.FocusPhase = ph
	}
	if p.MouthLevel != nil {
		lvl := *p.MouthLevel
		if lvl < 0 {
			lvl = 0
		} else if lvl > 1 {
			lvl = 1
		}
		h.snap.MouthLevel = lvl
	}
	if p.Subtitle != nil {
		sub := strings.TrimSpace(*p.Subtitle)
		if sub != h.snap.Subtitle {
			h.snap.Subtitle = sub
			if sub != "" {
				h.snap.SubtitleAt = time.Now()
			}
		}
	}
	if conn := strings.TrimSpace(p.Connection); conn != "" {
		h.snap.Connection = conn
	}
	if name := strings.TrimSpace(p.BackendName); name != "" {
		h.snap.BackendName = name
	}
	if place := strings.ToLower(strings.TrimSpace(p.ScenePlace)); place == "desk" || place == "lounge" {
		h.snap.ScenePlace = place
	}
	if tm := strings.ToLower(strings.TrimSpace(p.SceneTime)); tm == "noon" || tm == "night" {
		h.snap.SceneTime = tm
	}
	// 一次替换整张卡，禁止只更新计数时续期旧文本。
	if p.DailySummary != nil || p.TodoCount != nil {
		h.snap.clearDaily()
		// An empty/expired card must not fall back to the previous conversation.
		if p.StateSubject != "" {
			h.snap.TodayCard = true
		}
		if h.snap.Subject != "" && now.UnixMilli() < h.quotes.authUntil {
			if p.DailySummary != nil && !h.quotes.redacted {
				h.snap.DailySummary = sanitizeWidgetDailySummary(*p.DailySummary)
			}
			if p.TodoCount != nil {
				h.snap.TodoCount = min(999, max(0, *p.TodoCount))
			}
			if h.snap.DailySummary != "" || h.snap.TodoCount > 0 {
				h.snap.DailySummarySubject = h.snap.Subject
				tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
				h.snap.DailySummaryExpires = min(tomorrow.UnixMilli(), now.Add(12*time.Hour).UnixMilli(), h.quotes.authUntil)
			}
		}
	}
	h.applyCueLocked(p)
	// Only the legacy, single-payload narrated greeting includes its own subtitle.
	// A manual gesture (and any subsequent speech onset) must yield to speech.
	h.snap.subtitleGreeting = p.Clip == "wave_hello" && p.Speaking != nil && *p.Speaking && p.Subtitle != nil && *p.Subtitle != "" && p.Cue == nil
	next := h.snap
	listeners := h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	if p.Pull || prev.ClipSeq != next.ClipSeq || prev.OwnerEpoch != next.OwnerEpoch || prev.Skin != next.Skin {
		h.pushCue()
	}
	return true
}

// SetSkin updates the active skin across windows.
func (h *StageStateHub) SetSkin(skin string) {
	if h == nil {
		return
	}
	skin = strings.TrimSpace(skin)
	if skin != "default" && skin != "christmas" {
		return
	}
	h.mu.Lock()
	h.snap.Skin = skin
	if h.snap.Clip != "" && h.snap.Cue.Skin != skin {
		h.cueLocked("", "gesture", 0)
	}
	next := h.snap
	listeners := h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	h.pushCue()
}

// ClearClip clears the active pre-rendered clip on the hub and bumps ClipSeq.
func (h *StageStateHub) ClearClip() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.cueLocked("", "gesture", 0)
	next := h.snap
	listeners := h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	h.pushCue()
}

// SetBackendName updates the active provider label.
func (h *StageStateHub) SetBackendName(name string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.snap.BackendName = strings.TrimSpace(name)
	next := h.snap
	listeners := h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
}

// SetReminderBubble displays a transient reminder notice above the desktop pet
// and returns the normalized display text.
func (h *StageStateHub) SetReminderBubble(title, body string) string {
	text := formatStageReminderText(title, body)
	if h == nil || text == "" {
		return text
	}
	h.mu.Lock()
	h.snap.ReminderText = text
	h.snap.ReminderAt = time.Now()
	next := h.snap
	listeners := h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	return text
}

func formatStageReminderText(title, body string) string {
	text := strings.TrimSpace(body)
	t := strings.TrimSpace(title)
	if text == "" {
		return t
	}
	if t != "" && t != "Amadeus" && t != "提醒" && t != "牧濑红莉栖" && t != text && !strings.Contains(text, t) {
		return t + "：" + text
	}
	return text
}
