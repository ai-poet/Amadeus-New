package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

type fakeReminderBackend struct {
	now   time.Time
	seq   int
	items map[string]ReminderItem
}

func (f *fakeReminderBackend) CreateReminder(in ReminderCreateParams) (ReminderItem, error) {
	if in.Body == "" {
		return ReminderItem{}, errors.New("body is required")
	}
	f.seq++
	at := f.now.Add(10 * time.Minute)
	if in.InMinutes != nil {
		at = f.now.Add(time.Duration(*in.InMinutes) * time.Minute)
	}
	repeat := in.Repeat
	if repeat == "" {
		repeat = "once"
	}
	title := in.Title
	if title == "" {
		title = "提醒"
	}
	item := ReminderItem{
		ID:      fmt.Sprintf("r-%d", f.seq),
		Title:   title,
		Body:    in.Body,
		At:      at.Format(time.RFC3339),
		Repeat:  repeat,
		Weekday: in.Weekday,
		Enabled: true,
		NextAt:  at.Format(time.RFC3339),
	}
	f.items[item.ID] = item
	return item, nil
}

func (f *fakeReminderBackend) ListReminders() []ReminderItem {
	out := make([]ReminderItem, 0, len(f.items))
	for _, it := range f.items {
		out = append(out, it)
	}
	return out
}

func (f *fakeReminderBackend) DeleteReminder(id string) error {
	if _, ok := f.items[id]; !ok {
		return errors.New("not found")
	}
	delete(f.items, id)
	return nil
}

func TestReminderToolsLifecycleAndGating(t *testing.T) {
	var enabled atomic.Bool
	enabled.Store(true)

	backend := &fakeReminderBackend{
		now:   time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC),
		items: make(map[string]ReminderItem),
	}
	reg := NewRegistry()
	RegisterReminderTools(reg, backend, enabled.Load)
	srv := NewServer(ServerOptions{Registry: reg})

	notified := 0
	srv.OnToolsUpdated(func(_ []byte) { notified++ })

	client := NewClient(srv)
	defer client.Close()
	if err := client.Initialize(t.Context()); err != nil {
		t.Fatal(err)
	}

	// List returns sorted reminder tools: cancel, create, list.
	tools, err := client.ListTools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 3 ||
		tools[0].Name != "self.reminder.cancel" ||
		tools[1].Name != "self.reminder.create" ||
		tools[2].Name != "self.reminder.list" {
		t.Fatalf("unexpected tools order: %+v", tools)
	}

	// Create reminder.
	res, err := client.CallTool(t.Context(), "self.reminder.create", json.RawMessage(`{"body":"喝水","in_minutes":10}`))
	if err != nil || res.IsError {
		t.Fatalf("create failed: res=%+v err=%v", res, err)
	}
	var created struct {
		OK     bool   `json:"ok"`
		ID     string `json:"id"`
		Repeat string `json:"repeat"`
		At     string `json:"at"`
	}
	if err := json.Unmarshal([]byte(ResultText(res)), &created); err != nil {
		t.Fatal(err)
	}
	if !created.OK || created.ID != "r-1" || created.Repeat != "once" {
		t.Fatalf("unexpected created payload: %+v", created)
	}
	parsedAt, err := time.Parse(time.RFC3339, created.At)
	if err != nil || !parsedAt.After(backend.now) {
		t.Fatalf("created at should be in the future: %q", created.At)
	}

	// List contains the new reminder.
	listRes, err := client.CallTool(t.Context(), "self.reminder.list", nil)
	if err != nil || listRes.IsError {
		t.Fatalf("list failed: %+v %v", listRes, err)
	}
	var listed struct {
		OK    bool           `json:"ok"`
		Total int            `json:"total"`
		Items []ReminderItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(ResultText(listRes)), &listed); err != nil {
		t.Fatal(err)
	}
	if !listed.OK || listed.Total != 1 || listed.Items[0].ID != "r-1" {
		t.Fatalf("unexpected list result: %+v", listed)
	}

	// Cancel removes it.
	cancelRes, err := client.CallTool(t.Context(), "self.reminder.cancel", json.RawMessage(`{"id":"r-1"}`))
	if err != nil || cancelRes.IsError {
		t.Fatalf("cancel failed: %+v %v", cancelRes, err)
	}
	listRes, _ = client.CallTool(t.Context(), "self.reminder.list", nil)
	_ = json.Unmarshal([]byte(ResultText(listRes)), &listed)
	if listed.Total != 0 {
		t.Fatalf("expected 0 items after cancel, got %d", listed.Total)
	}

	// Missing body returns isError:true.
	badRes, err := client.CallTool(t.Context(), "self.reminder.create", json.RawMessage(`{"in_minutes":5}`))
	if err != nil || !badRes.IsError {
		t.Fatalf("expected isError for missing body: %+v %v", badRes, err)
	}

	// Disabling gate hides all 3 tools and fires OnToolsUpdated.
	enabled.Store(false)
	reg.Refresh()
	if notified != 1 {
		t.Fatalf("expected OnToolsUpdated notification, got %d", notified)
	}
	tools, err = client.ListTools(t.Context())
	if err != nil || len(tools) != 0 {
		t.Fatalf("expected 0 tools when disabled, got %+v (err=%v)", tools, err)
	}
}
