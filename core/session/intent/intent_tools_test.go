package intent

import (
	"context"
	"testing"

	configtypes "github.com/ai-poet/amadeus-system-new/core/config"
)

type namedTool struct {
	name string
}

func (t namedTool) Info(context.Context) (*ToolInfo, error) {
	return &ToolInfo{Name: t.name}, nil
}

func (t namedTool) InvokableRun(context.Context, string) (string, error) {
	return "", nil
}

func toolMap(names ...string) map[string]InvokableTool {
	tools := make(map[string]InvokableTool, len(names))
	for _, name := range names {
		tools[name] = namedTool{name: name}
	}
	return tools
}

func TestFilterToolsByIntentConfigAlwaysAllowsDeviceIotTools(t *testing.T) {
	tools := toolMap("self_alarm_set_alarm", "self_lamp_turn_on", "self_screen_set_brightness", "get_weather")

	filtered := FilterToolsByIntentConfig(tools, configtypes.UConfig{
		Intent: configtypes.IntentConfig{
			Provider:  "function_call",
			Functions: []string{"play_music"},
		},
	})

	for _, name := range []string{"self_alarm_set_alarm", "self_lamp_turn_on", "self_screen_set_brightness"} {
		if _, ok := filtered[name]; !ok {
			t.Fatalf("device tool %s should survive intent filtering, got %d tools", name, len(filtered))
		}
	}
	if _, ok := filtered["get_weather"]; ok {
		t.Fatalf("get_weather should be filtered out when not in intent functions")
	}
}

func TestFilterToolsByIntentConfigNoIntentStillDisablesDeviceTools(t *testing.T) {
	tools := toolMap("self_alarm_set_alarm", "get_time")

	filtered := FilterToolsByIntentConfig(tools, configtypes.UConfig{
		Intent: configtypes.IntentConfig{Provider: "nointent"},
	})

	if len(filtered) != 0 {
		t.Fatalf("nointent should disable all tools, got %d", len(filtered))
	}
}

func TestFilterToolsByIntentConfigFunctionCallWithoutWhitelistAllowsAll(t *testing.T) {
	tools := toolMap("get_weather", "hass_get_state", "self_alarm_set_alarm")

	filtered := FilterToolsByIntentConfig(tools, configtypes.UConfig{
		Intent: configtypes.IntentConfig{Provider: "function_call"},
	})

	if len(filtered) != len(tools) {
		t.Fatalf("function_call without whitelist should preserve all %d tools, got %d", len(tools), len(filtered))
	}
	for _, name := range []string{"get_weather", "hass_get_state", "self_alarm_set_alarm"} {
		if _, ok := filtered[name]; !ok {
			t.Fatalf("tool %s should be preserved when function_call has no whitelist", name)
		}
	}
}

func TestFilterToolsByIntentConfigAlwaysAllowsSendEmail(t *testing.T) {
	tools := toolMap("send_email", "get_weather", "play_music", "hass_get_state", "self.lamp.turn_on", "self_alarm_set_alarm")

	// functions 不含 send_email 时，send_email 与设备端 self.xxx 工具仍保留；在白名单内的 get_weather 保留，未在白名单的 hass_get_state 被过滤。
	filteredWithWeather := FilterToolsByIntentConfig(tools, configtypes.UConfig{
		Intent: configtypes.IntentConfig{
			Provider:  "function_call",
			Functions: []string{"get_weather", "play_music"},
		},
	})
	for _, name := range []string{"send_email", "get_weather", "play_music", "self.lamp.turn_on", "self_alarm_set_alarm"} {
		if _, ok := filteredWithWeather[name]; !ok {
			t.Fatalf("tool %s should survive intent filtering, got %d tools", name, len(filteredWithWeather))
		}
	}
	if _, ok := filteredWithWeather["hass_get_state"]; ok {
		t.Fatalf("hass_get_state should be filtered out when not in intent functions")
	}

	// get_weather 不在 functions 中时仍按原语义被过滤，而 send_email 与 self.xxx 始终保留。
	filteredWithoutWeather := FilterToolsByIntentConfig(tools, configtypes.UConfig{
		Intent: configtypes.IntentConfig{
			Provider:  "function_call",
			Functions: []string{"play_music"},
		},
	})
	for _, name := range []string{"send_email", "play_music", "self.lamp.turn_on", "self_alarm_set_alarm"} {
		if _, ok := filteredWithoutWeather[name]; !ok {
			t.Fatalf("tool %s should survive intent filtering, got %d tools", name, len(filteredWithoutWeather))
		}
	}
	if _, ok := filteredWithoutWeather["get_weather"]; ok {
		t.Fatalf("get_weather should be filtered out when not in intent functions")
	}
	if _, ok := filteredWithoutWeather["hass_get_state"]; ok {
		t.Fatalf("hass_get_state should be filtered out when not in intent functions")
	}

	// nointent 仍关闭全部工具（含 send_email）。
	noIntentFiltered := FilterToolsByIntentConfig(tools, configtypes.UConfig{
		Intent: configtypes.IntentConfig{Provider: "nointent"},
	})
	if len(noIntentFiltered) != 0 {
		t.Fatalf("nointent should disable all tools including send_email, got %d", len(noIntentFiltered))
	}
}
