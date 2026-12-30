//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/screencapture"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func platformScreenCaptureSupported(cx *core.Scope) bool {
	return screencapture.Supported(cx)
}

func startPlatformScreenCapture(
	_ *ScopeHost,
	cx *core.Scope,
	req host.ScreenCaptureRequest,
	onDone func(host.ScreenCaptureResult, error),
) (cancel func()) {
	return startDesktopScreenCapture(cx, req, onDone)
}

type desktopCaptureTask struct {
	mu        sync.Mutex
	finished  bool
	innerStop func()
	onDone    func(host.ScreenCaptureResult, error)
}

func (t *desktopCaptureTask) bindStop(stop func()) {
	if stop == nil {
		return
	}
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		stop()
		return
	}
	t.innerStop = stop
	t.mu.Unlock()
}

func (t *desktopCaptureTask) isFinished() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.finished
}

func (t *desktopCaptureTask) finish(res host.ScreenCaptureResult, err error) {
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	t.finished = true
	stop := t.innerStop
	t.innerStop = nil
	cb := t.onDone
	t.mu.Unlock()

	if stop != nil {
		stop()
	}
	if cb != nil {
		cb(res, err)
	}
}

func (t *desktopCaptureTask) cancel() {
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	t.finished = true
	stop := t.innerStop
	t.innerStop = nil
	t.mu.Unlock()

	if stop != nil {
		stop()
	}
}

// startDesktopScreenCapture kicks off a one-shot screen capture on the engine
// goroutine without ever blocking it. The first BGRA frame stops the stream
// immediately, encodes to resized JPEG (<=190 KiB) on the capture goroutine,
// and delivers the result to onDone.
func startDesktopScreenCapture(
	cx *core.Scope,
	req host.ScreenCaptureRequest,
	onDone func(host.ScreenCaptureResult, error),
) (cancel func()) {
	task := &desktopCaptureTask{onDone: onDone}
	if cx == nil || cx.Disposed() {
		task.finish(host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "屏幕捕获不可用（窗口上下文未就绪）",
		})
		return func() {}
	}
	if !screencapture.Supported(cx) {
		capInfo := resolveScreenCaptureCapability(host.CurrentPlatform(), "", false)
		task.finish(host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: capInfo.Reason,
			Cause:   screencapture.ErrUnsupported,
		})
		return func() {}
	}

	maxWidth := req.MaxWidth
	if maxWidth <= 0 {
		maxWidth = defaultScreenCaptureMaxWidth
	}
	jpegQuality := req.JPEGQuality
	if jpegQuality <= 0 || jpegQuality > 100 {
		jpegQuality = defaultScreenCaptureJPEGQuality
	}

	var frameOnce sync.Once
	makeCallbacks := func(displayLabel string) (func(screencapture.Frame), func(error)) {
		frameCb := func(f screencapture.Frame) {
			frameOnce.Do(func() {
				if task.isFinished() {
					return
				}
				jpegBytes, w, h, err := encodeScreenFrameJPEG(f, maxWidth, jpegQuality, screenCaptureMaxBytes)
				if err != nil {
					task.finish(host.ScreenCaptureResult{}, &host.ScreenCaptureError{
						Code:    host.ScreenCaptureErrInternal,
						Message: "截屏编码失败: " + err.Error(),
						Cause:   err,
					})
					return
				}
				task.finish(host.ScreenCaptureResult{
					OK:          true,
					ImageBase64: base64.StdEncoding.EncodeToString(jpegBytes),
					MIME:        "image/jpeg",
					Width:       w,
					Height:      h,
					Bytes:       len(jpegBytes),
					CapturedAt:  time.Now().UTC().Format(time.RFC3339),
					Display:     displayLabel,
				}, nil)
			})
		}
		doneCb := func(err error) {
			if err != nil {
				task.finish(host.ScreenCaptureResult{}, mapScreenCaptureError(err))
				return
			}
			task.finish(host.ScreenCaptureResult{}, &host.ScreenCaptureError{
				Code:    host.ScreenCaptureErrInterrupted,
				Message: "屏幕捕获流在收到画面前已结束",
				Cause:   screencapture.ErrInterrupted,
			})
		}
		return frameCb, doneCb
	}

	startPick := func() {
		if task.isFinished() {
			return
		}
		frameCb, doneCb := makeCallbacks("picker")
		// Pass Width=0, Height=0 (NSGo requires both zero or both positive) and
		// scale proportionally with BiLinear in Go afterwards.
		stop := screencapture.PickFrames(cx, screencapture.PickOptions{
			Sources:     screencapture.SourceAny,
			FPS:         1,
			Cursor:      false,
			ExcludeSelf: true,
		}, frameCb, doneCb)
		task.bindStop(stop)
	}

	if req.UsePicker {
		startPick()
		return task.cancel
	}

	requestedDisplay := strings.TrimSpace(req.Display)
	screencapture.Displays(cx, func(list []screencapture.Display, err error) {
		if task.isFinished() {
			return
		}
		if errors.Is(err, screencapture.ErrUnsupported) {
			// Linux portal only supports interactive PickFrames.
			startPick()
			return
		}
		if err != nil {
			task.finish(host.ScreenCaptureResult{}, mapScreenCaptureError(err))
			return
		}
		var target *screencapture.Display
		if requestedDisplay != "" {
			for i := range list {
				if string(list[i].ID) == requestedDisplay {
					target = &list[i]
					break
				}
			}
		} else {
			for i := range list {
				if list[i].Main {
					target = &list[i]
					break
				}
			}
			if target == nil && len(list) > 0 {
				target = &list[0]
			}
		}
		if target == nil {
			task.finish(host.ScreenCaptureResult{}, mapScreenCaptureError(screencapture.ErrNotFound))
			return
		}
		frameCb, doneCb := makeCallbacks(string(target.ID))
		// Pass Width=0, Height=0 so NSGo captures at native aspect ratio without
		// tripping validateOptions; encodeScreenFrameJPEG scales to maxWidth.
		stop := screencapture.Frames(cx, screencapture.Options{
			Display:     target.ID,
			FPS:         1,
			Cursor:      false,
			ExcludeSelf: true,
		}, frameCb, doneCb)
		task.bindStop(stop)
	})

	return task.cancel
}

// captureScreenJPEG captures a single JPEG frame from cx off the engine
// goroutine by hopping onto cx via cx.Post and awaiting the result with ctx
// timeout/cancellation.
func captureScreenJPEG(ctx context.Context, cx *core.Scope, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancelCtx context.CancelFunc
		ctx, cancelCtx = context.WithTimeout(ctx, screenCaptureTimeout)
		defer cancelCtx()
	}
	if cx == nil || cx.Disposed() {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "屏幕捕获不可用（窗口上下文未就绪）",
		}
	}

	type outcome struct {
		res host.ScreenCaptureResult
		err error
	}
	resCh := make(chan outcome, 1)

	var cancelMu sync.Mutex
	var cancelled bool
	var cancelCapture func()
	abortCapture := func() {
		cancelMu.Lock()
		cancelled = true
		fn := cancelCapture
		cancelCapture = nil
		cancelMu.Unlock()
		if fn != nil {
			fn()
		}
	}

	cx.Post(func() {
		cancelMu.Lock()
		if cancelled {
			cancelMu.Unlock()
			return
		}
		cancelMu.Unlock()

		stop := startDesktopScreenCapture(cx, req, func(res host.ScreenCaptureResult, err error) {
			select {
			case resCh <- outcome{res: res, err: err}:
			default:
			}
		})

		cancelMu.Lock()
		if cancelled {
			cancelMu.Unlock()
			if stop != nil {
				stop()
			}
			return
		}
		cancelCapture = stop
		cancelMu.Unlock()
	})

	select {
	case out := <-resCh:
		return out.res, out.err
	case <-ctx.Done():
		abortCapture()
		return host.ScreenCaptureResult{}, mapScreenCaptureError(ctx.Err())
	}
}
