package main

import (
	"slices"
	"strings"
	"time"
)

// Only the base pool is eligible without scene-specific art and metadata.
// Slot order and weights mirror computeIdleClipWeights on the main stage.
var petIdleIDs = []string{"idle_glance", "idle_hum", "idle_fidget", "idle_sigh", "yawn_tired", "stretch"}

func petIdleWeights(hour int, place string, quiet time.Duration) [6]float64 {
	var w [6]float64
	switch {
	case hour < 2 || hour >= 23:
		w = [6]float64{10, 0, 10, 45, 35, 0}
	case hour < 6:
		w = [6]float64{10, 0, 10, 60, 20, 0}
	case hour < 10:
		w = [6]float64{35, 25, 15, 5, 0, 20}
	case hour >= 18:
		w = [6]float64{25, 30, 20, 25, 0, 0}
	case place == "lounge":
		w = [6]float64{45, 35, 15, 5, 0, 0}
		if quiet >= 15*time.Minute {
			w[5] = 10
		}
	default:
		w = [6]float64{25, 20, 35, 15, 0, 5}
		if quiet >= 15*time.Minute {
			w[5] = 15
		}
	}
	if quiet < 3*time.Minute {
		w[2] *= .5
		w[3] *= .5
		w[4] = 0
	} else if quiet >= 15*time.Minute {
		w[2] *= 1.5
	}
	return w
}
func petIdleCooldown(id string, hour int, ms int) time.Duration {
	switch id {
	case "yawn_tired":
		if hour >= 2 && hour < 6 {
			return 45 * time.Minute
		}
		return 30 * time.Minute
	case "stretch":
		if hour >= 6 && hour < 10 {
			return 15 * time.Minute
		}
		return 20 * time.Minute
	}
	return time.Duration(ms) * time.Millisecond
}
func (h *StageStateHub) roll() float64 {
	h.history.Seed = h.history.Seed*1664525 + 1013904223
	return float64(h.history.Seed) / 4294967296
}
func (h *StageStateHub) petIdle(lib *petSpriteLibrary, skin string, blocked bool) {
	h.mu.Lock()
	if !h.pickPetIdleLocked(lib, skin, blocked) {
		h.mu.Unlock()
		return
	}
	next, listeners := h.snap, h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	h.pushCue()
}
func (h *StageStateHub) pickPetIdleLocked(lib *petSpriteLibrary, skin string, blocked bool) bool {
	s := h.snap
	if s.Owner != "pet" {
		return false
	}
	now := h.now()
	if blocked || s.IsBusyForProactive() || s.LowPower || !h.idleEnabled || skin != s.Skin {
		h.quietSince = now
		h.nextIdle = time.Time{}
		return false
	}
	quiet := now.Sub(h.quietSince)
	if s.Clip != "" || quiet < 45*time.Second || now.Before(h.nextIdle) {
		return false
	}
	first := h.nextIdle.IsZero()
	interval := time.Duration(55000+h.roll()*80000) * time.Millisecond
	if quiet > 15*time.Minute {
		interval += interval / 2
	}
	h.nextIdle = now.Add(interval)
	chance := .42
	hour := now.Hour()
	if hour < 2 || hour >= 23 {
		chance = .25
	} else if hour < 6 {
		chance = .15
	}
	if first || h.roll() >= chance*.8 {
		return false
	}
	lib.mu.RLock()
	pack := lib.packs[skin]
	lib.mu.RUnlock()
	if pack == nil {
		return false
	}
	w := petIdleWeights(hour, s.ScenePlace, quiet)
	switch strings.TrimPrefix(s.Expression, "xmas_") {
	case "sad", "disappointed", "sided_worried":
		w = [6]float64{0, 0, 0, w[3] * .6}
	case "normal", "neutral", "eyes_closed", "sided_pleasant", "side", "indifferent":
	default:
		return false
	}
	recent := h.history.Recent
	sum := 0.
	family := []string{"look", "quiet", "hand", "quiet", "stretch", "stretch"}
	for i, id := range petIdleIDs {
		c, ok := pack.clips[id]
		if !ok || c.Loop || c.PackWidth > 960 || len(c.Frames) > 32 || c.FPS > 8 || (c.Skin != "" && c.Skin != skin) || c.From.Pose != "" && c.From.Pose != s.Pose || h.history.Until[id] > now.UnixMilli() ||
			slices.Contains(recent[max(0, len(recent)-2):], id) {
			w[i] = 0
			continue
		}
		for _, old := range recent {
			if j := slices.Index(petIdleIDs, old); j >= 0 && family[j] == family[i] {
				w[i] *= .25
				break
			}
		}
		sum += w[i]
	}
	x := h.roll() * sum
	for i, weight := range w {
		x -= weight
		if x < 0 {
			h.cueLocked(petIdleIDs[i], "idle", 0)
			return true
		}
	}
	return false
}
