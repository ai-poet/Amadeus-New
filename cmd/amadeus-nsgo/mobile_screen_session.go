package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

// A projection can serve several looks. Its wire epoch stays fixed while the
// local generation changes on every look and immediately on revocation.
var nextProjectionEpoch atomic.Uint64

type projectionReceipt struct {
	SessionActive    *bool  `json:"sessionActive,omitempty"`
	SessionExpiresAt string `json:"sessionExpiresAt,omitempty"`
	Released         *bool  `json:"released,omitempty"`
	Epoch            uint64 `json:"epoch,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

const projectionStopTimeout = 5 * time.Second

type projectionStop struct {
	started  time.Time
	done     chan struct{}
	timer    *time.Timer
	finished bool
	released bool
	reason   string
}

func (c *mobileScreenCommentaryController) invalidateLocked() (dropped, busy bool) {
	dropped, busy = c.pendingFrame != nil, c.busy
	c.generation++
	c.clearPendingFrameLocked()
	c.clearAckLocked()
	c.busy = false
	if c.inFlightCancel != nil {
		c.inFlightCancel()
		c.inFlightCancel = nil
	}
	return
}

func (c *mobileScreenCommentaryController) stopPlaybackLocked() {
	if player := c.activePlayer; player != nil {
		c.activePlayer = nil
		c.cx.Post(player.Close)
	}
}

func (c *mobileScreenCommentaryController) notifyConsumed(dropped bool) {
	if dropped && c.onFrameConsumed != nil {
		c.onFrameConsumed()
	}
}

func (c *mobileScreenCommentaryController) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.mu.Unlock()
	c.lifeCancel()
	c.beginStop(0)
}

func (c *mobileScreenCommentaryController) OnCapabilitiesChanged() {
	if c != nil && !c.isEnabled() {
		c.beginStop(0)
	}
}

// beginStop seals the current look synchronously, even on the engine thread.
// Only StopSession waits. A retry uses the same projection epoch, with a new
// attempt pointer so a delayed callback cannot complete the retry.
func (c *mobileScreenCommentaryController) beginStop(expected uint64) *projectionStop {
	c.mu.Lock()
	if expected != 0 && c.generation != expected {
		c.mu.Unlock()
		return nil
	}
	if prev := c.stop; prev != nil && (!prev.finished || prev.released) {
		c.mu.Unlock()
		return prev
	}
	dropped, busy := false, false
	if c.stop == nil {
		dropped, busy = c.invalidateLocked()
	}
	epoch := c.epoch
	if c.media != nil {
		c.media.Stop(c.screenLease)
	}
	op := &projectionStop{started: c.nowFn(), done: make(chan struct{}), reason: "stopping"}
	c.stop = op
	c.stopPlaybackLocked()
	if busy && c.setOverlayBusy != nil {
		c.setOverlayBusy(false)
	}
	if c.setOverlayProj != nil {
		c.setOverlayProj(true)
	}
	c.mu.Unlock()
	c.notifyConsumed(dropped)

	const timeout = projectionStopTimeout
	c.mu.Lock()
	if c.stop != op || op.finished {
		c.mu.Unlock()
		return op
	}
	op.timer = time.AfterFunc(timeout, func() { c.completeStop(op, projectionReceipt{Reason: "timeout"}, false) })
	c.mu.Unlock()
	if c.callHost == nil {
		c.completeStop(op, projectionReceipt{Reason: "host_unavailable"}, false)
		return op
	}
	c.callHost("screen.stopSession", projectionReceipt{Epoch: epoch}, timeout, func(raw []byte, err error) {
		var r projectionReceipt
		switch {
		case err != nil:
			r.Reason = "host_error"
			if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
				r.Reason = "timeout"
			}
		case json.Unmarshal(raw, &r) != nil:
			r = projectionReceipt{Reason: "invalid_receipt"}
		case r.Epoch != 0 && epoch != 0 && r.Epoch != epoch:
			r = projectionReceipt{Reason: "stale_receipt"}
		default:
			// Explicit negatives override all positive evidence. A missing bool
			// must never be interpreted as alpha6's explicit sessionActive=false.
			released := (r.SessionActive == nil || !*r.SessionActive) && (r.Released == nil || *r.Released) && (r.Released != nil || r.SessionActive != nil)
			c.completeStop(op, r, released)
			return
		}
		c.completeStop(op, r, false)
	})
	return op
}

func (c *mobileScreenCommentaryController) completeStop(op *projectionStop, r projectionReceipt, released bool) {
	c.mu.Lock()
	lateConfirmation := released && !op.released && op.reason == "timeout"
	if c.stop != op || (op.finished && !lateConfirmation) {
		c.mu.Unlock()
		return
	}
	c.finishStopLocked(op, r, released)
	c.mu.Unlock()
	if !released {
		if r.Reason == host.ScreenCaptureErrTimeout {
			diag.Warn("screen", "timeout")
		} else {
			diag.Warn("screen", "unavailable")
		}
	}
}

func (c *mobileScreenCommentaryController) finishStopLocked(op *projectionStop, r projectionReceipt, released bool) {
	if op.timer != nil {
		op.timer.Stop()
	}
	op.released = released
	op.reason = strings.TrimSpace(r.Reason)
	if released {
		if op.reason == "" {
			op.reason = "stopped"
		}
		c.releaseScreenLocked()
		c.sessionActive = false
		c.sessionExpiresAt = ""
		if c.emitEvent != nil && !c.closed {
			c.emitEvent("screen.sessionEnded", map[string]any{"reason": op.reason, "epoch": c.epoch, "released": true})
		}
	} else {
		if op.reason == "" {
			op.reason = "release_unconfirmed"
		}
		if r.SessionExpiresAt != "" {
			c.sessionExpiresAt = r.SessionExpiresAt
		}
	}
	if c.setOverlayProj != nil {
		c.setOverlayProj(!released)
	}
	if !op.finished {
		op.finished = true
		close(op.done)
	}
}

func (c *mobileScreenCommentaryController) StopSession() host.MobileScreenStatusResult {
	if c == nil {
		return host.MobileScreenStatusResult{}
	}
	op := c.beginStop(0)
	<-op.done
	return c.snapshot()
}

func (c *mobileScreenCommentaryController) HandleSessionEnded(reason string) {
	c.handleProjectionEnded(projectionReceipt{Reason: reason})
}

func (c *mobileScreenCommentaryController) handleProjectionEnded(r projectionReceipt) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.media != nil && r.Epoch != 0 {
		if l, _ := c.media.Current("screen"); l.Owner == "capture" && l.SessionID == fmt.Sprint(r.Epoch) {
			if r.Released != nil && *r.Released && (r.SessionActive == nil || !*r.SessionActive) {
				c.media.Released(l)
			}
			c.mu.Unlock()
			return
		}
	}
	if (c.media != nil && r.Epoch == 0) || c.closed || (r.Epoch != 0 && r.Epoch != c.epoch) || (c.stop != nil && c.stop.released) {
		c.mu.Unlock()
		return
	}
	// The default one-shot tears down immediately after handing off its
	// authorized frame. This is not a revocation of the commentary itself.
	if r.Reason == "single_shot_done" && c.stop == nil && (r.Released == nil || *r.Released) {
		if r.Epoch == c.epoch && r.Released != nil && (r.SessionActive == nil || !*r.SessionActive) {
			c.releaseScreenLocked()
		}
		c.mu.Unlock()
		return
	}
	// Legacy unsolicited events have no identity. After reopening, corroborate
	// them with a fresh status read instead of clearing a new active projection.
	if r.Epoch == 0 && c.reopened {
		gen := c.generation
		active := c.stop == nil && c.sessionActive && !c.busy && !c.tagged
		c.mu.Unlock()
		if active {
			go c.refreshStatus(gen)
		}
		return
	}
	if c.stop == nil && !c.busy && !c.sessionActive && c.ack == nil && c.pendingFrame == nil {
		c.mu.Unlock()
		return
	}
	dropped, busy := false, false
	if c.stop == nil {
		dropped, busy = c.invalidateLocked()
		c.stopPlaybackLocked()
		c.stop = &projectionStop{done: make(chan struct{})}
	}
	released := (r.Released == nil || *r.Released) && (r.SessionActive == nil || !*r.SessionActive) && (c.media == nil || r.Released != nil || r.SessionActive != nil)
	c.finishStopLocked(c.stop, r, released)
	if busy && c.setOverlayBusy != nil {
		c.setOverlayBusy(false)
	}
	c.mu.Unlock()
	c.notifyConsumed(dropped)
}

func (c *mobileScreenCommentaryController) releaseScreenLocked() {
	if c.media != nil {
		c.media.Released(c.screenLease)
	}
}

func (c *mobileScreenCommentaryController) setSessionState(active bool, expiresAt string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop == nil {
		c.setProjectionLocked(active, expiresAt)
	}
}

func (c *mobileScreenCommentaryController) setProjectionLocked(active bool, expiresAt string) {
	c.sessionActive = active
	c.sessionExpiresAt = strings.TrimSpace(expiresAt)
	if c.setOverlayProj != nil {
		c.setOverlayProj(active)
	}
}

func (c *mobileScreenCommentaryController) Status() host.MobileScreenStatusResult {
	if c == nil {
		return host.MobileScreenStatusResult{Reason: "仅 Android 端支持按需单帧看屏点评"}
	}
	c.mu.Lock()
	gen := c.generation
	poll := !c.closed && !c.busy && c.stop == nil
	c.mu.Unlock()
	if poll && c.isSupported() {
		c.refreshStatus(gen)
	}
	return c.snapshot()
}

func (c *mobileScreenCommentaryController) refreshStatus(gen uint64) {
	if c.callHost == nil {
		return
	}
	done := make(chan projectionReceipt, 1)
	c.callHost("screen.status", nil, 2500*time.Millisecond, func(raw []byte, err error) {
		var r projectionReceipt
		if err != nil || json.Unmarshal(raw, &r) != nil {
			r = projectionReceipt{}
		}
		select {
		case done <- r:
		default:
		}
	})
	select {
	case r := <-done:
		c.mu.Lock()
		if gen != c.generation || c.stop != nil || c.busy || r.SessionActive == nil || (r.Epoch != 0 && c.epoch != 0 && r.Epoch != c.epoch) {
			c.mu.Unlock()
			return
		}
		if r.Epoch != 0 && *r.SessionActive {
			c.epoch = r.Epoch
			c.tagged = true
		}
		dropped := false
		if !*r.SessionActive && (r.Released == nil || *r.Released) {
			c.releaseScreenLocked()
		}
		if c.sessionActive && !*r.SessionActive {
			dropped, _ = c.invalidateLocked()
			c.stopPlaybackLocked()
		}
		c.setProjectionLocked(*r.SessionActive, r.SessionExpiresAt)
		c.mu.Unlock()
		c.notifyConsumed(dropped)
	case <-time.After(3 * time.Second):
	}
}

func (c *mobileScreenCommentaryController) snapshot() host.MobileScreenStatusResult {
	supported, enabled := c.isSupported(), c.isEnabled()
	c.mu.Lock()
	expired := c.pendingFrame != nil && !c.nowFn().Before(c.pendingExpiresAt)
	if expired {
		c.clearPendingFrameLocked()
	}
	out := host.MobileScreenStatusResult{
		Supported: supported, Enabled: enabled, Busy: c.busy, Epoch: c.epoch,
		SessionActive: c.sessionActive, SessionExpiresAt: c.sessionExpiresAt,
		KeepSession: c.keepSession, SessionTTLSec: c.sessionTTLSec, HasPendingFrame: c.pendingFrame != nil,
	}
	if c.lastResult != nil {
		cp := *c.lastResult
		out.LastResult = &cp
	}
	if op := c.stop; op != nil {
		released := op.released
		out.Released = &released
		out.Stopping = !op.finished
		out.ReleaseUnconfirmed = op.finished && !released
		out.StopReason = op.reason
		if out.Stopping && c.nowFn().Sub(op.started) >= 2*time.Second {
			out.StopReason = "awaiting_release"
		}
		out.SessionActive = !released // alpha6 UI keeps the retry button available
	}
	c.mu.Unlock()
	c.notifyConsumed(expired)
	switch {
	case out.ReleaseUnconfirmed:
		out.Reason = "投屏清理未确认，请再次停止后重试"
	case out.Stopping:
		out.Reason = "投屏停止中，正在等待宿主释放"
	case !supported:
		out.Reason = "仅 Android 端（含原生宿主）支持「看看这条」按需单帧截屏点评"
	case !enabled:
		out.Reason = "尚未开启「看看这条」单帧看屏开关"
	}
	return out
}
