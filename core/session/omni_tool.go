package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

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
	onImage       func(mimeType, base64Data string) error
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
	if !res.IsError && t.onImage != nil {
		for _, img := range mcp.ResultImages(res) {
			if attachErr := t.onImage(img.MIMEType, img.Data); attachErr != nil {
				log.Warnf("omni: attach MCP tool %s image failed: %v", t.originalName, attachErr)
			}
		}
	}
	return mcp.ResultText(res), nil
}

// mcpCallTimeout bounds one local MCP handshake/list round trip made while a
// session starts or refreshes its tools: a stalled MCP server must not stall
// session startup (the in-process transport is fast; a future WS transport
// could be slow).
const mcpCallTimeout = 3 * time.Second

func withMCPCallTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, mcpCallTimeout)
}

// loadOmniTools queries the local in-process MCP client (when configured) and
// maps visible MCP tools to Omni function definitions with sanitized names.
// MCP tools bypass FilterToolsByIntentConfig; a handshake or initial list
// error degrades gracefully to an empty tool set without failing session
// startup (runtime refreshes keep the previous snapshot and report errors).
func (s *ChatSession) loadOmniTools(ctx context.Context) (map[string]intent.InvokableTool, []omni.Tool, error) {
	if s.mcpClient == nil {
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	initCtx, cancel := withMCPCallTimeout(ctx)
	err := s.mcpClient.Initialize(initCtx)
	cancel()
	if err != nil {
		log.Warnf("omni: local MCP initialize failed (degrading without tools): %v", err)
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	tools, defs, err := s.fetchMCPTools(ctx)
	if err != nil {
		// The initial tools/list failure degrades to "no tools" like the handshake
		// failure above: a chat-only session must still start. Runtime refreshes
		// keep the previous snapshot and return the error (see refreshOmniTools).
		log.Warnf("omni: local MCP tools/list failed on startup (degrading without tools): %v", err)
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	return tools, defs, nil
}

func (s *ChatSession) fetchMCPTools(ctx context.Context) (map[string]intent.InvokableTool, []omni.Tool, error) {
	if s.mcpClient == nil {
		return map[string]intent.InvokableTool{}, []omni.Tool{}, nil
	}
	listCtx, cancel := withMCPCallTimeout(ctx)
	mcpTools, err := s.mcpClient.ListTools(listCtx)
	cancel()
	if err != nil {
		log.Warnf("omni: local MCP tools/list failed: %v", err)
		return nil, nil, err
	}
	tools := make(map[string]intent.InvokableTool, len(mcpTools))
	owners := make(map[string]string, len(mcpTools))
	for _, mt := range mcpTools {
		sanitized := sanitizeToolName(mt.Name)
		if sanitized == "" {
			continue
		}
		// Two MCP tool names that sanitize to the same identifier (e.g.
		// "self.a.b" and "self_a_b") would silently overwrite each other and
		// make a function call ambiguous. Reject any colliding tool entirely.
		if prev, dup := owners[sanitized]; dup && prev != mt.Name {
			log.Warnf("omni: MCP tools %q and %q collide after sanitize (%q); skipping both", prev, mt.Name, sanitized)
			delete(tools, sanitized)
			owners[sanitized] = ""
			continue
		}
		if prev, dup := owners[sanitized]; dup && prev == "" {
			continue
		}
		owners[sanitized] = mt.Name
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
			onImage:       s.attachToolImage,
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
	// A new snapshot has not been pushed to the realtime session yet; clear the
	// applied hash so the next push (or handshake alignment) sends it.
	s.toolsAppliedHash = ""
	return true
}

// toolsSnapshot returns the current tool map and the Omni function definitions
// built from it, sorted by tool name.
func (s *ChatSession) toolsSnapshot() (map[string]intent.InvokableTool, []omni.Tool) {
	s.toolsMu.RLock()
	defer s.toolsMu.RUnlock()
	var defs []omni.Tool
	for _, name := range sortedToolNames(s.toolsMap) {
		info, err := s.toolsMap[name].Info(context.Background())
		if err != nil || info == nil {
			continue
		}
		params := info.Parameters
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		defs = append(defs, omni.Tool{Type: "function", Name: info.Name, Description: info.Description, Parameters: params})
	}
	return s.toolsMap, defs
}

func sortedToolNames(tools map[string]intent.InvokableTool) []string {
	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// markToolsApplied records that the snapshot with hash h has been pushed to the
// realtime session. It only records the hash that was actually sent: if the
// snapshot already moved on (a newer toolsHash is in place) the new snapshot
// stays pending.
func (s *ChatSession) markToolsApplied(h string) {
	s.toolsMu.Lock()
	if s.toolsHash == h {
		s.toolsAppliedHash = h
	}
	s.toolsMu.Unlock()
}

// toolsNeedPush reports whether the current snapshot differs from what was
// last successfully pushed to the realtime session.
func (s *ChatSession) toolsNeedPush() (bool, string) {
	s.toolsMu.RLock()
	defer s.toolsMu.RUnlock()
	return s.toolsMap != nil && s.toolsHash != s.toolsAppliedHash, s.toolsHash
}

func (s *ChatSession) currentOmniTools() map[string]intent.InvokableTool {
	s.toolsMu.RLock()
	defer s.toolsMu.RUnlock()
	return s.toolsMap
}

func (s *ChatSession) currentOmniSession() *OmniSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.omniSession
}

// refreshOmniTools re-lists the visible MCP tools and pushes them to the
// realtime session. All list+push work (handshake alignment and
// subscription-triggered refreshes) is serialised by refreshMu, so a list
// always reflects the state after the previous push and the handshake's final
// alignment cannot interleave with a refresh.
func (s *ChatSession) refreshOmniTools(ctx context.Context) {
	if s.mcpClient == nil || ctx.Err() != nil {
		return
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	s.refreshOmniToolsLocked(ctx)
}

// relistOmniToolsLocked lists the visible MCP tools (re-initializing the MCP
// client if its handshake had failed) and records the snapshot; caller holds
// refreshMu. It returns false when the list could not be obtained (the
// previous snapshot is kept).
func (s *ChatSession) relistOmniToolsLocked(ctx context.Context) bool {
	// If initial handshake had failed, retry initialize before listing.
	if name, _, _ := s.mcpClient.ServerInfo(); name == "" {
		initCtx, cancel := withMCPCallTimeout(ctx)
		err := s.mcpClient.Initialize(initCtx)
		cancel()
		if err != nil {
			log.Warnf("omni: local MCP re-initialize failed: %v", err)
			return false
		}
	}
	tools, defs, err := s.fetchMCPTools(ctx)
	if err != nil {
		// Keep the previous snapshot; the next notification retries.
		log.Warnf("omni: refresh local MCP tools failed: %v", err)
		return false
	}
	s.setOmniTools(tools, defs)
	return true
}

// refreshOmniToolsLocked is one subscription/notification-triggered refresh
// with refreshMu held by the caller.
func (s *ChatSession) refreshOmniToolsLocked(ctx context.Context) {
	if !s.relistOmniToolsLocked(ctx) {
		return
	}
	if err := s.pushOmniToolsLocked(); err != nil {
		log.Warnf("omni: UpdateTools after MCP change failed: %v", err)
	}
}

// pushOmniToolsLocked sends the current tool snapshot to the realtime session
// when it differs from the last successfully sent one (S11: a failed send
// must not suppress later refreshes of the same hash). It does nothing before
// the session exists (the handshake alignment pushes then). Caller holds
// refreshMu.
func (s *ChatSession) pushOmniToolsLocked() error {
	need, h := s.toolsNeedPush()
	if !need {
		return nil
	}
	sess := s.currentOmniSession()
	if sess == nil {
		return nil
	}
	_, defs := s.toolsSnapshot()
	if err := sess.UpdateTools(defs); err != nil {
		return err
	}
	s.markToolsApplied(h)
	return nil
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
