package media

import (
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/audio"
	"github.com/nsgo-dev/nsgo/core"
)

// Ringtone represents one of the 7 Steins;Gate alarm ringtones (mirrored from sfx.ts).
type Ringtone struct {
	ID    string
	Label string
	File  string
}

var Ringtones = []Ringtone{
	{ID: "gate-of-steiner", Label: "Gate of Steiner", File: "ringtone-gate-of-steiner.m4a"},
	{ID: "village", Label: "Village", File: "ringtone-village.m4a"},
	{ID: "beginning-of-fight", Label: "Beginning of Fight", File: "ringtone-beginning-of-fight.m4a"},
	{ID: "easygoingness", Label: "Easygoingness", File: "ringtone-easygoingness.m4a"},
	{ID: "reunion", Label: "Reunion", File: "ringtone-reunion.m4a"},
	{ID: "precaution", Label: "Precaution", File: "ringtone-precaution.m4a"},
	{ID: "over-the-sky", Label: "Over the Sky", File: "ringtone-over-the-sky.m4a"},
}

// RingtoneByID returns the matching ringtone or the default Gate of Steiner.
func RingtoneByID(id string) Ringtone {
	for _, r := range Ringtones {
		if r.ID == id {
			return r
		}
	}
	return Ringtones[0]
}

// NormalizeAudioAsset maps legacy ".ogg" asset filenames to transcoded ".m4a"
// files under resources/audio/ so all 4 platforms (including macOS/iOS AVFoundation)
// play them natively.
func NormalizeAudioAsset(file string) string {
	name := strings.TrimSpace(file)
	if name == "" {
		return ""
	}
	name = strings.TrimPrefix(name, "asset:audio/")
	name = strings.TrimPrefix(name, "/")
	if strings.HasSuffix(strings.ToLower(name), ".ogg") {
		name = name[:len(name)-4] + ".m4a"
	}
	return "asset:audio/" + name
}

// SfxPlayer plays single-channel UI sound effects, dial tones, S;G ringtones,
// guest greetings, and nullpo easter-egg voice clips.
type SfxPlayer struct {
	mu       sync.Mutex
	cx       *core.Scope
	current  *audio.Sound
	playback *audio.Playback
	seq      uint64
}

func NewSfxPlayer(cx *core.Scope) *SfxPlayer {
	return &SfxPlayer{cx: cx}
}

// PlayOptions controls SFX playback.
type PlayOptions struct {
	Loop    bool
	Volume  float32
	OnEnded func()
}

// Play plays a bundled audio asset (replacing any currently playing SFX).
func (p *SfxPlayer) Play(file string, opts PlayOptions) {
	uri := NormalizeAudioAsset(file)
	if uri == "" {
		if opts.OnEnded != nil {
			opts.OnEnded()
		}
		return
	}
	p.Stop()

	p.mu.Lock()
	cx := p.cx
	p.seq++
	mySeq := p.seq
	p.mu.Unlock()

	if cx == nil || cx.Disposed() {
		if opts.OnEnded != nil {
			opts.OnEnded()
		}
		return
	}

	vol := opts.Volume
	if vol <= 0 {
		vol = 1
	}

	cx.Post(func() {
		audio.LoadSound(cx, audio.Source{URI: uri}, func(snd *audio.Sound, err error) {
			if err != nil || snd == nil {
				if opts.OnEnded != nil {
					opts.OnEnded()
				}
				return
			}
			p.mu.Lock()
			if mySeq != p.seq {
				p.mu.Unlock()
				snd.Close()
				return
			}
			pb := snd.Play(audio.Voice{
				Volume: vol,
				Loop:   opts.Loop,
			})
			p.current = snd
			p.playback = pb
			p.mu.Unlock()

			if !opts.Loop && opts.OnEnded != nil && pb != nil {
				cx.Effect(func() {
					if pb.Ended() {
						opts.OnEnded()
					}
				})
			}
		})
	})
}

// PlayCallTone plays the looping incoming/outgoing dial tone.
func (p *SfxPlayer) PlayCallTone() {
	p.Play("call-tone.m4a", PlayOptions{Loop: true, Volume: 1})
}

// PlayAlarmRingtone plays the selected Steins;Gate ringtone in a loop.
func (p *SfxPlayer) PlayAlarmRingtone(ringtoneID string) {
	p.Play(RingtoneByID(ringtoneID).File, PlayOptions{Loop: true, Volume: 1})
}

// Stop stops any currently playing SFX and releases its sound resource.
func (p *SfxPlayer) Stop() {
	p.mu.Lock()
	p.seq++
	pb := p.playback
	snd := p.current
	p.playback = nil
	p.current = nil
	cx := p.cx
	p.mu.Unlock()

	if cx != nil && !cx.Disposed() && (pb != nil || snd != nil) {
		cx.Post(func() {
			if pb != nil {
				pb.Stop()
			}
			if snd != nil {
				snd.Close()
			}
		})
	}
}
