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
// belongs to. ok is false when ctx is not a pinned request context: direct
// gate calls, a Registry.Refresh, tests, or the outer call made by a server
// evaluation (Refresh / PrepareRefresh / PreparePublished). Those evaluations
// pin their OWN live snapshot internally, so the switch and the gates of one
// evaluation still agree; the callback only sees such an internal pin when it
// is resolved through the request context the evaluation passes on. Callers
// then fall back to resolving the live config.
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
	// recordedHash is the visible-set hash of the last configuration
	// generation whose change was RECORDED (announced) — updated in publish
	// order by RecordPublished (shell, under its publish mutex) and by Refresh.
	// lastVisibleHash is the hash the client's model is known to hold; a plain
	// Refresh announces a transition to the live state when they differ.
	recordedHash    string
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
		enabledCtxFn:    opts.EnabledCtx,
		capture:         opts.Capture,
		onLog:           opts.OnLog,
	}
	s.lastVisibleHash = s.visibleHash(context.Background())
	s.mu.Lock() // settle the derived field under the same lock as every other use
	s.recordedHash = s.lastVisibleHash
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
// notifications/tools/updated if so. A configuration publish that overlaps
// another publish is tracked in publish order by PreparePublished/Commit (see
// there); Refresh only compares the live state with the last recorded one.
func (s *Server) Refresh() {
	ticket := s.PrepareRefresh()
	s.Commit(ticket)
}

// VisibleHash returns the snapshot digest of the tool set visible RIGHT NOW
// for the live configuration. It starts from the published state (Capture)
// and does NOT inherit any business request's pin.
func (s *Server) VisibleHash() string {
	return s.visibleHash(context.Background())
}

// RefreshTicket is the pure, lock-free phase of a change announcement: the
// visible hash of a generation and whatever payload it needs (none today).
// Commit applies it under the Server mutex and returns the listeners to run
// outside every lock.
type RefreshTicket struct {
	hash string
}

// PrepareRefresh computes the live visible hash WITHOUT taking s.mu: the
// configuration Capture and the tool gates are caller-supplied callbacks and
// may call back into the Server (e.g. ToolsGeneration), so they must never run
// under the Server lock (review-r7 S4).
func (s *Server) PrepareRefresh() RefreshTicket {
	return RefreshTicket{hash: s.visibleHash(context.Background())}
}

// PreparePublished computes the ticket for a configuration generation that was
// just published: the shell calls it while still holding its publish mutex,
// so tickets are prepared in publish order (review-r7 B2). A later publish can
// therefore never be applied before an earlier one.
func (s *Server) PreparePublished() RefreshTicket {
	return RefreshTicket{hash: s.visibleHash(context.Background())}
}

// Commit applies a ticket: when its hash differs from the last recorded one
// the generation is bumped and notifications/tools/updated is emitted. A
// stale ticket (a generation already recorded) is ignored; the live state is
// NOT re-read here (the next Refresh or publish records it).
func (s *Server) Commit(t RefreshTicket) {
	s.mu.Lock()
	listeners, emit := s.commitLocked(t)
	s.mu.Unlock()
	if !emit {
		return
	}
	s.notifyUpdated(listeners)
}

func (s *Server) commitLocked(t RefreshTicket) (listeners []func([]byte), emit bool) {
	if t.hash == s.recordedHash {
		return nil, false
	}
	s.recordedHash = t.hash
	s.lastVisibleHash = t.hash
	s.lastVisibleGen++
	return append([]func([]byte){}, s.onToolsUpdated...), true
}

// refreshLive computes the live visible hash WITHOUT taking s.mu (the
// configuration Capture and the tool gates are caller-supplied callbacks and
// may call back into the Server, e.g. ToolsGeneration — they must never run
// under the Server lock), then applies it.
func (s *Server) refreshLive() (listeners []func([]byte), emit bool) {
	h := s.visibleHash(context.Background())
	s.mu.Lock()
	if h == s.recordedHash {
		s.mu.Unlock()
		return nil, false
	}
	s.recordedHash = h
	s.lastVisibleHash = h
	s.lastVisibleGen++
	listeners = append([]func([]byte){}, s.onToolsUpdated...)
	s.mu.Unlock()
	return listeners, true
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
