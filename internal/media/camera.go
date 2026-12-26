package media

import (
	"bytes"
	"image"
	"image/jpeg"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/camera"
	"github.com/nsgo-dev/nsgo/core"
)

const (
	// Mirrors videoCall.ts: 3s interval, 500x500 max side, quality 80.
	VideoFrameInterval = 3 * time.Second
	VideoFrameMaxEdge  = 500
	VideoFrameJPEGQual = 80
)

// encodeResizedJPEG defaults to EncodeResizedJPEG and may be swapped in package tests
// to synchronize around slow JPEG encoding.
var encodeResizedJPEG = EncodeResizedJPEG

// CameraPipeline streams live camera frames across macOS, Windows, iOS, and Android,
// updates a reusable RGBA preview image, and periodically encodes 500x500 JPEGs for
// cyber-spirit-server's video_frame protocol.
type CameraPipeline struct {
	mu          sync.Mutex
	cx          *core.Scope
	stopFn      func()
	facing      camera.Facing
	active      bool
	frameGen    uint64
	frameIndex  int
	lastSentAt  time.Time
	latestRGBA  *image.RGBA
	previewVer  uint64
	onPreview   func(img *image.RGBA, version uint64, mirrored bool)
	onJPEGFrame func(index int, tsMS int64, jpegData []byte)
	onError     func(err error)
}

func NewCameraPipeline(cx *core.Scope) *CameraPipeline {
	return &CameraPipeline{
		cx:     cx,
		facing: camera.FacingFront,
	}
}

// SetCallbacks sets preview, JPEG frame, and error callbacks.
// onJPEG 仅在 JPEG 编码完成后回调，Stop 后不会再触发迟到的帧回调。
func (c *CameraPipeline) SetCallbacks(
	onPreview func(img *image.RGBA, version uint64, mirrored bool),
	onJPEG func(index int, tsMS int64, jpegData []byte),
	onErr func(err error),
) {
	c.mu.Lock()
	c.onPreview = onPreview
	c.onJPEGFrame = onJPEG
	c.onError = onErr
	c.mu.Unlock()
}

func (c *CameraPipeline) Active() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active
}

func (c *CameraPipeline) Facing() camera.Facing {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.facing
}

// Start opens camera frame streaming with the requested facing direction.
func (c *CameraPipeline) Start(facing camera.Facing) bool {
	c.Stop()
	if c.cx == nil || !camera.Supported(c.cx) {
		return false
	}
	if facing == 0 {
		facing = camera.FacingFront
	}
	c.mu.Lock()
	c.facing = facing
	c.active = true
	c.frameGen++
	gen := c.frameGen
	c.frameIndex = 0
	c.lastSentAt = time.Time{}
	c.mu.Unlock()

	stop := camera.Frames(c.cx, camera.Options{
		Facing: facing,
		Width:  640,
		Height: 480,
		FPS:    15,
		Format: camera.FormatRGBA,
	}, func(frame camera.Frame) {
		c.handleFrame(frame)
	}, func(err error) {
		c.mu.Lock()
		if c.frameGen != gen {
			c.mu.Unlock()
			return
		}
		c.active = false
		c.stopFn = nil
		c.frameGen++
		onErr := c.onError
		c.mu.Unlock()
		if err != nil && onErr != nil {
			onErr(err)
		}
	})

	c.mu.Lock()
	if c.frameGen == gen && c.active {
		c.stopFn = stop
		c.mu.Unlock()
	} else {
		c.mu.Unlock()
		if stop != nil {
			stop()
		}
	}
	return true
}

// ToggleFacing switches between front and back cameras.
func (c *CameraPipeline) ToggleFacing() bool {
	c.mu.Lock()
	next := camera.FacingBack
	if c.facing == camera.FacingBack {
		next = camera.FacingFront
	}
	c.mu.Unlock()
	return c.Start(next)
}

// CaptureSnapshotJPEG returns the most recent camera frame encoded as JPEG (<=500x500).
func (c *CameraPipeline) CaptureSnapshotJPEG() ([]byte, bool) {
	c.mu.Lock()
	src := c.latestRGBA
	c.mu.Unlock()
	if src == nil {
		return nil, false
	}
	data, err := EncodeResizedJPEG(src, VideoFrameMaxEdge, VideoFrameJPEGQual)
	if err != nil {
		return nil, false
	}
	return data, true
}

// Stop terminates camera streaming.
func (c *CameraPipeline) Stop() {
	c.mu.Lock()
	stop := c.stopFn
	c.stopFn = nil
	c.active = false
	c.frameGen++
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (c *CameraPipeline) handleFrame(frame camera.Frame) {
	if frame.Width <= 0 || frame.Height <= 0 || len(frame.Data) == 0 {
		return
	}
	rgba := frameToRGBA(frame)
	if rgba == nil {
		return
	}
	c.acceptFrame(rgba, frame.Mirrored)
}

func (c *CameraPipeline) acceptFrame(rgba *image.RGBA, frameMirrored bool) {
	if rgba == nil {
		return
	}

	c.mu.Lock()
	if !c.active {
		c.mu.Unlock()
		return
	}
	gen := c.frameGen
	c.latestRGBA = rgba
	c.previewVer++
	ver := c.previewVer
	mirrored := frameMirrored || c.facing == camera.FacingFront
	onPreview := c.onPreview
	onJPEG := c.onJPEGFrame

	now := time.Now()
	shouldSend := onJPEG != nil && (c.lastSentAt.IsZero() || now.Sub(c.lastSentAt) >= VideoFrameInterval)
	var sendIdx int
	if shouldSend {
		c.frameIndex++
		sendIdx = c.frameIndex
		c.lastSentAt = now
	}
	c.mu.Unlock()

	if onPreview != nil {
		onPreview(rgba, ver, mirrored)
	}
	if shouldSend {
		if data, err := encodeResizedJPEG(rgba, VideoFrameMaxEdge, VideoFrameJPEGQual); err == nil && len(data) > 0 {
			c.deliverJPEG(gen, sendIdx, now.UnixMilli(), data)
		}
	}
}

func (c *CameraPipeline) deliverJPEG(gen uint64, idx int, tsMS int64, data []byte) {
	c.mu.Lock()
	if !c.active || c.frameGen != gen {
		c.mu.Unlock()
		return
	}
	onJPEG := c.onJPEGFrame
	c.mu.Unlock()
	if onJPEG != nil {
		onJPEG(idx, tsMS, data)
	}
}

func frameToRGBA(f camera.Frame) *image.RGBA {
	w, h := f.Width, f.Height
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	plane := f.PlaneBytes(0)
	if len(plane) == 0 {
		plane = f.Data
	}
	stride := f.Stride
	if stride <= 0 {
		stride = w * 4
	}
	switch f.Format {
	case camera.FormatRGBA:
		for y := range h {
			srcRow := y * stride
			if srcRow+w*4 > len(plane) {
				break
			}
			copy(dst.Pix[y*dst.Stride:y*dst.Stride+w*4], plane[srcRow:srcRow+w*4])
		}
		return dst
	case camera.FormatBGRA:
		for y := range h {
			srcRow := y * stride
			dstRow := y * dst.Stride
			if srcRow+w*4 > len(plane) {
				break
			}
			for x := range w {
				si := srcRow + x*4
				di := dstRow + x*4
				dst.Pix[di+0] = plane[si+2]
				dst.Pix[di+1] = plane[si+1]
				dst.Pix[di+2] = plane[si+0]
				dst.Pix[di+3] = plane[si+3]
			}
		}
		return dst
	default:
		return nil
	}
}

// EncodeResizedJPEG downscales src to fit within maxEdge x maxEdge and encodes JPEG.
func EncodeResizedJPEG(src image.Image, maxEdge, quality int) ([]byte, error) {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, nil
	}
	dw, dh := sw, sh
	if maxEdge > 0 && (sw > maxEdge || sh > maxEdge) {
		if sw >= sh {
			dw = maxEdge
			dh = max(1, sh*maxEdge/sw)
		} else {
			dh = maxEdge
			dw = max(1, sw*maxEdge/sh)
		}
	}
	var outImg image.Image = src
	if dw != sw || dh != sh {
		scaled := image.NewRGBA(image.Rect(0, 0, dw, dh))
		for y := range dh {
			sy := b.Min.Y + y*sh/dh
			for x := range dw {
				sx := b.Min.X + x*sw/dw
				scaled.Set(x, y, src.At(sx, sy))
			}
		}
		outImg = scaled
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
