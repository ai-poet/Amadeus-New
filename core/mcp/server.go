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
	// Capture, when set, pins the configuration generation for ONE request
	// (tools/list or tools/call). The server calls it once at the start of the
	// request and resolves the MCP switch (EnabledCtx / Enabled) AND every
	// per-tool gate (ContextGater / PinningGate) against that pinned snapshot
	// (see RequestContext), so one reply can never pair an mcp.enabled value
	// from one published config with tool gates from another: a config
	// published (atomically) behind the capture is simply invisible to this
	// request, and the next request sees all of it or none. With Capture set
	// there is no retry and no re-list: a single consistent read is the result.
	Capture func() any
	// EnabledCtx, when set, resolves the MCP switch for the given request
	// context (which carries the pinned generation when Capture is set).
	// Enabled is the plain fallback for callers not using Capture.
	EnabledCtx func(ctx context.Context) bool
	OnLog      func(format string, args ...any)
}

// RequestContext carries the configuration generation pinned by Capture for
// one in-flight MCP request. Contexts derived from the one passed to
// Server.HandleJSONRPC inherit it; use Pinned to resolve the config snapshot
// captured for the request.
type RequestContext struct {
	// Gen is the captured generation (the value returned by Capture). Any
	// comparable value works; the concrete capabilities snapshot is the
	// caller's to type-assert.
	Gen any
}

type requestContextKey struct{}

// WithRequestContext attaches a pinned configuration generation to ctx.
func WithRequestContext(ctx context.Context, rc RequestContext) context.Context {
	return context.WithValue(ctx, requestContextKey{}, rc)
}

// Pinned returns the configuration generation pinned for the request that ctx
// belongs to. ok is false outside of a pinned request context: direct gate
// calls, a Registry.Refresh, tests, or a Server.Refresh (which captures its
// own live snapshot per hash). Callers then fall back to resolving the live
// config.
func Pinned(ctx context.Context) (gen any, ok bool) {
	rc, ok := ctx.Value(requestContextKey{}).(RequestContext)
	if !ok {
		return nil, false
	}
	return rc.Gen, true
}

// PinningGate adapts a single-switch gate (such as the reminders master
// switch) to the pinned request generation: gate receives the generation
// pinned for ctx (when ok) instead of reading live state, so it agrees with
// the server's mcp.enabled decision for the same request.
func PinningGate(gate func(gen any, pinned bool) bool) Gater {
	return pinnedGater(gate)
}

type pinnedGater func(gen any, pinned bool) bool

func (g pinnedGater) Enabled() bool { return g(nil, false) }

func (g pinnedGater) EnabledWithContext(ctx context.Context) bool {
	gen, ok := Pinned(ctx)
	return g(gen, ok)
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
	enabledCtxFn    func(ctx context.Context) bool
	capture         func() any
	onLog           func(format string, args ...any)

	mu sync.Mutex
	// lastVisibleHash is the visible set last ANNOUNCED through
	// notifications/tools/updated; lastVisibleGen counts those announcements.
	lastVisibleHash string
	lastVisibleGen  uint64
	// lastRecordedHash is the visible-set hash of the last configuration
	// generation accounted for (announced or recorded as already known): a
	// publish whose generation matches it needs no announcement.
	lastRecordedHash string
	onToolsUpdated   []func(msg []byte)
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
		enabledCtxFn:    opts.EnabledCtx,
		capture:         opts.Capture,
		onLog:           opts.OnLog,
	}
	s.lastVisibleHash = s.visibleHash(context.Background())
	s.mu.Lock() // settle the derived fields under the same lock as every other use
	s.lastRecordedHash = s.lastVisibleHash
	s.mu.Unlock()
	reg.OnChange(func() {
		s.Refresh()
	})
	return s
}

// Registry returns the underlying tool registry.
func (s *Server) Registry() *Registry {
	return s.registry
}

// requestContext returns the context for ONE MCP request: when Capture is
// configured the configuration generation is pinned here, once, and every
// switch/gate resolved for this request (EnabledCtx, the registry's
// ContextGaters) reads that pinned generation. A context that already carries
// a pinned generation is left untouched.
func (s *Server) requestContext(ctx context.Context) context.Context {
	if s.capture == nil {
		return ctx
	}
	if _, ok := Pinned(ctx); ok {
		return ctx
	}
	return WithRequestContext(ctx, RequestContext{Gen: s.capture()})
}

// isEnabled reports whether the MCP server is enabled for a request in ctx
// (which must already carry the pinned generation — see requestContext).
func (s *Server) isEnabled(ctx context.Context) bool {
	if s.enabledCtxFn != nil {
		return s.enabledCtxFn(ctx)
	}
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

// visibleHash is the snapshot hash for the configuration currently in force
// (Refresh / generation tracking; not a captured request).
func (s *Server) visibleHash(ctx context.Context) string {
	ctx = s.requestContext(ctx)
	if !s.isEnabled(ctx) {
		return hashTools(nil)
	}
	return s.registry.snapshotHash(ctx)
}

// visibleTools returns the tools/list result for a request whose configuration
// generation was pinned by Capture (when configured).
//
// The visibility spans two sources of truth: mcp.enabled (the server's
// enabled callback) and each tool's gate (in the registry). With Capture the
// request pins ONE configuration generation in ctx: mcp.enabled and every
// ContextGater tool gate (PinningGate) resolve from that same snapshot, so a
// capability change landing mid-request cannot mix generations — there is no
// retry and no re-list. Without Capture, or for a plain GateFunc gate (live
// state), each source is evaluated once from whatever is live at that instant.
func (s *Server) visibleTools(ctx context.Context) []Tool {
	if !s.isEnabled(ctx) {
		return []Tool{}
	}
	return s.registry.listFor(ctx)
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
// notifications/tools/updated if so. A change is counted only when the set
// actually differs from the last announced one; a newer configuration
// published since then is a separate overlap (see RefreshFrom).
func (s *Server) Refresh() {
	listeners, emit := s.refreshLive()
	if !emit {
		return
	}
	s.notifyUpdated(listeners)
}

// VisibleHash returns the snapshot digest of the tool set visible RIGHT NOW
// for the live (unpinned) configuration. The shell captures it under its
// publish mutex (a generation token, review-r6 B2) and hands it to
// RefreshFrom: every configuration generation is then accounted for, even
// when two publishes overlap and the first would otherwise be collapsed into
// the second's state before any Refresh observed it.
func (s *Server) VisibleHash() string {
	return s.visibleHash(context.Background())
}

// RefreshFrom records that the configuration generation whose visible tool
// hash is genHash was published and must be announced: when genHash differs
// from the last recorded snapshot (which includes generations that were
// visible for a moment and superseded), the generation is bumped and
// notifications/tools/updated is emitted even if the live state already moved
// on. Listeners re-list and see the current (final) state.
func (s *Server) RefreshFrom(genHash string) {
	if genHash == "" {
		s.Refresh()
		return
	}
	s.mu.Lock()
	listeners, emit := s.recordPublishedHash(genHash)
	if !emit {
		// The published generation was already accounted for; the live state
		// may still have moved since (e.g. a refresh raced ahead of this
		// publish): announce that transition too.
		listeners, emit = s.refreshLiveLocked()
	}
	s.mu.Unlock()
	if !emit {
		return
	}
	s.notifyUpdated(listeners)
}

// refreshLive computes the live visible hash and, when it differs from the
// last announced one, records and announces the transition. The hash is
// computed BEFORE taking s.mu (VisibleHash may invoke the configured Capture
// and gates; neither re-enters this server's lock).
func (s *Server) refreshLive() (listeners []func([]byte), emit bool) {
	h := s.visibleHash(context.Background())
	s.mu.Lock()
	listeners, emit = s.applyLiveHashLocked(h)
	s.mu.Unlock()
	return listeners, emit
}

func (s *Server) refreshLiveLocked() (listeners []func([]byte), emit bool) {
	h := s.visibleHash(context.Background())
	return s.applyLiveHashLocked(h)
}

func (s *Server) applyLiveHashLocked(h string) (listeners []func([]byte), emit bool) {
	if h == s.lastVisibleHash {
		return nil, false
	}
	// Both the last ANNOUNCED and the last RECORDED generation move to the
	// live state.
	s.lastVisibleHash = h
	s.lastRecordedHash = h
	s.lastVisibleGen++
	return append([]func([]byte){}, s.onToolsUpdated...), true
}

func (s *Server) recordPublishedHash(genHash string) (listeners []func([]byte), emit bool) {
	// A published generation is announced when it differs from the last one
	// recorded (a generation a request may still be holding) and from the
	// live state already announced.
	if genHash == s.lastRecordedHash {
		return nil, false
	}
	s.lastRecordedHash = genHash
	if genHash == s.lastVisibleHash {
		return nil, false
	}
	s.lastVisibleHash = genHash
	s.lastVisibleGen++
	return append([]func([]byte){}, s.onToolsUpdated...), true
}

func (s *Server) notifyUpdated(listeners []func([]byte)) {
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
		reqCtx := s.requestContext(ctx)
		return marshalReplyResult(in.ID, map[string]any{"tools": s.visibleTools(reqCtx)}), true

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
		reqCtx := s.requestContext(ctx)
		if !s.isEnabled(reqCtx) {
			return marshalReplyResult(in.ID, NewTextResult("mcp is disabled", true)), true
		}
		args := bytes.TrimSpace(params.Arguments)
		if len(args) == 0 || bytes.Equal(args, []byte("null")) {
			args = json.RawMessage(`{}`)
		}
		result, err := s.registry.Call(reqCtx, params.Name, args)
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
