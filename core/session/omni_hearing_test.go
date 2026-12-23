package session

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

// 回归：App 在切换拾音模式/静音时会补发一条 listen:stop（mode=realtime）。
// server_vad 下断句归上游，这条 stop 不能把上行永久关掉，否则后续没有配套
// listen:start 的音频会被 AppendAudio 静默丢弃，表现为"模型听不见、也不打断"。
func TestOmniServerVADStopInputKeepsUplinkOpen(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	session, _ := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{}, func(config *OmniSessionConfig) {
		config.InputFormat = AudioFormat{Format: "pcm", SampleRate: 16000, Channels: 1}
		autoCreate := false
		config.Session.TurnDetection = &omni.TurnDetection{Type: "server_vad", CreateResponse: &autoCreate}
	})

	if err := session.startInput("realtime"); err != nil {
		t.Fatalf("startInput(realtime) = %v", err)
	}
	if err := session.stopInput(); err != nil {
		t.Fatalf("server_vad 下 stopInput 必须是无操作，实际报错 %v", err)
	}

	pcm := testPCMBytes(make([]int16, 960)) // 60ms / 16k / mono
	if err := session.AppendAudio(pcm); err != nil {
		t.Fatalf("AppendAudio = %v", err)
	}
	event := readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferAppend)

	var encoded string
	if err := json.Unmarshal(event["audio"], &encoded); err != nil {
		t.Fatal(err)
	}
	if decoded, err := base64.StdEncoding.DecodeString(encoded); err != nil || len(decoded) != 1920 {
		t.Fatalf("上行 PCM 字节数 = %d（err=%v），期望 1920：stop 之后音频仍必须转发给上游", len(decoded), err)
	}
}

// Manual（按键说话）语义必须保留：listen:stop 后提交并请求回复，且不再接收尾帧。
func TestOmniManualStopInputStillLatchesUplink(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	session, _ := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{}, func(config *OmniSessionConfig) {
		config.InputFormat = AudioFormat{Format: "pcm", SampleRate: 16000, Channels: 1}
	})

	if err := session.startInput("manual"); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventSessionUpdate) // turn_detection: null

	if err := session.AppendAudio(testPCMBytes(make([]int16, 960))); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferAppend)

	if err := session.stopInput(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferCommit)
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)

	// 松键后的尾帧必须被丢弃。
	if err := session.AppendAudio(testPCMBytes(make([]int16, 960))); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-upstream.events:
		t.Fatalf("manual stop 后仍向上游发送了 %v", event["type"])
	case <-time.After(200 * time.Millisecond):
	}
}
