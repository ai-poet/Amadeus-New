package host

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type stubStagePetHost struct {
	Backend
	lastStage StageStatePayload
	lastPet   PetControlRequest
	lastHand  PetHandRequest
}

func (s *stubStagePetHost) Notify(NotifyRequest) (bool, error)             { return true, nil }
func (s *stubStagePetHost) NotificationPermission() (string, error)        { return "granted", nil }
func (s *stubStagePetHost) RequestNotificationPermission() (string, error) { return "granted", nil }
func (s *stubStagePetHost) PermissionStatus(string) (string, error)        { return "granted", nil }
func (s *stubStagePetHost) RequestPermission(string) (string, error)       { return "granted", nil }
func (s *stubStagePetHost) OpenPermissionSettings(string) (bool, error)    { return true, nil }
func (s *stubStagePetHost) OpenURL(string) (bool, error)                   { return true, nil }
func (s *stubStagePetHost) ClipboardRead() (string, error)                 { return "", nil }
func (s *stubStagePetHost) ClipboardWrite(string) error                    { return nil }
func (s *stubStagePetHost) KeepAwake(bool) error                           { return nil }
func (s *stubStagePetHost) Capabilities() CapabilitiesSnapshot {
	return CapabilitiesSnapshot{Version: 1}
}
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

type stubMobileCompanionHost struct {
	stubStagePetHost
	overlayPerm  string
	openSettings bool
	preferSystem bool
	refreshed    bool
	pinnedKind   string
	lastPipReq   PipStateRequest
}

func (s *stubMobileCompanionHost) OverlayPermission() (OverlayPermissionResult, error) {
	return OverlayPermissionResult{Status: s.overlayPerm, Supported: true}, nil
}
func (s *stubMobileCompanionHost) RequestOverlayPermission() (OverlayPermissionResult, error) {
	s.overlayPerm = "granted"
	return OverlayPermissionResult{Status: "granted", Supported: true, Opened: true}, nil
}
func (s *stubMobileCompanionHost) OpenOverlaySettings(preferSystem bool) (bool, error) {
	s.openSettings = true
	s.preferSystem = preferSystem
	return true, nil
}
func (s *stubMobileCompanionHost) WidgetStatus() (WidgetStatusResult, error) {
	return WidgetStatusResult{Available: true, CanPin: true, Kind: "companion"}, nil
}
func (s *stubMobileCompanionHost) RefreshWidget() (WidgetRefreshResult, error) {
	s.refreshed = true
	return WidgetRefreshResult{OK: true, Updated: true, Kind: "companion"}, nil
}
func (s *stubMobileCompanionHost) PinWidget(kind string) (WidgetPinResult, error) {
	s.pinnedKind = kind
	return WidgetPinResult{Supported: true, Requested: true, Kind: kind}, nil
}
func (s *stubMobileCompanionHost) PipStatus() (PipStatusResult, error) {
	return PipStatusResult{OK: true, Supported: true, Enabled: true, InCall: true, Active: false}, nil
}
func (s *stubMobileCompanionHost) SetPipState(req PipStateRequest) (PipStatusResult, error) {
	s.lastPipReq = req
	inCall := req.InCall != nil && *req.InCall
	enabled := req.Enabled == nil || *req.Enabled
	return PipStatusResult{OK: true, Supported: true, Enabled: enabled, InCall: inCall, Active: req.Enter}, nil
}

func TestBridgeMobileOverlayWidgetAndPipOps(t *testing.T) {
	ops := SupportedBridgeOps()
	for _, want := range []string{
		"overlay.permission",
		"overlay.requestPermission",
		"overlay.openSettings",
		"widget.status",
		"widget.refresh",
		"widget.pin",
		"pip.status",
		"pip.setState",
	} {
		found := false
		for _, got := range ops {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("SupportedBridgeOps missing %q", want)
		}
	}

	sh := &stubMobileCompanionHost{overlayPerm: "denied"}
	b := NewBridge(BridgeOptions{Host: sh})
	origin := "http://127.0.0.1:39200"

	checkOK := func(payload string) Response {
		t.Helper()
		raw, ok := b.HandleMessage(origin, payload)
		if !ok {
			t.Fatalf("HandleMessage(%s) returned ok=false", payload)
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil || !resp.OK {
			t.Fatalf("HandleMessage(%s) invalid reply: err=%v resp=%+v", payload, err, resp)
		}
		return resp
	}

	checkOK(`{"id":"m1","op":"permission.status","args":{"name":"overlay"}}`)
	checkOK(`{"id":"m2","op":"overlay.permission","args":{}}`)
	checkOK(`{"id":"m3","op":"overlay.requestPermission","args":{}}`)
	if sh.overlayPerm != "granted" {
		t.Fatalf("overlay.requestPermission did not update stub: %q", sh.overlayPerm)
	}
	checkOK(`{"id":"m4","op":"overlay.openSettings","args":{"preferSystem":true}}`)
	if !sh.openSettings || !sh.preferSystem {
		t.Fatalf("overlay.openSettings not forwarded: open=%v prefer=%v", sh.openSettings, sh.preferSystem)
	}
	checkOK(`{"id":"m5","op":"widget.status","args":{}}`)
	checkOK(`{"id":"m6","op":"widget.refresh","args":{}}`)
	if !sh.refreshed {
		t.Fatal("widget.refresh did not invoke RefreshWidget")
	}
	checkOK(`{"id":"m7","op":"widget.pin","args":{"kind":"companion"}}`)
	if sh.pinnedKind != "companion" {
		t.Fatalf("widget.pin kind = %q, want companion", sh.pinnedKind)
	}
	checkOK(`{"id":"m8","op":"pip.status","args":{}}`)
	checkOK(`{"id":"m9","op":"pip.setState","args":{"inCall":true,"enabled":true,"enter":true}}`)
	if sh.lastPipReq.InCall == nil || !*sh.lastPipReq.InCall || !sh.lastPipReq.Enter {
		t.Fatalf("pip.setState args lost: %+v", sh.lastPipReq)
	}
	checkOK(`{"id":"m10","op":"stage.syncState","args":{"focus":true,"focusMinutes":25,"focusSessions":1,"focusPhase":"focus"}}`)
	if sh.lastStage.FocusMinutes == nil || *sh.lastStage.FocusMinutes != 25 || sh.lastStage.FocusPhase != "focus" {
		t.Fatalf("stage.syncState focus stats lost: %+v", sh.lastStage)
	}
	checkOK(`{"id":"m11","op":"pet.control","args":{"action":"update","style":"phone","muted":true,"passive":true}}`)
	if sh.lastPet.Style == nil || *sh.lastPet.Style != "phone" || sh.lastPet.Muted == nil || !*sh.lastPet.Muted || sh.lastPet.Passive == nil || !*sh.lastPet.Passive {
		t.Fatalf("pet.control mobile overlay fields lost: %+v", sh.lastPet)
	}
}

type stubVideoWatchAndScreenHost struct {
	stubMobileCompanionHost
	openedUsage    bool
	lastLookReq    MobileScreenLookRequest
	stoppedSession bool
	lastAck        MobileScreenLookAck
	lastPrefs      MobileScreenSessionPrefsRequest
}

func (s *stubVideoWatchAndScreenHost) VideoWatchStatus() (VideoWatchStatusResult, error) {
	return VideoWatchStatusResult{
		Supported:         true,
		Enabled:           true,
		Permission:        "granted",
		Running:           true,
		CurrentPackage:    "com.ss.android.ugc.aweme",
		CurrentAppName:    "抖音",
		IsVideoApp:        true,
		ContinuousSeconds: 360,
		TodayVideoSeconds: 1200,
		Thresholds:        []int{5, 15, 30},
	}, nil
}
func (s *stubVideoWatchAndScreenHost) OpenUsageStatsSettings() (bool, error) {
	s.openedUsage = true
	return true, nil
}
func (s *stubVideoWatchAndScreenHost) SensitiveBlacklist() (SensitiveBlacklistResult, error) {
	return SensitiveBlacklistResult{
		Message: "这个页面不方便看哦",
		Total:   1,
		Entries: []SensitiveAppEntry{{PackageName: "com.tencent.mm", Category: "payment_im", Label: "微信"}},
	}, nil
}
func (s *stubVideoWatchAndScreenHost) MobileScreenStatus() (MobileScreenStatusResult, error) {
	return MobileScreenStatusResult{Supported: true, Enabled: true, SessionTTLSec: 180}, nil
}
func (s *stubVideoWatchAndScreenHost) TriggerMobileLookOnce(req MobileScreenLookRequest) (MobileLookLastResult, error) {
	s.lastLookReq = req
	return MobileLookLastResult{Status: "ok", Commentary: "这条视频还挺有意思的嘛。", Mode: "direct-go"}, nil
}
func (s *stubVideoWatchAndScreenHost) StopMobileScreenSession() (MobileScreenStatusResult, error) {
	s.stoppedSession = true
	return MobileScreenStatusResult{Supported: true, Enabled: true, SessionActive: false}, nil
}
func (s *stubVideoWatchAndScreenHost) AckMobileScreenLook(ack MobileScreenLookAck) error {
	s.lastAck = ack
	return nil
}
func (s *stubVideoWatchAndScreenHost) ConsumePendingLookFrame() (PendingLookFrame, error) {
	return PendingLookFrame{Pending: true, RequestID: "req-1", ImageBase64: "AAAA"}, nil
}
func (s *stubVideoWatchAndScreenHost) SetMobileScreenSessionPrefs(req MobileScreenSessionPrefsRequest) (MobileScreenStatusResult, error) {
	s.lastPrefs = req
	return MobileScreenStatusResult{Supported: true, Enabled: true, KeepSession: req.KeepSession, SessionTTLSec: req.SessionTTLSec}, nil
}

func TestBridgeVideoWatchAndMobileScreenOps(t *testing.T) {
	ops := SupportedBridgeOps()
	for _, want := range []string{
		"videoWatch.status",
		"videoWatch.openUsageSettings",
		"videoWatch.blacklist",
		"screen.mobileStatus",
		"screen.lookOnce",
		"screen.stopSession",
		"screen.lookAck",
		"screen.consumePendingLook",
		"screen.setSessionPrefs",
	} {
		found := false
		for _, got := range ops {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("SupportedBridgeOps missing %q", want)
		}
	}

	sh := &stubVideoWatchAndScreenHost{}
	b := NewBridge(BridgeOptions{Host: sh})
	origin := "http://127.0.0.1:39200"

	checkOK := func(payload string) Response {
		t.Helper()
		raw, ok := b.HandleMessage(origin, payload)
		if !ok {
			t.Fatalf("HandleMessage(%s) returned ok=false", payload)
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil || !resp.OK {
			t.Fatalf("HandleMessage(%s) invalid reply: err=%v resp=%+v", payload, err, resp)
		}
		return resp
	}

	checkOK(`{"id":"v1","op":"permission.status","args":{"name":"usageStats"}}`)
	checkOK(`{"id":"v2","op":"videoWatch.status","args":{}}`)
	checkOK(`{"id":"v3","op":"videoWatch.openUsageSettings","args":{}}`)
	if !sh.openedUsage {
		t.Fatal("videoWatch.openUsageSettings did not invoke OpenUsageStatsSettings")
	}
	checkOK(`{"id":"v4","op":"videoWatch.blacklist","args":{}}`)
	checkOK(`{"id":"v5","op":"screen.mobileStatus","args":{}}`)
	checkOK(`{"id":"v6","op":"screen.lookOnce","args":{"source":"overlay"}}`)
	if sh.lastLookReq.Source != "overlay" {
		t.Fatalf("screen.lookOnce source = %q, want overlay", sh.lastLookReq.Source)
	}
	checkOK(`{"id":"v7","op":"screen.stopSession","args":{}}`)
	if !sh.stoppedSession {
		t.Fatal("screen.stopSession did not invoke StopMobileScreenSession")
	}
	checkOK(`{"id":"v8","op":"screen.lookAck","args":{"requestId":"req-1","status":"reply","text":"挺好玩的","emotion":"happy"}}`)
	if sh.lastAck.RequestID != "req-1" || sh.lastAck.Status != "reply" || sh.lastAck.Text != "挺好玩的" {
		t.Fatalf("screen.lookAck lost fields: %+v", sh.lastAck)
	}
	checkOK(`{"id":"v9","op":"screen.consumePendingLook","args":{}}`)
	checkOK(`{"id":"v10","op":"screen.setSessionPrefs","args":{"keepSession":true,"sessionTtlSec":180}}`)
	if !sh.lastPrefs.KeepSession || sh.lastPrefs.SessionTTLSec != 180 {
		t.Fatalf("screen.setSessionPrefs lost fields: %+v", sh.lastPrefs)
	}
}

func TestBridgeQueuedEventsLookFrame60sTTLAndDrop(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	var sent []string
	b := NewBridge(BridgeOptions{
		EnableReplayBuffer: true,
		Now:                func() time.Time { return now },
		Send: func(msg []byte) {
			sent = append(sent, string(msg))
		},
	})

	// 1. Queuing a second screen.lookFrame replaces the older one (no pileup).
	b.EmitEvent("screen.lookFrame", map[string]any{"requestId": "req-old", "imageBase64": "OLD"})
	b.EmitEvent("screen.lookFrame", map[string]any{"requestId": "req-new", "imageBase64": "NEW"})
	b.EmitEvent("videoWatch.threshold", map[string]any{"thresholdMinutes": 5})

	// 2. Advancing past 60s expires screen.lookFrame before MarkReady while keeping non-TTL events.
	now = now.Add(61 * time.Second)
	replayed := b.MarkReady()
	if replayed != 1 || len(sent) != 1 || !strings.Contains(sent[0], "videoWatch.threshold") {
		t.Fatalf("expired screen.lookFrame should be pruned on MarkReady: replayed=%d sent=%v", replayed, sent)
	}

	// 3. Within 60s, DropQueuedEvent removes screen.lookFrame so ConsumePendingLook never double-delivers.
	sent = nil
	b.ResetReady()
	b.EmitEvent("screen.lookFrame", map[string]any{"requestId": "req-live", "imageBase64": "LIVE"})
	if dropped := b.DropQueuedEvent("screen.lookFrame"); dropped != 1 {
		t.Fatalf("DropQueuedEvent = %d, want 1", dropped)
	}
	if n := b.MarkReady(); n != 0 || len(sent) != 0 {
		t.Fatalf("dropped screen.lookFrame must not replay: n=%d sent=%v", n, sent)
	}

	// 4. Unexpired screen.lookFrame (<60s) still replays cleanly when not dropped.
	sent = nil
	b.ResetReady()
	b.EmitEvent("screen.lookFrame", map[string]any{"requestId": "req-fresh", "imageBase64": "FRESH"})
	now = now.Add(30 * time.Second)
	if n := b.MarkReady(); n != 1 || len(sent) != 1 || !strings.Contains(sent[0], "req-fresh") {
		t.Fatalf("fresh screen.lookFrame (<60s) should replay: n=%d sent=%v", n, sent)
	}
}

type screenReceiptBackend struct{ stubVideoWatchAndScreenHost }

func (s *screenReceiptBackend) StopMobileScreenSession() (MobileScreenStatusResult, error) {
	released := false
	return MobileScreenStatusResult{Supported: true, SessionActive: true, ReleaseUnconfirmed: true, StopReason: "timeout", Released: &released, Epoch: 17}, nil
}

func TestBridgeScreenReleaseAndOneTimeFrame(t *testing.T) {
	var sends, claims int
	b := NewBridge(BridgeOptions{Host: &screenReceiptBackend{}, EnableReplayBuffer: true, Send: func([]byte) { sends++ },
		SendLookFrame: func(id string, msg []byte) {
			claims++
			if id != "req-1" || !strings.Contains(string(msg), `"imageBase64":"AAAA"`) {
				t.Fatalf("invalid frame %s", msg)
			}
		},
	})
	call := func(op string) map[string]any {
		t.Helper()
		raw, ok := b.HandleMessage("http://127.0.0.1:39200", `{"id":"s","op":"`+op+`","args":{}}`)
		var res struct {
			OK     bool
			Result map[string]any
		}
		if !ok || json.Unmarshal(raw, &res) != nil || !res.OK {
			t.Fatalf("bad reply %s", raw)
		}
		return res.Result
	}
	old := call("screen.mobileStatus")
	for _, field := range []string{"released", "stopping", "releaseUnconfirmed", "stopReason", "epoch"} {
		if _, exists := old[field]; exists {
			t.Fatalf("new zero value %s in legacy response", field)
		}
	}
	st := call("screen.stopSession")
	if st["sessionActive"] != true || st["releaseUnconfirmed"] != true || st["released"] != false || st["epoch"] != float64(17) || st["stopReason"] != "timeout" {
		t.Fatalf("lost receipt: %v", st)
	}
	f := PendingLookFrame{Pending: true, RequestID: "req-1", ImageBase64: "AAAA"}
	b.EmitEvent("screen.lookFrame", f)
	b.EmitEvent("screen.lookResult", MobileLookLastResult{Status: "ok"})
	b.EmitEvent("screen.sessionEnded", map[string]any{"epoch": 3})
	if b.CanPushLook() || b.MarkReady() != 0 || claims != 0 || !b.CanPushLook() {
		t.Fatal("screen frame entered replay buffer")
	}
	b.EmitEvent("screen.lookFrame", f)
	if claims != 1 || sends != 2 {
		t.Fatal("push bypassed frame gate")
	}
	if call("screen.consumePendingLook")["pending"] != true || claims != 2 || sends != 2 {
		t.Fatal("pull bypassed frame gate")
	}
}
