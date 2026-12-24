package appserver

import (
	"math"

	"github.com/ai-poet/amadeus-system-new/core/opus"
)

const (
	opusSampleRate = 16000
	opusFrameMS    = 60
	opusFrameSize  = opusSampleRate * opusFrameMS / 1000 // 960 samples
)

// opusDownlink resamples arbitrary mono PCM16 input chunks to 16 kHz and
// emits fixed 60 ms (960-sample) raw Opus frames.
// Callers must serialize access.
type opusDownlink struct {
	enc *opus.Encoder

	inRate  int
	hasOdd  bool
	oddByte byte

	inBuf  []int16
	pos    float64
	outBuf []int16
}

func newOpusDownlink() (*opusDownlink, error) {
	enc, err := opus.NewEncoder(opusSampleRate, opus.ApplicationVOIP)
	if err != nil {
		return nil, err
	}
	return &opusDownlink{enc: enc}, nil
}

func (d *opusDownlink) Reset() {
	d.hasOdd = false
	d.oddByte = 0
	d.inBuf = d.inBuf[:0]
	d.pos = 0
	d.outBuf = d.outBuf[:0]
}

func (d *opusDownlink) Close() error {
	if d.enc != nil {
		return d.enc.Close()
	}
	return nil
}

// WritePCM ingests little-endian mono PCM16 at sampleRate Hz, resamples to
// 16 kHz, and invokes emit for each complete 60 ms Opus frame.
func (d *opusDownlink) WritePCM(pcm []byte, sampleRate int, emit func([]byte) error) error {
	if len(pcm) == 0 {
		return nil
	}
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	if d.inRate != 0 && d.inRate != sampleRate {
		d.inBuf = d.inBuf[:0]
		d.pos = 0
		d.hasOdd = false
	}
	d.inRate = sampleRate

	samples := d.decodeLE(pcm)
	if len(samples) == 0 {
		return nil
	}

	if sampleRate == opusSampleRate {
		d.outBuf = append(d.outBuf, samples...)
	} else {
		d.resampleTo16k(samples, sampleRate)
	}

	return d.drainFrames(emit)
}

// Flush emits any remaining buffered audio (< 60 ms) zero-padded to a full
// 60 ms Opus frame, then resets stream state for the next utterance.
func (d *opusDownlink) Flush(emit func([]byte) error) error {
	if len(d.inBuf) > 0 && int(d.pos) < len(d.inBuf) {
		d.outBuf = append(d.outBuf, d.inBuf[int(d.pos)])
	}
	d.inBuf = d.inBuf[:0]
	d.pos = 0
	d.hasOdd = false

	if err := d.drainFrames(emit); err != nil {
		d.outBuf = d.outBuf[:0]
		return err
	}
	if len(d.outBuf) > 0 {
		padded := make([]int16, opusFrameSize)
		copy(padded, d.outBuf)
		d.outBuf = d.outBuf[:0]
		pkt, err := d.enc.Encode(padded)
		if err != nil {
			return err
		}
		return emit(pkt)
	}
	return nil
}

func (d *opusDownlink) decodeLE(pcm []byte) []int16 {
	var data []byte
	if d.hasOdd {
		data = make([]byte, 1+len(pcm))
		data[0] = d.oddByte
		copy(data[1:], pcm)
		d.hasOdd = false
	} else {
		data = pcm
	}
	if len(data)%2 == 1 {
		d.oddByte = data[len(data)-1]
		d.hasOdd = true
		data = data[:len(data)-1]
	}
	if len(data) == 0 {
		return nil
	}
	return opus.PCM16LEToInt16(data)
}

func (d *opusDownlink) resampleTo16k(samples []int16, inRate int) {
	d.inBuf = append(d.inBuf, samples...)
	step := float64(inRate) / float64(opusSampleRate)
	for int(d.pos)+1 < len(d.inBuf) {
		idx := int(d.pos)
		frac := d.pos - float64(idx)
		v := float64(d.inBuf[idx])*(1-frac) + float64(d.inBuf[idx+1])*frac
		d.outBuf = append(d.outBuf, clampInt16(math.Round(v)))
		d.pos += step
	}
	drop := int(d.pos)
	if drop > 0 {
		if drop >= len(d.inBuf) {
			d.inBuf = d.inBuf[:0]
			d.pos -= float64(drop)
		} else {
			copy(d.inBuf, d.inBuf[drop:])
			d.inBuf = d.inBuf[:len(d.inBuf)-drop]
			d.pos -= float64(drop)
		}
	}
}

func (d *opusDownlink) drainFrames(emit func([]byte) error) error {
	for len(d.outBuf) >= opusFrameSize {
		pkt, err := d.enc.Encode(d.outBuf[:opusFrameSize])
		if err != nil {
			return err
		}
		if err := emit(pkt); err != nil {
			return err
		}
		remaining := copy(d.outBuf, d.outBuf[opusFrameSize:])
		d.outBuf = d.outBuf[:remaining]
	}
	return nil
}

func clampInt16(v float64) int16 {
	if v > math.MaxInt16 {
		return math.MaxInt16
	}
	if v < math.MinInt16 {
		return math.MinInt16
	}
	return int16(v)
}
