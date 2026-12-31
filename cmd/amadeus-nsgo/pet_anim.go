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
}

// petAnimState holds engine-goroutine-only reactive signals and clip playback
// state shared between desktop pet and mobile overlay views.
type petAnimState struct {
	cfg petAnimConfig

	breathY       *core.Signal[core.Points]
	blinking      *core.Signal[bool]
	clipActiveSig *core.Signal[bool]
	clipRevSig    *core.Signal[uint64]

	clipPlaying        bool
	clipID             string
	clipSkin           string
	clipImage          core.ImageSource
	clipElapsed        time.Duration
	clipLastFrameIdx   int
	clipSuppressBlink  bool
	clipSuppressBreath bool
	lastHubClipSeq     uint64
	clipEffectInited   bool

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
		breathY:          core.NewSignal[core.Points](scope, 0),
		blinking:         core.NewSignal(scope, false),
		clipActiveSig:    core.NewSignal(scope, false),
		clipRevSig:       core.NewSignal(scope, uint64(0)),
		clipLastFrameIdx: -1,
		nextBlinkAt:      cfg.nowFn().Add(time.Duration(2600+rand.IntN(cfg.blinkJitterMs)) * time.Millisecond),
	}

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
			if a.clipEffectInited && snap.ClipSeq == a.lastHubClipSeq {
				if a.clipPlaying && skin != a.clipSkin {
					a.stopClip()
				}
				return
			}
			a.clipEffectInited = true
			a.lastHubClipSeq = snap.ClipSeq
			nextClip := strings.TrimSpace(snap.Clip)
			if nextClip == "" {
				a.stopClip()
				return
			}
			// Avoid restarting from frame 0 when the main window echoes stage.syncState
			// right after TriggerGesture("pet"/"poke") already started the same clip locally.
			if a.clipPlaying && a.clipID == nextClip && a.clipSkin == skin && a.clipElapsed < 500*time.Millisecond {
				return
			}
			a.startClip(skin, nextClip)
		})
	}
	return a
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

func (a *petAnimState) startClip(skin, id string) {
	id = strings.TrimSpace(id)
	if id == "" || a.cfg.sprites == nil {
		a.stopClip()
		return
	}
	fr := a.cfg.sprites.ClipFrame(skin, id, 0)
	if fr.Done || fr.Image.Empty() {
		a.stopClip()
		return
	}
	a.clipPlaying = true
	a.clipID = id
	a.clipSkin = skin
	a.clipImage = fr.Image
	a.clipElapsed = 0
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
	if a.clipPlaying && a.cfg.sprites != nil {
		a.clipElapsed += a.cfg.tickInterval
		fr := a.cfg.sprites.ClipFrame(a.clipSkin, a.clipID, a.clipElapsed)
		if fr.Done || fr.Image.Empty() {
			finishedID := a.clipID
			a.stopClip()
			if a.cfg.hub != nil && finishedID != "" && a.cfg.hub.Snapshot().Clip == finishedID {
				a.cfg.hub.ClearClip()
			}
		} else if fr.FrameIndex != a.clipLastFrameIdx {
			a.clipLastFrameIdx = fr.FrameIndex
			a.clipImage = fr.Image
			a.clipRevSig.Set(a.clipRevSig.GetUntracked() + 1)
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
		offset := core.Points((math.Sin(a.phase)+0.16*math.Sin(2*a.phase)) / 1.16 * amp)
		if a.cfg.hoverLiftFn != nil {
			offset += a.cfg.hoverLiftFn()
		}
		a.breathY.Set(offset)
	}

	now := a.cfg.nowFn()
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
