package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/session/intent"
)

// sanitizeToolName maps an MCP tool name (e.g. "self.reminder.create") to the
// [A-Za-z0-9_] identifier expected by Omni function calling ("self_reminder_create").
func sanitizeToolName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range strings.TrimSpace(name) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

type mcpInvokableTool struct {
	client        *mcp.Client
	originalName  string
	sanitizedName string
	description   string
	parameters    json.RawMessage
}

func (t *mcpInvokableTool) Info(context.Context) (*intent.ToolInfo, error) {
	return &intent.ToolInfo{
		Name:        t.sanitizedName,
		Description: t.description,
		Parameters:  t.parameters,
	}, nil
}

func (t *mcpInvokableTool) InvokableRun(ctx context.Context, arguments string) (string, error) {
	raw := strings.TrimSpace(arguments)
	if raw == "" {
		raw = "{}"
	}
	res, err := t.client.CallTool(ctx, t.originalName, json.RawMessage(raw))
	if err != nil {
		return "", err
	}
	return mcp.ResultText(res), nil
}

// loadOmniTools queries the local in-process MCP client (when configured) and
// maps visible MCP tools to Omni function definitions with sanitized names.
// MCP tools bypass FilterToolsByIntentConfig; handshake or list errors degrade
// gracefully to an empty tool set without failing session startup.
func (s *ChatSession) loadOmniTools(ctx context.Context) (map[string]intent.InvokableTool, []omni.Tool, error) {
	if s.mcpClient == nil {
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	if err := s.mcpClient.Initialize(ctx); err != nil {
		log.Warnf("omni: local MCP initialize failed (degrading without tools): %v", err)
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	return s.fetchMCPTools(ctx)
}

func (s *ChatSession) fetchMCPTools(ctx context.Context) (map[string]intent.InvokableTool, []omni.Tool, error) {
	if s.mcpClient == nil {
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	mcpTools, err := s.mcpClient.ListTools(ctx)
	if err != nil {
		log.Warnf("omni: local MCP tools/list failed: %v", err)
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	tools := make(map[string]intent.InvokableTool, len(mcpTools))
	for _, mt := range mcpTools {
		sanitized := sanitizeToolName(mt.Name)
		if sanitized == "" {
			continue
		}
		params := mt.InputSchema
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		tools[sanitized] = &mcpInvokableTool{
			client:        s.mcpClient,
			originalName:  mt.Name,
			sanitizedName: sanitized,
			description:   mt.Description,
			parameters:    params,
		}
	}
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

func hashOmniTools(defs []omni.Tool) string {
	if defs == nil {
		defs = []omni.Tool{}
	}
	raw, _ := json.Marshal(defs)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *ChatSession) setOmniTools(tools map[string]intent.InvokableTool, defs []omni.Tool) (changed bool) {
	h := hashOmniTools(defs)
	s.toolsMu.Lock()
	defer s.toolsMu.Unlock()
	if s.toolsHash == h && s.toolsMap != nil {
		return false
	}
	s.toolsMap = tools
	s.toolsHash = h
	return true
}

func (s *ChatSession) currentOmniTools() map[string]intent.InvokableTool {
	s.toolsMu.RLock()
	defer s.toolsMu.RUnlock()
	return s.toolsMap
}

func (s *ChatSession) refreshOmniTools(ctx context.Context) {
	if s.mcpClient == nil || ctx.Err() != nil {
		return
	}
	// If initial handshake had failed, retry initialize before listing.
	if name, _, _ := s.mcpClient.ServerInfo(); name == "" {
		if err := s.mcpClient.Initialize(ctx); err != nil {
			log.Warnf("omni: local MCP re-initialize failed: %v", err)
			return
		}
	}
	tools, defs, err := s.fetchMCPTools(ctx)
	if err != nil {
		log.Warnf("omni: refresh local MCP tools failed: %v", err)
		return
	}
	if !s.setOmniTools(tools, defs) {
		return
	}
	if s.omniSession != nil {
		if err := s.omniSession.UpdateTools(defs); err != nil {
			log.Warnf("omni: UpdateTools after MCP change failed: %v", err)
		}
	}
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
