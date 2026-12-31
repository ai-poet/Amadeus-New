//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/jpeg"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/screencapture"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
)

func makeSyntheticBGRAFrame(width, height, stride int, noisy bool) screencapture.Frame {
	if stride == 0 {
		stride = width * 4
	}
	pixels := make([]byte, stride*height)
	rng := rand.New(rand.NewSource(12345))
	for y := 0; y < height; y++ {
		row := y * stride
		for x := 0; x < width; x++ {
			off := row + x*4
			if noisy {
				pixels[off+0] = uint8(rng.Intn(256)) // B
				pixels[off+1] = uint8(rng.Intn(256)) // G
				pixels[off+2] = uint8(rng.Intn(256)) // R
				pixels[off+3] = 0x00                 // intentionally zero alpha (like WGC/X11)
			} else {
				pixels[off+0] = uint8((x * 7) % 256)  // B
				pixels[off+1] = uint8((y * 11) % 256) // G
				pixels[off+2] = uint8((x + y) % 256)  // R
				pixels[off+3] = 0x80
			}
		}
		// Fill trailing stride padding with sentinel bytes to prove padding is ignored.
		for p := width * 4; p < stride; p++ {
			pixels[row+p] = 0xAA
		}
	}
	return screencapture.Frame{
		Pixels: pixels,
		Stride: stride,
		Width:  width,
		Height: height,
	}
}

func TestBGRAFrameToRGBAHandlesStridePaddingAndChannelSwap(t *testing.T) {
	// 3x2 frame with stride = 20 (> 3*4 = 12) and known BGRA values.
	const w, h, stride = 3, 2, 20
	pixels := make([]byte, stride*h)
	// Pixel (0,0): B=10, G=20, R=30, A=0
	pixels[0], pixels[1], pixels[2], pixels[3] = 10, 20, 30, 0
	// Pixel (2,0): B=40, G=50, R=60, A=128
	pixels[8], pixels[9], pixels[10], pixels[11] = 40, 50, 60, 128
	// Padding bytes on row 0
	for i := 12; i < stride; i++ {
		pixels[i] = 0xEE
	}
	// Pixel (1,1): B=70, G=80, R=90, A=255
	off := stride + 4
	pixels[off+0], pixels[off+1], pixels[off+2], pixels[off+3] = 70, 80, 90, 255

	rgba, err := bgraFrameToRGBA(pixels, w, h, stride)
	if err != nil {
		t.Fatalf("bgraFrameToRGBA failed: %v", err)
	}
	if got := rgba.RGBAAt(0, 0); got.R != 30 || got.G != 20 || got.B != 10 || got.A != 0xFF {
		t.Fatalf("pixel (0,0) = %+v, want R=30 G=20 B=10 A=255", got)
	}
	if got := rgba.RGBAAt(2, 0); got.R != 60 || got.G != 50 || got.B != 40 || got.A != 0xFF {
		t.Fatalf("pixel (2,0) = %+v, want R=60 G=50 B=40 A=255", got)
	}
	if got := rgba.RGBAAt(1, 1); got.R != 90 || got.G != 80 || got.B != 70 || got.A != 0xFF {
		t.Fatalf("pixel (1,1) = %+v, want R=90 G=80 B=70 A=255", got)
	}

	// Reject bad inputs cleanly.
	if _, err := bgraFrameToRGBA(pixels, 0, 2, stride); err == nil {
		t.Fatal("expected error for zero width")
	}
	if _, err := bgraFrameToRGBA(pixels, w, h, w*4-1); err == nil {
		t.Fatal("expected error for stride < width*4")
	}
	if _, err := bgraFrameToRGBA(pixels[:10], w, h, stride); err == nil {
		t.Fatal("expected error for truncated buffer")
	}
}

func TestEncodeScreenFrameJPEGScalesAndFitsUnder190KiB(t *testing.T) {
	// High-entropy 1920x1080 frame with extra stride padding (> 1920*4).
	frame := makeSyntheticBGRAFrame(1920, 1080, 1920*4+64, true)

	jpegBytes, w, h, err := encodeScreenFrameJPEG(frame, 1280, 70, screenCaptureMaxBytes)
	if err != nil {
		t.Fatalf("encodeScreenFrameJPEG failed: %v", err)
	}
	if len(jpegBytes) == 0 || len(jpegBytes) > screenCaptureMaxBytes {
		t.Fatalf("JPEG size = %d bytes, want 1..%d", len(jpegBytes), screenCaptureMaxBytes)
	}
	if w > 1280 || w <= 0 || h <= 0 {
		t.Fatalf("scaled dims = %dx%d, want width <= 1280", w, h)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(jpegBytes))
	if err != nil {
		t.Fatalf("output is not valid JPEG: %v", err)
	}
	if cfg.Width != w || cfg.Height != h {
		t.Fatalf("decoded dims %dx%d != reported %dx%d", cfg.Width, cfg.Height, w, h)
	}
	// Aspect ratio stays ~16:9.
	ratio := float64(w) / float64(h)
	if ratio < 1.7 || ratio > 1.85 {
		t.Fatalf("aspect ratio drifted: %dx%d (%.3f)", w, h, ratio)
	}
}

func TestScopeHostCaptureScreenWithNsgotest(t *testing.T) {
	var cx *core.Scope
	app := nsgotest.Start(t, func(c *core.Scope) core.Node {
		cx = c
		return core.View{Children: []core.Node{core.Text{Content: "screen-test"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}), nsgotest.Size(400, 300))

	app.SetScreenCaptureSupported(true)
	app.SetScreenDisplays(screencapture.Display{
		ID:    "main-disp",
		Name:  "Main Display",
		Frame: core.Bounds{Size: core.Size{Width: 1920, Height: 1080}},
		Scale: 1,
		Main:  true,
	})

	sh := newScopeHost(nil)
	sh.Attach(opsFromScopeFor(cx, sh, func() bool { return false }))
	if !sh.ScreenCaptureSupported() {
		t.Fatal("ScopeHost.ScreenCaptureSupported() = false, want true")
	}

	// 1. Happy path: first frame stops stream and returns compressed JPEG.
	type resPair struct {
		res host.ScreenCaptureResult
		err error
	}
	ch := make(chan resPair, 1)
	go func() {
		r, err := sh.CaptureScreen(context.Background(), host.ScreenCaptureRequest{MaxWidth: 640, JPEGQuality: 70})
		ch <- resPair{res: r, err: err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !app.ScreenCapturing() && time.Now().Before(deadline) {
		app.Settle()
		time.Sleep(5 * time.Millisecond)
	}
	if !app.ScreenCapturing() {
		t.Fatal("expected screencapture.Frames session to start")
	}
	frame := makeSyntheticBGRAFrame(800, 450, 800*4+16, false)
	app.EmitScreenFrame(frame)

	select {
	case got := <-ch:
		if got.err != nil {
			t.Fatalf("CaptureScreen failed: %v", got.err)
		}
		if !got.res.OK || got.res.MIME != "image/jpeg" || got.res.Width != 640 || got.res.Height != 360 {
			t.Fatalf("unexpected capture result: %+v", got.res)
		}
		if got.res.Bytes <= 0 || got.res.Bytes > screenCaptureMaxBytes {
			t.Fatalf("unexpected capture bytes: %d", got.res.Bytes)
		}
		if got.res.Display != "main-disp" || got.res.CapturedAt == "" {
			t.Fatalf("missing metadata: %+v", got.res)
		}
		raw, err := base64.StdEncoding.DecodeString(got.res.ImageBase64)
		if err != nil || len(raw) != got.res.Bytes {
			t.Fatalf("invalid base64 payload: err=%v len=%d want=%d", err, len(raw), got.res.Bytes)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("CaptureScreen timed out waiting for synthetic frame")
	}
	app.Settle()
	if app.ScreenCapturing() {
		t.Fatal("stream must be stopped immediately after first frame")
	}

	// 2. Denied permission maps cleanly.
	app.SetScreenCaptureDenied(true)
	go func() {
		r, err := sh.CaptureScreen(context.Background(), host.ScreenCaptureRequest{})
		ch <- resPair{res: r, err: err}
	}()
	for len(ch) == 0 && time.Now().Before(time.Now().Add(time.Second)) {
		app.Settle()
		time.Sleep(5 * time.Millisecond)
		if len(ch) > 0 {
			break
		}
	}
	gotDenied := <-ch
	var scErr *host.ScreenCaptureError
	if !errors.As(gotDenied.err, &scErr) || scErr.Code != host.ScreenCaptureErrDenied {
		t.Fatalf("denied err = %v, want ScreenCaptureErrDenied", gotDenied.err)
	}
	app.SetScreenCaptureDenied(false)

	// 3. Picker cancelled maps cleanly.
	app.SetScreenCapturePickError(screencapture.ErrCancelled)
	go func() {
		r, err := sh.CaptureScreen(context.Background(), host.ScreenCaptureRequest{UsePicker: true})
		ch <- resPair{res: r, err: err}
	}()
	deadline = time.Now().Add(2 * time.Second)
	for len(ch) == 0 && time.Now().Before(deadline) {
		app.Settle()
		time.Sleep(5 * time.Millisecond)
	}
	gotCancel := <-ch
	if !errors.As(gotCancel.err, &scErr) || scErr.Code != host.ScreenCaptureErrCancelled {
		t.Fatalf("picker cancel err = %v, want ScreenCaptureErrCancelled", gotCancel.err)
	}
	app.SetScreenCapturePickError(nil)

	// 4. Timeout stops active stream and returns timeout code.
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	go func() {
		r, err := sh.CaptureScreen(ctx, host.ScreenCaptureRequest{})
		ch <- resPair{res: r, err: err}
	}()
	deadline = time.Now().Add(2 * time.Second)
	for len(ch) == 0 && time.Now().Before(deadline) {
		app.Settle()
		time.Sleep(5 * time.Millisecond)
	}
	gotTimeout := <-ch
	if !errors.As(gotTimeout.err, &scErr) || scErr.Code != host.ScreenCaptureErrTimeout {
		t.Fatalf("timeout err = %v, want ScreenCaptureErrTimeout", gotTimeout.err)
	}
	app.Settle()
	if app.ScreenCapturing() {
		t.Fatal("stream must be stopped after capture timeout")
	}

	// 5. Unsupported environment reports supported=false + clear reason.
	app.SetScreenCaptureSupported(false)
	if sh.ScreenCaptureSupported() {
		t.Fatal("ScreenCaptureSupported must track false")
	}
	capInfo := sh.ScreenCaptureCapability("linux", "not-gated")
	if capInfo.Supported || capInfo.Reason == "" || strings.Contains(capInfo.Reason, "P4-2") {
		t.Fatalf("unexpected unsupported capability: %+v", capInfo)
	}
}

func TestShellSystemHostScreenCaptureGateAndMCPAdapter(t *testing.T) {
	dir := t.TempDir()
	provider := config.LocalConfigProvider{Path: filepath.Join(dir, "missing.json")}
	boot := prepareReminders(context.Background(), reminderBootOptions{
		provider:           provider,
		defaultPersistPath: filepath.Join(dir, "reminders.json"),
	})
	defer boot.service.Close()

	// Discovery does not authorize a capture.
	if !boot.capsHolder.Load().caps.ScreenCapture.Enabled {
		t.Fatal("default screenCapture.enabled must be true")
	}

	supported := false
	sh := &shellSystemHost{
		provider:   provider,
		capsHolder: boot.capsHolder,
		reminders:  boot.service,
		platform:   "linux",
		screenCapFn: func(platformName, screenPerm string) screenCaptureCapability {
			return resolveScreenCaptureCapability(platformName, screenPerm, supported)
		},
	}

	// When unsupported: Capabilities reports supported=false + reason, and UpdateCapabilities rejects enabling.
	snap := sh.Capabilities()
	if snap.Capabilities.ScreenCapture.Supported || !snap.Capabilities.ScreenCapture.Enabled {
		t.Fatalf("unexpected initial screenCapture cap: %+v", snap.Capabilities.ScreenCapture)
	}
	if snap.Capabilities.ScreenCapture.Reason == "" || strings.Contains(snap.Capabilities.ScreenCapture.Reason, "P4-2") {
		t.Fatalf("unexpected screenCapture reason: %q", snap.Capabilities.ScreenCapture.Reason)
	}
	if _, err := sh.UpdateCapabilities(map[string]any{"screenCapture": map[string]any{"enabled": true}}); err == nil {
		t.Fatal("enabling screenCapture while unsupported must fail")
	}

	if _, err := sh.UpdateCapabilities(map[string]any{"screenCapture": map[string]any{"enabled": false}}); err != nil {
		t.Fatal(err)
	}
	// When disabled, CaptureScreen returns ScreenCaptureErrDisabled.
	_, err := sh.CaptureScreen(context.Background(), host.ScreenCaptureRequest{})
	var scErr *host.ScreenCaptureError
	if !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrDisabled {
		t.Fatalf("disabled CaptureScreen err = %v, want disabled", err)
	}

	// When supported: enabling succeeds and modes are populated.
	supported = true
	snap, err = sh.UpdateCapabilities(map[string]any{"screenCapture": map[string]any{"enabled": true}})
	if err != nil {
		t.Fatalf("UpdateCapabilities enable failed: %v", err)
	}
	if !snap.Capabilities.ScreenCapture.Supported || !snap.Capabilities.ScreenCapture.Enabled || len(snap.Capabilities.ScreenCapture.Modes) == 0 {
		t.Fatalf("unexpected enabled screenCapture cap: %+v", snap.Capabilities.ScreenCapture)
	}

	// MCP adapter refuses when disabled in caps.
	adapter := screenCaptureMCPAdapter{
		caps: func() config.SystemCapabilities {
			c := config.DefaultSystemCapabilities()
			c.ScreenCapture.Enabled = false
			return c
		},
	}
	if _, err := adapter.CaptureScreen(context.Background(), mcp.ScreenCaptureParams{}); !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrDisabled {
		t.Fatalf("MCP adapter disabled err = %v, want disabled", err)
	}
}
