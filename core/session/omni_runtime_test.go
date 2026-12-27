package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniTTSModeConfiguration(t *testing.T) {
	for input, want := range map[string]OmniTTSMode{
		"":             OmniTTSModeAudio,
		"omni_audio":   OmniTTSModeAudio,
		"external_tts": OmniTTSModeExternalTTS,
	} {
		got, err := normalizeOmniTTSMode(input)
		if err != nil || got != want {
			t.Fatalf("normalizeOmniTTSMode(%q) = %q, %v；期望 %q", input, got, err, want)
		}
	}
	if _, err := normalizeOmniTTSMode("invalid"); err == nil {
		t.Fatal("非法 tts_mode 必须报错，不能静默降级")
	}
}

func TestOmniConfigDeviceValuePrecedesServerFallback(t *testing.T) {
	if got := omniConfigString(map[string]interface{}{"url": "ws://device"}, "url", "ws://server-fallback"); got != "ws://device" {
		t.Fatalf("设备配置优先级错误：%q", got)
	}
	if got := omniConfigString(nil, "url", "ws://server-fallback"); got != "ws://server-fallback" {
		t.Fatalf("服务端兜底配置错误：%q", got)
	}
	if !isOmniProvider(" Omni ") || isOmniProvider("openai") {
		t.Fatal("omni provider 分派识别错误")
	}
}

// R-01 (2026-12-27 retest): a realtime_qwen profile with an external CosyVoice
// voice (ttsVoice=longanyang) must keep that voice on the CosyVoice TTS
// channel only. The realtime session.update must not carry it: the qwen
// realtime endpoint rejects it with "Voice 'longanyang' is not supported" and
// the turn ends with no reply.
func TestQwenRealtimeSessionDoesNotReuseCosyVoiceTTSVoice(t *testing.T) {
	cases := []struct {
		name      string
		ttsMode   config.TTSMode
		native    bool
		wantVoice string
	}{
		{"external cosyvoice tts, text only", config.TTSModeQwen, false, ""},
		{"native audio uses dialect default", config.TTSModeNative, true, "Tina"},
		{"tts off, text only", config.TTSModeOff, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := config.ApplyProviderDefaults(config.ProviderProfile{
				Kind:     config.ProviderRealtimeQwen,
				APIKey:   "sk-ws-real-key-0000",
				TTSMode:  tc.ttsMode,
				TTSVoice: "longanyang",
			})
			u, err := p.ToUserConfig()
			if err != nil {
				t.Fatalf("ToUserConfig: %v", err)
			}
			if _, has := u.Llm.Config["voice"]; has {
				t.Fatalf("llmCfg leaked TTSVoice into the realtime session: %v", u.Llm.Config["voice"])
			}
			sc := qwenSessionConfig(u.Llm.Config, !tc.native)
			if sc.Voice != tc.wantVoice {
				t.Fatalf("session voice = %q, want %q", sc.Voice, tc.wantVoice)
			}
			for _, m := range sc.Modalities {
				if m == "audio" {
					if sc.Audio == nil || sc.Audio.Output == nil {
						t.Fatal("audio modality without audio.output")
					}
					if sc.Audio.Output.Voice == "longanyang" {
						t.Fatal("cosyvoice voice leaked into realtime audio output")
					}
				}
			}
			raw, err := json.Marshal(sc)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "longanyang") {
				t.Fatalf("session.update payload carries the cosyvoice voice: %s", raw)
			}
			// The external CosyVoice channel still speaks longanyang.
			if tc.ttsMode == config.TTSModeQwen {
				if u.Tts.Provider != "qwen_audio_tts" || u.Tts.Config["voice"] != "longanyang" {
					t.Fatalf("external TTS voice changed: %+v", u.Tts)
				}
			}
		})
	}
}

// An explicitly configured session voice still reaches session.update.
func TestQwenRealtimeSessionHonoursExplicitSessionVoice(t *testing.T) {
	p := config.ApplyProviderDefaults(config.ProviderProfile{
		Kind:         config.ProviderRealtimeQwen,
		APIKey:       "sk-ws-real-key-0000",
		TTSMode:      config.TTSModeQwen,
		TTSVoice:     "longanyang",
		SessionVoice: "Cherry",
	})
	u, err := p.ToUserConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Llm.Config["voice"]; got != "Cherry" {
		t.Fatalf("llmCfg voice = %v, want Cherry", got)
	}
	if got := qwenSessionConfig(u.Llm.Config, false).Voice; got != "Cherry" {
		t.Fatalf("session voice = %q, want Cherry", got)
	}
	if u.Tts.Config["voice"] != "longanyang" {
		t.Fatalf("external TTS voice = %v, want longanyang", u.Tts.Config["voice"])
	}
}

func TestOmniUpstreamErrorSummaryCarriesMessageAndParam(t *testing.T) {
	got := omniUpstreamErrorSummary(omni.ErrorDetail{
		Type:    "invalid_request_error",
		Code:    "INVALID_PARAMETER",
		Message: "<400> InternalError.Algo.InvalidParameter: Voice 'longanyang' is not supported.",
		Param:   "session.voice",
	})
	want := "omni: upstream error: request_error (<400> InternalError.Algo.InvalidParameter: Voice 'longanyang' is not supported.; param=session.voice)"
	if got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
	if got := omniUpstreamErrorSummary(omni.ErrorDetail{Type: "invalid_request_error"}); got != "omni: upstream error: request_error" {
		t.Fatalf("bare summary = %q", got)
	}
	got = omniUpstreamErrorSummary(omni.ErrorDetail{Code: "invalid_commit", Message: "line1\nline2"})
	if got != "omni: upstream error: invalid_commit (line1 line2)" {
		t.Fatalf("flattened summary = %q", got)
	}
	long := strings.Repeat("x", 400)
	if got := omniUpstreamErrorSummary(omni.ErrorDetail{Code: "c", Message: long}); len([]rune(got)) > 260 {
		t.Fatalf("summary not bounded: %d runes", len([]rune(got)))
	}
}
