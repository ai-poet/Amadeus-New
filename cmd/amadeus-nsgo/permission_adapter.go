package main

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
)

type permissionAdapter struct {
	h       *ScopeHost
	changes chan host.GrantState
}

func (p *permissionAdapter) Changes() <-chan host.GrantState { return p.changes }
func (h *ScopeHost) hasPermissionBridge() bool {
	nb := h.getNativeBridge()
	return nb != nil && nb.HostPermissionsV1()
}

// Adapt the original onboarding and notification operations to the same
// Activity queue. They grant OS access only, independent of agent policy.
func (h *ScopeHost) legacyGrant(name string, request bool) (string, bool) {
	if !h.hasPermissionBridge() {
		return "", false
	}
	k := name
	switch name {
	case "microphone":
		k = "mic"
	case "notifications":
		k = "notification.post"
	case "camera", "location":
	default:
		return "", false
	}
	a := permissionAdapter{h: h}
	var g host.GrantState
	var err error
	if request {
		id, _ := host.NewToken()
		g, err = a.Request(context.Background(), k, id)
	} else {
		var items []host.GrantState
		items, err = a.Probe(context.Background(), []string{k})
		if len(items) == 1 {
			g = items[0]
		}
	}
	if err != nil || g.State == "" || g.Reason == "timeout" || g.Reason == "no_turn" {
		return "unknown", true
	}
	if g.State == "blocked" {
		g.State = "denied"
	}
	if g.State == "prompt" {
		g.State = "not-asked"
	}
	h.setCachedPerm(name, g.State)
	return g.State, true
}

func permissionAlias(k string) string {
	switch k {
	case "mic":
		return "microphone"
	case "notification.post":
		return "notifications"
	case "usage":
		return "usageStats"
	}
	return k
}
func (p *permissionAdapter) Probe(ctx context.Context, keys []string) ([]host.GrantState, error) {
	h := p.h
	if h.HasAndroidHost() {
		if !h.hasPermissionBridge() {
			return nil, nil
		}
		var out struct {
			Items []host.GrantState `json:"items"`
		}
		err := h.callAndroidHost("permissions.probe/v1", map[string]any{"keys": keys}, &out)
		if err == nil {
			for _, g := range out.Items {
				h.setCachedPerm(permissionAlias(g.Key), g.State)
			}
		}
		return out.Items, err
	}
	var out []host.GrantState
	for _, k := range keys {
		state := "unknown"
		switch k {
		case "mic", "camera", "location", "notification.post":
			if s, err := h.PermissionStatus(permissionAlias(k)); err == nil {
				state = s
			}
		case "screenRecording":
			if runtime.GOOS == "darwin" {
				state, _ = h.PermissionStatus(k)
			} else if h.ScreenCaptureSupported() {
				state = "prompt"
			}
		case "accessibility", "notification.listen", "shizuku":
			state = "unavailable"
		}
		g := host.GrantFor(k, state)
		if k == "screenRecording" && g.State == "prompt" {
			g.Route = "manual"
		}
		out = append(out, g)
	}
	return out, nil
}

// Detach this task from the Activity queue if its continuation is revoked.
// A merged turn can still have other interested callers.
func (p *permissionAdapter) cancelOnRevoke(ctx context.Context, key, id string) func() bool {
	return context.AfterFunc(ctx, func() {
		_ = p.h.callAndroidHost("permissions.cancel/v1", map[string]string{"key": key, "requestId": id}, nil)
	})
}

func (p *permissionAdapter) Request(ctx context.Context, k, id string) (host.GrantState, error) {
	if p.h.HasAndroidHost() {
		var out host.GrantState
		defer p.cancelOnRevoke(ctx, k, id)()
		err := p.h.callAndroidContext(ctx, "permissions.request/v1", map[string]any{"key": k, "requestId": id}, &out)
		if out.Key != k && err == nil {
			err = errors.New("missing permission response")
		}
		return out, err
	}
	s, err := p.h.RequestPermission(permissionAlias(k))
	return host.GrantFor(k, s), err
}
func (p *permissionAdapter) OpenSettings(ctx context.Context, k string) (bool, error) {
	if p.h.HasAndroidHost() {
		var out struct {
			Opened bool   `json:"opened"`
			Reason string `json:"reason"`
		}
		id, _ := host.NewToken()
		defer p.cancelOnRevoke(ctx, k, id)()
		err := p.h.callAndroidContext(ctx, "permissions.openSettings/v1", map[string]string{"key": k, "requestId": id}, &out)
		switch out.Reason {
		case "timeout":
			return false, context.DeadlineExceeded
		case "no_turn":
			return false, host.ErrNoTurn
		}
		return out.Opened, err
	}
	return p.h.OpenPermissionSettings(permissionAlias(k))
}

func (h *ScopeHost) ReadSummary(fields []string) map[string]any {
	var out map[string]any
	if h.hasPermissionBridge() {
		_ = h.callAndroidHost("device.summary/v1", map[string]any{"fields": fields}, &out)
	}
	return out
}

func (h *ScopeHost) setupBroker(ctx context.Context, reg *mcp.Registry, emit func(string, any), pet bool) {
	adapter := &permissionAdapter{h, make(chan host.GrantState, 1)}
	h.permissionEvents = adapter.changes
	h.requestDecision = func(data any) { emit("ability.request", data) }
	h.broker = host.NewPermissionBroker(host.CurrentPlatform(), adapter, func(id string) bool {
		switch id {
		case "realtime.voice", "vision.video", "notify.voice":
			h.mu.RLock()
			defer h.mu.RUnlock()
			if id == "notify.voice" {
				return !h.ttsUnavailable
			}
			return !h.voiceUnavailable
		case "screen.look", "screen.session":
			return h.ScreenCaptureSupported()
		case "pet.touch", "pet.overlay":
			return pet
		case "video.watch", "pip.video":
			return h.hasPermissionBridge()
		}
		return true
	}, func(id, reason string) {
		if reason == "policy" || reason == "profile" {
			if id == "memory.local" || id == "" {
				if s := h.profiles.current.Load(); s != nil {
					s.grant.Store(nil)
				}
			}
			if id == "" || id == "realtime.voice" || id == "vision.video" || id == "vision.camera" {
				h.stopMedia()
			}
			if reason == "profile" || id == "notify.voice" || id == "call.incoming" || id == "notify.send" || id == "reminder.local" {
				h.revokeQuotes()
			}
			if id == "video.watch" || id == "" {
				_, _ = h.VideoWatchLease(0)
			}
			if id == "screen.session" || id == "screen.look" || id == "" {
				_, _ = h.StopMobileScreenSession()
			}
		}
		ids := []string{}
		if id != "" {
			ids = append(ids, id)
		}
		emit("ability.changed", map[string]any{"revision": h.broker.Revision(), "ids": ids, "reason": reason})
		emit("system.capabilities", map[string]bool{"changed": true})
		emit("notifications/tools/updated", map[string]any{})
		reg.Refresh()
	})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-adapter.Changes():
				// Re-probe on Android AppOps changes, including revocation
				// while a foreground service is still running.
				if h.hasPermissionBridge() {
					_, _ = h.broker.ProbeMany(ctx, []string{"mic", "camera", "notification.post"})
				}
				h.broker.Invalidate("permissions")
			}
		}
	}()
}
func (h *ScopeHost) startPermissionSession(ev appserver.BackendChangedEvent) {
	h.mu.Lock()
	h.voiceUnavailable = ev.Kind != "" && !ev.SupportsVoiceInput
	h.ttsUnavailable = ev.Kind != "" && !ev.SupportsTTS
	server := h.server
	h.mu.Unlock()
	endpoint := ""
	if ev.Mode == appserver.BackendModeCloud && server != nil {
		endpoint = server.BackendNamespace()
	}
	if err := h.broker.BeginBackendSession(ev.ProfileID, h.policyDir, ev.Mode, endpoint); err != nil {
		diag.Warn("permission", "settings_read_failed")
	}
}
func (h *ScopeHost) registerSummary(reg *mcp.Registry) {
	reg.Register(mcp.Tool{Name: "self.device.summary", Description: "按需读取本机平台、系统大版本、电量、充电状态或剩余字节。fields 从 platform、osMajor、batteryPct、charging、freeBytes 选择。", InputSchema: json.RawMessage(`{"type":"object","properties":{"fields":{"type":"array","items":{"type":"string"}}},"required":["fields"]}`)}, mcp.GateFunc(func() bool { return h.broker.Discoverable("device.summary") }), func(ctx context.Context, args json.RawMessage) (mcp.CallToolResult, error) {
		var q host.DeviceQuery
		if json.Unmarshal(args, &q) != nil {
			q.Fields = nil
		}
		q.RequestID, _ = host.NewToken()
		result := h.broker.Summary(ctx, q, h)
		if result.Error != nil && result.Error.Reason == "confirm" && h.requestDecision != nil {
			// Summary already validated the whitelist and bound this exact query.
			bound, _ := json.Marshal(map[string]any{"fields": q.Fields})
			o, err := h.broker.Prepare(ctx, host.Invocation{RequestID: q.RequestID, Ability: "device.summary", Operation: "read", Args: bound})
			if err == nil && o.Reason == "confirm" {
				defer h.authorizing()()
				h.requestDecision(map[string]any{"operation": "self.device.summary", "target": strings.Join(q.Fields, ", "), "outcome": o})
				consent, err := h.broker.AwaitDecision(ctx, o.ContinuationID)
				if err == nil && consent.State == "ready" && ctx.Err() == nil {
					result = h.broker.Summary(ctx, q, h)
				} else {
					result.Error.Reason = "dialog_denied"
				}
			}
		}
		data, _ := json.Marshal(result)
		return mcp.NewTextResult(string(data), !result.OK), nil
	})
}

// A model can propose a task. Only the local WebView may resolve its card.
func (h *ScopeHost) prepareTool(ctx context.Context, name string, args json.RawMessage) (mcp.CallToolResult, bool) {
	var id, op string
	switch name {
	case "self.screen.capture":
		id, op = "screen.look", "capture"
	case "self.reminder.cancel":
		id, op = "reminder.local", "delete"
	case "self.reminder.create":
		id, op = "reminder.local", "create"
	case "self.reminder.list":
		id, op = "reminder.local", "list"
	default:
		return mcp.CallToolResult{}, true
	}
	requestID, _ := host.NewToken()
	in := host.Invocation{RequestID: requestID, Ability: id, Operation: op, Args: args}
	out, err := h.broker.Prepare(ctx, in)
	if err != nil {
		return mcp.NewTextResult("无法核对权限", true), false
	}
	if out.State == "pending_user" && out.Reason == "confirm" && h.requestDecision != nil {
		// Only send a bounded target preview to the local dialog. No model text,
		// page contents, credentials or reminder bodies in events or audit logs.
		var preview struct {
			ID      string `json:"id"`
			Display string `json:"display"`
			At      string `json:"at"`
			Time    string `json:"time"`
			Minutes int    `json:"in_minutes"`
			Repeat  string `json:"repeat"`
			Weekday int    `json:"weekday"`
		}
		if len(args) != 0 && json.Unmarshal(args, &preview) != nil {
			return mcp.NewTextResult("操作参数无效", true), false
		}
		target := ""
		if op == "create" {
			// Match system.resolveReminderTime precedence when more than
			// one time field is present.
			preview.At = strings.TrimSpace(preview.At)
			preview.Time = strings.TrimSpace(preview.Time)
			switch {
			case preview.At != "":
				instant, e := time.Parse(time.RFC3339, preview.At)
				if e != nil {
					return mcp.NewTextResult("提醒时间无效", true), false
				}
				target = instant.Format(time.RFC3339)
			case preview.Time != "":
				instant, e := time.Parse("15:04", preview.Time)
				if e != nil {
					return mcp.NewTextResult("提醒时间无效", true), false
				}
				target = instant.Format("15:04")
			case preview.Minutes > 0:
				target = strconv.Itoa(preview.Minutes) + " 分钟后"
			default:
				return mcp.NewTextResult("提醒时间无效", true), false
			}
			switch strings.ToLower(strings.TrimSpace(preview.Repeat)) {
			case "daily":
				target += " · 每天"
			case "weekly":
				target += " · 每周"
				if preview.Weekday != 0 {
					target += " " + strconv.Itoa(preview.Weekday)
				}
			}
		}
		if op == "delete" {
			target = preview.ID
		}
		if op == "capture" {
			target = preview.Display
		}
		if len(target) > 256 {
			return mcp.NewTextResult("目标无效", true), false
		}
		defer h.authorizing()()
		h.requestDecision(map[string]any{"operation": name, "target": target, "outcome": out})
		out, err = h.broker.AwaitDecision(ctx, out.ContinuationID)
		if err != nil {
			return mcp.NewTextResult("操作已取消", true), false
		}
	}
	if out.State == "ready" {
		if h.broker.ConsumeApproved(ctx, out.ContinuationID, in) == nil {
			return mcp.CallToolResult{}, true
		}
		out.State, out.Reason = "cancelled", "revoked"
	}
	out.ContinuationID = ""
	data, _ := json.Marshal(map[string]any{"ability": id, "outcome": out, "message": "请用户在本机完成操作，尚未执行"})
	return mcp.NewTextResult(string(data), true), false
}

func (h *ScopeHost) VideoWatchLease(minutes int) (host.VideoWatchStatusResult, error) {
	h.mu.RLock()
	c := h.videoWatchCtrl
	h.mu.RUnlock()
	if c == nil || !c.isSupported() || minutes < 0 || minutes > 120 {
		return host.VideoWatchStatusResult{}, errors.New("unsupported watch task")
	}
	h.watchMu.Lock()
	h.watchRevision++
	revision := h.watchRevision
	h.watchMu.Unlock()
	if minutes > 0 && (!c.currentConfig().Enabled || c.Status().Permission != "granted") {
		return c.buildStatusFromCache(), errors.New("watch paused")
	}
	h.watchMu.Lock()
	if revision != h.watchRevision {
		h.watchMu.Unlock()
		return c.buildStatusFromCache(), errors.New("superseded")
	}
	c.setLease(time.Duration(minutes) * time.Minute)
	h.watchMu.Unlock()
	return c.Status(), nil
}

// Check actual hooks, including late attachment and loss of the Android host.
// This does not request permissions or start any services.
func (p *permissionAdapter) SupportsOperation(op string) bool {
	h := p.h
	h.mu.RLock()
	ops, stage, watch, screen, widget, pet := h.ops, h.stageHub, h.videoWatchCtrl, h.mobileScreenCtrl, h.widgetCtrl, h.petControlFn
	h.mu.RUnlock()
	switch op {
	case "apps.launch", "dialer.open":
		nb := h.getNativeBridge()
		return nb != nil && nb.HostPublicEntry()
	case "profile.transfer":
		s := h.profiles.current.Load()
		return s != nil && s.ctx.Err() == nil && stage != nil && h.contacts != nil
	case "reminder.createLocal":
		return h.publicSystem != nil && h.publicSystem.reminders != nil
	case "window.focus":
		_, ok := any(h).(host.WindowBackend)
		return ok
	case "files.plan":
		return p.SupportsOperation("file.pickFiles")
	case "context.busy":
		return ops != nil && ops.deviceStatus != nil && stage != nil
	case "research.open", "openUrl":
		return ops != nil && ops.openURL != nil
	case "clipboard.read":
		return ops != nil && ops.readClipboard != nil
	case "clipboard.write":
		return ops != nil && ops.setClipboard != nil
	case "device.status":
		return ops != nil && ops.deviceStatus != nil
	case "camera.takePhoto":
		return ops != nil && ops.takePhoto != nil
	case "location.current":
		return ops != nil && ops.locate != nil
	case "haptics":
		return ops != nil && ops.playHaptic != nil
	case "notify":
		return ops != nil && ops.showNotification != nil
	case "file.pickFiles":
		return ops != nil && ops.pickFiles != nil && (ops.pickImagesSilent == nil || !ops.pickImagesSilent())
	case "stage.syncState":
		return stage != nil
	case "pet.control":
		return pet != nil
	case "widget.status":
		return widget != nil
	case "videoWatch.status", "videoWatch.lease":
		return watch != nil && watch.isSupported()
	case "screen.lookOnce", "screen.lookAck", "screen.setSessionPrefs", "screen.stopSession":
		return screen != nil && h.HasAndroidHost()
	case "alarm.capabilities", "alarm.sync", "call.consumePending", "pip.status", "pip.setState":
		return h.HasAndroidHost()
	}
	return true
}
