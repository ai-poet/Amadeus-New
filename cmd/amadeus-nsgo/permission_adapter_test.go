package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
)

func TestMCPDiscoveryDoesNotExecuteOrGrant(t *testing.T) {
	h := newScopeHost(nil)
	reg := mcp.NewRegistry()
	h.setupBroker(t.Context(), reg, func(string, any) {}, true)
	reg.BeforeCall = h.prepareTool
	h.registerSummary(reg)
	count := 0
	const name = "self.reminder.cancel"
	reg.Register(mcp.Tool{Name: name, Description: "delete", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)}, mcp.GateFunc(func() bool { return h.broker.Discoverable("reminder.local") }), func(context.Context, json.RawMessage) (mcp.CallToolResult, error) {
		count++
		return mcp.NewTextResult("done", false), nil
	})
	has := func(name string) bool {
		return slices.ContainsFunc(reg.List(), func(tool mcp.Tool) bool { return tool.Name == name })
	}
	if !has(name) || !has("self.device.summary") || count != 0 {
		t.Fatal("discovery ran a tool or hid an intent")
	}
	result, err := reg.Call(t.Context(), "self.device.summary", json.RawMessage(`{"fields":["batteryPct"]}`))
	if err != nil || result.IsError || !strings.Contains(mcp.ResultText(result), `"batteryPct":null`) {
		t.Fatal(result, err)
	}
	for _, action := range []string{"decline", "confirm"} {
		h.requestDecision = func(payload any) {
			card := payload.(map[string]any)
			out := card["outcome"].(host.Outcome)
			if card["target"] != "specific-id" || out.Reason != "confirm" {
				t.Fatal(card)
			}
			if _, err := h.broker.Resolve(t.Context(), host.Resolution{RequestID: out.RequestID, Action: action}, true); err != nil {
				t.Fatal(err)
			}
		}
		result, err = reg.Call(t.Context(), name, json.RawMessage(`{"id":"specific-id"}`))
		if err != nil || result.IsError != (action == "decline") || strings.Contains(mcp.ResultText(result), "continuationId") {
			t.Fatal(result, err)
		}
	}
	if _, err := h.broker.SetPolicy(t.Context(), host.PolicyUpdate{ID: "device.summary", AgentPolicy: "ask"}, true); err != nil {
		t.Fatal(err)
	}
	h.requestDecision = func(payload any) {
		card := payload.(map[string]any)
		out := card["outcome"].(host.Outcome)
		if card["target"] != "platform" || out.Reason != "confirm" {
			t.Fatal(card)
		}
		if _, err := h.broker.Resolve(t.Context(), host.Resolution{RequestID: out.RequestID, Action: "confirm"}, true); err != nil {
			t.Fatal(err)
		}
	}
	result, err = reg.Call(t.Context(), "self.device.summary", json.RawMessage(`{"fields":["platform"]}`))
	if err != nil || result.IsError {
		t.Fatal(result, err)
	}
	if count != 1 {
		t.Fatal(count)
	}
	if _, err = h.broker.SetPolicy(t.Context(), host.PolicyUpdate{ID: "reminder.local", AgentPolicy: "off"}, true); err != nil || has(name) {
		t.Fatal("explicit pause must survive", err)
	}
}

func TestProviderChangeAndNativeHookLoss(t *testing.T) {
	h := newScopeHost(nil)
	h.setupBroker(t.Context(), mcp.NewRegistry(), func(string, any) {}, true)
	h.startPermissionSession(appserver.BackendChangedEvent{ProfileID: "text", Kind: "chat_openai"})
	for _, id := range []string{"realtime.voice", "vision.video", "notify.voice"} {
		if a := h.broker.List(t.Context(), 0, id).Items[0]; a.Supported || a.Reason != "provider_unavailable" {
			t.Fatal(a)
		}
	}
	o, err := h.broker.Prepare(t.Context(), host.Invocation{RequestID: "test", Ability: "email", Operation: "self.email.send"})
	if err != nil || o.Reason != "confirm" {
		t.Fatal(o, err)
	}
	h.startPermissionSession(appserver.BackendChangedEvent{ProfileID: "voice", Kind: "realtime_qwen", SupportsVoiceInput: true, SupportsTTS: true})
	if _, err = h.broker.Resume(t.Context(), o.ContinuationID); err == nil {
		t.Fatal("old profile authorized")
	}
	if a := h.broker.List(t.Context(), 0, "realtime.voice").Items[0]; !a.Supported || a.Available {
		t.Fatal(a)
	}
	h.ops = &scopeOps{readClipboard: func(func(string)) {}}
	before := h.broker.List(t.Context(), 0, "clipboard").Items[0]
	if !before.Available || slices.Contains(before.EffectiveOps, "self.phone.write_clipboard") {
		t.Fatal(before)
	}
	h.ops = nil
	if a := h.broker.List(t.Context(), before.Revision, "clipboard").Items[0]; a.Supported || a.Reason != "missing_operation" {
		t.Fatal(a)
	}
}

func TestReminderDecisionShowsScheduleAndRechecksPause(t *testing.T) {
	h := newScopeHost(nil)
	h.setupBroker(t.Context(), mcp.NewRegistry(), func(string, any) {}, true)
	h.requestDecision = func(payload any) {
		card := payload.(map[string]any)
		if card["target"] != "07:00 · 每天" {
			t.Fatal(card["target"])
		}
		o := card["outcome"].(host.Outcome)
		if _, err := h.broker.Resolve(t.Context(), host.Resolution{RequestID: o.RequestID, Action: "confirm"}, true); err != nil {
			t.Fatal(err)
		}
		if _, err := h.broker.SetPolicy(t.Context(), host.PolicyUpdate{ID: "reminder.local", AgentPolicy: "off"}, true); err != nil {
			t.Fatal(err)
		}
	}
	result, allowed := h.prepareTool(t.Context(), "self.reminder.create", json.RawMessage(`{"time":"07:00","in_minutes":99,"body":"private","repeat":"daily"}`))
	if allowed || !result.IsError || strings.Contains(mcp.ResultText(result), "private") {
		t.Fatal(result)
	}
}
