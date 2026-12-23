package session

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/session/intent"
)

func (s *ChatSession) loadOmniTools(ctx context.Context) (map[string]intent.InvokableTool, []omni.Tool, error) {
	// P1 has no registered in-process tools. Preserve the whitelist and
	// schema conversion for local tools; never ask a device or MCP service.
	tools := intent.FilterToolsByIntentConfig(map[string]intent.InvokableTool{}, s.clientState.DeviceConfig)
	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	sort.Strings(names)
	definitions := make([]omni.Tool, 0, len(names))
	for _, name := range names {
		info, err := tools[name].Info(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("omni: 读取工具 %s schema: %w", name, err)
		}
		if info == nil {
			continue
		}
		parameters := info.Parameters
		if len(parameters) == 0 {
			parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		definitions = append(definitions, omni.Tool{
			Type:        "function",
			Name:        info.Name,
			Description: info.Description,
			Parameters:  parameters,
		})
	}
	return tools, definitions, nil
}

// filterVideoCallTools 在视频通话进行中从 Omni 工具快照里移除设备拍照工具（原键 self.camera.take_photo
// 及固件侧别名 self_camera_take_photo），其余工具不受影响。入参为 nil 时返回空 map。
// 不改动调用方传入的 map：始终返回新 map。
func filterVideoCallTools(tools map[string]intent.InvokableTool, videoCallActive bool) map[string]intent.InvokableTool {
	filtered := make(map[string]intent.InvokableTool, len(tools))
	for name, invokable := range tools {
		if videoCallActive && isVideoCallForbiddenTool(name) {
			continue
		}
		filtered[name] = invokable
	}
	return filtered
}

// isVideoCallForbiddenTool 判断工具名是否为视频通话期间需要隐藏的设备拍照工具，
// 同时兼容带点原名与固件侧下划线别名（self.camera.take_photo / self_camera_take_photo）。
func isVideoCallForbiddenTool(name string) bool {
	normalized := strings.ReplaceAll(strings.TrimSpace(name), ".", "_")
	return normalized == "self_camera_take_photo"
}

// executeOmniTool 只允许调用 session.update 中已声明的本地工具。
func executeOmniTool(ctx context.Context, tools map[string]intent.InvokableTool, name, arguments string) (string, error) {
	if t := tools[name]; t != nil {
		return t.InvokableRun(ctx, arguments)
	}
	return "", fmt.Errorf("omni: unknown local tool %q", name)
}
