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
	// evalSeq counts STARTED evaluations (bumped in beginEval). An evaluation
	// whose start is older than a request's capture may have sampled a state
	// older than the request's own (review-r17 B1): its record must not
	// consume the request's unannounced state.
	evalSeq uint64
	// curStart / lastCompletedStart are the evalSeq of the evaluation in
	// progress and of the most recently completed one: a completion whose
	// start is after the request's sample came from an evaluation that began
	// after the read and recorded while it was running (a "truly late" read).
	curStart           uint64
	lastCompletedStart uint64
	// unannounced maps a served state (not reflected by the recorded
	// baseline) to the evalSeq at which its entry was recorded. A record by
	// an evaluation that started before the entry was written (evalSeq <=
	// the entry's value) cannot judge it (it sampled before the read) and
	// leaves the entry alone. A record by a newer evaluation compares the
	// state with the baseline and announces a difference — except for a
	// state that a late response already announced as truly stale
	// (announcedOk): its re-list was sent, the plain settle is silent.
	unannounced map[string]unannouncedEntry
	// lateAnnounced records, per stale state h, the completedSeq batch at
	// which a late response announced it (review-r17 S4): responses that
	// crossed the same completed evaluation(s) dedupe; a NEW completion (a
	// new batch) is announced again.
	lateAnnounced map[string]uint64
}

// unannouncedEntry is one served-but-unrecorded state (see Server.unannounced).
type unannouncedEntry struct {
	at          uint64 // evalSeq when the entry was recorded
	announcedOk bool   // a late response already announced this stale state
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
		unannounced:     make(map[string]unannouncedEntry),
		lateAnnounced:   make(map[string]uint64),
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
	s.unannounced = make(map[string]unannouncedEntry)
	s.lateAnnounced = make(map[string]uint64)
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
	s.evalSeq++ // this evaluation's start sequence
	s.curStart = s.evalSeq
	s.mu.Unlock()
}

// endEvalLocked marks the evaluation complete (caller holds s.mu): its
// completedSeq increment must already be visible; waiters are woken when no
// evaluation is left in progress.
func (s *Server) endEvalLocked() {
	s.openSeq--
	s.lastCompletedStart = s.curStart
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
	// The stale states that this evaluation is allowed to judge: only those
	// read before this evaluation started (startedAt < evalSeq). A state read
	// after this evaluation started (its entry was recorded at a later
	// evalSeq) is not consumed here: this evaluation sampled before the read
	// (review-r17 B1).
	changed := h != s.lastVisibleHash
	for st, entry := range s.unannounced {
		if entry.at >= s.evalSeq {
			continue // read after this evaluation started: not ours to judge
		}
		if st != h && !entry.announcedOk {
			changed = true
		}
		delete(s.unannounced, st)
	}
	if !changed {
		return nil, false
	}
	s.lastVisibleHash = h
	s.lastVisibleGen++
	return append([]func([]byte){}, s.onToolsUpdated...), true
}

// noteServed reconciles a tools/list response with hash h that started when
// the completed-evaluation counter was seq (sampled before the read, together
// with the baseline and the started-evaluation counter). The client may now
// hold h.
//
//   - h == the recorded baseline: the client is in sync, nothing to do.
//   - completedSeq != seq (an evaluation completed during the read) and h is
//     not the baseline: the response is late. It announces a re-list once per
//     completion batch for h (lateAnnounced), WITHOUT moving the baseline. A
//     truly-late state (the completion changed the baseline during the read,
//     or began after the read sampled) is marked announcedOk: a later plain
//     settle of the unchanged live state stays silent (review-r17 S5).
//   - in every case the state is remembered in unannounced with the evalSeq
//     of its record: a FRESH evaluation (one that started after the entry was
//     written) compares it against the baseline and announces a later real
//     change (e.g. its removal); an OLDER evaluation (started before the
//     entry was written) does not consume it (review-r17 B1).
//   - an evaluation in progress is waited for before deciding (the
//     linearisation point for completedSeq is completion).
func (s *Server) noteServed(h string, seq uint64, baselineBefore string, started uint64) {
	if h == "" {
		return
	}
	s.mu.Lock()
	for {
		if h == s.lastVisibleHash {
			s.mu.Unlock()
			return
		}
		// Remember the state for a fresh evaluation (idempotent: the first
		// record's evalSeq sticks).
		entry, seen := s.unannounced[h]
		if !seen {
			entry = unannouncedEntry{at: s.evalSeq}
		}
		if s.completedSeq != seq {
			// An evaluation completed during the read: the response is late.
			// It announces a re-list once per completion for h (lateAnnounced):
			// responses that crossed the same completed evaluation dedupe; a
			// new completion is announced again. The recorded baseline may
			// have changed meanwhile: if it did, the stale state's re-list was
			// sent and a plain settle of the unchanged live state stays silent
			// (announcedOk). If the completion was a no-op (the baseline did
			// not change), h may still be live: a later real change of it must
			// be announced.
			batch := s.completedSeq
			if s.lateAnnounced[h] < batch || s.lastVisibleHash != baselineBefore {
				s.lateAnnounced[h] = batch
				// "Truly late": the completion changed the baseline while the
				// read was running, or the evaluation began after the read
				// sampled (it recorded while the read was running) — the state
				// h was superseded, its re-list was sent, and a later plain
				// settle of the unchanged live state stays silent. Otherwise
				// (an evaluation that began before the read sampled the old
				// state and completed as a no-op) h may still be live: a later
				// real change of h must be announced.
				entry.announcedOk = s.lastVisibleHash != baselineBefore || s.lastCompletedStart > started
				s.unannounced[h] = entry
				s.lastVisibleGen++ // the invalidation itself is announced
				listeners := append([]func([]byte){}, s.onToolsUpdated...)
				s.mu.Unlock()
				s.notifyUpdated(listeners)
				return
			}
			s.unannounced[h] = entry
			s.mu.Unlock()
			return
		}
		s.unannounced[h] = entry
		if s.openSeq > 0 {
			// An evaluation is in progress: wait for its completion, then
			// re-decide with the same sampled seq/epoch.
			wait := s.openDone
			s.mu.Unlock()
			<-wait
			s.mu.Lock()
			continue
		}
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
		baselineAtStart := s.lastVisibleHash
		started := s.evalSeq
		s.mu.Unlock()
		reqCtx := s.requestContext(ctx)
		tools := s.visibleTools(reqCtx)
		s.noteServed(hashTools(tools), seq, baselineAtStart, started)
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
