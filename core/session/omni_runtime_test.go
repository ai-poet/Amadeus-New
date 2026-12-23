package session

import "testing"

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
