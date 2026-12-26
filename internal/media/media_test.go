package media

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpusPipeline16k60msAnd24k20msRoundTrip(t *testing.T) {
	pipe, err := NewOpusPipeline()
	if err != nil {
		t.Fatalf("NewOpusPipeline: %v", err)
	}
	defer pipe.Close()

	// Feed arbitrary chunk sizes (320 samples x 6 = 1920 samples = 2 x 60ms frames @ 16kHz)
	var allPackets [][]byte
	for chunk := range 6 {
		pcm := make([]int16, 320)
		for i := range pcm {
			tSec := float64(chunk*320+i) / 16000.0
			pcm[i] = int16(10000 * math.Sin(2*math.Pi*440*tSec))
		}
		pkts, err := pipe.PushPCM16(pcm)
		if err != nil {
			t.Fatalf("PushPCM16 chunk %d: %v", chunk, err)
		}
		allPackets = append(allPackets, pkts...)
	}
	if len(allPackets) != 2 {
		t.Fatalf("expected 2 x 60ms Opus packets, got %d", len(allPackets))
	}
	for i, pkt := range allPackets {
		decoded, rate, err := pipe.DecodePacket(pkt)
		if err != nil {
			t.Fatalf("DecodePacket[%d]: %v", i, err)
		}
		if rate != 16000 || len(decoded) != 960 {
			t.Fatalf("packet %d decoded rate=%d len=%d, want 16000/960", i, rate, len(decoded))
		}
	}

	// Switch to 24kHz/20ms (Xiaozhi TTS mode)
	if err := pipe.ConfigureEncoder(24000, 20); err != nil {
		t.Fatalf("ConfigureEncoder 24k/20ms: %v", err)
	}
	if err := pipe.ConfigureDecoder(24000); err != nil {
		t.Fatalf("ConfigureDecoder 24k: %v", err)
	}
	pcm24 := make([]int16, 480) // 20ms @ 24kHz
	for i := range pcm24 {
		pcm24[i] = int16(9000 * math.Sin(2*math.Pi*520*float64(i)/24000.0))
	}
	pkts24, err := pipe.PushPCM16(pcm24)
	if err != nil || len(pkts24) != 1 {
		t.Fatalf("24kHz/20ms encode failed: pkts=%d err=%v", len(pkts24), err)
	}
	dec24, rate24, err := pipe.DecodePacket(pkts24[0])
	if err != nil || rate24 != 24000 || len(dec24) != 480 {
		t.Fatalf("24kHz/20ms decode failed: rate=%d len=%d err=%v", rate24, len(dec24), err)
	}
}

func TestPCMRingBufferResampleAbortAndRMS(t *testing.T) {
	var ended atomic.Bool
	rb := NewPCMRingBuffer(16000, 48000, nil, func() { ended.Store(true) })
	defer rb.Close()

	// 10ms @ 16kHz -> 160 samples -> resamples to 480 samples @ 48kHz
	in := make([]int16, 160)
	for i := range in {
		in[i] = 16000
	}
	ver := rb.Version()
	rb.PushInt16(in, ver)
	if rem := rb.RemainingMS(); rem < 8 || rem > 12 {
		t.Fatalf("RemainingMS = %d, want ~10", rem)
	}

	out := make([]float32, 480)
	n := rb.Render(out, 1)
	if n != 480 {
		t.Fatalf("Render frames = %d, want 480", n)
	}
	if out[100] < 0.4 || out[100] > 0.6 {
		t.Fatalf("unexpected resampled sample value: %v", out[100])
	}

	// Abort invalidates stale version
	rb.Stop()
	rb.PushInt16(in, ver) // stale version must be dropped
	if rb.RemainingMS() != 0 {
		t.Fatalf("stale frame should have been dropped after Stop, rem=%d", rb.RemainingMS())
	}

	// Drain & verify playback end debounce fires after ~150ms
	rb.PushInt16(in, rb.Version())
	rb.Render(make([]float32, 480), 1)
	time.Sleep(220 * time.Millisecond)
	if !ended.Load() {
		t.Fatal("expected onPlaybackEnd to fire after debounce")
	}

	// Verify exact AudioPlayer.ts RMS smoothing math
	lvl := ComputeRMSLevel([]int16{16384, 16384, 16384, 16384}, 0)
	if math.Abs(lvl-0.4) > 0.01 { // rms=0.5, *6 -> clamped to 1.0, *0.4 = 0.4
		t.Fatalf("ComputeRMSLevel = %.4f, want 0.4000", lvl)
	}
}

func TestNormalizeAudioAssetAndResizedJPEG(t *testing.T) {
	if got := NormalizeAudioAsset("call-tone.ogg"); got != "asset:audio/call-tone.m4a" {
		t.Fatalf("NormalizeAudioAsset = %q", got)
	}
	if got := RingtoneByID("unknown").ID; got != "gate-of-steiner" {
		t.Fatalf("RingtoneByID fallback = %q", got)
	}

	img := image.NewRGBA(image.Rect(0, 0, 1000, 800))
	for y := range 800 {
		for x := range 1000 {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 215, B: 0, A: 255})
		}
	}
	data, err := EncodeResizedJPEG(img, VideoFrameMaxEdge, VideoFrameJPEGQual)
	if err != nil {
		t.Fatalf("EncodeResizedJPEG: %v", err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("jpeg.Decode: %v", err)
	}
	if decoded.Bounds().Dx() != 500 || decoded.Bounds().Dy() != 400 {
		t.Fatalf("unexpected resized dimensions: %v", decoded.Bounds())
	}
}

func TestCameraPipelineDropsFrameEncodedAfterStop(t *testing.T) {
	origEncode := encodeResizedJPEG
	defer func() { encodeResizedJPEG = origEncode }()

	entered := make(chan struct{})
	release := make(chan struct{})
	encodeResizedJPEG = func(src image.Image, maxEdge, quality int) ([]byte, error) {
		close(entered)
		<-release
		return origEncode(src, maxEdge, quality)
	}

	cam := NewCameraPipeline(nil)
	var jpegCount atomic.Int32
	cam.SetCallbacks(nil, func(idx int, tsMS int64, data []byte) {
		jpegCount.Add(1)
	}, nil)

	// Simulate an active camera session at generation 1.
	cam.mu.Lock()
	cam.active = true
	cam.frameGen = 1
	cam.mu.Unlock()

	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	done := make(chan struct{})
	go func() {
		defer close(done)
		cam.acceptFrame(img, false)
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for encodeResizedJPEG to begin")
	}

	// Stop while encoding is still in-flight; frameGen increments and active becomes false.
	cam.Stop()
	close(release)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for acceptFrame to return")
	}

	if got := jpegCount.Load(); got != 0 {
		t.Fatalf("expected 0 JPEG callbacks after Stop, got %d", got)
	}

	// Even if a new session starts later (new frameGen), a late deliverJPEG from gen 1 is ignored,
	// while a frame from the active session (current gen) IS delivered.
	encodeResizedJPEG = origEncode
	cam.mu.Lock()
	cam.active = true
	cam.frameGen++
	curGen := cam.frameGen
	cam.lastSentAt = time.Time{}
	cam.mu.Unlock()

	cam.deliverJPEG(1, 1, time.Now().UnixMilli(), []byte{0xff, 0xd8})
	if got := jpegCount.Load(); got != 0 {
		t.Fatalf("stale generation JPEG should be dropped, got %d", got)
	}
	cam.deliverJPEG(curGen, 2, time.Now().UnixMilli(), []byte{0xff, 0xd8})
	if got := jpegCount.Load(); got != 1 {
		t.Fatalf("active generation JPEG should be delivered, got %d", got)
	}
}
