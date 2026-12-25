package host

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

// Backend is implemented by the NSGo ScopeHost (or a fake in unit tests).
type Backend interface {
	Notify(title, body, id string) (bool, error)
	NotificationPermission() (string, error)
	RequestNotificationPermission() (string, error)
	PermissionStatus(name string) (string, error)
	RequestPermission(name string) (string, error)
	OpenPermissionSettings(name string) (bool, error)
	OpenURL(url string) (bool, error)
	ClipboardRead() (string, error)
	ClipboardWrite(text string) error
	KeepAwake(on bool) error
	Capabilities() CapabilitiesSnapshot
}

// BridgeOptions configures a WebView message Bridge.
type BridgeOptions struct {
	Host           Backend
	Capabilities   func() CapabilitiesSnapshot
	Send           func(msg []byte)
	AllowedOrigins []string
	OnLog          func(format string, args ...any)
}

// Bridge validates origins, decodes bridge requests, dispatches ops to Host,
// and encodes replies with source:"bridge".
type Bridge struct {
	host           Backend
	capabilities   func() CapabilitiesSnapshot
	send           func(msg []byte)
	allowedOrigins []string
	onLog          func(format string, args ...any)
}

// NewBridge builds a Bridge with default loopback allowed origins.
func NewBridge(opts BridgeOptions) *Bridge {
	origins := opts.AllowedOrigins
	if len(origins) == 0 {
		origins = []string{"http://127.0.0.1:", "http://localhost:"}
	}
	return &Bridge{
		host:           opts.Host,
		capabilities:   opts.Capabilities,
		send:           opts.Send,
		allowedOrigins: origins,
		onLog:          opts.OnLog,
	}
}

func (b *Bridge) logf(format string, args ...any) {
	if b.onLog != nil {
		b.onLog(format, args...)
	}
}

// OriginAllowed reports whether origin matches one of the configured allowed prefixes.
func (b *Bridge) OriginAllowed(origin string) bool {
	o := strings.ToLower(strings.TrimSpace(origin))
	if o == "" {
		return false
	}
	for _, prefix := range b.allowedOrigins {
		p := strings.ToLower(strings.TrimSpace(prefix))
		if p == "" {
			continue
		}
		if strings.HasPrefix(o, p) || o == strings.TrimSuffix(p, ":") {
			return true
		}
	}
	return false
}

// HandleMessage processes an inbound message from the WebView page.
// Returns (reply, true) for valid requests and invokes Send when configured.
func (b *Bridge) HandleMessage(origin, data string) ([]byte, bool) {
	if !b.OriginAllowed(origin) {
		b.logf("host bridge: dropped message from disallowed origin %q", origin)
		return nil, false
	}
	var req Request
	if err := json.Unmarshal([]byte(data), &req); err != nil {
		b.logf("host bridge: invalid JSON: %v", err)
		return nil, false
	}
	if strings.TrimSpace(req.ID) == "" {
		return nil, false
	}

	resp := b.dispatch(req)
	resp.ID = req.ID
	resp.Source = "bridge"

	reply, err := json.Marshal(resp)
	if err != nil {
		return nil, false
	}
	if b.send != nil {
		b.send(reply)
	}
	return reply, true
}

// EmitEvent pushes an unsolicited event (no id) to the WebView page.
func (b *Bridge) EmitEvent(event string, data any) {
	if b.send == nil || strings.TrimSpace(event) == "" {
		return
	}
	msg, err := json.Marshal(Response{
		Event:  event,
		Data:   data,
		Source: "bridge",
	})
	if err != nil {
		return
	}
	b.send(msg)
}

func (b *Bridge) dispatch(req Request) Response {
	if req.Op == "system.capabilities" {
		if b.capabilities != nil {
			return Response{OK: true, Result: b.capabilities()}
		}
		if b.host != nil {
			return Response{OK: true, Result: b.host.Capabilities()}
		}
		return errResp("unavailable", "capabilities unavailable")
	}

	if b.host == nil {
		return errResp("unavailable", "host backend unavailable")
	}

	switch req.Op {
	case "notify":
		var args struct {
			Title string `json:"title"`
			Body  string `json:"body"`
			ID    string `json:"id"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		body := strings.TrimSpace(args.Body)
		if body == "" {
			return errResp("invalid_args", "body is required")
		}
		title := strings.TrimSpace(args.Title)
		if title == "" {
			title = "Amadeus"
		}
		id := strings.TrimSpace(args.ID)
		if id == "" {
			id = "amadeus:bridge:" + req.ID
		}
		shown, err := b.host.Notify(title, body, id)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"shown": shown}}

	case "notification.permission":
		status, err := b.host.NotificationPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "notification.request":
		status, err := b.host.RequestNotificationPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.status":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		status, err := b.host.PermissionStatus(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.request":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		status, err := b.host.RequestPermission(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.openSettings":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		opened, err := b.host.OpenPermissionSettings(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "clipboard.read":
		text, err := b.host.ClipboardRead()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"text": text}}

	case "clipboard.write":
		var args struct {
			Text string `json:"text"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := b.host.ClipboardWrite(args.Text); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "openUrl":
		var args struct {
			URL string `json:"url"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !AllowedURL(args.URL) {
			return errResp("denied", "URL scheme is not allowed")
		}
		opened, err := b.host.OpenURL(args.URL)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "keepAwake":
		var args struct {
			On bool `json:"on"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := b.host.KeepAwake(args.On); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	default:
		return errResp("unsupported", fmt.Sprintf("unsupported op: %s", req.Op))
	}
}

func unmarshalArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func errResp(code, msg string) Response {
	return Response{
		OK:    false,
		Error: &ErrorBody{Code: code, Message: msg},
	}
}

// reminderHostAdapter bridges host.Backend to system.Host.
type reminderHostAdapter struct {
	backend Backend
}

// NewReminderHost adapts a host.Backend to system.Host for ReminderService.
func NewReminderHost(b Backend) system.Host {
	return reminderHostAdapter{backend: b}
}

func (a reminderHostAdapter) Notify(n system.Notification) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	_, err := a.backend.Notify(n.Title, n.Body, n.ID)
	return err
}

func (a reminderHostAdapter) NotificationPermission() (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.NotificationPermission()
}

func (a reminderHostAdapter) RequestNotificationPermission() (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.RequestNotificationPermission()
}

func (a reminderHostAdapter) PermissionStatus(name string) (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.PermissionStatus(name)
}

func (a reminderHostAdapter) RequestPermission(name string) (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.RequestPermission(name)
}

func (a reminderHostAdapter) OpenPermissionSettings(name string) (bool, error) {
	if a.backend == nil {
		return false, fmt.Errorf("host backend unavailable")
	}
	return a.backend.OpenPermissionSettings(name)
}

func (a reminderHostAdapter) OpenURL(u string) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	_, err := a.backend.OpenURL(u)
	return err
}

func (a reminderHostAdapter) ClipboardRead() (string, error) {
	if a.backend == nil {
		return "", fmt.Errorf("host backend unavailable")
	}
	return a.backend.ClipboardRead()
}

func (a reminderHostAdapter) ClipboardWrite(text string) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	return a.backend.ClipboardWrite(text)
}
