package media

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// Exact constants mirrored from amadeus-system/src/app/services/audio/AudioPlayer.ts.
	PlaybackEndDebounce = 150 * time.Millisecond
	LevelPollInterval   = 50 * time.Millisecond
	LevelSmoothing      = 0.4
	LevelRMSGain        = 6.0
)

// PCMRingBuffer is a lock-light float32 ring buffer shared between decoded audio
// producers and real-time audio render callbacks (audio/voice or audio.Output).
// It supports zero-click abort via PlaybackVersion, linear sample-rate conversion
// when server audio_params (16k or 24k) differ from the OS device rate (e.g. 48k),
// and exact AudioPlayer.ts RMS envelope smoothing for lip sync.
type PCMRingBuffer struct {
	mu           sync.Mutex
	buf          []float32
	head         int
	tail         int
	size         int
	inRate       int
	outRate      int
	volume       float32
	version      uint64
	lastPushAt   time.Time
	active       bool
	smoothedLvl  float64
	onLevel      func(float64)
	onEnd        func()
	endTimer     *time.Timer
	levelTicker  *time.Ticker
	stopLevelCh  chan struct{}
	closed       atomic.Bool
}

// NewPCMRingBuffer creates a ring buffer sized for ~8 seconds of mono audio at outRate.
func NewPCMRingBuffer(inRate, outRate int, onLevel func(float64), onEnd func()) *PCMRingBuffer {
	if inRate <= 0 {
		inRate = 16000
	}
	if outRate <= 0 {
		outRate = inRate
	}
	capSamples := outRate * 8
	if capSamples < 65536 {
		capSamples = 65536
	}
	return &PCMRingBuffer{
		buf:     make([]float32, capSamples),
		inRate:  inRate,
		outRate: outRate,
		volume:  1.0,
		version: 1,
		onLevel: onLevel,
		onEnd:   onEnd,
	}
}

// Configure updates the expected input sample rate (16000 or 24000) and/or device output rate.
func (r *PCMRingBuffer) Configure(inRate, outRate int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if inRate > 0 {
		r.inRate = inRate
	}
	if outRate > 0 {
		r.outRate = outRate
	}
}

// SetVolume clamps playback gain into [0, 1].
func (r *PCMRingBuffer) SetVolume(v float64) {
	if v < 0 {
		v = 0
	} else if v > 1 {
		v = 1
	}
	r.mu.Lock()
	r.volume = float32(v)
	r.mu.Unlock()
}

// Volume returns the current playback gain in [0, 1].
func (r *PCMRingBuffer) Volume() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return float64(r.volume)
}

// Version returns the current playback generation (incremented on Abort/Stop).
func (r *PCMRingBuffer) Version() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.version
}

// RemainingMS estimates buffered audio duration remaining in milliseconds.
func (r *PCMRingBuffer) RemainingMS() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.size <= 0 || r.outRate <= 0 {
		return 0
	}
	return (r.size * 1000) / r.outRate
}

// PushInt16 pushes mono int16 PCM samples at inRate (resampling to outRate if needed).
// If version != 0 and does not match the current playback generation, the frame is dropped.
func (r *PCMRingBuffer) PushInt16(samples []int16, expectedVersion uint64) {
	if len(samples) == 0 || r.closed.Load() {
		return
	}
	r.mu.Lock()
	if expectedVersion != 0 && expectedVersion != r.version {
		r.mu.Unlock()
		return
	}
	f32 := make([]float32, len(samples))
	for i, s := range samples {
		f32[i] = float32(s) / 32768.0
	}
	if r.inRate != r.outRate && r.inRate > 0 && r.outRate > 0 {
		f32 = resampleLinear(f32, r.inRate, r.outRate)
	}
	r.writeLocked(f32)
	r.lastPushAt = time.Now()
	if r.endTimer != nil {
		r.endTimer.Stop()
		r.endTimer = nil
	}
	if !r.active {
		r.active = true
		r.startLevelPollingLocked()
	}
	r.mu.Unlock()
}

func (r *PCMRingBuffer) writeLocked(samples []float32) {
	capacity := len(r.buf)
	for _, s := range samples {
		if r.size == capacity {
			// Overwrite oldest sample on extreme buffer overrun rather than blocking audio pipeline.
			r.head = (r.head + 1) % capacity
			r.size--
		}
		r.buf[r.tail] = s
		r.tail = (r.tail + 1) % capacity
		r.size++
	}
}

// Render fills dst with interleaved float32 samples for the audio render thread
// (channels = 1 for mono or 2 for stereo). Never blocks.
func (r *PCMRingBuffer) Render(dst []float32, channels int) int {
	if len(dst) == 0 {
		return 0
	}
	if channels <= 0 {
		channels = 1
	}
	frames := len(dst) / channels

	r.mu.Lock()
	vol := r.volume
	capacity := len(r.buf)
	var sumSq float64
	played := 0
	for i := range frames {
		var sample float32
		if r.size > 0 {
			sample = r.buf[r.head] * vol
			r.head = (r.head + 1) % capacity
			r.size--
			played++
		}
		sumSq += float64(sample) * float64(sample)
		for ch := range channels {
			dst[i*channels+ch] = sample
		}
	}
	drained := r.active && r.size == 0
	if played > 0 {
		raw := math.Min(1.0, math.Sqrt(sumSq/float64(played))*LevelRMSGain)
		r.smoothedLvl += LevelSmoothing * (raw - r.smoothedLvl)
	} else if r.active {
		r.smoothedLvl += LevelSmoothing * (0 - r.smoothedLvl)
	}
	if drained && r.endTimer == nil {
		r.scheduleEndLocked()
	}
	r.mu.Unlock()
	return frames
}

// Stop immediately clears buffered playback, increments version to drop in-flight frames,
// resets smoothed level to 0, and stops level polling.
func (r *PCMRingBuffer) Stop() {
	r.mu.Lock()
	r.version++
	r.head = 0
	r.tail = 0
	r.size = 0
	r.active = false
	r.smoothedLvl = 0
	if r.endTimer != nil {
		r.endTimer.Stop()
		r.endTimer = nil
	}
	r.stopLevelPollingLocked()
	onLevel := r.onLevel
	r.mu.Unlock()

	if onLevel != nil {
		onLevel(0)
	}
}

// Close permanently stops the ring buffer and releases timers/goroutines.
func (r *PCMRingBuffer) Close() {
	r.closed.Store(true)
	r.Stop()
}

func (r *PCMRingBuffer) scheduleEndLocked() {
	r.endTimer = time.AfterFunc(PlaybackEndDebounce, func() {
		r.mu.Lock()
		r.endTimer = nil
		if r.size > 0 || !r.active {
			r.mu.Unlock()
			return
		}
		r.active = false
		r.smoothedLvl = 0
		r.stopLevelPollingLocked()
		onLevel := r.onLevel
		onEnd := r.onEnd
		r.mu.Unlock()

		if onLevel != nil {
			onLevel(0)
		}
		if onEnd != nil {
			onEnd()
		}
	})
}

func (r *PCMRingBuffer) startLevelPollingLocked() {
	if r.onLevel == nil || r.stopLevelCh != nil {
		return
	}
	stopCh := make(chan struct{})
	r.stopLevelCh = stopCh
	r.levelTicker = time.NewTicker(LevelPollInterval)
	ticker := r.levelTicker
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				r.mu.Lock()
				active := r.active
				lvl := r.smoothedLvl
				cb := r.onLevel
				r.mu.Unlock()
				if active && cb != nil {
					cb(lvl)
				}
			}
		}
	}()
}

func (r *PCMRingBuffer) stopLevelPollingLocked() {
	if r.stopLevelCh != nil {
		close(r.stopLevelCh)
		r.stopLevelCh = nil
		r.levelTicker = nil
	}
}

// ComputeRMSLevel applies the exact AudioPlayer.ts RMS -> gain -> exponential smoothing step.
func ComputeRMSLevel(samples []int16, prev float64) float64 {
	if len(samples) == 0 {
		return prev + LevelSmoothing*(0-prev)
	}
	var sum float64
	for _, s := range samples {
		v := float64(s) / 32768.0
		sum += v * v
	}
	raw := math.Min(1.0, math.Sqrt(sum/float64(len(samples)))*LevelRMSGain)
	return prev + LevelSmoothing*(raw-prev)
}

func resampleLinear(in []float32, inRate, outRate int) []float32 {
	if len(in) == 0 || inRate == outRate || inRate <= 0 || outRate <= 0 {
		return in
	}
	ratio := float64(inRate) / float64(outRate)
	outLen := int(math.Round(float64(len(in)) * float64(outRate) / float64(inRate)))
	if outLen <= 0 {
		return nil
	}
	out := make([]float32, outLen)
	lastIdx := len(in) - 1
	for i := range outLen {
		pos := float64(i) * ratio
		idx := int(pos)
		if idx >= lastIdx {
			out[i] = in[lastIdx]
			continue
		}
		frac := float32(pos - float64(idx))
		out[i] = in[idx]*(1-frac) + in[idx+1]*frac
	}
	return out
}

// Float32ToInt16Resampled converts float32 [-1, 1] capture audio (interleaved) to
// mono 16kHz int16 samples for uplink Opus encoding or LocalDirectTransport.
func Float32ToInt16Resampled(samples []float32, channels, inRate, targetRate int) []int16 {
	if len(samples) == 0 {
		return nil
	}
	if channels <= 0 {
		channels = 1
	}
	frames := len(samples) / channels
	mono := make([]float32, frames)
	if channels == 1 {
		copy(mono, samples)
	} else {
		inv := float32(1.0 / float64(channels))
		for i := range frames {
			var sum float32
			for ch := range channels {
				sum += samples[i*channels+ch]
			}
			mono[i] = sum * inv
		}
	}
	if inRate > 0 && targetRate > 0 && inRate != targetRate {
		mono = resampleLinear(mono, inRate, targetRate)
	}
	out := make([]int16, len(mono))
	for i, s := range mono {
		if s > 1 {
			s = 1
		} else if s < -1 {
			s = -1
		}
		if s < 0 {
			out[i] = int16(s * 32768.0)
		} else {
			out[i] = int16(s * 32767.0)
		}
	}
	return out
}
