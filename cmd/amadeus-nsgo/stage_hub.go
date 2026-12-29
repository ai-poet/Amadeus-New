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
	Skin          string    `json:"skin"`        // "default" | "christmas"
	Expression    string    `json:"expression"`  // "normal" | "happy" | "blush" | ...
	Pose          string    `json:"pose"`        // optional pose key
	Clip          string    `json:"clip"`        // active pre-rendered clip id ("" when idle)
	ClipSeq       uint64    `json:"clipSeq,omitempty"`
	Speaking      bool      `json:"speaking"`
	Recording     bool      `json:"recording"`
	InCall        bool      `json:"inCall"`
	Focus         bool      `json:"focus"`
	MouthLevel    float32   `json:"mouthLevel"`  // 0.0 ~ 1.0
	Subtitle      string    `json:"subtitle"`    // current spoken line for pet bubble
	SubtitleAt    time.Time `json:"subtitleAt"`
	ReminderText  string    `json:"reminderText"`
	ReminderAt    time.Time `json:"reminderAt"`
	Connection    string    `json:"connection"`  // "connected" | "connecting" | "offline"
	BackendName   string    `json:"backendName"` // active Provider name
	ScenePlace    string    `json:"scenePlace"`  // "desk" | "lounge"
	SceneTime     string    `json:"sceneTime"`   // "noon" | "night"
}

// IsBusyForProactive reports whether proactive desktop pet interruptions
// (time-aware bubbles and proactive incoming calls) must be temporarily
// suppressed and deferred. Covers Speaking, Recording, InCall, and E3 Focus.
func (s StageSnapshot) IsBusyForProactive() bool {
	return s.Speaking || s.Recording || s.InCall || s.Focus
}

// StageStateHub holds a cross-window reactive NSGo Signal alongside a
// concurrency-safe mirror so background goroutines can publish updates cleanly.
type StageStateHub struct {
	cx  *core.Scope
	sig *core.Signal[StageSnapshot]

	mu   sync.RWMutex
	snap StageSnapshot
}

func newStageStateHub(cx *core.Scope) *StageStateHub {
	initial := StageSnapshot{
		Skin:       "default",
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
		cx:   cx,
		sig:  sig,
		snap: initial,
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
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.snap
}

func (h *StageStateHub) publishLocked() {
	next := h.snap
	if h.sig == nil || h.cx == nil || h.cx.Disposed() {
		return
	}
	h.cx.Post(func() {
		if !h.cx.Disposed() {
			h.sig.Set(next)
		}
	})
}

// ApplyPatch merges a frontend stage.syncState update into the hub.
func (h *StageStateHub) ApplyPatch(p host.StageStatePayload) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if skin := strings.TrimSpace(p.Skin); skin == "default" || skin == "christmas" {
		h.snap.Skin = skin
	}
	if expr := strings.TrimSpace(p.Expression); expr != "" {
		h.snap.Expression = expr
	}
	if p.Pose != "" {
		h.snap.Pose = strings.TrimSpace(p.Pose)
	}
	if rawClip := strings.TrimSpace(p.Clip); rawClip != "" {
		if rawClip == "-" || strings.EqualFold(rawClip, "none") {
			h.snap.Clip = ""
		} else {
			h.snap.Clip = rawClip
		}
		h.snap.ClipSeq++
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
	h.publishLocked()
	h.mu.Unlock()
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
	h.publishLocked()
	h.mu.Unlock()
}

// ClearClip clears the active pre-rendered clip on the hub and bumps ClipSeq.
func (h *StageStateHub) ClearClip() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.snap.Clip = ""
	h.snap.ClipSeq++
	h.publishLocked()
	h.mu.Unlock()
}

// SetBackendName updates the active provider label.
func (h *StageStateHub) SetBackendName(name string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.snap.BackendName = strings.TrimSpace(name)
	h.publishLocked()
	h.mu.Unlock()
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
	h.publishLocked()
	h.mu.Unlock()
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
