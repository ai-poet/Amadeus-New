package host

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

type bridgePage struct {
	task                        *publicTask
	ref                         publicRef
	epoch, session, client      string
	phase                       int
	deadline                    time.Time
	incoming, outgoing, changes int64
	count, size, stops          int
	ctx                         context.Context
	cancel                      context.CancelFunc
	sub                         *subscription
}
type subscription struct {
	id        string
	high      int64
	confirmed bool
	pending   [][]byte
}
type bridgeSession struct {
	sync.Mutex
	runtime, window, ticket, role string
	page                          *bridgePage
	takeover                      func(context.Context, string, int64) (string, bool)
}

func opaqueID() string {
	id, err := NewToken()
	if err != nil {
		panic(err)
	}
	return id
}

func (b *Bridge) rotateLocked() {
	if p := b.v2.page; p != nil {
		p.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.v2.page = &bridgePage{epoch: opaqueID(), ctx: ctx, cancel: cancel}
}

func (b *PermissionBroker) revokePage(account string, change bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.requests {
		b.finishLocked(p, "cancelled", "revoked")
	}
	clear(b.requests)
	clear(b.remembered)
	if change && b.account != account {
		clear(b.denied)
		b.account = account
	}
	// Reload revokes grants but cannot erase an explicit session denial.
	session := opaqueID()
	denied := map[scopeKey]bool{}
	for key := range b.denied {
		key.Session = session
		denied[key] = true
	}
	b.denied = denied
	b.session = session
	b.rev++
}

// PageContext lets UI callbacks drop work posted before navigation.
func (b *Bridge) PageContext() context.Context {
	b.v2.Lock()
	defer b.v2.Unlock()
	return b.v2.page.ctx
}

func (b *Bridge) resetSession() {
	b.v2.Lock()
	defer b.v2.Unlock()
	if b.broker != nil && b.v2.ticket != "" {
		b.broker.revokePage("", false)
	}
	b.rotateLocked()
}

// Only the injected top-level bootstrap sends a directory ticket. Bind the
// account partition to that bootstrap, never to an action payload.
func (b *Bridge) directory(s CapabilitiesSnapshot, req Request) CapabilitiesSnapshot {
	if req.remote || b.broker == nil || b.v2.ticket == "" || req.Ticket != b.v2.ticket || b.v2.role != "main" {
		return s
	}
	b.v2.Lock()
	defer b.v2.Unlock()
	if req.page != b.v2.page {
		return s
	}
	var q struct {
		ClientID string `json:"clientId"`
	}
	_ = json.Unmarshal(req.Args, &q)
	account := digest(req.Account)
	b.broker.mu.Lock()
	changed := b.broker.account != account
	b.broker.mu.Unlock()
	if changed && b.v2.page.session == "" {
		b.broker.mu.Lock()
		if b.broker.account == "" {
			b.broker.account = account
			changed = false
		}
		b.broker.mu.Unlock()
	}
	if changed || (q.ClientID != "" && b.v2.page.client != "" && b.v2.page.client != q.ClientID) {
		b.broker.revokePage(account, changed)
		b.rotateLocked()
	}
	p := b.v2.page
	b.broker.mu.Lock()
	p.session = b.broker.session
	if q.ClientID != "" {
		p.client = q.ClientID
	}
	scope := digest(b.broker.profile, b.broker.backend, b.broker.account, b.v2.role)
	b.broker.mu.Unlock()
	cap := &s.Capabilities.Bridge
	if cap.Version != 1 {
		return s
	}
	cap.Epoch = p.epoch
	cap.ReceiptScope = scope
	cap.WindowID = b.v2.window
	cap.RuntimeID = b.v2.runtime
	allOps := b.withPublicOps(cap.Ops)
	for name, o := range operations {
		if o.RequestResponse && (o.Capability == "bridge" || slices.Contains(allOps, name)) {
			cap.V2Ops = append(cap.V2Ops, name)
		}
	}
	slices.Sort(cap.V2Ops)
	return s
}

func (p *bridgePage) admit(size int, stop bool) bool {
	if stop {
		if p.stops >= 4 {
			return false
		}
		p.stops++
	} else {
		if p.count >= 64 || p.size+size > 256<<10 {
			return false
		}
		p.count++
		p.size += size
	}
	return true
}
func (p *bridgePage) release(size int, stop bool) {
	if stop {
		p.stops--
	} else {
		p.count--
		p.size -= size
	}
}

// PrepareMessage is called in WebView delivery order *before* scheduling.
// NSGo MessageOrigins already filters subframes. Keep the explicit check for
// hosts with a different embedding API. The returned work runs off the UI.
func (b *Bridge) PrepareMessage(parent context.Context, origin, data string, mainFrame bool) func() ([]byte, bool) {
	drop := func() ([]byte, bool) { return nil, false }
	arrival := b.nowFn()
	if !mainFrame || !b.OriginAllowed(origin) {
		b.logReason("origin_denied")
		return drop
	}
	var header struct {
		V, Epoch, Payload, Kind, Seq json.RawMessage
		Op                           string
	}
	if json.Unmarshal([]byte(data), &header) != nil {
		b.logReason("invalid_json")
		return drop
	}
	b.v2.Lock()
	p := b.v2.page
	b.v2.Unlock()
	if header.Op == "profile.data" && len(data) > MaxBridgeFrame {
		return drop
	}
	if header.V == nil && header.Epoch == nil && header.Kind == nil && header.Payload == nil && header.Seq == nil {
		return func() ([]byte, bool) {
			b.v2.Lock()
			stale := b.v2.page != p || (p.phase >= 1 && operations[header.Op].Mode == "write")
			b.v2.Unlock()
			if stale {
				return nil, false
			}
			return b.handleLegacy(parent, origin, data, p)
		}
	}
	if !localOrigin(origin) || len(data) > MaxBridgeFrame {
		return drop
	}
	f, err := ParseEnvelopeV2([]byte(data))
	if err != nil || f.Kind != "request" || b.broker == nil || b.v2.role != "main" || b.v2.ticket == "" || f.Ticket != b.v2.ticket {
		return drop
	}
	o := operations[f.Op]
	stop := o.QueueClass == "stop"
	b.v2.Lock()
	defer b.v2.Unlock()
	if b.v2.page != p || p.epoch != f.Epoch || p.session == "" {
		return drop
	}
	fail := func(code string) func() ([]byte, bool) {
		return func() ([]byte, bool) { return b.respond(p, f, errResp(code, code), 1) }
	}
	if f.Seq <= p.incoming {
		return fail("REPLAY")
	}
	p.incoming = f.Seq
	if !p.admit(len(data), stop) {
		return fail("QUEUE_FULL")
	}
	base := p.ctx
	if f.Op == "ability.execute" {
		if f.UIProof == "" || f.UIProof != b.uiProof || p.phase != 3 {
			p.release(len(data), stop)
			return fail("DENIED")
		}
		if p.task != nil {
			p.release(len(data), stop)
			return fail("BUSY")
		}
		var cancel context.CancelFunc
		base, cancel = context.WithCancel(p.ctx)
		p.task = &publicTask{f.RequestID, cancel}
	}
	parentDeadline, _ := parent.Deadline()
	end := f.deadline(arrival, parentDeadline)
	return func() ([]byte, bool) {
		defer func() {
			b.v2.Lock()
			if f.Op == "ability.execute" {
				p.task.cancel()
				p.task = nil
			}
			p.release(len(data), stop)
			b.v2.Unlock()
		}()
		ctx, cancel := context.WithCancel(base)
		defer cancel()
		detach := context.AfterFunc(parent, cancel)
		defer detach()
		if parent.Err() != nil || p.ctx.Err() != nil {
			return nil, false
		}
		var auth struct{ RequestID, ContinuationID string }
		_ = json.Unmarshal(f.Payload, &auth)
		if f.RequestID != "" {
			auth.RequestID = f.RequestID
		}
		if o.Mode != "stop" && f.Op != "bridge.receipt" && (auth.RequestID != "" || auth.ContinuationID != "") {
			b.broker.mu.Lock()
			grant := b.broker.requests[auth.RequestID]
			if auth.ContinuationID != "" {
				grant = b.broker.lookupLocked(auth.ContinuationID)
			}
			if grant != nil && !grant.consumed {
				end = f.deadline(arrival, parentDeadline, grant.until)
			}
			b.broker.mu.Unlock()
		}
		ctx, expire := context.WithTimeout(ctx, end.Sub(b.nowFn()))
		defer expire()
		res := b.execute(ctx, p, f, end)
		// A stop may overtake this worker before the first reservation. Preserve
		// a terminal receipt even in that case, never re-admit the business id.
		if f.Op == "ability.execute" && base.Err() != nil && p.ctx.Err() == nil && res.Error != nil && res.Error.Code == "DENIED" {
			b.v2.Lock()
			session := p.session
			b.v2.Unlock()
			a, prior := b.broker.reserve(p.ctx, session, b.v2.role, f)
			if a.key != "" {
				res = b.broker.finishAction(a, f.Op, errResp("denied", "任务已停止"))
			} else {
				res = prior
			}
		}
		left := end.Sub(b.nowFn()).Milliseconds()
		if left <= 0 {
			res = errResp("EXPIRED", "请求已过期")
		}
		return b.respond(p, f, res, max(1, left))
	}
}

func (b *Bridge) respond(p *bridgePage, f EnvelopeV2, res Response, ttl int64) ([]byte, bool) {
	b.v2.Lock()
	if p != b.v2.page {
		b.v2.Unlock()
		return nil, false
	}
	p.outgoing++
	out := EnvelopeV2{V: 2, Kind: "response", ID: opaqueID(), ReplyTo: f.ID, Epoch: p.epoch, Seq: p.outgoing, TS: b.nowFn().UnixMilli(), TraceID: f.TraceID, Op: f.Op, Capability: f.Capability, TTL: ttl, Error: res.Error}
	b.v2.Unlock()
	if res.OK {
		out.Result, _ = json.Marshal(res.Result)
		if f.Op == "ability.execute" {
			// Echo only to the requester. Receipts and audits never contain caller ids.
			var value map[string]string
			if json.Unmarshal(out.Result, &value) == nil && value != nil {
				value["taskId"] = f.RequestID
				out.Result, _ = json.Marshal(value)
			}
		}
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > MaxBridgeFrame || res.OK && out.Result == nil {
		out.Result = nil
		out.Error = &ErrorBody{"FRAME_TOO_LARGE", "响应超出控制帧上限"}
		raw, _ = json.Marshal(out)
	}
	if b.send != nil {
		b.send(raw)
	}
	return raw, true
}
func success(result any) Response { return Response{OK: true, Result: result} }

func (b *Bridge) execute(ctx context.Context, p *bridgePage, f EnvelopeV2, end time.Time) Response {
	denied := errResp("DENIED", "当前页面无权执行")
	b.v2.Lock()
	if ctx.Err() != nil || p != b.v2.page {
		b.v2.Unlock()
		return denied
	}
	session := p.session
	b.v2.Unlock()
	b.broker.mu.Lock()
	active := session == b.broker.session
	b.broker.mu.Unlock()
	if !active {
		return denied
	}
	o := operations[f.Op]
	trusted := b.uiProof != "" && f.UIProof == b.uiProof
	if slices.Contains(o.Permissions, "gesture") && !trusted {
		return denied
	}
	if o.Capability != "bridge" && !slices.Contains(b.bridgeOps(), f.Op) && o.Mode != "stop" {
		return denied
	}
	if !b.nowFn().Before(end) || ctx.Err() != nil {
		return errResp("EXPIRED", "请求已过期")
	}
	b.v2.Lock()
	switch f.Op {
	case "bridge.negotiate", "bridge.ready", "bridge.ack":
		defer b.v2.Unlock()
		phase := map[string]int{"bridge.negotiate": 0, "bridge.ready": 1, "bridge.ack": 2}[f.Op]
		if phase != p.phase || p != b.v2.page {
			return denied
		}
		if phase == 0 {
			p.deadline = end
		}
		if !b.nowFn().Before(p.deadline) {
			return errResp("EXPIRED", "握手已过期")
		}
		p.phase++
		return success(map[string]any{"ok": true, "version": 2})
	}
	ready := p.phase == 3 && p == b.v2.page
	b.v2.Unlock()
	if !ready && o.Mode != "stop" && f.Op != "ability.list" {
		return denied
	}
	switch f.Op {
	case "ability.stopTask":
		return b.stopTask(p, f.Payload)
	case "bridge.receipt":
		var q struct {
			Op, RequestID string
			Args          json.RawMessage
		}
		_ = json.Unmarshal(f.Payload, &q)
		if operations[q.Op].Mode != "write" || !identifier.MatchString(q.RequestID) {
			return denied
		}
		if q.Args != nil && !validFields(q.Args, operations[q.Op].Fields) {
			return denied
		}
		return b.broker.lookupReceipt(session, b.v2.role, q.Op, q.RequestID, q.Args)
	case "bridge.writer":
		var q struct {
			SessionID string
			Revision  int64
		}
		if b.v2.takeover == nil || json.Unmarshal(f.Payload, &q) != nil {
			return denied
		}
		ticket, ok := b.v2.takeover(p.ctx, q.SessionID, q.Revision)
		if !ok {
			return errResp("CONFLICT", "会话已变更")
		}
		return success(map[string]string{"ticket": ticket})
	case "bridge.subscribe", "bridge.confirm", "bridge.unsubscribe":
		return b.subscription(ctx, p, f)
	}
	req := Request{ID: f.ID, Op: f.Op, Args: f.Payload, localUI: trusted, ctx: ctx, page: p}
	if o.Mode != "write" {
		return b.dispatch(req)
	}
	action, prior := b.broker.reserve(ctx, session, b.v2.role, f)
	if action.key == "" {
		return prior
	}
	req.ctx = context.WithValue(ctx, actionKey{}, action)
	req.ID = f.RequestID
	res := errResp("EXPIRED", "请求已过期")
	if ctx.Err() == nil && b.nowFn().Before(end) {
		if f.Op == "ability.execute" {
			res = b.executePublic(req)
		} else {
			res = b.dispatch(req)
		}
	}
	return b.broker.finishAction(action, f.Op, res)
}

func (b *Bridge) bridgeOps() []string {
	var s CapabilitiesSnapshot
	if b.capabilities != nil {
		s = b.capabilities()
	} else if b.host != nil {
		s = b.host.Capabilities()
	}
	if s.Capabilities.Bridge.Version != 1 || s.Platform != "" && s.Platform != b.broker.platform {
		return nil
	}
	return b.withPublicOps(s.Capabilities.Bridge.Ops)
}

// The ability stream carries invalidations, never grants. Increment its own
// contiguous sequence, as broker revisions may advance by more than one.
func (b *Bridge) subscription(ctx context.Context, p *bridgePage, f EnvelopeV2) Response {
	if !slices.Contains(b.bridgeOps(), "ability.list") {
		return errResp("DENIED", "目录不可用")
	}
	if f.Op == "bridge.subscribe" {
		sub := &subscription{id: opaqueID()}
		b.v2.Lock()
		sub.high = p.changes
		p.sub = sub
		b.v2.Unlock()
		list := b.broker.List(b.abilityContext(Request{ctx: ctx}), 0, "")
		b.v2.Lock()
		defer b.v2.Unlock()
		if p.sub != sub || ctx.Err() != nil {
			return errResp("RESET_REQUIRED", "请刷新目录")
		}
		return success(map[string]any{"subscriptionId": sub.id, "highWater": sub.high, "snapshot": list})
	}
	var q struct {
		SubscriptionID string
		HighWater      int64
	}
	_ = json.Unmarshal(f.Payload, &q)
	b.v2.Lock()
	sub := p.sub
	if sub == nil || sub.id != q.SubscriptionID || f.Op == "bridge.confirm" && sub.high != q.HighWater {
		b.v2.Unlock()
		return errResp("RESET_REQUIRED", "请刷新目录")
	}
	if f.Op == "bridge.unsubscribe" {
		p.sub = nil
		b.v2.Unlock()
		return success(true)
	}
	sub.confirmed = true
	pending := sub.pending
	sub.pending = nil
	b.v2.Unlock()
	for _, raw := range pending {
		if b.send != nil {
			b.send(raw)
		}
	}
	return success(true)
}
func (b *Bridge) emitAbilityChange() bool {
	b.v2.Lock()
	p := b.v2.page
	p.changes++
	sub := p.sub
	if sub == nil {
		b.v2.Unlock()
		return false
	}

	p.outgoing++
	payload, _ := json.Marshal(map[string]any{"subscriptionId": sub.id, "revision": p.changes})
	raw, _ := json.Marshal(EnvelopeV2{V: 2, Kind: "event", ID: opaqueID(), Epoch: p.epoch, TS: b.nowFn().UnixMilli(), Seq: p.outgoing, TraceID: opaqueID(), TTL: 5000, Capability: "ability", Op: "ability.changed", Payload: payload})
	if !sub.confirmed {
		if len(sub.pending) >= 16 {
			p.sub = nil
		} else {
			sub.pending = append(sub.pending, raw)
		}
		b.v2.Unlock()
		return true
	}
	b.v2.Unlock()
	b.send(raw)
	return true
}
