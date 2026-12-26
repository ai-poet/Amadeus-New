package appstate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

type memKV struct {
	m map[string]string
}

func (k *memKV) GetString(key string) (string, bool) {
	v, ok := k.m[key]
	return v, ok
}

func (k *memKV) SetString(key, val string) {
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[key] = val
}

func TestLocalMemoryLimitsDuplicateAndReadFailureGate(t *testing.T) {
	dir := t.TempDir()
	mem := NewLocalMemory(dir)
	if !mem.Ready() {
		t.Fatal("first run memory should be ready")
	}
	if err := mem.AddEntry(MemoryTargetUser, "喜欢 Dr Pepper"); err != nil {
		t.Fatalf("AddEntry: %v", err)
	}
	if err := mem.AddEntry(MemoryTargetUser, "喜欢 Dr Pepper"); err == nil {
		t.Fatal("duplicate entry must be rejected")
	}
	if err := mem.ReplaceEntry(MemoryTargetUser, "Dr Pepper", "最喜欢喝 Dr Pepper"); err != nil {
		t.Fatalf("ReplaceEntry: %v", err)
	}
	if hits := mem.Search("dr pepper"); len(hits) != 1 || !strings.Contains(hits[0], "[用户档案]") {
		t.Fatalf("Search unexpected: %v", hits)
	}
	if rendered := mem.Render(); !strings.Contains(rendered, "[用户档案") || !strings.Contains(rendered, "最喜欢喝 Dr Pepper") {
		t.Fatalf("Render unexpected: %q", rendered)
	}

	// Simulate disk read failure: replace memories/notes.md with a directory so ReadFile fails with EISDIR!
	badDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badDir, "memories", "notes.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	broken := NewLocalMemory(badDir)
	if broken.Ready() {
		t.Fatal("memory with non-ENOENT read error must remain unready")
	}
	if err := broken.AddEntry(MemoryTargetUser, "new fact"); err == nil {
		t.Fatal("writes must be refused when hydrate failed to avoid wiping disk memory")
	}
}

func TestSessionLogTombstonesAndGrouping(t *testing.T) {
	dir := t.TempDir()
	sl := NewSessionLog(dir)
	now := time.Now().UnixMilli()

	sl.LogMessage(SessionLogEntry{At: now - 3000, Role: "user", Text: "你好红莉栖", SessionID: "s1"})
	sl.LogMessage(SessionLogEntry{At: now - 2000, Role: "assistant", Text: "旧回答", SessionID: "s1"})
	sl.MarkAssistantReplaced(now - 2000)
	sl.LogMessage(SessionLogEntry{At: now - 1000, Role: "assistant", Text: "新回答", SessionID: "s1"})

	recent := sl.ReadRecent(20, 0, "s1")
	if len(recent) != 2 || recent[1].Text != "新回答" {
		t.Fatalf("timeline should hide replaced assistant message, got %+v", recent)
	}
	// Archive search still retains original text.
	if hits := sl.Search("旧回答", 5); len(hits) != 1 {
		t.Fatalf("archive search should find original text, got %+v", hits)
	}
	sessions := sl.ListSessions(10)
	if len(sessions) != 1 || sessions[0].SessionID != "s1" || sessions[0].Title != "你好红莉栖" {
		t.Fatalf("ListSessions unexpected: %+v", sessions)
	}
}

func TestPrefsDNDClockAndSanitizePhone(t *testing.T) {
	p := DefaultPrefs() // 00:30 - 07:00
	if !IsInDndPeriod(p, time.Date(2026, 12, 26, 2, 15, 0, 0, time.Local)) {
		t.Fatal("02:15 should be inside 00:30-07:00 DND")
	}
	if IsInDndPeriod(p, time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)) {
		t.Fatal("12:00 should be outside DND")
	}
	p.DNDStart, p.DNDEnd = "23:00", "06:00"
	if !IsInDndPeriod(p, time.Date(2026, 12, 26, 23, 30, 0, 0, time.Local)) {
		t.Fatal("23:30 should be inside overnight 23:00-06:00 DND")
	}
	if got := FormatClock(14, 5, false); got != "14:05" {
		t.Fatalf("24h clock = %q", got)
	}
	if got := FormatClock(14, 5, true); got != "下午 2:05" {
		t.Fatalf("12h clock = %q", got)
	}

	if _, ok := platform.SanitizePhoneNumber("*#06#"); ok {
		t.Fatal("USSD code must be rejected")
	}
	if got, ok := platform.SanitizePhoneNumber("+86 138-0013-8000"); !ok || got != "+8613800138000" {
		t.Fatalf("SanitizePhoneNumber = (%q, %v)", got, ok)
	}
	if call, ok := platform.ParseCallLink("amadeus://call?source=alarm&alarmId=7&message=起床啦"); !ok || call.Source != "alarm" || call.AlarmID != "7" || call.Message != "起床啦" {
		t.Fatalf("ParseCallLink = (%+v, %v)", call, ok)
	}
}

func TestMCPEndpointVisionRewriteAndConfirmGate(t *testing.T) {
	reg := NewToolRegistry()
	var confirmPrompted bool
	reg.SetConfirmResolver(func(t ToolDefinition, _ map[string]any) bool {
		confirmPrompted = true
		return false // simulate user rejecting sensitive call
	})
	_ = reg.Register(ToolDefinition{
		Name:        "self.phone.dial",
		Description: "dial",
		Confirm:     true,
		InputSchema: ToolInputSchema{
			Type:       "object",
			Properties: map[string]PropertySchema{"phone_number": {Type: "string"}},
			Required:   []string{"phone_number"},
		},
		Handler: func(context.Context, map[string]any) (string, error) { return "dialed", nil },
	})

	ep := NewMCPEndpoint(reg)
	var sent []map[string]any
	ep.Attach(func(p any) error {
		raw, _ := json.Marshal(p)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		sent = append(sent, m)
		return nil
	}, "wss://test-realtime.cyberspirit.io/xiaozhi/v1")

	initParams, _ := json.Marshal(map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities": map[string]any{
			"vision": map[string]any{
				"url":   "http://127.0.0.1:8989/xiaozhi/api/vision",
				"token": "vtok",
			},
		},
	})
	ep.Handle(context.Background(), wsclient.JSONRPCMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Method:  "initialize",
		Params:  initParams,
	})
	vis := ep.VisionEndpoint()
	if vis == nil || vis.URL != "https://test-realtime.cyberspirit.io/xiaozhi/api/vision" || vis.Token != "vtok" {
		t.Fatalf("VisionEndpoint rewrite failed: %+v", vis)
	}

	// Sensitive tool call rejected by user confirm dialog
	res := reg.Call(context.Background(), "self.phone.dial", map[string]any{"phone_number": "13800138000"})
	if !confirmPrompted || !res.IsError {
		t.Fatalf("expected confirm rejection, prompted=%v res=%+v", confirmPrompted, res)
	}
}

func TestNullpoChainAndGuestChatController(t *testing.T) {
	kv := &memKV{}
	for i := 1; i <= 9; i++ {
		line := TriggerNullpo(kv)
		if i < 5 && line.Emotion != stage.EmotionSurprised {
			t.Fatalf("step %d expected Gah surprised, got %+v", i, line)
		}
		if i == 9 && !strings.Contains(line.Text, "来早点") {
			t.Fatalf("step 9 expected Holy Cow line, got %+v", line)
		}
	}
	// Reset after 9th trigger -> 10th goes back to Gah!
	if line := TriggerNullpo(kv); line.Emotion != stage.EmotionSurprised {
		t.Fatalf("expected reset to Gah after 9th trigger, got %+v", line)
	}

	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	// Unauthenticated cloud mode handles nullpo & guest replies locally with zero network.
	if err := ctrl.SendText("ぬるぽ", false); err != nil {
		t.Fatalf("SendText(nullpo): %v", err)
	}
	snap := ctrl.Snapshot()
	if len(snap.Messages) != 2 || snap.Messages[1].Role != "assistant" {
		t.Fatalf("unexpected nullpo messages: %+v", snap.Messages)
	}
}
