package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// ServerOptions configures an in-process MCP server.
type ServerOptions struct {
	Registry        *Registry
	ServerName      string
	ServerVersion   string
	ProtocolVersion string
	Enabled         func() bool
	// Revision, when set, returns a counter that changes whenever the
	// configuration backing the Enabled/gate callbacks is published (even if
	// the resulting visible tool set is identical). tools/list uses it to
	// detect a capability swap that lands between the mcp.enabled read and the
	// per-tool gate reads, and re-lists a consistent snapshot.
	Revision func() uint64
	OnLog    func(format string, args ...any)
}

// Server handles JSON-RPC 2.0 MCP requests (initialize, tools/list, tools/call)
// and emits notifications/tools/updated when visible tools change.
// It never initiates JSON-RPC requests with an id.
type Server struct {
	registry        *Registry
	serverName      string
	serverVersion   string
	protocolVersion string
	enabled         func() bool
	revision        func() uint64
	onLog           func(format string, args ...any)

	mu              sync.Mutex
	lastVisibleHash string
	lastVisibleGen  uint64
	onToolsUpdated  []func(msg []byte)
}

// NewServer constructs a Server bound to opts.Registry (creating one if nil).
func NewServer(opts ServerOptions) *Server {
	reg := opts.Registry
	if reg == nil {
		reg = NewRegistry()
	}
	name := opts.ServerName
	if name == "" {
		name = "amadeus-nsgo"
	}
	ver := opts.ServerVersion
	if ver == "" {
		ver = "1.0.0"
	}
	pv := opts.ProtocolVersion
	if pv == "" {
		pv = DefaultProtocolVersion
	}
	s := &Server{
		registry:        reg,
		serverName:      name,
		serverVersion:   ver,
		protocolVersion: pv,
		enabled:         opts.Enabled,
		revision:        opts.Revision,
		onLog:           opts.OnLog,
	}
	s.lastVisibleHash = s.visibleHash()
	reg.OnChange(func() {
		s.Refresh()
	})
	return s
}

// Registry returns the underlying tool registry.
func (s *Server) Registry() *Registry {
	return s.registry
}

func (s *Server) isEnabled() bool {
	if s.enabled == nil {
		return true
	}
	return s.enabled()
}

func (s *Server) logf(format string, args ...any) {
	if s.onLog != nil {
		s.onLog(format, args...)
	}
}

// ToolsGeneration returns a counter that increments only when the visible
// tools of tools/list change (registry mutation, gate change, mcp.enabled).
// A client compares generations around its OnToolsChanged registration to
// catch a change that happened between tools/list and subscription setup.
func (s *Server) ToolsGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastVisibleGen
}

func (s *Server) visibleHash() string {
	if !s.isEnabled() {
		return hashTools(nil)
	}
	return s.registry.SnapshotHash()
}

// configRevision returns the configuration revision when a Revision callback
// is configured, otherwise the visible-tools generation (which only changes
// when the visible set changes).
func (s *Server) configRevision() uint64 {
	if s.revision != nil {
		return s.revision()
	}
	return s.ToolsGeneration()
}

// visibleTools returns the current tools/list result.
//
// The visibility spans two sources of truth: mcp.enabled (the server's
// enabled callback) and each tool's gate (in the registry). A capability swap
// that toggles both between the two reads would yield a list that never
// existed as a whole (e.g. mcp on + reminders on while the swap was mcp off /
// reminders on), and when the swap keeps the visible set equal the
// visible-tools generation does not even change. To avoid publishing such a
// mixed snapshot, the configuration revision is compared around the list: a
// swap that lands meanwhile re-lists the consistent state (bounded retries).
func (s *Server) visibleTools() []Tool {
	for attempt := 0; attempt < 4; attempt++ {
		before := s.configRevision()
		tools := []Tool{}
		if s.isEnabled() {
			tools = s.registry.List()
		}
		if s.configRevision() == before {
			return tools
		}
	}
	tools := []Tool{}
	if s.isEnabled() {
		tools = s.registry.List()
	}
	return tools
}

// OnToolsUpdated registers a callback invoked with the encoded JSON-RPC
// notifications/tools/updated message whenever the visible tool set changes.
func (s *Server) OnToolsUpdated(fn func(msg []byte)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	s.onToolsUpdated = append(s.onToolsUpdated, fn)
	s.mu.Unlock()
}

// Refresh checks whether the effective visible tool set changed (either due to
// registry mutations, tool gates, or mcp.enabled) and emits
// notifications/tools/updated if so.
func (s *Server) Refresh() {
	s.mu.Lock()
	h := s.visibleHash()
	if h == s.lastVisibleHash {
		s.mu.Unlock()
		return
	}
	s.lastVisibleHash = h
	s.lastVisibleGen++
	listeners := append([]func([]byte){}, s.onToolsUpdated...)
	s.mu.Unlock()

	if len(listeners) == 0 {
		return
	}
	msg, err := NewJSONRPCNotification(MethodNotificationToolsUpdated, nil)
	if err != nil {
		return
	}
	for _, fn := range listeners {
		fn(msg)
	}
}

type rawInbound struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func hasValidID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// HandleNotification processes a peer JSON-RPC notification (no id).
func (s *Server) HandleNotification(data []byte) {
	var in rawInbound
	if err := json.Unmarshal(data, &in); err != nil {
		return
	}
	if in.Method == MethodNotificationInitialized {
		s.logf("mcp: peer initialized")
	}
}

// HandleJSONRPC processes an inbound JSON-RPC message. ok=false means no reply
// should be sent (notifications, responses, or malformed payloads).
func (s *Server) HandleJSONRPC(ctx context.Context, data []byte) ([]byte, bool) {
	var in rawInbound
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, false
	}
	if in.Method == "" {
		// Response to a request we never sent, or invalid payload without method.
		return nil, false
	}
	if !hasValidID(in.ID) {
		s.HandleNotification(data)
		return nil, false
	}

	switch in.Method {
	case MethodInitialize:
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(bytes.TrimSpace(in.Params)) > 0 {
			_ = json.Unmarshal(in.Params, &params)
		}
		pv := params.ProtocolVersion
		if pv == "" {
			pv = s.protocolVersion
		}
		res := map[string]any{
			"protocolVersion": pv,
			"capabilities": map[string]any{
				"tools": map[string]any{
					"listChanged": true,
				},
			},
			"serverInfo": map[string]any{
				"name":    s.serverName,
				"version": s.serverVersion,
			},
		}
		return marshalReplyResult(in.ID, res), true

	case MethodToolsList:
		return marshalReplyResult(in.ID, map[string]any{"tools": s.visibleTools()}), true

	case MethodToolsCall:
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if len(bytes.TrimSpace(in.Params)) > 0 {
			if err := json.Unmarshal(in.Params, &params); err != nil {
				return marshalReplyError(in.ID, -32602, "invalid tools/call params"), true
			}
		}
		if params.Name == "" {
			return marshalReplyError(in.ID, -32602, "tools/call 缺少 name"), true
		}
		if !s.isEnabled() {
			return marshalReplyResult(in.ID, NewTextResult("mcp is disabled", true)), true
		}
		args := bytes.TrimSpace(params.Arguments)
		if len(args) == 0 || bytes.Equal(args, []byte("null")) {
			args = json.RawMessage(`{}`)
		}
		result, err := s.registry.Call(ctx, params.Name, args)
		if err != nil {
			var rpcErr *RPCError
			if errors.As(err, &rpcErr) {
				return marshalReplyError(in.ID, rpcErr.Code, rpcErr.Message), true
			}
			return marshalReplyResult(in.ID, NewTextResult(err.Error(), true)), true
		}
		return marshalReplyResult(in.ID, result), true

	default:
		return marshalReplyError(in.ID, -32601, fmt.Sprintf("不支持的方法: %s", in.Method)), true
	}
}

// ServeEnvelope decodes a {"type":"mcp","payload":...} envelope, runs
// HandleJSONRPC, and wraps any response back into an envelope preserving
// session_id.
func (s *Server) ServeEnvelope(ctx context.Context, envBytes []byte) ([]byte, bool, error) {
	env, err := DecodeEnvelope(envBytes)
	if err != nil {
		return nil, false, err
	}
	reply, ok := s.HandleJSONRPC(ctx, env.Payload)
	if !ok {
		return nil, false, nil
	}
	out, err := EncodeEnvelopeWithSession(env.SessionID, json.RawMessage(reply))
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

func marshalReplyResult(id json.RawMessage, result any) []byte {
	raw, _ := json.Marshal(result)
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Result:  raw,
	}
	out, _ := json.Marshal(resp)
	return out
}

func marshalReplyError(id json.RawMessage, code int, message string) []byte {
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *RPCError       `json:"error"`
	}{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Error:   &RPCError{Code: code, Message: message},
	}
	out, _ := json.Marshal(resp)
	return out
}
