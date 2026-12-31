package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ReminderItem is the MCP-layer view of a scheduled reminder, keeping core/mcp
// independent of core/host/system.
type ReminderItem struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	At      string `json:"at"`
	Repeat  string `json:"repeat"`
	Weekday int    `json:"weekday,omitempty"`
	Enabled bool   `json:"enabled"`
	NextAt  string `json:"nextAt,omitempty"`
}

// ReminderCreateParams carries arguments from self.reminder.create.
type ReminderCreateParams struct {
	Title           string
	Body            string
	At              string
	Time            string
	InMinutes       *int
	Repeat          string
	Weekday         int
	ClientRequestID string
}

// ReminderBackend is the subset of reminder service operations invoked by the
// built-in MCP reminder tools.
type ReminderBackend interface {
	CreateReminder(in ReminderCreateParams) (ReminderItem, error)
	ListReminders() []ReminderItem
	DeleteReminder(id string) error
}

// gateOf normalises an enabled callback: a Gater (GateFunc, PinningGate) is
// used as-is and a plain func() bool reads live state. It panics on any other
// type instead of silently registering an always-enabled gate (a gate that
// fails to adapt must never fail open).
func gateOf(caller string, src any) Gater {
	switch g := src.(type) {
	case nil:
		return nil
	case Gater:
		return g
	case func() bool:
		return GateFunc(g)
	}
	panic(fmt.Sprintf("mcp: %s: unsupported enabled type %T (want func() bool, GateFunc, PinningGate or nil)", caller, src))
}

// RegisterReminderTools registers self.reminder.create, self.reminder.list, and
// self.reminder.cancel on reg, gated by enabled: a plain func() bool (reads
// live state), a Gater, or a PinningGate (resolves against the configuration
// generation pinned for each MCP request). nil registers the tools ungated.
func RegisterReminderTools(reg *Registry, svc ReminderBackend, enabled any) {
	gate := gateOf("RegisterReminderTools", enabled)

	reg.Register(Tool{
		Name: "self.reminder.create",
		Description: "设置一个定时提醒，到点通过系统通知提醒用户。用户说“提醒我…/到点叫我…”等时调用。" +
			"body 为提醒正文；in_minutes 表示多少分钟后；at 为 RFC3339 绝对时间；time 为 HH:MM（今天或明天）；" +
			"repeat 为 once（默认）/daily/weekly，weekly 需 weekday 1-7（周一到周日）。",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"title": {"type": "string", "description": "标题（可选，默认“提醒”）"},
				"body": {"type": "string", "description": "提醒内容（必填，≤400 字）"},
				"in_minutes": {"type": "integer", "description": "多少分钟后（1-525600）"},
				"at": {"type": "string", "description": "RFC3339 绝对时间"},
				"time": {"type": "string", "description": "HH:MM 本地时间"},
				"repeat": {"type": "string", "description": "重复：once/daily/weekly", "enum": ["once", "daily", "weekly"], "default": "once"},
				"weekday": {"type": "integer", "description": "weekly 时的星期：1=周一…7=周日"},
				"client_request_id": {"type": "string", "description": "可选去重键"}
			},
			"required": ["body"]
		}`),
	}, gate, func(_ context.Context, raw json.RawMessage) (CallToolResult, error) {
		var args struct {
			Title           string `json:"title"`
			Body            string `json:"body"`
			InMinutes       *int   `json:"in_minutes"`
			At              string `json:"at"`
			Time            string `json:"time"`
			Repeat          string `json:"repeat"`
			Weekday         int    `json:"weekday"`
			ClientRequestID string `json:"client_request_id"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return NewTextResult(mustJSON(map[string]any{"ok": false, "error": "invalid arguments: " + err.Error()}), true), nil
		}
		if strings.TrimSpace(args.Body) == "" {
			return NewTextResult(mustJSON(map[string]any{"ok": false, "error": "body is required"}), true), nil
		}
		item, err := svc.CreateReminder(ReminderCreateParams{
			Title:           args.Title,
			Body:            args.Body,
			At:              args.At,
			Time:            args.Time,
			InMinutes:       args.InMinutes,
			Repeat:          args.Repeat,
			Weekday:         args.Weekday,
			ClientRequestID: args.ClientRequestID,
		})
		if err != nil {
			return NewTextResult(mustJSON(map[string]any{"ok": false, "error": err.Error()}), true), nil
		}
		out := map[string]any{
			"ok":     true,
			"id":     item.ID,
			"title":  item.Title,
			"body":   item.Body,
			"at":     item.At,
			"repeat": item.Repeat,
		}
		if item.Weekday != 0 {
			out["weekday"] = item.Weekday
		}
		if item.NextAt != "" {
			out["nextAt"] = item.NextAt
		}
		return NewTextResult(mustJSON(out), false), nil
	})

	reg.Register(Tool{
		Name:        "self.reminder.list",
		Description: "列出当前已设置的定时提醒。",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}, gate, func(_ context.Context, _ json.RawMessage) (CallToolResult, error) {
		items := svc.ListReminders()
		if items == nil {
			items = []ReminderItem{}
		}
		return NewTextResult(mustJSON(map[string]any{
			"ok":    true,
			"items": items,
			"total": len(items),
		}), false), nil
	})

	reg.Register(Tool{
		Name:        "self.reminder.cancel",
		Description: "按 ID 取消并删除一条定时提醒。",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"id": {"type": "string", "description": "提醒 ID"}
			},
			"required": ["id"]
		}`),
	}, gate, func(_ context.Context, raw json.RawMessage) (CallToolResult, error) {
		var args struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return NewTextResult(mustJSON(map[string]any{"ok": false, "error": "invalid arguments"}), true), nil
		}
		id := strings.TrimSpace(args.ID)
		if id == "" {
			return NewTextResult(mustJSON(map[string]any{"ok": false, "error": "id is required"}), true), nil
		}
		if err := svc.DeleteReminder(id); err != nil {
			return NewTextResult(mustJSON(map[string]any{"ok": false, "error": err.Error()}), true), nil
		}
		return NewTextResult(mustJSON(map[string]any{"ok": true, "id": id}), false), nil
	})
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
