package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// These requests originate on the engine. A notification may answer later,
// even after a second Activity has attached to the same engine.
func (c *mobilePetOverlayController) requestID() string {
	c.requests++
	return fmt.Sprintf("%d-%d-%d", c.nowFn().UnixNano(), c.epoch, c.requests)
}

func (c *mobilePetOverlayController) reportMode(epoch uint64) {
	if c.actual == "passive" {
		c.cx.Run(func() {
			c.passiveStop = c.cx.AfterFunc(30*time.Second, func() {
				if c.epoch == epoch && c.desired == "passive" {
					c.SetPassiveOnEngine(false)
				}
			})
		})
	}
	if c.callHost == nil {
		return
	}
	c.callHost("overlay.mode", map[string]any{"mode": c.actual, "epoch": epoch}, time.Second, func(data []byte, err error) {
		if c.epoch != epoch || err != nil {
			return
		}
		var status struct{ Recovery, Recording bool }
		if json.Unmarshal(data, &status) != nil {
			return
		}
		c.recordingSig.Set(status.Recording)
		if status.Recovery && c.passiveStop != nil {
			c.passiveStop()
			c.passiveStop = nil
		}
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
	if state == "pending" {
		c.panelErrorSig.Set("请点击通知返回应用继续通话")
		c.cx.Run(func() {
			c.cx.AfterFunc(30*time.Second, func() {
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
	if id == "" || c.desired == "" || (action != "restore" && action != "close") {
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
		c.SetPassiveOnEngine(false)
	case "close":
		c.closeOverlayOnEngine(true, true)
	}
	if c.onCapsChanged != nil {
		c.onCapsChanged()
	}
}
