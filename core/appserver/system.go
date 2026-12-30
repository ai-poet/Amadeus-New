package appserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

// SystemHost is the in-process backend for /api/system/* (implemented by the
// NSGo desktop shell; unit tests supply a fake).
type SystemHost interface {
	Capabilities() host.CapabilitiesSnapshot
	UpdateCapabilities(patch map[string]any) (host.CapabilitiesSnapshot, error)
	ListReminders() []system.Reminder
	CreateReminder(in system.CreateInput) (system.Reminder, error)
	UpdateReminder(id string, patch system.ReminderPatch) (system.Reminder, error)
	DeleteReminder(id string) error
	RequestPermission(name string) (string, error)
	CaptureScreen(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error)
}

func writeSystem(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiEnvelope{Code: 0, Msg: "", Data: data})
}

func writeSystemError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiEnvelope{Code: status, Msg: msg, Data: nil})
}

func (h *Handler) handleSystem(w http.ResponseWriter, r *http.Request) {
	sub := "/" + strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/system"), "/")

	if strings.HasPrefix(sub, "/picked/") {
		h.handlePicked(w, r, strings.TrimPrefix(sub, "/picked/"))
		return
	}
	if sub == "/backend" {
		if !host.CheckToken(r, h.systemToken) {
			writeSystemError(w, http.StatusUnauthorized, "invalid or missing X-Amadeus-Token")
			return
		}
		h.handleBackend(w, r)
		return
	}
	if sub == "/providers" || strings.HasPrefix(sub, "/providers/") {
		if !host.CheckToken(r, h.systemToken) {
			writeSystemError(w, http.StatusUnauthorized, "invalid or missing X-Amadeus-Token")
			return
		}
		h.handleProviders(w, r, sub)
		return
	}
	if sub == "/voice-clone" || strings.HasPrefix(sub, "/voice-clone/") {
		if !host.CheckToken(r, h.systemToken) {
			writeSystemError(w, http.StatusUnauthorized, "invalid or missing X-Amadeus-Token")
			return
		}
		h.handleVoiceClone(w, r, sub)
		return
	}

	if h.systemHost == nil {
		writeSystemError(w, http.StatusServiceUnavailable, "system capabilities unavailable")
		return
	}
	if !host.CheckToken(r, h.systemToken) {
		writeSystemError(w, http.StatusUnauthorized, "invalid or missing X-Amadeus-Token")
		return
	}

	switch {
	case sub == "/screen/status":
		if r.Method != http.MethodGet {
			writeSystemError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		snap := h.systemHost.Capabilities()
		sc := snap.Capabilities.ScreenCapture
		modes := sc.Modes
		if modes == nil {
			modes = []string{}
		}
		writeSystem(w, http.StatusOK, host.ScreenCaptureStatus{
			Supported:  sc.Supported,
			Enabled:    sc.Enabled,
			Permission: sc.Permission,
			Modes:      modes,
			Mode:       sc.Mode,
			Reason:     sc.Reason,
			Platform:   snap.Platform,
		})
		return

	case sub == "/screen/capture":
		if r.Method != http.MethodPost {
			writeSystemError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		snap := h.systemHost.Capabilities()
		sc := snap.Capabilities.ScreenCapture
		if !sc.Enabled {
			writeSystemError(w, http.StatusForbidden, "看屏功能未开启，请先在「系统能力」中打开「看屏」开关")
			return
		}
		if !sc.Supported {
			reason := strings.TrimSpace(sc.Reason)
			if reason == "" {
				reason = "当前平台/会话不支持屏幕捕获"
			}
			writeSystemError(w, http.StatusNotImplemented, reason)
			return
		}
		var req host.ScreenCaptureRequest
		if r.Body != nil {
			if err := decodeOptionalJSONBody(r, &req); err != nil {
				writeSystemError(w, http.StatusBadRequest, "invalid screen capture payload")
				return
			}
		}
		if req.MaxWidth != 0 && (req.MaxWidth < 160 || req.MaxWidth > 7680) {
			writeSystemError(w, http.StatusBadRequest, "maxWidth must be between 160 and 7680")
			return
		}
		if req.JPEGQuality != 0 && (req.JPEGQuality < 1 || req.JPEGQuality > 100) {
			writeSystemError(w, http.StatusBadRequest, "jpegQuality must be between 1 and 100")
			return
		}
		if req.MaxWidth == 0 {
			req.MaxWidth = sc.MaxWidth
		}
		if req.JPEGQuality == 0 {
			req.JPEGQuality = sc.JPEGQuality
		}
		res, err := h.systemHost.CaptureScreen(r.Context(), req)
		if err != nil {
			writeScreenCaptureError(w, err)
			return
		}
		res.OK = true
		if res.MIME == "" {
			res.MIME = "image/jpeg"
		}
		writeSystem(w, http.StatusOK, res)
		return

	case sub == "/screen" || strings.HasPrefix(sub, "/screen/"):
		writeSystemError(w, http.StatusNotFound, "not found")
		return
	case sub == "/control" || strings.HasPrefix(sub, "/control/"):
		writeSystemError(w, http.StatusNotFound, "not implemented in P3-P0")
		return

	case sub == "/capabilities" && r.Method == http.MethodGet:
		writeSystem(w, http.StatusOK, h.systemHost.Capabilities())
		return

	case sub == "/capabilities" && r.Method == http.MethodPut:
		patch, err := decodeSystemMap(r)
		if err != nil {
			writeSystemError(w, http.StatusBadRequest, "invalid capabilities payload")
			return
		}
		if err := ValidateCapabilitiesPatch(patch); err != nil {
			writeSystemError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := ValidateScreenCaptureEnable(patch, h.systemHost.Capabilities().Capabilities.ScreenCapture); err != nil {
			writeSystemError(w, http.StatusBadRequest, err.Error())
			return
		}
		snap, err := h.systemHost.UpdateCapabilities(patch)
		if err != nil {
			var valErr system.ValidationError
			if errors.As(err, &valErr) {
				writeSystemError(w, http.StatusBadRequest, valErr.Error())
				return
			}
			writeSystemError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeSystem(w, http.StatusOK, snap)
		return

	case sub == "/reminders" && r.Method == http.MethodGet:
		items := h.systemHost.ListReminders()
		if items == nil {
			items = []system.Reminder{}
		}
		writeSystem(w, http.StatusOK, map[string]any{
			"items": items,
			"total": len(items),
		})
		return

	case sub == "/reminders" && r.Method == http.MethodPost:
		if !h.systemHost.Capabilities().Capabilities.Reminders.Enabled {
			writeSystemError(w, http.StatusForbidden, "reminders are disabled")
			return
		}
		var in system.CreateInput
		if err := decodeJSONBody(r, &in); err != nil {
			writeSystemError(w, http.StatusBadRequest, "invalid reminder payload")
			return
		}
		item, err := h.systemHost.CreateReminder(in)
		if err != nil {
			var valErr system.ValidationError
			if errors.As(err, &valErr) {
				writeSystemError(w, http.StatusBadRequest, valErr.Error())
				return
			}
			writeSystemError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeSystem(w, http.StatusOK, item)
		return

	case strings.HasPrefix(sub, "/reminders/"):
		id := strings.TrimPrefix(sub, "/reminders/")
		if id == "" || strings.Contains(id, "/") {
			writeSystemError(w, http.StatusNotFound, "not found")
			return
		}
		switch r.Method {
		case http.MethodPatch:
			var patch system.ReminderPatch
			if err := decodeJSONBody(r, &patch); err != nil {
				writeSystemError(w, http.StatusBadRequest, "invalid reminder patch")
				return
			}
			item, err := h.systemHost.UpdateReminder(id, patch)
			if err != nil {
				if errors.Is(err, system.ErrNotFound) {
					writeSystemError(w, http.StatusNotFound, err.Error())
					return
				}
				var valErr system.ValidationError
				if errors.As(err, &valErr) {
					writeSystemError(w, http.StatusBadRequest, valErr.Error())
					return
				}
				writeSystemError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeSystem(w, http.StatusOK, item)
			return

		case http.MethodDelete:
			if err := h.systemHost.DeleteReminder(id); err != nil {
				if errors.Is(err, system.ErrNotFound) {
					writeSystemError(w, http.StatusNotFound, err.Error())
					return
				}
				writeSystemError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeSystem(w, http.StatusOK, map[string]any{"ok": true})
			return

		default:
			writeSystemError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

	case sub == "/permission/request" && r.Method == http.MethodPost:
		var body struct {
			Name string `json:"name"`
		}
		if err := decodeJSONBody(r, &body); err != nil {
			writeSystemError(w, http.StatusBadRequest, "invalid permission payload")
			return
		}
		name := strings.TrimSpace(body.Name)
		if !system.ValidPermissionName(name) {
			writeSystemError(w, http.StatusBadRequest, fmt.Sprintf("unknown permission: %s", body.Name))
			return
		}
		status, err := h.systemHost.RequestPermission(name)
		if err != nil {
			writeSystemError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeSystem(w, http.StatusOK, map[string]any{"status": status})
		return

	default:
		writeSystemError(w, http.StatusNotFound, "not found")
		return
	}
}

func decodeSystemMap(r *http.Request) (map[string]any, error) {
	if r.Body == nil {
		return nil, io.EOF
	}
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("empty JSON object")
	}
	return m, nil
}

func decodeOptionalJSONBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeScreenCaptureError(w http.ResponseWriter, err error) {
	var scErr *host.ScreenCaptureError
	if errors.As(err, &scErr) {
		status := http.StatusInternalServerError
		switch scErr.Code {
		case host.ScreenCaptureErrDisabled, host.ScreenCaptureErrDenied, host.ScreenCaptureErrBlockedSensitive:
			status = http.StatusForbidden
		case host.ScreenCaptureErrBlackScreen:
			status = http.StatusUnprocessableEntity
		case host.ScreenCaptureErrUnsupported:
			status = http.StatusNotImplemented
		case host.ScreenCaptureErrTimeout:
			status = http.StatusGatewayTimeout
		case host.ScreenCaptureErrCancelled, host.ScreenCaptureErrInvalid:
			status = http.StatusBadRequest
		case host.ScreenCaptureErrNotFound:
			status = http.StatusNotFound
		}
		writeSystemError(w, status, scErr.Error())
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		writeSystemError(w, http.StatusGatewayTimeout, "屏幕捕获超时，请重试")
		return
	}
	if errors.Is(err, context.Canceled) {
		writeSystemError(w, http.StatusBadRequest, "屏幕捕获已取消")
		return
	}
	writeSystemError(w, http.StatusInternalServerError, err.Error())
}

// ValidateScreenCaptureEnable rejects enabling screenCapture when the current
// platform/session does not support it. Disabling (false) or editing other
// fields is always allowed.
func ValidateScreenCaptureEnable(patch map[string]any, cap host.ScreenCaptureCap) error {
	raw, ok := patch["screenCapture"]
	if !ok {
		return nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	v, exists := obj["enabled"]
	if !exists {
		return nil
	}
	b, ok := v.(bool)
	if !ok || !b {
		return nil
	}
	if !cap.Supported {
		reason := strings.TrimSpace(cap.Reason)
		if reason == "" {
			reason = "当前平台/会话不支持屏幕捕获"
		}
		return system.ValidationError{Msg: "当前环境不支持看屏：" + reason}
	}
	return nil
}

// ValidateCapabilitiesPatch validates that patch only touches whitelisted
// PUT /api/system/capabilities keys with valid types and ranges.
func ValidateCapabilitiesPatch(patch map[string]any) error {
	_, err := ApplyCapabilitiesPatch(config.DefaultSystemCapabilities(), patch)
	return err
}

// ApplyCapabilitiesPatch validates and applies a whitelisted patch map onto cur.
func ApplyCapabilitiesPatch(cur config.SystemCapabilities, patch map[string]any) (config.SystemCapabilities, error) {
	next := cur.Normalized()
	for section, rawVal := range patch {
		obj, ok := rawVal.(map[string]any)
		if !ok {
			return cur, system.ValidationError{Msg: fmt.Sprintf("section %q must be an object", section)}
		}
		switch section {
		case "screenCapture":
			for k, v := range obj {
				switch k {
				case "enabled":
					b, ok := v.(bool)
					if !ok {
						return cur, system.ValidationError{Msg: "screenCapture.enabled must be boolean"}
					}
					next.ScreenCapture.Enabled = b
				case "fps":
					n, err := asInt(v)
					if err != nil || n < 1 || n > 60 {
						return cur, system.ValidationError{Msg: "screenCapture.fps must be an integer between 1 and 60"}
					}
					next.ScreenCapture.FPS = n
				case "maxWidth":
					n, err := asInt(v)
					if err != nil || n < 160 || n > 7680 {
						return cur, system.ValidationError{Msg: "screenCapture.maxWidth must be an integer between 160 and 7680"}
					}
					next.ScreenCapture.MaxWidth = n
				case "jpegQuality":
					n, err := asInt(v)
					if err != nil || n < 1 || n > 100 {
						return cur, system.ValidationError{Msg: "screenCapture.jpegQuality must be an integer between 1 and 100"}
					}
					next.ScreenCapture.JPEGQuality = n
				case "autoIncludeInVision":
					b, ok := v.(bool)
					if !ok {
						return cur, system.ValidationError{Msg: "screenCapture.autoIncludeInVision must be boolean"}
					}
					next.ScreenCapture.AutoIncludeInVision = b
				case "mode":
					s, ok := v.(string)
					if !ok || (s != "pick" && s != "stream") {
						return cur, system.ValidationError{Msg: "screenCapture.mode must be \"pick\" or \"stream\""}
					}
					next.ScreenCapture.Mode = s
				default:
					return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field screenCapture.%s", k)}
				}
			}

		case "inputControl":
			for k, v := range obj {
				switch k {
				case "enabled":
					b, ok := v.(bool)
					if !ok {
						return cur, system.ValidationError{Msg: "inputControl.enabled must be boolean"}
					}
					if b {
						// Input control (屏幕控制) is not delivered until P3-P2 and must
						// stay off until then (§5.0/§6: 默认关、显式开启 only when the
						// feature exists). Disabling is always accepted.
						return cur, system.ValidationError{Msg: "inputControl.enabled cannot be turned on before P3-P2 delivers input control"}
					}
					next.InputControl.Enabled = b
				case "hotkey":
					s, ok := v.(string)
					if !ok || strings.TrimSpace(s) == "" {
						return cur, system.ValidationError{Msg: "inputControl.hotkey must be a non-empty string"}
					}
					next.InputControl.Hotkey = strings.TrimSpace(s)
				case "confirmDangerous":
					b, ok := v.(bool)
					if !ok {
						return cur, system.ValidationError{Msg: "inputControl.confirmDangerous must be boolean"}
					}
					next.InputControl.ConfirmDangerous = b
				case "maxActionsPerMinute":
					n, err := asInt(v)
					if err != nil || n < 1 || n > 600 {
						return cur, system.ValidationError{Msg: "inputControl.maxActionsPerMinute must be an integer between 1 and 600"}
					}
					next.InputControl.MaxActionsPerMinute = n
				case "scope":
					s, ok := v.(string)
					if !ok || (s != "fullscreen" && s != "window") {
						return cur, system.ValidationError{Msg: "inputControl.scope must be \"fullscreen\" or \"window\""}
					}
					next.InputControl.Scope = s
				default:
					return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field inputControl.%s", k)}
				}
			}

		case "reminders":
			for k, v := range obj {
				switch k {
				case "enabled":
					b, ok := v.(bool)
					if !ok {
						return cur, system.ValidationError{Msg: "reminders.enabled must be boolean"}
					}
					next.Reminders.Enabled = b
				case "sound":
					b, ok := v.(bool)
					if !ok {
						return cur, system.ValidationError{Msg: "reminders.sound must be boolean"}
					}
					next.Reminders.Sound = b
				default:
					return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field reminders.%s", k)}
				}
			}

		case "mcp":
			for k, v := range obj {
				switch k {
				case "enabled":
					b, ok := v.(bool)
					if !ok {
						return cur, system.ValidationError{Msg: "mcp.enabled must be boolean"}
					}
					next.MCP.Enabled = b
				default:
					return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field mcp.%s", k)}
				}
			}

		case "fun":
			for k, v := range obj {
				subObj, ok := v.(map[string]any)
				if !ok {
					return cur, system.ValidationError{Msg: fmt.Sprintf("fun.%s must be an object", k)}
				}
				switch k {
				case "petBubbles":
					minChanged, maxChanged := false, false
					for pk, pv := range subObj {
						switch pk {
						case "enabled":
							b, ok := pv.(bool)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.petBubbles.enabled must be boolean"}
							}
							next.Fun.PetBubbles.Enabled = b
						case "quietHours":
							s, ok := pv.(string)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.petBubbles.quietHours must be string"}
							}
							sm, em, valid := config.ParseQuietHours(s)
							if !valid {
								return cur, system.ValidationError{Msg: "fun.petBubbles.quietHours must use HH:MM-HH:MM format"}
							}
							next.Fun.PetBubbles.QuietHours = fmt.Sprintf("%02d:%02d-%02d:%02d", sm/60, sm%60, em/60, em%60)
						case "maxPerDay":
							n, err := asInt(pv)
							if err != nil || n < 1 || n > 50 {
								return cur, system.ValidationError{Msg: "fun.petBubbles.maxPerDay must be an integer between 1 and 50"}
							}
							next.Fun.PetBubbles.MaxPerDay = n
						case "intervalMinMinutes":
							n, err := asInt(pv)
							if err != nil || n < 1 || n > 1440 {
								return cur, system.ValidationError{Msg: "fun.petBubbles.intervalMinMinutes must be an integer between 1 and 1440"}
							}
							next.Fun.PetBubbles.IntervalMinMinutes = n
							minChanged = true
						case "intervalMaxMinutes":
							n, err := asInt(pv)
							if err != nil || n < 1 || n > 1440 {
								return cur, system.ValidationError{Msg: "fun.petBubbles.intervalMaxMinutes must be an integer between 1 and 1440"}
							}
							next.Fun.PetBubbles.IntervalMaxMinutes = n
							maxChanged = true
						default:
							return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.petBubbles.%s", pk)}
						}
					}
					if (minChanged || maxChanged) && next.Fun.PetBubbles.IntervalMaxMinutes < next.Fun.PetBubbles.IntervalMinMinutes {
						return cur, system.ValidationError{Msg: "fun.petBubbles.intervalMaxMinutes must be >= intervalMinMinutes"}
					}
				case "notifyVoice":
					for nk, nv := range subObj {
						switch nk {
						case "enabled":
							b, ok := nv.(bool)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.notifyVoice.enabled must be boolean"}
							}
							next.Fun.NotifyVoice.Enabled = b
						default:
							return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.notifyVoice.%s", nk)}
						}
					}
				case "petGestures":
					for pk, pv := range subObj {
						switch pk {
						case "enabled":
							b, ok := pv.(bool)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.petGestures.enabled must be boolean"}
							}
							next.Fun.PetGestures.Enabled = b
						default:
							return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.petGestures.%s", pk)}
						}
					}
				case "callMe":
					for ck, cv := range subObj {
						switch ck {
						case "enabled":
							b, ok := cv.(bool)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.callMe.enabled must be boolean"}
							}
							next.Fun.CallMe.Enabled = b
						case "wakingHours":
							str, ok := cv.(string)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.callMe.wakingHours must be string"}
							}
							sm, em, valid := config.ParseQuietHours(str)
							if !valid || sm == em {
								return cur, system.ValidationError{Msg: "fun.callMe.wakingHours must use HH:MM-HH:MM format with a non-empty window"}
							}
							next.Fun.CallMe.WakingHours = fmt.Sprintf("%02d:%02d-%02d:%02d", sm/60, sm%60, em/60, em%60)
						case "maxPerDay":
							n, err := asInt(cv)
							if err != nil || n < 1 || n > 10 {
								return cur, system.ValidationError{Msg: "fun.callMe.maxPerDay must be an integer between 1 and 10"}
							}
							next.Fun.CallMe.MaxPerDay = n
						case "minGapHours":
							n, err := asInt(cv)
							if err != nil || n < 1 || n > 24 {
								return cur, system.ValidationError{Msg: "fun.callMe.minGapHours must be an integer between 1 and 24"}
							}
							next.Fun.CallMe.MinGapHours = n
						default:
							return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.callMe.%s", ck)}
						}
					}
				case "screenAware":
					for sk, sv := range subObj {
						switch sk {
						case "enabled":
							b, ok := sv.(bool)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.screenAware.enabled must be boolean"}
							}
							next.Fun.ScreenAware.Enabled = b
						default:
							return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.screenAware.%s", sk)}
						}
					}
				case "petTouch":
					for pk, pv := range subObj {
						switch pk {
						case "enabled":
							b, ok := pv.(bool)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.petTouch.enabled must be boolean"}
							}
							next.Fun.PetTouch.Enabled = b
						default:
							return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.petTouch.%s", pk)}
						}
					}
				case "videoWatch":
					for vk, vv := range subObj {
						switch vk {
						case "enabled":
							b, ok := vv.(bool)
							if !ok {
								return cur, system.ValidationError{Msg: "fun.videoWatch.enabled must be boolean"}
							}
							next.Fun.VideoWatch.Enabled = b
						case "thresholds":
							arr, ok := vv.([]any)
							if !ok || len(arr) == 0 || len(arr) > 8 {
								return cur, system.ValidationError{Msg: "fun.videoWatch.thresholds must be an array of 1 to 8 integers (1-240)"}
							}
							parsed := make([]int, 0, len(arr))
							for _, elem := range arr {
								n, err := asInt(elem)
								if err != nil || n < 1 || n > 240 {
									return cur, system.ValidationError{Msg: "fun.videoWatch.thresholds entries must be integers between 1 and 240"}
								}
								parsed = append(parsed, n)
							}
							next.Fun.VideoWatch.Thresholds = parsed
						case "packages":
							arr, ok := vv.([]any)
							if !ok || len(arr) > 50 {
								return cur, system.ValidationError{Msg: "fun.videoWatch.packages must be an array of at most 50 package names"}
							}
							parsed := make([]string, 0, len(arr))
							for _, elem := range arr {
								s, ok := elem.(string)
								if !ok || strings.TrimSpace(s) == "" {
									return cur, system.ValidationError{Msg: "fun.videoWatch.packages entries must be non-empty strings"}
								}
								parsed = append(parsed, strings.TrimSpace(s))
							}
							next.Fun.VideoWatch.Packages = parsed
						default:
							return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.videoWatch.%s", vk)}
						}
					}
				default:
					return cur, system.ValidationError{Msg: fmt.Sprintf("unknown field fun.%s", k)}
				}
			}

		default:
			return cur, system.ValidationError{Msg: fmt.Sprintf("unknown capabilities section %q", section)}
		}
	}
	return next.Normalized(), nil
}

func asInt(v any) (int, error) {
	switch n := v.(type) {
	case json.Number:
		v64, err := n.Int64()
		if err != nil {
			return 0, err
		}
		return int(v64), nil
	case float64:
		if n != float64(int(n)) {
			return 0, errors.New("not an integer")
		}
		return int(n), nil
	case int:
		return n, nil
	default:
		return 0, errors.New("not a number")
	}
}
