package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// These requests originate on the engine. A notification may answer later,
// even after a second Activity has attached to the same engine.
func (c *mobilePetOverlayController) requestID() string {
	c.requests++
	return fmt.Sprintf("%d-%d-%d", c.nowFn().UnixNano(), c.epoch, c.requests)
}

const passiveDuration = 30 * time.Second

func (c *mobilePetOverlayController) notifyOverlayHost(method, reason string) {
	if c.callHost != nil && !c.cx.Disposed() {
		c.callHost(method, map[string]any{"epoch": c.epoch, "reason": reason}, time.Second, func([]byte, error) {})
	}
}

func (c *mobilePetOverlayController) restorePassive(epoch uint64) {
	if c.cx.Disposed() || epoch != c.epoch || c.desired != "passive" {
		return
	}
	if c.hiddenForCapture {
		// A stalled capture must not extend click-through or reveal a capture frame.
		c.failWindow(c.win, core.OverlayEndFailed, "failed")
		return
	}
	c.SetPassiveOnEngine(false)
}

func (c *mobilePetOverlayController) reportMode(epoch uint64) {
	if epoch != c.epoch || c.actual == "" || c.passiveStop != nil || c.passiveDeadline != nil {
		return
	}
	deadline := c.cx.Now().Add(passiveDuration)
	if c.actual == "passive" {
		c.cx.Run(func() {
			c.passiveStop = c.cx.AfterFunc(passiveDuration, func() { c.restorePassive(epoch) })
		})
	}
	if c.callHost == nil {
		return
	}
	c.callHost("overlay.mode", map[string]any{"mode": c.actual, "epoch": epoch, "surfaceId": overlaySurfaceID(c.win)}, time.Second, func(data []byte, err error) {
		if c.cx.Disposed() || c.epoch != epoch || err != nil {
			return
		}
		var status struct{ Recovery, Recording, Bound bool }
		if json.Unmarshal(data, &status) != nil {
			return
		}
		c.boundControls = c.boundControls || status.Bound
		c.recordingSig.Set(status.Recording)
		if status.Recovery && c.passiveStop != nil {
			c.passiveStop()
			c.passiveStop = nil
			// The host now owns recovery. Guard against a lost timeout without
			// extending the original deadline by the round-trip latency.
			if !c.boundControls {
				// Legacy notification-only hosts have no epoch or timeout event.
				deadline = deadline.Add(2 * time.Second)
			}
			c.cx.Run(func() {
				c.passiveDeadline = c.cx.AfterFunc(max(0, deadline.Sub(c.cx.Now())), func() { c.restorePassive(epoch) })
			})
		}
	})
}

func (c *mobilePetOverlayController) showPermissionFailure(p core.OverlayPermission) {
	c.epoch++
	c.retryEpoch = c.epoch
	c.notifyOverlayHost("overlay.failure", mapOverlayPermissionString(p))
}

// Only the visible failure card can request a retry. Re-probe without opening
// settings. Stopping or starting another task invalidates the permission reply.
func (c *mobilePetOverlayController) retryOverlay(epoch uint64) {
	if c.retryEpoch != epoch || epoch == 0 || c.permissionPending || c.desired != "" {
		return
	}
	c.permissionSeq++
	seq := c.permissionSeq
	c.permissionPending = true
	mobile.OverlayPermission(c.cx, func(p core.OverlayPermission) {
		if c.cx.Disposed() || seq != c.permissionSeq || epoch != c.epoch {
			return
		}
		c.permissionPending = false
		c.updatePermission(p)
		if p != core.OverlayGranted {
			c.notifyOverlayHost("overlay.failure", mapOverlayPermissionString(p))
			return
		}
		c.mu.Lock()
		c.prefs.Enabled = true
		c.savePrefsLocked()
		c.mu.Unlock()
		c.openOverlayOnEngine()
	})
}

// The native service and the foreground web recorder have different
// owners. A blind toggleListen could start another recording on a stale
// status, so take the user to the owning page for a foreground recording.
func (c *mobilePetOverlayController) recording() bool {
	return c.recordingSig.Get() || c.hub != nil && c.hub.Signal() != nil && c.hub.Signal().Get().Recording
}

func (c *mobilePetOverlayController) stopRecording() {
	if !c.recordingSig.GetUntracked() || c.callHost == nil {
		if c.hub != nil && c.hub.Snapshot().InCall {
			c.openMainRouteOnEngine("/voice")
		} else {
			c.openMainChatOnEngine()
		}
		return
	}
	epoch := c.epoch
	c.callHost("audioBg.deactivateCapture", map[string]any{"requestId": c.requestID()}, 3*time.Second, func(_ []byte, err error) {
		if epoch != c.epoch {
			return
		}
		if err == nil {
			c.recordingSig.Set(false)
		} else {
			c.panelErrorSig.Set("请打开通话页停止录音")
		}
	})
}

func (c *mobilePetOverlayController) startRealtimeFromOverlayOnEngine() {
	if c.voiceID != "" {
		return
	}
	id := c.requestID()
	c.voiceID = id
	if c.callHost == nil {
		c.voiceID = ""
		c.panelErrorSig.Set("请打开应用进入通话页")
		return
	}
	c.callHost("overlay.voice", map[string]any{"requestId": id}, 3*time.Second, func(raw []byte, err error) {
		if id != c.voiceID {
			return
		}
		var status struct{ State string }
		if err != nil || json.Unmarshal(raw, &status) != nil {
			status.State = "blocked"
		}
		c.finishVoice(id, status.State)
	})
}

func (c *mobilePetOverlayController) finishVoice(id, state string) {
	if id == "" || id != c.voiceID {
		return
	}
	if c.voiceStop != nil {
		c.voiceStop()
		c.voiceStop = nil
	}
	if state == "pending" {
		c.panelErrorSig.Set("请点击通知返回应用继续通话")
		c.cx.Run(func() {
			c.voiceStop = c.cx.AfterFunc(30*time.Second, func() {
				if c.voiceID == id {
					c.finishVoice(id, "blocked")
				}
			})
		})
		return
	}
	c.voiceID = ""
	if state != "ready" {
		if state == "microphone" {
			c.openMainRouteOnEngine("/voice")
			c.showLocalBubbleOnEngine("请在通话页允许麦克风后重试", "shy", 5*time.Second, true)
		} else {
			c.panelErrorSig.Set("请打开应用进入通话页，检查后台弹出权限")
		}
		return
	}
	c.openMainRouteOnEngine("/voice")
	if c.emitEvent != nil {
		c.emitEvent("pet.quickAction", map[string]any{"action": "startRealtime", "source": "overlay", "requestId": id})
	}
}

// Run UsageStats and the live sensitive-app gate before hiding anything.
// The existing capture manager checks again before and after acquisition.
func (c *mobilePetOverlayController) prepareCapture(ctx context.Context) (func(), error) {
	if c.callHost == nil {
		return nil, mapAndroidCaptureError(host.ScreenCaptureErrUnsupported, "宿主未就绪")
	}
	result := make(chan error, 1)
	c.callHost("overlay.captureCheck", nil, 2*time.Second, func(raw []byte, err error) {
		var check struct {
			Allowed       bool
			Code, Message string
		}
		if err != nil || json.Unmarshal(raw, &check) != nil {
			result <- mapAndroidCaptureError(host.ScreenCaptureErrInternal, "无法核对前台应用")
			return
		}
		if !check.Allowed {
			result <- mapAndroidCaptureError(check.Code, check.Message)
			return
		}
		result <- nil
	})
	select {
	case err := <-result:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return c.hideForCapture(ctx)
}

// Tokens are verified on Android. Also drop replays at the engine boundary,
// including a late close delivered after the next overlay has opened.
func (c *mobilePetOverlayController) handleHostControl(data any) {
	event, ok := data.(map[string]any)
	if !ok {
		return
	}
	action, _ := event["action"].(string)
	id, _ := event["requestId"].(string)
	if action == "voice" {
		state, _ := event["state"].(string)
		c.finishVoice(id, state)
		return
	}
	if action == "recording" {
		recording, _ := event["active"].(bool)
		c.recordingSig.Set(recording)
		return
	}
	name, _ := event["epoch"].(string)
	epoch, err := strconv.ParseUint(name, 10, 64)
	if err != nil || epoch != c.epoch {
		// Legacy controls have no epoch. Never accept unbound control events
		// from a host that has negotiated epoch support.
		if c.boundControls || event["epoch"] != nil || (action != "restore" && action != "close") {
			return
		}
	}
	switch action {
	case "interrupt":
		if c.cancelGesture != nil {
			c.cancelGesture()
		}
		return
	case "retry":
		c.retryOverlay(epoch)
		return
	case "unreachable":
		if c.desired == "passive" {
			c.failWindow(c.win, core.OverlayEndFailed, "notification")
		}
		return
	case "timeout":
		c.restorePassive(epoch)
		return
	case "trace":
		if row := c.trace.current(epoch); row != nil {
			down, _ := event["down"].(float64)
			sent, _ := event["event"].(float64)
			if down > 0 && down <= 1<<31 && sent >= 0 && sent <= 1<<31 {
				row.down = max(row.down, uint32(down))
				row.event = max(row.event, uint32(sent))
			}
		}
		return
	}
	if id == "" || len(id) > 128 || c.desired == "" || (action != "restore" && action != "close") {
		return
	}
	for _, previous := range c.controlIDs {
		if previous == id {
			return
		}
	}
	c.controlIDs[c.controlIndex] = id
	c.controlIndex = (c.controlIndex + 1) % len(c.controlIDs)
	switch action {
	case "restore":
		c.restorePassive(c.epoch)
	case "close":
		c.closeOverlayOnEngine(true, true)
	}
	if c.onCapsChanged != nil {
		c.onCapsChanged()
	}
}
