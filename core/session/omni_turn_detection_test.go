package session

import (
	"reflect"
	"testing"

	config_types "github.com/ai-poet/amadeus-system-new/core/config"
)

func TestQwenTurnDetectionSilenceDuration(t *testing.T) {
	intPtr := func(v int) *int { return &v }

	cases := []struct {
		name        string
		modelConfig map[string]interface{}
		wantMS      *int
	}{
		{
			name:        "model config 500",
			modelConfig: map[string]interface{}{"silence_duration_ms": "500"},
			wantMS:      intPtr(500),
		},
		{
			name:        "model config with spaces",
			modelConfig: map[string]interface{}{"silence_duration_ms": " 500 "},
			wantMS:      intPtr(500),
		},
		{
			name:        "boundary min 200",
			modelConfig: map[string]interface{}{"silence_duration_ms": "200"},
			wantMS:      intPtr(200),
		},
		{
			name:        "boundary max 6000",
			modelConfig: map[string]interface{}{"silence_duration_ms": "6000"},
			wantMS:      intPtr(6000),
		},
		{
			name:        "below range 199 ignored without panic",
			modelConfig: map[string]interface{}{"silence_duration_ms": "199"},
			wantMS:      nil,
		},
		{
			name:        "above range 6001 ignored without panic",
			modelConfig: map[string]interface{}{"silence_duration_ms": "6001"},
			wantMS:      nil,
		},
		{
			name:        "non-numeric abc ignored without panic",
			modelConfig: map[string]interface{}{"silence_duration_ms": "abc"},
			wantMS:      nil,
		},
		{
			name:        "empty string omitted",
			modelConfig: map[string]interface{}{"silence_duration_ms": ""},
			wantMS:      nil,
		},
		{
			name:        "unconfigured omitted for upstream default 800",
			modelConfig: nil,
			wantMS:      nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {

			got := qwenTurnDetectionForConfig(tc.modelConfig)
			if got == nil {
				t.Fatal("qwenTurnDetectionForConfig 不得返回 nil")
			}
			if got.Type != "server_vad" {
				t.Fatalf("Type = %q，期望 server_vad", got.Type)
			}
			if got.CreateResponse == nil || *got.CreateResponse {
				t.Fatalf("CreateResponse = %v，期望 false", got.CreateResponse)
			}
			if tc.wantMS == nil {
				if got.SilenceDurationMS != nil {
					t.Fatalf("SilenceDurationMS = %d，期望 nil（不写字段）", *got.SilenceDurationMS)
				}
				return
			}
			if got.SilenceDurationMS == nil || *got.SilenceDurationMS != *tc.wantMS {
				t.Fatalf("SilenceDurationMS = %v，期望 %d", got.SilenceDurationMS, *tc.wantMS)
			}
		})
	}
}

func TestQwenTurnDetectionAlwaysServerVAD(t *testing.T) {
	cases := []struct {
		name   string
		config map[string]interface{}
	}{
		{name: "nil config", config: nil},
		{name: "empty config", config: map[string]interface{}{}},
		{name: "legacy turn_detection_type=none ignored", config: map[string]interface{}{"turn_detection_type": "none"}},
		{name: "legacy turn_detection_type=null ignored", config: map[string]interface{}{"turn_detection_type": "null"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := qwenTurnDetectionForConfig(tc.config)
			if got == nil {
				t.Fatal("qwenTurnDetectionForConfig 不得返回 nil")
			}
			if got.Type != "server_vad" {
				t.Fatalf("Type = %q，期望 server_vad", got.Type)
			}
			if got.CreateResponse == nil || *got.CreateResponse {
				t.Fatalf("CreateResponse = %v，期望显式 false（由本地显式发 response.create）", got.CreateResponse)
			}
		})
	}
}

func TestQwenTurnDetectionDecoupledFromWakeGateVAD(t *testing.T) {
	configWithSilence := map[string]interface{}{
		"model":               "qwen3.8-omni-flash-realtime",
		"dialect":             "qwen",
		"silence_duration_ms": "750",
	}

	baseline := qwenTurnDetectionForConfig(configWithSilence)

	deviceCfg := config_types.UConfig{
		Vad: config_types.VadConfig{
			Provider: "webrtc_vad",
			Config: map[string]interface{}{
				"threshold":            0.9,
				"min_silence_duration": 1500,
			},
		},
		Llm: config_types.LlmConfig{
			Provider: "omni",
			Config:   configWithSilence,
		},
	}

	after := qwenTurnDetectionForConfig(deviceCfg.Llm.Config)
	if !reflect.DeepEqual(baseline, after) {
		t.Fatalf("修改本地唤醒门控 VAD 配置后 turn_detection 发生变化：baseline=%+v after=%+v", baseline, after)
	}
	if after.Type != "server_vad" || after.SilenceDurationMS == nil || *after.SilenceDurationMS != 750 {
		t.Fatalf("turn_detection 结果异常：%+v", after)
	}
}
