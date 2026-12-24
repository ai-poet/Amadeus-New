// Package opus provides minimal cgo bindings to system libopus for mono PCM16
// encoding and decoding (used by the local WebSocket bridge for 16 kHz / 60 ms
// Opus frames).
package opus

/*
#cgo pkg-config: opus
#include <opus.h>
*/
import "C"

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

// Application selects the Opus encoder coding mode.
type Application int

const (
	ApplicationVOIP               Application = C.OPUS_APPLICATION_VOIP
	ApplicationAudio              Application = C.OPUS_APPLICATION_AUDIO
	ApplicationRestrictedLowDelay Application = C.OPUS_APPLICATION_RESTRICTED_LOWDELAY
)

const (
	channels       = 1
	maxPacketBytes = 4000
	maxFrameMS     = 120
)

var (
	ErrClosed     = errors.New("opus: codec is closed")
	ErrEmptyFrame = errors.New("opus: empty frame")
)

func opusError(op string, code C.int) error {
	msg := C.GoString(C.opus_strerror(code))
	return fmt.Errorf("opus: %s: %s (%d)", op, msg, int(code))
}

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
	// Opus allows 2.5, 5, 10, 20, 40, or 60 ms per frame (sampleRate * 2.5ms = sampleRate/400).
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
	dec        *C.OpusDecoder
	sampleRate int
	maxSamples int
}

// NewDecoder creates a mono Opus decoder for sampleRate (8000, 12000, 16000,
// 24000, or 48000 Hz).
func NewDecoder(sampleRate int) (*Decoder, error) {
	if !validSampleRate(sampleRate) {
		return nil, fmt.Errorf("opus: unsupported sample rate %d", sampleRate)
	}
	var errCode C.int
	dec := C.opus_decoder_create(C.opus_int32(sampleRate), channels, &errCode)
	if errCode != C.OPUS_OK || dec == nil {
		return nil, opusError("decoder_create", errCode)
	}
	d := &Decoder{
		dec:        dec,
		sampleRate: sampleRate,
		maxSamples: sampleRate * maxFrameMS / 1000,
	}
	runtime.SetFinalizer(d, (*Decoder).Close)
	return d, nil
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
	n := C.opus_decode(
		d.dec,
		(*C.uchar)(unsafe.Pointer(&frame[0])),
		C.opus_int32(len(frame)),
		(*C.opus_int16)(unsafe.Pointer(&pcm[0])),
		C.int(len(pcm)),
		0,
	)
	if n < 0 {
		return nil, opusError("decode", n)
	}
	return pcm[:int(n)], nil
}

// Close frees the underlying libopus decoder.
func (d *Decoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil {
		C.opus_decoder_destroy(d.dec)
		d.dec = nil
		runtime.SetFinalizer(d, nil)
	}
	return nil
}

// Encoder encodes mono 16-bit signed PCM frames into raw Opus packets.
type Encoder struct {
	mu         sync.Mutex
	enc        *C.OpusEncoder
	sampleRate int
}

// NewEncoder creates a mono Opus encoder for sampleRate and application.
// A zero application defaults to ApplicationVOIP.
func NewEncoder(sampleRate int, application Application) (*Encoder, error) {
	if !validSampleRate(sampleRate) {
		return nil, fmt.Errorf("opus: unsupported sample rate %d", sampleRate)
	}
	if application == 0 {
		application = ApplicationVOIP
	}
	var errCode C.int
	enc := C.opus_encoder_create(C.opus_int32(sampleRate), channels, C.int(application), &errCode)
	if errCode != C.OPUS_OK || enc == nil {
		return nil, opusError("encoder_create", errCode)
	}
	e := &Encoder{
		enc:        enc,
		sampleRate: sampleRate,
	}
	runtime.SetFinalizer(e, (*Encoder).Close)
	return e, nil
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
	n := C.opus_encode(
		e.enc,
		(*C.opus_int16)(unsafe.Pointer(&pcm[0])),
		C.int(len(pcm)),
		(*C.uchar)(unsafe.Pointer(&out[0])),
		C.opus_int32(len(out)),
	)
	if n < 0 {
		return nil, opusError("encode", n)
	}
	res := make([]byte, int(n))
	copy(res, out[:int(n)])
	return res, nil
}

// Close frees the underlying libopus encoder.
func (e *Encoder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.enc != nil {
		C.opus_encoder_destroy(e.enc)
		e.enc = nil
		runtime.SetFinalizer(e, nil)
	}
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
