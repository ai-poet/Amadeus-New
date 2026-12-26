package media

import (
	"errors"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/audio"
	"github.com/nsgo-dev/nsgo/audio/voice"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/microphone"
)

// DuplexCallbacks receives captured 16kHz mono PCM16 frames, playback RMS levels,
// playback completion events, and audio interruption notices.
type DuplexCallbacks struct {
	OnCapturePCM16 func(samples []int16)
	OnLevel        func(level float64)
	OnPlaybackEnd  func()
	OnInterrupt    func(err error)
}

// DuplexAudio manages real-time voice playback and capture across macOS, Windows,
// iOS, and Android.
//
// In voice call / realtime mode, it prefers NSGo's synchronized audio/voice
// graph (OS 3A AEC/NS/AGC + mobile route switching). When voice is unsupported
// or only playback is needed, it uses audio.NewOutput + microphone.Capture.
type DuplexAudio struct {
	mu       sync.Mutex
	cx       *core.Scope
	cb       DuplexCallbacks
	ring     *PCMRingBuffer
	inRate   int
	outRate  int
	channels int

	voiceSess  *voice.Session
	output     *audio.Output
	micStream  *microphone.Stream
	capturing  bool
	muted      bool
	has3A      bool
	route      audio.OutputRoute
	closed     bool
}

// NewDuplexAudio creates a DuplexAudio bound to an NSGo scope (cx may be nil in headless unit tests).
func NewDuplexAudio(cx *core.Scope, cb DuplexCallbacks) *DuplexAudio {
	d := &DuplexAudio{
		cx:       cx,
		cb:       cb,
		inRate:   16000,
		outRate:  16000,
		channels: 1,
		route:    audio.OutputRouteDefault,
	}
	d.ring = NewPCMRingBuffer(16000, 16000, cb.OnLevel, cb.OnPlaybackEnd)
	return d
}

// ConfigurePlayback updates the decoded downlink PCM sample rate (16000 or 24000 Hz).
func (d *DuplexAudio) ConfigurePlayback(sampleRate int) {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	d.mu.Lock()
	d.inRate = sampleRate
	outRate := d.outRate
	d.mu.Unlock()
	d.ring.Configure(sampleRate, outRate)
}

// EnsurePlaybackOutput opens a standalone pull-PCM audio.Output when no full-duplex
// voice.Session is active (for StageView text/voice replies without full-duplex call).
func (d *DuplexAudio) EnsurePlaybackOutput() error {
	d.mu.Lock()
	if d.closed || d.voiceSess != nil || d.output != nil || d.cx == nil {
		d.mu.Unlock()
		return nil
	}
	cx := d.cx
	rate := d.inRate
	if rate <= 0 {
		rate = 16000
	}
	d.mu.Unlock()

	out, err := audio.NewOutput(cx, audio.OutputConfig{
		SampleRate: rate,
		Channels:   1,
		Session:    core.AudioSessionPlayback,
		Render: func(buf []float32) int {
			return d.ring.Render(buf, 1)
		},
		OnInterrupt: func(err error) {
			if d.cb.OnInterrupt != nil {
				d.cb.OnInterrupt(err)
			}
		},
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	if d.closed || d.voiceSess != nil {
		d.mu.Unlock()
		out.Close()
		return nil
	}
	d.output = out
	d.outRate = rate
	d.channels = 1
	d.ring.Configure(d.inRate, rate)
	d.mu.Unlock()
	return out.Start()
}

// StartCapture starts microphone capture (preferring OS 3A audio/voice full-duplex).
func (d *DuplexAudio) StartCapture(fullDuplex bool) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return errors.New("media: duplex audio closed")
	}
	if d.capturing {
		if d.voiceSess != nil {
			d.voiceSess.SetMuted(false)
			d.muted = false
		}
		d.mu.Unlock()
		return nil
	}
	cx := d.cx
	route := d.route
	d.mu.Unlock()

	if cx != nil && fullDuplex && voice.Supported(cx) {
		if err := d.openVoiceSession(cx, route); err == nil {
			return nil
		}
	}

	// Fallback: standalone playback output + microphone.Capture at 16kHz mono.
	_ = d.EnsurePlaybackOutput()
	stream, err := microphone.Capture(16000, func(samples []int16) {
		d.mu.Lock()
		muted := d.muted
		cb := d.cb.OnCapturePCM16
		d.mu.Unlock()
		if muted || cb == nil || len(samples) == 0 {
			return
		}
		cp := make([]int16, len(samples))
		copy(cp, samples)
		cb(cp)
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.micStream = stream
	d.capturing = true
	d.muted = false
	d.has3A = false
	d.mu.Unlock()
	return nil
}

func (d *DuplexAudio) openVoiceSession(cx *core.Scope, route audio.OutputRoute) error {
	// Close standalone output before opening full-duplex voice graph.
	d.mu.Lock()
	if d.output != nil {
		d.output.Close()
		d.output = nil
	}
	d.mu.Unlock()

	var sess *voice.Session
	var err error
	sess, err = voice.Open(cx, voice.Config{
		SampleRate:    16000,
		Channels:      1,
		FrameDuration: 20 * time.Millisecond,
		Route:         route,
		OnCapture: func(samples []float32) {
			d.mu.Lock()
			muted := d.muted
			cb := d.cb.OnCapturePCM16
			fmtRate := d.outRate
			fmtCh := d.channels
			d.mu.Unlock()
			if muted || cb == nil || len(samples) == 0 {
				return
			}
			pcm := Float32ToInt16Resampled(samples, fmtCh, fmtRate, 16000)
			if len(pcm) > 0 {
				cb(pcm)
			}
		},
		OnRender: func(buf []float32) int {
			d.mu.Lock()
			ch := d.channels
			d.mu.Unlock()
			return d.ring.Render(buf, ch)
		},
		OnInterrupt: func(e error) {
			if d.cb.OnInterrupt != nil {
				d.cb.OnInterrupt(e)
			}
		},
	})
	if err != nil {
		return err
	}
	f := sess.Format()
	outRate := f.SampleRate
	if outRate <= 0 {
		outRate = 16000
	}
	ch := f.Channels
	if ch <= 0 {
		ch = 1
	}
	d.mu.Lock()
	d.voiceSess = sess
	d.outRate = outRate
	d.channels = ch
	d.has3A = f.Processing.Any()
	d.capturing = true
	d.muted = false
	d.ring.Configure(d.inRate, outRate)
	d.mu.Unlock()

	if err := sess.Start(); err != nil {
		sess.Close()
		d.mu.Lock()
		d.voiceSess = nil
		d.capturing = false
		d.mu.Unlock()
		return err
	}
	return nil
}

// StopCapture stops microphone capture while keeping playback clean.
func (d *DuplexAudio) StopCapture() {
	d.mu.Lock()
	mic := d.micStream
	d.micStream = nil
	vs := d.voiceSess
	d.voiceSess = nil
	d.capturing = false
	d.muted = false
	d.mu.Unlock()

	if mic != nil {
		mic.Stop()
	}
	if vs != nil {
		vs.Close()
	}
}

// SetMuted mutes/unmutes microphone uplink without breaking OS 3A AEC convergence.
func (d *DuplexAudio) SetMuted(muted bool) {
	d.mu.Lock()
	d.muted = muted
	vs := d.voiceSess
	d.mu.Unlock()
	if vs != nil {
		vs.SetMuted(muted)
	}
}

func (d *DuplexAudio) Muted() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.muted
}

func (d *DuplexAudio) Capturing() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.capturing
}

func (d *DuplexAudio) HasOS3A() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.has3A
}

// SetOutputRoute switches mobile audio output route (speaker / earpiece / bluetooth / default).
func (d *DuplexAudio) SetOutputRoute(route audio.OutputRoute) error {
	d.mu.Lock()
	d.route = route
	vs := d.voiceSess
	cx := d.cx
	d.mu.Unlock()
	if vs != nil {
		return vs.SetOutputRoute(route)
	}
	if cx != nil {
		return audio.SetOutputRoute(cx, route)
	}
	return nil
}

// PushPlaybackPCM16 feeds decoded mono PCM16 audio into the playback ring buffer.
func (d *DuplexAudio) PushPlaybackPCM16(samples []int16, version uint64) {
	_ = d.EnsurePlaybackOutput()
	d.ring.PushInt16(samples, version)
}

func (d *DuplexAudio) PlaybackVersion() uint64 {
	return d.ring.Version()
}

func (d *DuplexAudio) PlaybackRemainingMS() int {
	return d.ring.RemainingMS()
}

func (d *DuplexAudio) StopPlayback() {
	d.ring.Stop()
}

func (d *DuplexAudio) SetVolume(v float64) {
	d.ring.SetVolume(v)
}

func (d *DuplexAudio) Volume() float64 {
	return d.ring.Volume()
}

// Close releases all audio resources.
func (d *DuplexAudio) Close() {
	d.mu.Lock()
	d.closed = true
	mic := d.micStream
	d.micStream = nil
	vs := d.voiceSess
	d.voiceSess = nil
	out := d.output
	d.output = nil
	d.capturing = false
	d.mu.Unlock()

	d.ring.Close()
	if mic != nil {
		mic.Stop()
	}
	if vs != nil {
		vs.Close()
	}
	if out != nil {
		out.Close()
	}
}
