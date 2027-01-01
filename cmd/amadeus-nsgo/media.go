package main

import (
	"context"
	"errors"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

func (h *ScopeHost) emitMediaStop(l appserver.Lease) {
	h.mu.RLock()
	emit := h.mediaEvent
	h.mu.RUnlock()
	if emit != nil {
		emit("media.stop", l)
	}
}

// Only a confirmed Web process exit after detach and writer drain proves
// that the old MediaStreamTracks are gone. A probe timeout is insufficient.
func (h *ScopeHost) releaseExitedWebProcess() {
	for _, resource := range []string{"mic", "camera"} {
		if l, _ := h.media.Current(resource); l.Owner == "web" {
			h.media.Released(l)
		}
	}
}

func (h *ScopeHost) stopMedia() {
	h.media.StopAll()
	h.mu.RLock()
	c := h.mobileScreenCtrl
	h.mu.RUnlock()
	if c != nil {
		c.mu.Lock()
		active := c.busy || c.sessionActive || c.pendingFrame != nil || c.ack != nil
		gen := c.generation
		c.mu.Unlock()
		if active {
			c.beginStop(gen)
		}
	}
}

func (h *ScopeHost) mediaStartContext(q host.MediaRequest) context.Context {
	if q.StartContext != nil {
		return q.StartContext
	}
	return h.media.StartContext()
}

func (h *ScopeHost) checkCaptureGrant(resource string) error {
	if h.hasPermissionBridge() {
		state, _ := h.legacyGrant(permissionAlias(resource), false)
		if state != "granted" && state != "not-gated" {
			return errors.New("采集权限未确认，请重新授权")
		}
	}
	return nil
}

func (h *ScopeHost) MediaCommand(op string, q host.MediaRequest) (any, error) {
	if op != "media.check" && h.contacts != nil {
		defer func() { go h.syncContactBusy() }()
	}
	if (q.Resource != "mic" && q.Resource != "camera") || len(q.SessionID) > 128 || q.SessionID == "" {
		return nil, appserver.ErrMediaBusy
	}
	if op == "media.acquire" {
		start := h.mediaStartContext(q)
		if err := h.checkCaptureGrant(q.Resource); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(start, 2*time.Second)
		defer cancel()
		return h.media.Acquire(ctx, q.Resource, "web", q.SessionID, time.Now().Add(8*time.Hour), h.emitMediaStop)
	}
	l, live := h.media.Current(q.Resource)
	if l.Owner != "web" || l.SessionID != q.SessionID || l.Epoch != q.Epoch {
		return false, nil
	}
	if op == "media.check" {
		if live && h.checkCaptureGrant(q.Resource) != nil {
			h.media.Stop(l)
			return false, nil
		}
		current, ok := h.media.Current(q.Resource)
		return ok && current == l, nil
	}
	if !q.Released {
		h.media.Stop(l)
		return false, nil
	}
	return h.media.Released(l), nil
}

func (h *ScopeHost) AudioBgActivateCapture() (host.AudioBgStatus, error) {
	return h.AudioBgCommand("audioBg.activateCapture", host.MediaRequest{SessionID: "audioBg"})
}

// A cancellation may be queued before activation returns its epoch. Match
// that cancellation by session, and require both fields once known.
func (h *ScopeHost) AudioBgCommand(op string, req host.MediaRequest) (host.AudioBgStatus, error) {
	start := h.mediaStartContext(req)
	h.audioMu.Lock()
	defer h.audioMu.Unlock()
	if len(req.SessionID) > 128 || req.SessionID == "" {
		return host.AudioBgStatus{}, appserver.ErrMediaBusy
	}
	if op != "audioBg.activateCapture" {
		if h.lastAudio.Epoch != 0 && (req.SessionID != h.lastAudio.SessionID || req.Epoch != 0 && req.Epoch != h.lastAudio.Epoch) {
			return host.AudioBgStatus{}, nil
		}
		return h.releaseNative(op == "audioBg.stopBackground")
	}
	var out host.AudioBgStatus
	if start.Err() != nil {
		return out, appserver.ErrMediaBusy
	}
	if !h.HasAndroidHost() {
		return out, errors.New("录音服务不可用")
	}
	if err := h.checkCaptureGrant("mic"); err != nil {
		return out, err
	}
	if l, live := h.media.Current("mic"); l.Owner == "native" {
		if live && l.SessionID == req.SessionID {
			return h.AudioBgGetStatus()
		}
		if _, err := h.releaseNative(false); err != nil {
			return out, err
		}
	}
	ctx, cancel := context.WithTimeout(start, 2*time.Second)
	defer cancel()
	l, err := h.media.Acquire(ctx, "mic", "native", req.SessionID, time.Now().Add(8*time.Hour), func(old appserver.Lease) {
		h.audioMu.Lock()
		defer h.audioMu.Unlock()
		if current, _ := h.media.Current("mic"); current == old {
			_, _ = h.releaseNative(false)
			h.emitMediaStop(old)
		}
	})
	if err != nil {
		return out, err
	}
	h.lastAudio = l
	err = h.callAndroidHost("audioBg.activateCapture", l, &out)
	current, live := h.media.Current("mic")
	if err != nil || !live || current != l || out.Epoch != l.Epoch || !out.Capturing {
		h.media.Stop(l)
		_, _ = h.releaseNative(false)
		if err == nil {
			err = appserver.ErrMediaBusy
		}
		return host.AudioBgStatus{}, err
	}
	return out, nil
}

func (h *ScopeHost) AudioBgStopBackground() (host.AudioBgStatus, error) {
	h.audioMu.Lock()
	defer h.audioMu.Unlock()
	return h.releaseNative(true)
}
func (h *ScopeHost) AudioBgDeactivateCapture() (host.AudioBgStatus, error) {
	h.audioMu.Lock()
	defer h.audioMu.Unlock()
	return h.releaseNative(false)
}

// The foreground flag drops before AudioRecord.release. Require both the
// worker barrier and a fresh status for the same recording generation.
func (h *ScopeHost) releaseNative(stop bool) (host.AudioBgStatus, error) {
	var out host.AudioBgStatus
	l, _ := h.media.Current("mic")
	if l.Owner == "native" {
		h.media.Stop(l)
	} else {
		l = appserver.Lease{}
	}
	if !h.HasAndroidHost() {
		if l.Epoch != 0 {
			return out, appserver.ErrMediaBusy
		}
		return out, nil
	}
	method := "audioBg.deactivateCapture"
	if stop {
		method = "audioBg.stopBackground"
	}
	if err := h.callAndroidHost(method, l, &out); err != nil {
		diag.Warn("bridge", "unavailable")
		return out, err
	}
	status, err := h.AudioBgGetStatus()
	if err != nil || !audioReleased(l, out, status) {
		diag.Warn("bridge", "unavailable")
		return out, appserver.ErrMediaBusy
	}
	if l.Epoch != 0 {
		h.media.Released(l)
	}
	return status, nil
}
func audioReleased(l appserver.Lease, receipt, status host.AudioBgStatus) bool {
	for _, s := range []host.AudioBgStatus{receipt, status} {
		if s.Capturing || s.Released == nil || !*s.Released || l.Epoch != 0 && s.Epoch != l.Epoch {
			return false
		}
	}
	return true
}
