package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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
// evaluation (Refresh, CommitPublish, VisibleHash). Those evaluations pin
// their OWN live snapshot internally, so the switch and the gates of one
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

	// evalMu serialises the change bookkeeping: every evaluation (Refresh and a
	// publish's CommitPublish) captures its hash AND records it while holding
	// evalMu, so evaluations are never applied in the opposite order of their
	// capture. It is never held while a caller's own lock order could invert
	// (the shell holds its publish mutex around the whole CommitPublish).
	evalMu sync.Mutex
	mu     sync.Mutex
	// lastVisibleHash is the visible-set hash of the configuration generation
	// the server last RECORDED (announced through notifications/tools/updated).
	// A Refresh / publish records a new generation when its hash differs from
	// it. lastVisibleGen counts these recordings (see ToolsGeneration).
	lastVisibleHash string
	lastVisibleGen  uint64
	onToolsUpdated  []func(msg []byte)

	// completedSeq counts COMPLETED evaluations (Refresh, CommitPublish, the
	// NewServer alignment), including no-op ones, and is bumped together with
	// the record under s.mu (review-r15 B1). A tools/list request snapshots
	// it before reading (before Capture) and compares it after: when it moved,
	// an evaluation finished during the read — the response may be stale even
	// though the baseline equals what it returned (an earlier state may have
	// vanished while the evaluations saw the baseline).
	completedSeq uint64
	// openSeq pairs with openDone: while > 0 an evaluation is in progress (its
	// completedSeq increment not yet taken). A late response waits for the
	// in-progress evaluation to complete before deciding whether it was
	// superseded (review-r15 B1: the linearisation point is completion, not
	// start). openDone is closed and replaced whenever openSeq returns to 0.
	openSeq  int
	openDone chan struct{}
	// unannounced holds hashes returned by tools/list responses that the
	// recorded baseline does not reflect: the next evaluation's record
	// compares against them and announces the difference. Guarded by mu.
	unannounced map[string]struct{}
	// lateEpoch counts the stale-state announcements made by late responses in
	// the current round; a read remembers the epoch when it sampled
	// completedSeq. Cleared whenever the baseline records a change. Guarded by
	// mu.
	lateEpoch uint64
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
		unannounced:     make(map[string]struct{}),
		openDone:        make(chan struct{}),
	}
	// Install the registry listeners FIRST (review-r11 B1), then align the
	// baseline under evalMu: a registry change that lands while the first
	// visible hash is being taken is then reconciled after the alignment
	// instead of being lost in a construction window.
	reg.OnChange(func() {
		s.Refresh()
	})
	// Reconcile on every registry mutation too: the registry's own baseline
	// can lag the server's (a publish records the server baseline without
	// touching the registry's), so a registry change de-duplicated by the
	// registry may still change what the server last announced.
	reg.OnMutate(func() {
		s.Refresh()
	})
	s.evalMu.Lock()
	s.beginEval()
	s.lastVisibleHash = s.visibleHash(context.Background())
	s.mu.Lock()
	s.unannounced = make(map[string]struct{})
	s.lateEpoch = 0
	s.completedSeq++ // an evaluation completed
	s.endEvalLocked()
	s.mu.Unlock()
	s.evalMu.Unlock()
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
// notifications/tools/updated if so.
//
// Change bookkeeping (review-r8 B1). All bookkeeping (Refresh and
// CommitPublish alike) is serialised through evalMu: an evaluation captures
// the live visible hash and records it in one evalMu critical section. The
// Capture callback and the tool gates are caller-supplied and run outside the
// Server mutex (under evalMu only); listeners are notified after evalMu and
// s.mu have both been released.
//
// Lock rules for callbacks:
//   - Capture / the gates must NOT call methods that take evalMu (Refresh,
//     CommitPublish): evalMu is not re-entrant and that would deadlock.
//   - They may call lock-free or s.mu-only accessors such as ToolsGeneration.
func (s *Server) Refresh() {
	s.evalMu.Lock()
	s.beginEval()
	h := s.visibleHash(context.Background())
	s.mu.Lock()
	listeners, emit := s.recordHashLocked(h)
	s.completedSeq++ // the evaluation completed (its record is visible)
	s.endEvalLocked()
	s.mu.Unlock()
	s.evalMu.Unlock()
	if emit {
		s.notifyUpdated(listeners)
	}
}

// beginEval marks an evaluation in progress (caller holds evalMu): late
// responses wait for it to complete before deciding whether they were
// superseded.
func (s *Server) beginEval() {
	s.mu.Lock()
	if s.openSeq == 0 {
		s.openDone = make(chan struct{})
	}
	s.openSeq++
	s.mu.Unlock()
}

// endEvalLocked marks the evaluation complete (caller holds s.mu): its
// completedSeq increment must already be visible; waiters are woken when no
// evaluation is left in progress.
func (s *Server) endEvalLocked() {
	s.openSeq--
	if s.openSeq == 0 {
		close(s.openDone)
	}
}

// VisibleHash returns the snapshot digest of the tool set visible RIGHT NOW
// for the live configuration. It starts from the published state (Capture)
// and does NOT inherit any business request's pin. It is informational: it
// does not record anything (a later Refresh records the live state).
func (s *Server) VisibleHash() string {
	return s.visibleHash(context.Background())
}

// PublishCommit is the caller-held state of one publish's change bookkeeping
// (see CommitPublish). CommitPublish returns it; the publish's notify payload
// is announced only when its Finish method is called, i.e. after the caller
// has released its own locks.
type PublishCommit struct {
	server    *Server
	listeners []func([]byte)
	// finished is the once-per-commit guard: a replayed Finish (the same
	// PublishCommit finished twice) is a no-op, so the announcement of one
	// publish is delivered at most once and a stale commit can never emit a
	// spurious notification. It is a pointer so PublishCommit stays a plain
	// value (no embedded lock): a value returned by CommitPublish can be
	// copied and passed around freely; the guard is shared by all copies.
	finished *atomic.Bool
}

// Finish sends the deferred notifications of a publish, once. It is a no-op
// when the publish changed nothing visible or was already finished. Call it
// AFTER releasing every lock of the caller (the shell's publish mutex, in
// particular): listeners must never run while the caller holds its own locks.
func (p PublishCommit) Finish() {
	if p.server == nil || p.finished == nil {
		return
	}
	if !p.finished.CompareAndSwap(false, true) {
		return
	}
	p.server.notifyUpdated(p.listeners)
}

// CommitPublish records the visible tool set of the configuration that was
// just published and returns the deferred announcement. It is meant to be
// called by the publisher (the shell) while it still holds its publish mutex:
//
//   - under evalMu the visible hash is captured (Capture and the tool gates
//     run outside the Server mutex) from the currently published configuration;
//   - under s.mu the hash is compared with the recorded one: when it differs,
//     the generation is bumped and the listeners are copied; when it is the
//     same, nothing is recorded and nothing will be announced.
//
// Evaluation and recording are one evalMu critical section, exactly like
// Refresh: an independent Registry change (its own Refresh) is serialised with
// the publish, so a capture taken before that change can never be recorded
// after it. Publishes are additionally ordered by the publisher's lock (the
// shell's). Nothing is kept after the call (no ticket), so a generation can
// never be replayed. The caller releases its locks and then calls
// PublishCommit.Finish(), which emits notifications/tools/updated.
func (s *Server) CommitPublish() PublishCommit {
	// Evaluate AND record under evalMu (exactly like Refresh): an independent
	// Registry change that lands while this publish is being evaluated
	// therefore cannot record a newer baseline that this capture would then
	// overwrite. Capture and the gates still run outside s.mu.
	s.evalMu.Lock()
	s.beginEval()
	h := s.visibleHash(context.Background())
	s.mu.Lock()
	listeners, emit := s.recordHashLocked(h)
	s.completedSeq++ // the evaluation completed (its record is visible)
	s.endEvalLocked()
	s.mu.Unlock()
	s.evalMu.Unlock()
	if !emit {
		return PublishCommit{}
	}
	return PublishCommit{server: s, listeners: listeners, finished: &atomic.Bool{}}
}

// recordHashLocked records h as the current visible-set hash and returns the
// listeners to notify when it differs from the recorded one OR from a state a
// tools/list response has already returned (caller holds s.mu). Pure state:
// no callback, no gate, no lock of another object.
func (s *Server) recordHashLocked(h string) (listeners []func([]byte), emit bool) {
	if h == "" {
		return nil, false
	}
	changed := h != s.lastVisibleHash || s.unannouncedLocked(h)
	s.unannounced = make(map[string]struct{}) // whatever was read is about to be brought up to date
	if !changed {
		return nil, false
	}
	s.lastVisibleHash = h
	s.lastVisibleGen++
	s.lateEpoch = 0 // a fresh round of late-reading announcements
	return append([]func([]byte){}, s.onToolsUpdated...), true
}

// unannouncedLocked reports whether some state a tools/list response has
// already returned differs from the baseline being recorded now (caller holds
// s.mu).
func (s *Server) unannouncedLocked(h string) bool {
	for u := range s.unannounced {
		if u != h {
			return true
		}
	}
	return false
}

// noteServed reconciles a tools/list response with hash h that started when
// the completed-evaluation counter was seq (review-r15/r16 B1). The client
// may now hold h.
//
//   - h == the recorded baseline: the client is in sync, nothing to do.
//   - h is not the baseline:
//   - the response is a LATE one when an evaluation completed during the
//     read (completedSeq != seq) AND the response's state was captured
//     before that evaluation recorded (lateEpoch == epoch). It is
//     announced once for the round (lateEpoch++).
//   - in every other case (no evaluation completed during the read, or the
//     evaluation that completed ran BEFORE the request pinned its state —
//     epoch unchanged) the state is still live for this client: it is
//     remembered in unannounced so the next record that changes the
//     baseline announces the difference. Nothing is dropped here: a later
//     real change of this state (e.g. its removal) is still announced.
//
// The baseline is never moved by a response: it stays the authoritative
// recorded state. If an evaluation is in progress when the response finishes,
// the response waits for its completion and re-checks (the linearisation point
// is completion).
func (s *Server) noteServed(h string, seq uint64) {
	if h == "" {
		return
	}
	s.mu.Lock()
	epoch := s.lateEpoch
	for {
		if h == s.lastVisibleHash {
			s.mu.Unlock()
			return
		}
		if s.completedSeq != seq && s.lateEpoch == epoch {
			// A state-changing evaluation completed during the read: the
			// response is late — announce the re-list once for this round.
			// The state is ALSO remembered: the evaluation that completed may
			// have sampled the state BEFORE this request pinned h (an
			// evaluation that started earlier), so h can still be the live
			// state; a later real change of h must still be announced.
			s.unannounced[h] = struct{}{}
			s.lateEpoch++
			s.lastVisibleGen++ // the invalidation itself is announced
			listeners := append([]func([]byte){}, s.onToolsUpdated...)
			s.mu.Unlock()
			s.notifyUpdated(listeners)
			return
		}
		if s.openSeq > 0 {
			// An evaluation is in progress: its outcome decides whether this
			// response is superseded.
			wait := s.openDone
			s.mu.Unlock()
			<-wait
			s.mu.Lock()
			continue
		}
		// The state is not recorded yet (a publish in progress, or a state the
		// server never recorded): the next record compares against it.
		s.unannounced[h] = struct{}{}
		s.mu.Unlock()
		return
	}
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
		// The sequence is sampled BEFORE the configuration is captured
		// (review-r14 B1): a request that pinned the old state and read after
		// an evaluation completed is a late response.
		s.mu.Lock()
		seq := s.completedSeq
		s.mu.Unlock()
		reqCtx := s.requestContext(ctx)
		tools := s.visibleTools(reqCtx)
		s.noteServed(hashTools(tools), seq)
		return marshalReplyResult(in.ID, map[string]any{"tools": tools}), true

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
