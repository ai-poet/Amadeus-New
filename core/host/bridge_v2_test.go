package host

import (
	"encoding/json"
	"testing"
)

type stubStagePetHost struct {
	Backend
	lastStage StageStatePayload
	lastPet   PetControlRequest
	lastHand  PetHandRequest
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
func (s *stubStagePetHost) HandlePetHand(r PetHandRequest) (PetHandResult, error) {
	s.lastHand = r
	return PetHandResult{Accepted: r.Gesture == "pet" || r.Gesture == "poke"}, nil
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

	// Test stage.syncState (including E3 focus flag, scenePlace/sceneTime, and clip) and pet.control ops.
	_, ok = b.HandleMessage("http://127.0.0.1:39200", `{"id":"r2","op":"stage.syncState","args":{"skin":"christmas","expression":"happy","mouthLevel":0.6,"focus":true,"scenePlace":"lounge","sceneTime":"night","clip":"wake_up"}}`)
	if !ok || sh.lastStage.Skin != "christmas" || sh.lastStage.Expression != "happy" || sh.lastStage.MouthLevel == nil || *sh.lastStage.MouthLevel != 0.6 || sh.lastStage.Focus == nil || !*sh.lastStage.Focus || sh.lastStage.ScenePlace != "lounge" || sh.lastStage.SceneTime != "night" || sh.lastStage.Clip != "wake_up" {
		t.Fatalf("stage.syncState failed: %+v", sh.lastStage)
	}
	_, ok = b.HandleMessage("http://127.0.0.1:39200", `{"id":"r2b","op":"stage.syncState","args":{"focus":false,"clip":"none"}}`)
	if !ok || sh.lastStage.Focus == nil || *sh.lastStage.Focus || sh.lastStage.Clip != "none" {
		t.Fatalf("stage.syncState focus=false/clip=none failed: %+v", sh.lastStage)
	}

	_, ok = b.HandleMessage("http://127.0.0.1:39200", `{"id":"r3","op":"pet.control","args":{"action":"show"}}`)
	if !ok || sh.lastPet.Action != "show" {
		t.Fatalf("pet.control failed: %+v", sh.lastPet)
	}

	// Test pet.control bubble action (E3) with text/emotion/durationMs and empty-text validation.
	if PetControlActionBubble != "bubble" {
		t.Fatalf("PetControlActionBubble = %q, want bubble", PetControlActionBubble)
	}
	bubbleReply, ok := b.HandleMessage("http://127.0.0.1:39200", `{"id":"r3b","op":"pet.control","args":{"action":"bubble","text":"辛苦了，喝口水吧","emotion":"happy","durationMs":6000}}`)
	if !ok || sh.lastPet.Action != PetControlActionBubble || sh.lastPet.Text == nil || *sh.lastPet.Text != "辛苦了，喝口水吧" || sh.lastPet.Emotion == nil || *sh.lastPet.Emotion != "happy" || sh.lastPet.DurationMs == nil || *sh.lastPet.DurationMs != 6000 {
		t.Fatalf("pet.control bubble failed: ok=%v pet=%+v reply=%s", ok, sh.lastPet, bubbleReply)
	}
	var parsedBubble Response
	if err := json.Unmarshal(bubbleReply, &parsedBubble); err != nil || !parsedBubble.OK {
		t.Fatalf("pet.control bubble reply invalid: err=%v resp=%+v", err, parsedBubble)
	}
	badBubbleReply, ok := b.HandleMessage("http://127.0.0.1:39200", `{"id":"r3c","op":"pet.control","args":{"action":"bubble","text":"   "}}`)
	if !ok {
		t.Fatal("expected error reply for empty bubble text")
	}
	var parsedBad Response
	if err := json.Unmarshal(badBubbleReply, &parsedBad); err != nil || parsedBad.OK || parsedBad.Error == nil || parsedBad.Error.Code != "invalid_args" {
		t.Fatalf("expected invalid_args for empty bubble text, got %+v", parsedBad)
	}

	// Test pet.hand op dispatch & SupportedBridgeOps registration.
	foundPetHand := false
	for _, op := range SupportedBridgeOps() {
		if op == "pet.hand" {
			foundPetHand = true
			break
		}
	}
	if !foundPetHand {
		t.Fatalf("SupportedBridgeOps missing pet.hand: %v", SupportedBridgeOps())
	}
	handReply, ok := b.HandleMessage("http://127.0.0.1:39200", `{"id":"r4","op":"pet.hand","args":{"x":0.42,"y":0.68,"gesture":"pet","inside":true,"confidence":0.92}}`)
	if !ok || sh.lastHand.Gesture != "pet" || sh.lastHand.X != 0.42 || sh.lastHand.Y != 0.68 || !sh.lastHand.Inside {
		t.Fatalf("pet.hand failed: ok=%v hand=%+v reply=%s", ok, sh.lastHand, handReply)
	}
	var parsedHand Response
	if err := json.Unmarshal(handReply, &parsedHand); err != nil || !parsedHand.OK {
		t.Fatalf("pet.hand reply invalid: err=%v resp=%+v", err, parsedHand)
	}
}
