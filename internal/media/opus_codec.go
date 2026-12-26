package media

import (
	"fmt"
	"sync"

	"github.com/ai-poet/amadeus-system-new/core/opus"
)

// OpusPipeline handles mono 16kHz/60ms (960 samples) uplink framing/encoding and
// dynamic 16kHz/24kHz downlink Opus decoding using pure-Go core/opus (CGO_ENABLED=0).
type OpusPipeline struct {
	mu          sync.Mutex
	enc         *opus.Encoder
	dec         *opus.Decoder
	encRate     int
	encFrameLen int
	decRate     int
	pendingPCM  []int16
}

// NewOpusPipeline initializes a 16kHz/60ms uplink encoder and 16kHz downlink decoder.
func NewOpusPipeline() (*OpusPipeline, error) {
	enc, err := opus.NewEncoder(16000, opus.ApplicationAudio)
	if err != nil {
		return nil, err
	}
	dec, err := opus.NewDecoder(16000)
	if err != nil {
		_ = enc.Close()
		return nil, err
	}
	return &OpusPipeline{
		enc:         enc,
		dec:         dec,
		encRate:     16000,
		encFrameLen: 960, // 60ms @ 16kHz
		decRate:     16000,
	}, nil
}

// ConfigureDecoder reconfigures the downlink Opus decoder when server hello
// negotiates 16000 Hz (Omni/default) or 24000 Hz (Xiaozhi TTS).
func (p *OpusPipeline) ConfigureDecoder(sampleRate int) error {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec != nil && p.decRate == sampleRate {
		return nil
	}
	dec, err := opus.NewDecoder(sampleRate)
	if err != nil {
		return fmt.Errorf("media: reconfigure opus decoder (%d Hz): %w", sampleRate, err)
	}
	if p.dec != nil {
		_ = p.dec.Close()
	}
	p.dec = dec
	p.decRate = sampleRate
	return nil
}

// ConfigureEncoder sets uplink sample rate and frame duration (default 16000Hz / 60ms).
func (p *OpusPipeline) ConfigureEncoder(sampleRate, frameDurationMS int) error {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if frameDurationMS <= 0 {
		frameDurationMS = 60
	}
	frameLen := sampleRate * frameDurationMS / 1000
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.enc != nil && p.encRate == sampleRate && p.encFrameLen == frameLen {
		return nil
	}
	enc, err := opus.NewEncoder(sampleRate, opus.ApplicationAudio)
	if err != nil {
		return fmt.Errorf("media: reconfigure opus encoder (%d Hz): %w", sampleRate, err)
	}
	if p.enc != nil {
		_ = p.enc.Close()
	}
	p.enc = enc
	p.encRate = sampleRate
	p.encFrameLen = frameLen
	p.pendingPCM = p.pendingPCM[:0]
	return nil
}

// PushPCM16 accumulates arbitrary-length 16kHz mono PCM chunks and emits zero or
// more encoded raw Opus packets (each frameDurationMS long).
func (p *OpusPipeline) PushPCM16(samples []int16) ([][]byte, error) {
	if len(samples) == 0 {
		return nil, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.enc == nil {
		return nil, opus.ErrClosed
	}
	p.pendingPCM = append(p.pendingPCM, samples...)
	var packets [][]byte
	for len(p.pendingPCM) >= p.encFrameLen {
		frame := p.pendingPCM[:p.encFrameLen]
		pkt, err := p.enc.Encode(frame)
		if err != nil {
			return packets, err
		}
		packets = append(packets, pkt)
		remaining := copy(p.pendingPCM, p.pendingPCM[p.encFrameLen:])
		p.pendingPCM = p.pendingPCM[:remaining]
	}
	return packets, nil
}

// FlushSilence zero-pads any residual pending samples and emits one trailing silence frame.
func (p *OpusPipeline) FlushSilence() ([][]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.enc == nil {
		return nil, nil
	}
	var packets [][]byte
	if len(p.pendingPCM) > 0 {
		padded := make([]int16, p.encFrameLen)
		copy(padded, p.pendingPCM)
		p.pendingPCM = p.pendingPCM[:0]
		if pkt, err := p.enc.Encode(padded); err == nil {
			packets = append(packets, pkt)
		}
	}
	if pkt, err := p.enc.Encode(make([]int16, p.encFrameLen)); err == nil {
		packets = append(packets, pkt)
	}
	return packets, nil
}

// DecodePacket decodes one raw downlink Opus frame into mono int16 PCM at decRate.
func (p *OpusPipeline) DecodePacket(packet []byte) ([]int16, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil {
		return nil, 0, opus.ErrClosed
	}
	pcm, err := p.dec.Decode(packet)
	return pcm, p.decRate, err
}

// ResetDecoder resets decoder state on TTS abort.
func (p *OpusPipeline) ResetDecoder() {
	p.mu.Lock()
	if p.dec != nil {
		p.dec.Reset()
	}
	p.mu.Unlock()
}

// ResetEncoder clears pending capture samples and resets encoder state.
func (p *OpusPipeline) ResetEncoder() {
	p.mu.Lock()
	p.pendingPCM = p.pendingPCM[:0]
	if p.enc != nil {
		p.enc.Reset()
	}
	p.mu.Unlock()
}

// Close frees encoder and decoder.
func (p *OpusPipeline) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.enc != nil {
		_ = p.enc.Close()
		p.enc = nil
	}
	if p.dec != nil {
		_ = p.dec.Close()
		p.dec = nil
	}
	p.pendingPCM = nil
}
