package main

import (
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// petAnimConfig tunes the shared clip-playback, breathing, and natural blink
// state machine used by both the desktop pet window (pet_ui.go) and the
// mobile floating overlay (mobile_pet_overlay_ui.go).
type petAnimConfig struct {
	sprites        *petSpriteLibrary
	hub            *StageStateHub
	skinOverride   *core.Signal[string]
	normalizeSkin  func(string) string
	tickInterval   time.Duration
	phaseStep      float64
	breathAmp      float64
	focusBreathAmp float64
	blinkJitterMs  int
	nowFn          func() time.Time
	hoverLiftFn    func() core.Points
	dragging       func() bool
}

// petAnimState holds engine-goroutine-only reactive signals and clip playback
// state shared between desktop pet and mobile overlay views.
type petAnimState struct {
	cfg    petAnimConfig
	hidden bool
	pixels float64

	breathY       *core.Signal[core.Points]
	blinking      *core.Signal[bool]
	clipActiveSig *core.Signal[bool]
	clipRevSig    *core.Signal[uint64]

	staticRev          *core.Signal[uint64]
	lastStatic         petSpriteFrame
	lastSkin           string
	reduced            bool
	misses             int
	lastDeadline       time.Duration
	started            time.Time
	clipPlaying        bool
	clipID             string
	clipSkin           string
	clipImage          core.ImageSource
	clipElapsed        time.Duration
	clipLastFrameIdx   int
	clipSuppressBlink  bool
	clipSuppressBreath bool
	lastHubClipSeq     uint64
	lastEpoch          uint64
	nextIdlePoll       time.Time
	petBusy            bool
	clipEffectInited   bool

	dragStarted time.Time
	dragPhase   *core.Signal[float64]
	phase       float64
	nextBlinkAt time.Time
	blinkEndAt  time.Time
}

func newPetAnimState(scope *core.Scope, cfg petAnimConfig) *petAnimState {
	if cfg.nowFn == nil {
		cfg.nowFn = time.Now
	}
	if cfg.blinkJitterMs <= 0 {
		cfg.blinkJitterMs = 3600
	}
	if cfg.normalizeSkin == nil {
		cfg.normalizeSkin = func(s string) string {
			if s == "" {
				return "default"
			}
			return s
		}
	}
	a := &petAnimState{
		cfg:              cfg,
		staticRev:        core.NewSignal(scope, uint64(0)),
		breathY:          core.NewSignal[core.Points](scope, 0),
		dragPhase:        core.NewSignal(scope, 0.0),
		blinking:         core.NewSignal(scope, false),
		clipActiveSig:    core.NewSignal(scope, false),
		clipRevSig:       core.NewSignal(scope, uint64(0)),
		clipLastFrameIdx: -1,
		nextBlinkAt:      cfg.nowFn().Add(time.Duration(2600+rand.IntN(cfg.blinkJitterMs)) * time.Millisecond),
	}

	if cfg.hub != nil {
		visible := true
		cfg.hub.presence(nil, &visible, nil, nil)
		scope.Cleanup(func() { v := false; cfg.hub.presence(nil, &v, &v, nil) })
	}
	scope.OnMemoryPressure(func(core.MemoryPressure) {
		a.degrade()
	})
	scope.Cleanup(func() { cfg.sprites.clearTextures() })
	scope.Effect(func() {
		env := scope.Env()
		b := env.Battery()
		reduced := env.ReduceMotion() || env.LowPowerMode() == core.LowPowerOn || env.ThermalState() >= core.ThermalSerious ||
			(b.State == core.BatteryUnplugged && b.Level >= 0 && b.Level <= 0.15)
		if reduced != a.reduced {
			a.reduced = reduced
			if reduced {
				a.degrade()
			}
		}
	})
	if cfg.hub != nil && cfg.hub.Signal() != nil {
		scope.Effect(func() {
			snap := cfg.hub.Signal().Get()
			skin := ""
			if cfg.skinOverride != nil {
				skin = cfg.skinOverride.Get()
			}
			if skin == "" {
				skin = snap.Skin
			}
			skin = cfg.normalizeSkin(skin)
			// Only legacy narrated greetings carry their own subtitle.
			if a.hidden || snap.PetBusy || (snap.Speaking && !snap.subtitleGreeting) || snap.InCall || snap.Recording || a.reduced || snap.LowPower || (snap.Cue.Reason == "idle" && snap.IsBusyForProactive()) {
				a.stopClip()
				a.lastHubClipSeq = snap.ClipSeq
				a.lastEpoch = snap.OwnerEpoch
				a.clipEffectInited = true
				return
			}
			if a.clipEffectInited && snap.ClipSeq == a.lastHubClipSeq && snap.OwnerEpoch == a.lastEpoch {
				if a.clipPlaying && skin != a.clipSkin {
					a.stopClip()
				}
				return
			}
			a.clipEffectInited = true
			a.lastHubClipSeq = snap.ClipSeq
			a.lastEpoch = snap.OwnerEpoch
			nextClip := strings.TrimSpace(snap.Clip)
			if nextClip == "" {
				a.stopClip()
				return
			}
			// Avoid restarting from frame 0 when the main window echoes stage.syncState
			// right after TriggerGesture("pet"/"poke") already started the same clip locally.
			if !snap.webAuthored && a.clipPlaying && a.clipID == nextClip && a.clipSkin == skin && a.clipElapsed < 500*time.Millisecond {
				return
			}
			if snap.Cue.V == 1 && snap.Cue.Skin != skin {
				a.stopClip()
				return
			}
			a.startClip(skin, nextClip, time.Duration(cfg.hub.Snapshot().Cue.ElapsedMs)*time.Millisecond)
		})
	}
	return a
}

// Visibility is reactive. A hidden surface retains no queued clip work and
// recovers the current cue from the hub's local monotonic clock on return.
func (a *petAnimState) setVisible(visible bool) {
	if visible == !a.hidden {
		return
	}
	a.hidden = !visible
	busy := false
	a.petBusy = false
	a.cfg.hub.presence(nil, &visible, &busy, nil)
	if !visible {
		a.stopClip()
		a.cfg.sprites.clearTextures()
		return
	}
	s := a.cfg.hub.Snapshot()
	if s.Clip != "" && !s.LowPower && !a.reduced && !s.IsBusyForProactive() {
		skin := s.Skin
		if a.cfg.skinOverride != nil && a.cfg.skinOverride.GetUntracked() != "" {
			skin = a.cfg.skinOverride.GetUntracked()
		}
		if s.Cue.Skin == skin {
			a.lastEpoch, a.lastHubClipSeq = s.OwnerEpoch, s.ClipSeq
			a.startClip(skin, s.Clip, time.Duration(s.Cue.ElapsedMs)*time.Millisecond)
		}
	}
}

func (a *petAnimState) stopClip() {
	if a.clipPlaying {
		a.clipPlaying = false
		a.clipID = ""
		a.clipSkin = ""
		a.clipElapsed = 0
		a.clipLastFrameIdx = -1
		a.clipSuppressBlink = false
		a.clipSuppressBreath = false
		if a.cfg.sprites != nil {
			a.cfg.sprites.ClearClipCache()
		}
	}
	if !a.clipImage.Empty() {
		a.clipImage = core.ImageSource{}
		a.clipRevSig.Set(a.clipRevSig.GetUntracked() + 1)
	}
	if a.clipActiveSig.GetUntracked() {
		a.clipActiveSig.Set(false)
	}
}

func (a *petAnimState) startClip(skin, id string, elapsed time.Duration) {
	id = strings.TrimSpace(id)
	if id == "" || a.cfg.sprites == nil {
		a.stopClip()
		return
	}
	a.stopClip()
	a.started = a.cfg.nowFn().Add(-elapsed)
	a.clipElapsed = elapsed
	a.misses = 0
	a.lastDeadline = elapsed
	fr := a.cfg.sprites.ClipFrame(skin, id, elapsed)
	if fr.Done {
		a.releaseNativeCue()
		a.stopClip()
		return
	}
	a.clipPlaying = true
	a.clipID = id
	a.clipSkin = skin
	if fr.Pending {
		return
	}
	a.showFrame(fr)
}
func (a *petAnimState) showFrame(fr petClipFrame) {
	a.clipImage = fr.Image
	a.clipLastFrameIdx = fr.FrameIndex
	a.clipSuppressBlink = fr.SuppressBlink
	a.clipSuppressBreath = fr.SuppressBreath
	if a.clipSuppressBreath {
		a.breathY.Set(0)
	}
	if a.clipSuppressBlink && a.blinking.GetUntracked() {
		a.blinking.Set(false)
	}
	a.clipRevSig.Set(a.clipRevSig.GetUntracked() + 1)
	a.clipActiveSig.Set(true)
}

// step advances clip frames, breathing offset, and natural blink state by one
// tick interval and returns the current timestamp for caller expiry checks.
func (a *petAnimState) step() time.Time {
	now := a.cfg.nowFn()
	lib := a.cfg.sprites
	if a.hidden {
		return now
	}
	busy := a.cfg.dragging != nil && a.cfg.dragging()
	if a.petBusy != busy {
		a.petBusy = busy
		a.dragStarted = now
		a.dragPhase.Set(0)
		a.cfg.hub.presence(nil, nil, &busy, nil)
	}
	if a.cfg.hub != nil && lib != nil && !now.Before(a.nextIdlePoll) {
		a.nextIdlePoll = now.Add(time.Second)
		snap := a.cfg.hub.Snapshot()
		skin := snap.Skin
		if a.cfg.skinOverride != nil && a.cfg.skinOverride.GetUntracked() != "" {
			skin = a.cfg.skinOverride.GetUntracked()
		}
		lib.selectGroups(skin, a.pixels, now, a.clipPlaying || busy || snap.InCall, a.reduced || snap.LowPower)
		a.cfg.hub.petIdle(lib, skin, a.reduced || busy)
	}
	if busy {
		// Breathing and clips pause during drag. Use the existing tick for
		// two small swings, then hold steady without extra invalidations.
		if !a.reduced {
			elapsed := min(1.0, max(0.0, now.Sub(a.dragStarted).Seconds()))
			a.dragPhase.Set(elapsed * 4 * math.Pi)
		}
		if a.clipPlaying {
			a.releaseNativeCue()
		}
		a.stopClip()
		return now
	}
	if lib != nil {
		lib.mu.RLock()
		rev, over := lib.revision, lib.overBudget
		lib.mu.RUnlock()
		if over {
			a.degrade()
			return now
		}
		if rev != a.staticRev.GetUntracked() {
			a.staticRev.Set(rev)
		}
	}
	if a.reduced {
		return now
	}
	if a.clipPlaying && lib != nil {
		if lib.target > 0 {
			a.clipElapsed = max(0, now.Sub(a.started))
		} else {
			a.clipElapsed += a.cfg.tickInterval
		}
		fr := lib.ClipFrame(a.clipSkin, a.clipID, a.clipElapsed)
		if fr.Pending {
			if a.missedDeadline(a.clipElapsed) {
				a.degrade()
			}
		} else if fr.Done {
			finishedID, skin := a.clipID, a.clipSkin
			a.stopClip()
			if a.cfg.hub != nil && finishedID != "" && a.cfg.hub.Snapshot().Clip == finishedID {
				snap := a.cfg.hub.Snapshot()
				if snap.Owner != "web" || !snap.webAuthored {
					lib.mu.RLock()
					spec := lib.packs[skin].clips[finishedID]
					lib.mu.RUnlock()
					a.cfg.hub.finishPetClip(a.lastEpoch, a.lastHubClipSeq, !fr.Missing, petIdleCooldown(finishedID, now.Hour(), spec.CooldownMs))
				}
			}
		} else {
			a.misses = 0
			a.lastDeadline = a.clipElapsed
			if fr.FrameIndex != a.clipLastFrameIdx {
				a.showFrame(fr)
			}
		}
	}

	if a.clipPlaying && a.clipSuppressBreath {
		a.breathY.Set(0)
	} else {
		a.phase += a.cfg.phaseStep
		if a.phase > math.Pi*2 {
			a.phase -= math.Pi * 2
		}
		amp := a.cfg.breathAmp
		if a.cfg.hub != nil && a.cfg.hub.Snapshot().Focus {
			amp = a.cfg.focusBreathAmp
		}
		// A single slow sine bob was the most mechanical-looking part of the
		// float sprite; slightly asymmetric double-frequency breathing reads
		// more naturally while keeping the same peak amplitude budget.
		offset := core.Points((math.Sin(a.phase) + 0.16*math.Sin(2*a.phase)) / 1.16 * amp)
		if a.cfg.hoverLiftFn != nil {
			offset += a.cfg.hoverLiftFn()
		}
		a.breathY.Set(offset)
	}

	if a.clipPlaying && a.clipSuppressBlink {
		if a.blinking.GetUntracked() {
			a.blinking.Set(false)
		}
	} else if a.blinking.GetUntracked() {
		if now.After(a.blinkEndAt) {
			a.blinking.Set(false)
			a.nextBlinkAt = now.Add(time.Duration(2600+rand.IntN(a.cfg.blinkJitterMs)) * time.Millisecond)
		}
	} else if now.After(a.nextBlinkAt) {
		a.blinking.Set(true)
		a.blinkEndAt = now.Add(110 * time.Millisecond)
	}

	return now
}

func (a *petAnimState) missedDeadline(elapsed time.Duration) bool {
	const deadline = 125 * time.Millisecond
	if n := (elapsed - a.lastDeadline) / deadline; n > 0 {
		a.misses += int(n)
		a.lastDeadline += n * deadline
	}
	return a.misses >= 3
}

func (a *petAnimState) releaseNativeCue() {
	if h := a.cfg.hub; h != nil {
		snap := h.Snapshot()
		if !snap.webAuthored || snap.Owner == "pet" {
			h.finishPetClip(a.lastEpoch, a.lastHubClipSeq, false, 0)
		}
	}
}

func (a *petAnimState) degrade() {
	if a.clipPlaying {
		a.releaseNativeCue()
	}
	a.stopClip()
	a.breathY.Set(0)
	a.blinking.Set(false)
	a.cfg.sprites.clearTextures()
}

// Swap all layers together. During a cache miss keep the last complete
// expression of this skin, never an unrelated head or another outfit.
func (a *petAnimState) staticFrame(skin, expr string, lvl float32) petSpriteFrame {
	a.staticRev.Get()
	fr := a.cfg.sprites.ResolveFrame(skin, expr, a.blinking.Get(), lvl)
	if fr.FullOnly && !fr.Body.Empty() {
		a.lastStatic, a.lastSkin = fr, skin
		return fr
	}
	if a.cfg.sprites.target == 0 {
		return fr
	}
	if (fr.Body.Empty() || fr.Head.Empty() || fr.Mouth.Empty()) && expr != "normal" {
		fallback := a.cfg.sprites.ResolveFrame(skin, "normal", false, 0)
		if a.lastSkin != skin || a.lastStatic.Body.Empty() {
			fr = fallback
		}
	}
	if a.lastSkin != skin {
		a.lastStatic = petSpriteFrame{}
		a.lastSkin = skin
	}
	if !fr.Body.Empty() && !fr.Head.Empty() && !fr.Mouth.Empty() && (!fr.Underlay.Empty() || strings.HasSuffix(fr.ExpressionKey, "singing")) {
		a.lastStatic = fr
	}
	return a.lastStatic
}
