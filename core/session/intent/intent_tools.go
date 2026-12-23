package intent

import (
	"strings"

	types "github.com/ai-poet/amadeus-system-new/core/config"
)

var pythonNecessaryToolAliases = map[string][]string{
	"handle_exit_intent":         {"handle_exit_intent", "exit_conversation"},
	"plugin_loader":              {"plugin_loader"},
	"get_time":                   {"get_time"},
	"get_lunar":                  {"get_lunar"},
	"generate_image":             {"generate_image", "generate_image_tool"},
	"clear_conversation_history": {"clear_conversation_history"},
	"send_email":                 {"send_email"},
}

var configuredToolAliases = map[string][]string{
	"change_role":    {"change_role", "switch_agent", "switch_device_role", "restore_device_default_role"},
	"get_news":       {"get_news", "get_news_from_newsnow", "get_news_from_chinanews"},
	"generate_image": {"generate_image", "generate_image_tool"},
	"play_music":     {"play_music", "play_online_music", "list_music", "control_music_playback"},
	// prod handle_alarm 对应 Go alarm_manage
	"handle_alarm":      {"handle_alarm", "alarm_manage"},
	"alarm_manage":      {"alarm_manage", "handle_alarm"},
	"list_music":        {"list_music"},
	"play_online_music": {"play_online_music", "play_music"},
}

func FilterToolsByIntentConfig(tools map[string]InvokableTool, config types.UConfig) map[string]InvokableTool {
	provider := strings.ToLower(strings.TrimSpace(config.Intent.Provider))
	functions := config.Intent.Functions
	if provider == "nointent" {
		return map[string]InvokableTool{}
	}
	if (provider == "" || provider == "function_call") && len(functions) == 0 && len(config.Intent.Config) == 0 {
		return tools
	}

	allowed := make(map[string]struct{})
	for _, aliases := range pythonNecessaryToolAliases {
		AllowToolAliases(allowed, aliases)
	}
	for _, functionName := range functions {
		functionName = strings.TrimSpace(functionName)
		if functionName == "" {
			continue
		}
		if aliases, ok := configuredToolAliases[functionName]; ok {
			AllowToolAliases(allowed, aliases)
			continue
		}
		allowed[functionName] = struct{}{}
	}

	filtered := make(map[string]InvokableTool, len(tools))
	for name, invokable := range tools {
		if _, ok := allowed[name]; ok || isDeviceIotTool(name) {
			filtered[name] = invokable
		}
	}
	return filtered
}

// isDeviceIotTool 判断是否为设备端 MCP 工具（固件工具统一以 self. 开头，
// 注册进 LLM 前会被 SanitizeToolName 转成 self_ 前缀）。
// 意图 functions 白名单只约束服务端插件，设备端工具与 Python 旧版保持一致，始终放行。
func isDeviceIotTool(name string) bool {
	return strings.HasPrefix(name, "self_") || strings.HasPrefix(name, "self.")
}

func AllowToolAliases(allowed map[string]struct{}, aliases []string) {
	for _, alias := range aliases {
		if alias = strings.TrimSpace(alias); alias != "" {
			allowed[alias] = struct{}{}
		}
	}
}
