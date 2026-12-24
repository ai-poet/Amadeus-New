package opus

import (
	"errors"
	"math"
	"testing"
)

func sineWave(sampleRate int, freq float64, amp float64, offset, count int) []int16 {
	out := make([]int16, count)
	for i := range count {
		t := float64(offset+i) / float64(sampleRate)
		out[i] = int16(math.Round(amp * math.Sin(2*math.Pi*freq*t)))
	}
	return out
}

func rms(samples []int16) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, s := range samples {
		v := float64(s)
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(samples)))
}

func TestSineRoundTrip16k60ms(t *testing.T) {
	const (
		sampleRate = 16000
		frameSize  = 960 // 60ms @ 16kHz
		frames     = 6
	)
	enc, err := NewEncoder(sampleRate, ApplicationVOIP)
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	defer enc.Close()

	dec, err := NewDecoder(sampleRate)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()

	var totalIn, totalOut []int16
	for i := range frames {
		in := sineWave(sampleRate, 440, 12000, i*frameSize, frameSize)
		pkt, err := enc.Encode(in)
		if err != nil {
			t.Fatalf("frame %d Encode: %v", i, err)
		}
		if len(pkt) == 0 || len(pkt) > maxPacketBytes {
			t.Fatalf("frame %d unexpected packet size %d", i, len(pkt))
		}
		out, err := dec.Decode(pkt)
		if err != nil {
			t.Fatalf("frame %d Decode: %v", i, err)
		}
		if len(out) != frameSize {
			t.Fatalf("frame %d decoded len=%d, want %d", i, len(out), frameSize)
		}
		if i >= 2 {
			totalIn = append(totalIn, in...)
			totalOut = append(totalOut, out...)
		}
	}

	inRMS := rms(totalIn)
	outRMS := rms(totalOut)
	ratio := outRMS / inRMS
	if ratio < 0.7 || ratio > 1.3 {
		t.Fatalf("decoded RMS ratio out of range: in=%.1f out=%.1f ratio=%.3f", inRMS, outRMS, ratio)
	}
}

func TestAllowedFrameDurations(t *testing.T) {
	const sampleRate = 16000
	enc, err := NewEncoder(sampleRate, 0) // defaults to ApplicationVOIP
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	dec, err := NewDecoder(sampleRate)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()

	for _, ms := range []int{20, 40, 60} {
		n := sampleRate * ms / 1000
		in := sineWave(sampleRate, 300, 8000, 0, n)
		pkt, err := enc.Encode(in)
		if err != nil {
			t.Fatalf("%dms Encode: %v", ms, err)
		}
		out, err := dec.Decode(pkt)
		if err != nil {
			t.Fatalf("%dms Decode: %v", ms, err)
		}
		if len(out) != n {
			t.Fatalf("%dms decoded len=%d, want %d", ms, len(out), n)
		}
	}
}

func TestValidationAndClose(t *testing.T) {
	if _, err := NewEncoder(44100, ApplicationVOIP); err == nil {
		t.Fatal("expected error for unsupported encoder sample rate")
	}
	if _, err := NewDecoder(44100); err == nil {
		t.Fatal("expected error for unsupported decoder sample rate")
	}

	enc, err := NewEncoder(16000, ApplicationVOIP)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := enc.Encode(make([]int16, 123)); err == nil {
		t.Fatal("expected error for invalid frame size")
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		t.Fatalf("double close failed: %v", err)
	}
	if _, err := enc.Encode(make([]int16, 960)); !errors.Is(err, ErrClosed) {
		t.Fatalf("Encode after Close = %v, want ErrClosed", err)
	}

	dec, err := NewDecoder(16000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode(nil); !errors.Is(err, ErrEmptyFrame) {
		t.Fatalf("Decode(nil) = %v, want ErrEmptyFrame", err)
	}
	if err := dec.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Decode([]byte{0x01}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Decode after Close = %v, want ErrClosed", err)
	}
}

func TestPCM16LEConversions(t *testing.T) {
	in := []int16{-32768, -1, 0, 1, 12345, 32767}
	raw := Int16ToPCM16LE(in)
	if len(raw) != len(in)*2 {
		t.Fatalf("len(raw)=%d, want %d", len(raw), len(in)*2)
	}
	got := PCM16LEToInt16(raw)
	if len(got) != len(in) {
		t.Fatalf("len(got)=%d, want %d", len(got), len(in))
	}
	for i := range in {
		if got[i] != in[i] {
			t.Fatalf("index %d: got %d, want %d", i, got[i], in[i])
		}
	}
}
