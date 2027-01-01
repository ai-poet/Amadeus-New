package main

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

func (h *ScopeHost) ScreenCaptureSupported() bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	ops := h.ops
	h.mu.RUnlock()
	if ops != nil && ops.screenCaptureSupported != nil {
		return ops.screenCaptureSupported()
	}
	if runtime.GOOS == "android" && h.HasAndroidHost() {
		return true
	}
	return cachedPlatformScreenCap.Load()
}

func (h *ScopeHost) ScreenCaptureCapability(platformName, screenPerm string) screenCaptureCapability {
	return resolveScreenCaptureCapability(platformName, screenPerm, h.ScreenCaptureSupported())
}

// CaptureScreen performs a one-shot screen capture by posting onto the NSGo
// engine goroutine without blocking it, encoding the first BGRA frame to a
// <=190 KiB JPEG, and awaiting the result with context/timeout cancellation.
func (h *ScopeHost) CaptureScreen(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	defer h.authorizing()()
	h.mu.RLock()
	ctrl := h.mobileScreenCtrl
	h.mu.RUnlock()
	if ctrl != nil {
		ctrl.mu.Lock()
		blocked := ctrl.closed || (ctrl.stop != nil && !ctrl.stop.released) ||
			(req.Epoch == 0 && (ctrl.busy || ctrl.sessionActive)) ||
			(req.Epoch != 0 && (req.Epoch != ctrl.epoch || !ctrl.busy))
		ctrl.mu.Unlock()
		if blocked {
			return host.ScreenCaptureResult{}, mapAndroidCaptureError(host.ScreenCaptureErrInterrupted, "投屏正在使用或清理未确认")
		}
	}
	if h.broker != nil {
		if !h.broker.Discoverable("screen.look") {
			return host.ScreenCaptureResult{}, &host.ScreenCaptureError{Code: host.ScreenCaptureErrDenied, Message: "看屏已暂停"}
		}
		if req.KeepSession && !h.broker.Discoverable("screen.session") {
			req.KeepSession = false
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		t := screenCaptureTimeout
		if runtime.GOOS == "android" && androidScreenCaptureTimeout > t {
			t = androidScreenCaptureTimeout
		}
		var cancelCtx context.CancelFunc
		ctx, cancelCtx = context.WithTimeout(ctx, t)
		defer cancelCtx()
	}
	ops, err := h.getOps()
	if err != nil {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "屏幕捕获不可用（宿主未就绪）",
			Cause:   err,
		}
	}
	if ops.captureScreen == nil {
		capInfo := resolveScreenCaptureCapability(host.CurrentPlatform(), "", false)
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: capInfo.Reason,
		}
	}

	// Commentary owns its tagged lease until onSessionEnded. Direct MCP,
	// desktop and HTTP captures acquire here and never keep a second session.
	var direct appserver.Lease
	if req.Epoch == 0 || ctrl == nil {
		epoch := nextProjectionEpoch.Add(1)
		wait, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		direct, err = h.media.Acquire(wait, "screen", "capture", fmt.Sprint(epoch), time.Now().Add(androidScreenCaptureTimeout), func(appserver.Lease) { cancel() })
		if err != nil {
			return host.ScreenCaptureResult{}, err
		}
		if h.HasAndroidHost() {
			req.Epoch = epoch
			req.KeepSession = false
			defer func() {
				h.media.Stop(direct)
				var receipt projectionReceipt
				if h.callAndroidHost("screen.stopSession", projectionReceipt{Epoch: epoch}, &receipt) == nil && receipt.Epoch == epoch && receipt.Released != nil && *receipt.Released && (receipt.SessionActive == nil || !*receipt.SessionActive) {
					h.media.Released(direct)
				}
			}()
		} else {
			defer h.media.Released(direct)
		}
	} else {
		ctrl.mu.Lock()
		current, live := h.media.Current("screen")
		ok := live && current == ctrl.screenLease && req.Epoch == ctrl.epoch
		ctrl.mu.Unlock()
		if !ok {
			return host.ScreenCaptureResult{}, appserver.ErrMediaBusy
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

	if !ops.post(func() {
		cancelMu.Lock()
		if cancelled || ctx.Err() != nil {
			cancelMu.Unlock()
			return
		}
		cancelMu.Unlock()

		stop := ops.captureScreen(req, func(res host.ScreenCaptureResult, err error) {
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
	}) {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "屏幕捕获不可用（窗口上下文已释放）",
		}
	}

	select {
	case out := <-resCh:
		if ctx.Err() != nil {
			abortCapture()
			return host.ScreenCaptureResult{}, mapScreenCaptureError(ctx.Err())
		}
		return out.res, out.err
	case <-ctx.Done():
		abortCapture()
		return host.ScreenCaptureResult{}, mapScreenCaptureError(ctx.Err())
	}
}
