// Package opus provides pure-Go mono PCM16 Opus encoding and decoding backed by
// github.com/tphakala/go-opus/opus (CGO_ENABLED=0 across macOS, Windows, iOS,
// Android, and Linux).
package opus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	goopus "github.com/tphakala/go-opus/opus"
)

// Application selects the Opus encoder coding mode (kept for API compatibility).
type Application int

const (
	ApplicationVOIP               Application = 2048
	ApplicationAudio              Application = 2049
	ApplicationRestrictedLowDelay Application = 2051
)

const (
	channels        = 1
	maxPacketBytes  = 4000
	maxFrameMS      = 120
	defaultBitrate  = 32000
	defaultComplex  = 5
)

var (
	ErrClosed     = errors.New("opus: codec is closed")
	ErrEmptyFrame = errors.New("opus: empty frame")
)

func validSampleRate(rate int) bool {
	switch rate {
	case 8000, 12000, 16000, 24000, 48000:
		return true
	default:
		return false
	}
}

func validFrameSize(sampleRate, samples int) bool {
	if samples <= 0 {
		return false
	}
	// Opus allows 2.5, 5, 10, 20, 40, or 60 ms per frame.
	switch samples * 1000 {
	case sampleRate * 5 / 2,
		sampleRate * 5,
		sampleRate * 10,
		sampleRate * 20,
		sampleRate * 40,
		sampleRate * 60:
		return true
	default:
		return false
	}
}

// Decoder decodes raw mono Opus packets into 16-bit signed PCM samples.
type Decoder struct {
	mu         sync.Mutex
	dec        *goopus.Decoder
	sampleRate int
	maxSamples int
}

// NewDecoder creates a mono Opus decoder for sampleRate (8000, 12000, 16000,
// 24000, or 48000 Hz).
func NewDecoder(sampleRate int) (*Decoder, error) {
	if !validSampleRate(sampleRate) {
		return nil, fmt.Errorf("opus: unsupported sample rate %d", sampleRate)
	}
	dec, err := goopus.NewDecoder(sampleRate, channels)
	if err != nil {
		return nil, fmt.Errorf("opus: decoder_create: %w", err)
	}
	return &Decoder{
		dec:        dec,
		sampleRate: sampleRate,
		maxSamples: sampleRate * maxFrameMS / 1000,
	}, nil
}

// SampleRate returns the configured output sample rate in Hz.
func (d *Decoder) SampleRate() int { return d.sampleRate }

// Decode decodes one raw Opus frame into mono int16 PCM samples.
func (d *Decoder) Decode(frame []byte) ([]int16, error) {
	if len(frame) == 0 {
		return nil, ErrEmptyFrame
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec == nil {
		return nil, ErrClosed
	}
	pcm := make([]int16, d.maxSamples)
	n, err := d.dec.Decode(frame, pcm)
	if err != nil {
		return nil, fmt.Errorf("opus: decode: %w", err)
	}
	return pcm[:n], nil
}

// Reset clears decoder state (used on TTS abort / stream discontinuity).
func (d *Decoder) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil {
		d.dec.Reset()
	}
}

// Close releases the decoder.
func (d *Decoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dec = nil
	return nil
}

// Encoder encodes mono 16-bit signed PCM frames into raw Opus packets.
type Encoder struct {
	mu         sync.Mutex
	enc        *goopus.Encoder
	sampleRate int
}

// NewEncoder creates a mono Opus encoder for sampleRate and application.
// A zero application defaults to ApplicationAudio.
func NewEncoder(sampleRate int, application Application) (*Encoder, error) {
	if !validSampleRate(sampleRate) {
		return nil, fmt.Errorf("opus: unsupported sample rate %d", sampleRate)
	}
	_ = application
	enc, err := goopus.NewEncoder(goopus.EncoderConfig{
		SampleRate:     sampleRate,
		Channels:       channels,
		Bitrate:        defaultBitrate,
		ConstrainedVBR: true,
		Complexity:     defaultComplex,
	})
	if err != nil {
		return nil, fmt.Errorf("opus: encoder_create: %w", err)
	}
	return &Encoder{
		enc:        enc,
		sampleRate: sampleRate,
	}, nil
}

// SampleRate returns the configured input sample rate in Hz.
func (e *Encoder) SampleRate() int { return e.sampleRate }

// Encode encodes one mono PCM16 frame (2.5, 5, 10, 20, 40, or 60 ms) into a
// raw Opus packet. For 16 kHz / 60 ms, len(pcm) is 960.
func (e *Encoder) Encode(pcm []int16) ([]byte, error) {
	if !validFrameSize(e.sampleRate, len(pcm)) {
		return nil, fmt.Errorf("opus: invalid frame size %d samples for %d Hz", len(pcm), e.sampleRate)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.enc == nil {
		return nil, ErrClosed
	}
	out := make([]byte, maxPacketBytes)
	n, err := e.enc.Encode(pcm, out)
	if err != nil {
		return nil, fmt.Errorf("opus: encode: %w", err)
	}
	res := make([]byte, n)
	copy(res, out[:n])
	return res, nil
}

// Reset clears encoder state between capture sessions.
func (e *Encoder) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.enc != nil {
		e.enc.Reset()
	}
}

// Close releases the encoder.
func (e *Encoder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.enc = nil
	return nil
}

// Int16ToPCM16LE converts mono int16 samples to little-endian PCM16 bytes.
func Int16ToPCM16LE(samples []int16) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(s))
	}
	return out
}

// PCM16LEToInt16 converts little-endian PCM16 bytes to mono int16 samples.
// A trailing odd byte, if any, is ignored.
func PCM16LEToInt16(pcm []byte) []int16 {
	n := len(pcm) / 2
	out := make([]int16, n)
	for i := range n {
		out[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
	}
	return out
}
