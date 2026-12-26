package host

import (
	"encoding/json"
	"testing"
)

type stubStagePetHost struct {
	Backend
	lastStage StageStatePayload
	lastPet   PetControlRequest
}

func (s *stubStagePetHost) Notify(NotifyRequest) (bool, error)         { return true, nil }
func (s *stubStagePetHost) NotificationPermission() (string, error)    { return "granted", nil }
func (s *stubStagePetHost) RequestNotificationPermission() (string, error) { return "granted", nil }
func (s *stubStagePetHost) PermissionStatus(string) (string, error)    { return "granted", nil }
func (s *stubStagePetHost) RequestPermission(string) (string, error)   { return "granted", nil }
func (s *stubStagePetHost) OpenPermissionSettings(string) (bool, error) { return true, nil }
func (s *stubStagePetHost) OpenURL(string) (bool, error)               { return true, nil }
func (s *stubStagePetHost) ClipboardRead() (string, error)             { return "", nil }
func (s *stubStagePetHost) ClipboardWrite(string) error                { return nil }
func (s *stubStagePetHost) KeepAwake(bool) error                       { return nil }
func (s *stubStagePetHost) Capabilities() CapabilitiesSnapshot         { return CapabilitiesSnapshot{Version: 1} }
func (s *stubStagePetHost) SyncStageState(p StageStatePayload) error {
	s.lastStage = p
	return nil
}
func (s *stubStagePetHost) ControlPet(r PetControlRequest) (PetStatus, error) {
	s.lastPet = r
	return PetStatus{Supported: true, Visible: r.Action == "show"}, nil
}

func TestBridgeReplayBufferAndStageOps(t *testing.T) {
	var sent []Response
	sh := &stubStagePetHost{}
	b := NewBridge(BridgeOptions{
		Host:               sh,
		EnableReplayBuffer: true,
		Send: func(msg []byte) {
			var r Response
			if err := json.Unmarshal(msg, &r); err == nil {
				sent = append(sent, r)
			}
		},
	})

	// Emit events before bridge.ready — must be buffered, not dropped or sent prematurely.
	b.EmitEvent("app.stateChange", map[string]any{"active": false})
	b.EmitEvent("app.stateChange", map[string]any{"active": true})
	b.EmitEvent("backend.changed", map[string]any{"mode": "local", "profileName": "DeepSeek"})
	b.EmitEvent("file.dropped", map[string]any{"files": []string{"a.png"}})

	if len(sent) != 0 {
		t.Fatalf("expected 0 messages before bridge.ready, got %d", len(sent))
	}

	reply, ok := b.HandleMessage("http://127.0.0.1:39200", `{"id":"r1","op":"bridge.ready","args":{}}`)
	if !ok || len(reply) == 0 {
		t.Fatal("bridge.ready call failed")
	}

	// Expect replayed events (backend.changed, latest app.stateChange, file.dropped) + reply for r1.
	var replayedEvents []string
	for _, msg := range sent {
		if msg.Event != "" {
			replayedEvents = append(replayedEvents, msg.Event)
		}
	}
	if len(replayedEvents) != 3 || replayedEvents[0] != "backend.changed" || replayedEvents[1] != "app.stateChange" || replayedEvents[2] != "file.dropped" {
		t.Fatalf("unexpected replayed event order: %v", replayedEvents)
	}

	// Test stage.syncState and pet.control ops.
	_, ok = b.HandleMessage("http://127.0.0.1:39200", `{"id":"r2","op":"stage.syncState","args":{"skin":"christmas","expression":"happy","mouthLevel":0.6}}`)
	if !ok || sh.lastStage.Skin != "christmas" || sh.lastStage.Expression != "happy" || sh.lastStage.MouthLevel == nil || *sh.lastStage.MouthLevel != 0.6 {
		t.Fatalf("stage.syncState failed: %+v", sh.lastStage)
	}

	_, ok = b.HandleMessage("http://127.0.0.1:39200", `{"id":"r3","op":"pet.control","args":{"action":"show"}}`)
	if !ok || sh.lastPet.Action != "show" {
		t.Fatalf("pet.control failed: %+v", sh.lastPet)
	}
}
