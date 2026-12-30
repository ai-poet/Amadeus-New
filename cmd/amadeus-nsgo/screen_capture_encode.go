package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/screencapture"
	xdraw "golang.org/x/image/draw"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const (
	// screenCaptureMaxBytes matches core/session's omniInputImageMaxBytes (190 KiB)
	// so every captured JPEG fits safely under the 256 KiB realtime WS frame limit
	// after base64 encoding.
	screenCaptureMaxBytes = 190 * 1024

	defaultScreenCaptureMaxWidth    = 1280
	defaultScreenCaptureJPEGQuality = 70

	screenCaptureMaxFrameSide   = 16384
	screenCaptureMaxFramePixels = 64_000_000
)

// screenCaptureTimeout bounds a single one-shot screen capture call.
// Variable so unit tests can shrink it.
var screenCaptureTimeout = 8 * time.Second

// cachedPlatformScreenCap stores the result of probing OS screen capture
// support off the engine goroutine so buildCapabilitiesSnapshot stays pure and
// non-blocking (probing Linux D-Bus/GStreamer synchronously on the engine
// goroutine would stall UI callbacks).
var cachedPlatformScreenCap atomic.Bool

func warmPlatformScreenCaptureSupport() bool {
	ok := platformScreenCaptureSupported(nil)
	cachedPlatformScreenCap.Store(ok)
	return ok
}

type screenCaptureCapability struct {
	Supported bool
	Modes     []string
	Reason    string
}

func resolveScreenCaptureCapability(platformName, screenPerm string, supported bool) screenCaptureCapability {
	p := strings.ToLower(strings.TrimSpace(platformName))
	if p == "" {
		p = host.CurrentPlatform()
	}
	if !supported {
		reason := "当前平台/会话不支持屏幕捕获"
		switch p {
		case "linux":
			reason = "当前 Linux 会话不支持屏幕捕获（需要 xdg-desktop-portal ScreenCast 与 PipeWire/GStreamer）"
		case "macos":
			reason = "当前 macOS 版本不支持 ScreenCaptureKit（需要 macOS 14 或更高版本）"
		case "windows":
			reason = "当前 Windows 环境不支持 Windows.Graphics.Capture"
		case "ios":
			reason = "当前平台不支持跨应用屏幕捕获（iOS 系统限制）"
		case "android":
			reason = "当前安装包未接入 Android 屏幕查看宿主"
		}
		return screenCaptureCapability{
			Supported: false,
			Modes:     []string{},
			Reason:    reason,
		}
	}

	modes := []string{"pick"}
	if p == "macos" || p == "windows" {
		modes = []string{"pick", "stream"}
	}
	reason := ""
	if p == "macos" && screenPerm == "denied" {
		reason = "未授予系统「屏幕录制」权限，请前往系统设置授权后重启应用"
	}
	return screenCaptureCapability{
		Supported: true,
		Modes:     modes,
		Reason:    reason,
	}
}

func mapScreenCaptureError(err error) error {
	if err == nil {
		return nil
	}
	var scErr *host.ScreenCaptureError
	if errors.As(err, &scErr) {
		return scErr
	}
	switch {
	case errors.Is(err, screencapture.ErrUnsupported):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "当前平台或桌面会话不支持屏幕捕获",
			Cause:   err,
		}
	case errors.Is(err, screencapture.ErrDenied):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrDenied,
			Message: "屏幕录制权限被拒绝，请在系统设置中授予权限后重试（macOS 授权后需重启应用）",
			Cause:   err,
		}
	case errors.Is(err, screencapture.ErrCancelled):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrCancelled,
			Message: "已取消屏幕共享选择",
			Cause:   err,
		}
	case errors.Is(err, screencapture.ErrNotFound):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrNotFound,
			Message: "未找到可捕获的显示器",
			Cause:   err,
		}
	case errors.Is(err, screencapture.ErrInterrupted):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrInterrupted,
			Message: "屏幕捕获被系统中断",
			Cause:   err,
		}
	case errors.Is(err, screencapture.ErrInvalidOptions):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrInvalid,
			Message: "无效的截屏参数",
			Cause:   err,
		}
	case errors.Is(err, context.DeadlineExceeded):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrTimeout,
			Message: "屏幕捕获超时，请重试",
			Cause:   err,
		}
	case errors.Is(err, context.Canceled):
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrCancelled,
			Message: "屏幕捕获已取消",
			Cause:   err,
		}
	default:
		return &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrInternal,
			Message: err.Error(),
			Cause:   err,
		}
	}
}

// bgraFrameToRGBA converts a 32-bit BGRA capture buffer (with optional row
// padding where stride > width*4) into an opaque image.RGBA.
// Alpha is forced to 0xFF because screen capture backends (e.g. WGC/X11) can
// leave the alpha byte at 0 for opaque desktop pixels.
func bgraFrameToRGBA(pixels []byte, width, height, stride int) (*image.RGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("invalid frame dimensions: %dx%d", width, height)
	}
	if width > screenCaptureMaxFrameSide || height > screenCaptureMaxFrameSide {
		return nil, fmt.Errorf("frame side exceeds limit: %dx%d", width, height)
	}
	if int64(width)*int64(height) > screenCaptureMaxFramePixels {
		return nil, fmt.Errorf("frame pixel count exceeds limit: %dx%d", width, height)
	}
	rowBytes := width * 4
	if stride == 0 {
		stride = rowBytes
	}
	if stride < rowBytes {
		return nil, fmt.Errorf("invalid frame stride %d for width %d", stride, width)
	}
	need := (height-1)*stride + rowBytes
	if len(pixels) < need {
		return nil, fmt.Errorf("truncated frame buffer: got %d bytes, need %d", len(pixels), need)
	}

	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		srcRow := pixels[y*stride : y*stride+rowBytes]
		dstRow := dst.Pix[y*dst.Stride : y*dst.Stride+rowBytes]
		for x := 0; x < rowBytes; x += 4 {
			dstRow[x+0] = srcRow[x+2] // R
			dstRow[x+1] = srcRow[x+1] // G
			dstRow[x+2] = srcRow[x+0] // B
			dstRow[x+3] = 0xFF        // opaque desktop pixel
		}
	}
	return dst, nil
}

// encodeRGBAAsJPEGUnderLimit scales src proportionally so its width does not
// exceed maxWidth and adaptively lowers JPEG quality (and resolution if needed)
// until the encoded JPEG fits within maxBytes.
func encodeRGBAAsJPEGUnderLimit(src *image.RGBA, maxWidth, initialQuality, maxBytes int) ([]byte, int, int, error) {
	if src == nil {
		return nil, 0, 0, errors.New("nil image")
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, fmt.Errorf("invalid image dimensions: %dx%d", w, h)
	}
	if maxWidth <= 0 {
		maxWidth = defaultScreenCaptureMaxWidth
	}
	if initialQuality <= 0 || initialQuality > 100 {
		initialQuality = defaultScreenCaptureJPEGQuality
	}
	if maxBytes <= 0 {
		maxBytes = screenCaptureMaxBytes
	}

	qualities := buildJPEGQualityLadder(initialQuality)
	scale := 1.0
	if w > maxWidth {
		scale = float64(maxWidth) / float64(w)
	}

	for attempt := 0; attempt < 12; attempt++ {
		dw := int(math.Round(float64(w) * scale))
		dh := int(math.Round(float64(h) * scale))
		if dw < 1 {
			dw = 1
		}
		if dh < 1 {
			dh = 1
		}
		var target *image.RGBA
		if dw == w && dh == h {
			target = src
		} else {
			target = image.NewRGBA(image.Rect(0, 0, dw, dh))
			xdraw.BiLinear.Scale(target, target.Bounds(), src, bounds, xdraw.Src, nil)
		}
		for _, q := range qualities {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, target, &jpeg.Options{Quality: q}); err != nil {
				return nil, 0, 0, fmt.Errorf("jpeg encode failed: %w", err)
			}
			if buf.Len() <= maxBytes {
				return buf.Bytes(), dw, dh, nil
			}
		}
		if dw <= 64 && dh <= 64 {
			break
		}
		scale *= 0.75
	}
	return nil, 0, 0, fmt.Errorf("compressed screenshot still exceeds %d bytes", maxBytes)
}

func buildJPEGQualityLadder(initial int) []int {
	if initial <= 0 || initial > 100 {
		initial = defaultScreenCaptureJPEGQuality
	}
	ladder := make([]int, 0, 8)
	ladder = append(ladder, initial)
	for _, q := range []int{85, 75, 65, 55, 45, 35, 25, 15} {
		if q < initial {
			ladder = append(ladder, q)
		}
	}
	return ladder
}

// encodeScreenFrameJPEG converts one NSGo screencapture.Frame (BGRA + stride)
// to a resized JPEG fitting under maxBytes (default 190 KiB).
func encodeScreenFrameJPEG(f screencapture.Frame, maxWidth, initialQuality, maxBytes int) ([]byte, int, int, error) {
	rgba, err := bgraFrameToRGBA(f.Pixels, f.Width, f.Height, f.Stride)
	if err != nil {
		return nil, 0, 0, err
	}
	return encodeRGBAAsJPEGUnderLimit(rgba, maxWidth, initialQuality, maxBytes)
}
