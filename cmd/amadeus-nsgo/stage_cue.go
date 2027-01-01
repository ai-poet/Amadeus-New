package main

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func (h *StageStateHub) progressLocked() StageSnapshot {
	s := h.snap
	if s.Cue.Action == "start" {
		s.Cue.ElapsedMs += max(0, h.now().Sub(h.cueAt).Milliseconds())
	}
	return s
}

// Snapshot events deliberately omit subtitles, reminders and user content.
func (h *StageStateHub) pushCue() {
	h.mu.RLock()
	fn := h.emit
	s := h.progressLocked()
	history := host.IdleHistory{Seed: h.history.Seed, Recent: slices.Clone(h.history.Recent), Until: maps.Clone(h.history.Until)}
	h.mu.RUnlock()
	if fn != nil {
		fn("stage.playCue", map[string]any{"cue": s.Cue, "owner": s.Owner, "ownerEpoch": s.OwnerEpoch, "clipSeq": s.ClipSeq, "history": history, "petBusy": s.PetBusy, "lowPower": s.LowPower})
	}
}

func (h *StageStateHub) cueLocked(id, reason string, elapsed int64) {
	now := h.now()
	if h.snap.Cue.Reason == "idle" && h.snap.Clip != "" {
		h.history.Until[h.snap.Clip] = now.Add(15 * time.Second).UnixMilli()
	}
	action := "start"
	if id == "" {
		action = "stop"
		id = h.snap.Clip
		h.snap.Clip = ""
	} else {
		h.snap.Clip = id
	}
	h.snap.webAuthored = false
	h.snap.ClipSeq++
	h.cueAt = now
	h.snap.Cue = host.PlayCue{V: 1, OwnerEpoch: h.snap.OwnerEpoch, Seq: h.snap.ClipSeq, ID: id, Skin: h.snap.Skin, ElapsedMs: elapsed, IssuedAtMs: now.UnixMilli(), Seed: h.history.Seed, Reason: reason, Action: action}
}

func (h *StageStateHub) electLocked() {
	owner := "none"
	if h.mainVisible && h.foreground {
		owner = "web"
	} else if h.petVisible {
		owner = "pet"
	}
	if owner == h.snap.Owner {
		return
	}
	h.snap.Owner = owner
	h.snap.OwnerEpoch++
	h.quietSince = h.now()
	h.nextIdle = time.Time{}
	if h.snap.Clip != "" {
		if owner == "none" || h.snap.Cue.Reason == "idle" {
			h.cueLocked("", "idle", 0)
		} else {
			h.snap.Cue.OwnerEpoch = h.snap.OwnerEpoch
		}
	}
}

func (h *StageStateHub) applyCueLocked(p host.StageStatePayload) {
	if p.History != nil && h.snap.Owner == "web" && p.OwnerEpoch == h.snap.OwnerEpoch && len(p.History.Recent) <= 3 && len(p.History.Until) <= 32 {
		h.history = host.IdleHistory{Recent: append([]string{}, p.History.Recent...), Until: map[string]int64{}, Seed: p.History.Seed}
		maps.Copy(h.history.Until, p.History.Until)
	}
	if p.MainVisible != nil {
		h.mainVisible = *p.MainVisible
	}
	if p.IdleEnabled != nil {
		h.idleEnabled = *p.IdleEnabled
	}
	if p.StageBusy != nil {
		h.snap.StageBusy = *p.StageBusy
	}
	h.electLocked()
	if c := p.Cue; c != nil {
		if c.V == 1 && c.OwnerEpoch == h.snap.OwnerEpoch && c.Seq > h.snap.ClipSeq && c.Seq < 1<<53 && c.Skin == h.snap.Skin &&
			c.ElapsedMs >= 0 && c.ElapsedMs < 86400000 && c.ID != "" && h.snap.Owner == "web" &&
			slices.Contains([]string{"idle", "focus", "gesture", "voice"}, c.Reason) &&
			(c.Action == "start" || c.Action == "stop" && c.ID == h.snap.Clip) {
			id := c.ID
			if c.Action == "stop" {
				id = ""
			}
			h.snap.ClipSeq = c.Seq - 1
			h.history.Seed = c.Seed
			h.cueLocked(id, c.Reason, c.ElapsedMs)
			h.snap.webAuthored = true
		}
	} else if id := strings.TrimSpace(p.Clip); id != "" {
		if id == "-" || strings.EqualFold(id, "none") {
			id = ""
		}
		reason := "gesture"
		if strings.HasPrefix(id, "idle_") || id == "yawn_tired" || id == "stretch" {
			reason = "idle"
		}
		h.cueLocked(id, reason, 0)
	}
	if h.snap.Clip != "" && (h.snap.Skin != h.snap.Cue.Skin || h.snap.InCall || h.snap.PetBusy || h.snap.Cue.Reason == "idle" && (!h.idleEnabled || h.snap.IsBusyForProactive() || h.snap.LowPower)) {
		h.cueLocked("", "idle", 0)
	}
}

// These updates come from actual surface lifetime and platform signals.
func (h *StageStateHub) presence(main, pet, busy, power *bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	prev := h.snap
	if main != nil {
		h.foreground = *main
	}
	if pet != nil {
		h.petVisible = *pet
	}
	if busy != nil {
		h.snap.PetBusy = *busy
	}
	if power != nil {
		h.snap.LowPower = *power
	}
	h.electLocked()
	if h.snap.Clip != "" && (h.snap.LowPower || h.snap.PetBusy) {
		h.cueLocked("", "idle", 0)
	}
	next := h.snap
	listeners := h.snapshotListenersLocked()
	h.mu.Unlock()
	if next != prev {
		h.publishAndNotify(next, listeners)
		h.pushCue()
	}
}

func (h *StageStateHub) finishPetClip(epoch, seq uint64, completed bool, cd time.Duration) {
	h.mu.Lock()
	if h.snap.OwnerEpoch != epoch || h.snap.ClipSeq != seq || h.snap.Clip == "" {
		h.mu.Unlock()
		return
	}
	id := h.snap.Clip
	idle := h.snap.Cue.Reason == "idle"
	h.cueLocked("", h.snap.Cue.Reason, 0)
	if completed && idle {
		h.history.Recent = append(h.history.Recent, id)
		if len(h.history.Recent) > 3 {
			h.history.Recent = h.history.Recent[1:]
		}
		h.history.Until[id] = h.now().Add(cd).UnixMilli()
	}
	next := h.snap
	listeners := h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	h.pushCue()
}
