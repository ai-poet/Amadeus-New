package host

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"
)

// BridgeOptions configures a WebView message Bridge.
type BridgeOptions struct {
	Ticket, Role, RuntimeID string
	Takeover                func(context.Context, string, int64) (string, bool)
	Broker                  *PermissionBroker
	UIProof                 string
	Host                    Backend
	Capabilities            func() CapabilitiesSnapshot
	Send                    func(msg []byte)
	// SendLookFrame validates the one-time claim on the UI thread at delivery.
	SendLookFrame      func(requestID string, msg []byte)
	AllowedOrigins     []string
	OnLog              func(reason string, _ ...any)
	EnableReplayBuffer bool
	Now                func() time.Time
}

const bridgeLookFrameEventTTL = 60 * time.Second

type queuedBridgeEvent struct {
	event     string
	payload   []byte
	expiresAt time.Time
}

// Bridge validates origins, decodes bridge requests, dispatches ops to Host,
// and encodes replies with source:"bridge".
type Bridge struct {
	v2                 bridgeSession
	broker             *PermissionBroker
	uiProof            string
	host               Backend
	capabilities       func() CapabilitiesSnapshot
	send               func(msg []byte)
	sendLookFrame      func(requestID string, msg []byte)
	allowedOrigins     []string
	onLog              func(reason string, _ ...any)
	enableReplayBuffer bool
	nowFn              func() time.Time

	replayMu     sync.Mutex
	pageReady    bool
	stickyEvents map[string][]byte
	queuedEvents []queuedBridgeEvent
}

// NewBridge builds a Bridge with default loopback allowed origins.
func NewBridge(opts BridgeOptions) *Bridge {
	origins := opts.AllowedOrigins
	if len(origins) == 0 {
		origins = []string{"http://127.0.0.1:", "http://localhost:"}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if opts.RuntimeID == "" {
		opts.RuntimeID = opaqueID()
	}
	b := &Bridge{v2: bridgeSession{ticket: opts.Ticket, role: opts.Role, runtime: opts.RuntimeID, window: opaqueID(), takeover: opts.Takeover}, broker: opts.Broker, uiProof: opts.UIProof,
		host:               opts.Host,
		capabilities:       opts.Capabilities,
		send:               opts.Send,
		sendLookFrame:      opts.SendLookFrame,
		allowedOrigins:     origins,
		onLog:              opts.OnLog,
		enableReplayBuffer: opts.EnableReplayBuffer,
		nowFn:              nowFn,
		stickyEvents:       make(map[string][]byte),
	}
	b.rotateLocked()
	return b
}

func (b *Bridge) logReason(reason string) {
	if b.onLog != nil {
		b.onLog(reason)
	}
}

// OriginAllowed reports whether origin matches one of the configured allowed
// loopback origins. Entries are either exact origins ("http://127.0.0.1:39200")
// or scheme://host: patterns ("http://127.0.0.1:", "http://localhost:") that
// accept any port on that host. Matching compares parsed scheme, host and port,
// so lookalikes such as "http://127.0.0.1:39200.evil.com" are rejected.
func (b *Bridge) OriginAllowed(origin string) bool {
	u, ok := parseOrigin(origin)
	if !ok {
		return false
	}
	for _, pattern := range b.allowedOrigins {
		if originMatchesPattern(u, pattern) {
			return true
		}
	}
	return false
}

type parsedOrigin struct {
	scheme string
	host   string
	port   string
}

// parseOrigin parses an http(s) origin ("scheme://host[:port]") with no path,
// query, fragment or userinfo. The URL origin form "null" is never allowed.
func parseOrigin(raw string) (parsedOrigin, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "null") {
		return parsedOrigin{}, false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return parsedOrigin{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return parsedOrigin{}, false
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return parsedOrigin{}, false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return parsedOrigin{}, false
	}
	return parsedOrigin{scheme: scheme, host: host, port: u.Port()}, true
}

func originMatchesPattern(o parsedOrigin, pattern string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	anyPort := strings.HasSuffix(p, ":") && !strings.HasSuffix(p, "://")
	base := strings.TrimSuffix(p, ":")
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	if strings.ToLower(u.Scheme) != o.scheme || strings.ToLower(u.Hostname()) != o.host || u.User != nil {
		return false
	}
	if anyPort {
		return true
	}
	return u.Port() == o.port
}

// HandleMessage processes an inbound message from the WebView page.
// Returns (reply, true) for valid requests and invokes Send when configured.
func (b *Bridge) HandleMessage(origin, data string) ([]byte, bool) {
	return b.HandleMessageContext(context.Background(), origin, data)
}

// HandleMessageContext carries the host's admission lifetime through queued
// work. Cleanup and release receipts must still run after cancellation.
func (b *Bridge) HandleMessageContext(ctx context.Context, origin, data string) ([]byte, bool) {
	return b.PrepareMessage(ctx, origin, data, true)()
}

func (b *Bridge) handleLegacy(ctx context.Context, origin, data string, p *bridgePage) ([]byte, bool) {
	var req Request
	if err := json.Unmarshal([]byte(data), &req); err != nil {
		b.logReason("invalid_json")
		return nil, false
	}
	if strings.TrimSpace(req.ID) == "" {
		return nil, false
	}

	req.page = p
	req.ctx = p.ctx
	req.remote = !localOrigin(origin)
	req.localUI = localOrigin(origin) && b.uiProof != "" && req.UIProof == b.uiProof
	resp := b.dispatchContext(ctx, req)
	// Directory negotiation may itself rotate the page. All other legacy
	// replies must still belong to the page that started the operation.
	if p.ctx.Err() != nil && req.Op != "system.capabilities" {
		return nil, false
	}
	resp.ID = req.ID
	resp.Source = "bridge"

	reply, err := json.Marshal(resp)
	if err != nil {
		return nil, false
	}
	if f, ok := resp.Result.(PendingLookFrame); ok && f.Pending && b.sendLookFrame != nil {
		b.sendLookFrame(f.RequestID, reply)
	} else if b.send != nil {
		b.send(reply)
	}
	return reply, true
}

func isStickyEvent(event string) bool {
	switch event {
	case "backend.changed", "app.stateChange", "network.change", "appUpdate.status":
		return true
	default:
		return false
	}
}

func isQueueableEvent(event string) bool {
	switch event {
	case "amadeusIncomingCall", "reminder.deliveryFailed", "reminder.stageNotice",
		"file.dropped", "pet.quickAction", "pet.overlayEnded", "dialog.focusInput",
		"pip.modeChanged", "videoWatch.update", "videoWatch.threshold",
		"screen.lookFrame", "screen.lookResult", "screen.sessionEnded":
		return true
	default:
		return false
	}
}

func queuedEventTTL(event string) time.Duration {
	if event == "screen.lookFrame" {
		return bridgeLookFrameEventTTL
	}
	return 0
}

func (b *Bridge) pruneExpiredQueuedLocked(now time.Time) {
	if len(b.queuedEvents) == 0 {
		return
	}
	kept := b.queuedEvents[:0]
	for _, ev := range b.queuedEvents {
		if !ev.expiresAt.IsZero() && now.After(ev.expiresAt) {
			continue
		}
		kept = append(kept, ev)
	}
	b.queuedEvents = kept
}

// DropQueuedEvent removes any buffered replay events matching [event] (for example
// dropping a queued screen.lookFrame once ConsumePendingLook/AckLook claims it).
func (b *Bridge) DropQueuedEvent(event string) int {
	if b == nil || strings.TrimSpace(event) == "" {
		return 0
	}
	b.replayMu.Lock()
	defer b.replayMu.Unlock()
	if len(b.queuedEvents) == 0 {
		return 0
	}
	removed := 0
	kept := b.queuedEvents[:0]
	for _, ev := range b.queuedEvents {
		if ev.event == event {
			removed++
			continue
		}
		kept = append(kept, ev)
	}
	b.queuedEvents = kept
	return removed
}

// ResetReady marks the WebView page as unready (for example when reloading after
// a renderer crash) so subsequent events buffer until bridge.ready fires again.
func (b *Bridge) ResetReady() {
	b.resetSession()
	b.replayMu.Lock()
	b.pageReady = false
	b.replayMu.Unlock()
}

// MarkReady marks the page ready and replays buffered sticky + unexpired queued events in order.
func (b *Bridge) MarkReady() int {
	now := b.nowFn()
	b.replayMu.Lock()
	b.pageReady = true
	b.pruneExpiredQueuedLocked(now)
	var toSend [][]byte
	for _, name := range []string{"backend.changed", "app.stateChange", "network.change", "appUpdate.status"} {
		if raw, ok := b.stickyEvents[name]; ok {
			toSend = append(toSend, raw)
		}
	}
	if len(b.queuedEvents) > 0 {
		for _, ev := range b.queuedEvents {
			toSend = append(toSend, ev.payload)
		}
		b.queuedEvents = nil
	}
	b.replayMu.Unlock()

	if b.send != nil {
		for _, raw := range toSend {
			b.send(raw)
		}
	}
	return len(toSend)
}

// CanPushLook lets the controller retain the sole RAM copy while the page
// is unavailable. A delivered frame must never enter the replay buffer.
func (b *Bridge) CanPushLook() bool {
	if b == nil || b.send == nil {
		return false
	}
	b.replayMu.Lock()
	defer b.replayMu.Unlock()
	return !b.enableReplayBuffer || b.pageReady
}

// EmitEvent pushes an unsolicited event (no id) to the WebView page. When
// EnableReplayBuffer is active, events arriving before bridge.ready are
// buffered (with 60s TTL enforcement for screen.lookFrame) and replayed once
// the page confirms readiness.
func (b *Bridge) EmitEvent(event string, data any) {
	if b.send == nil || strings.TrimSpace(event) == "" {
		return
	}
	if event == "backend.changed" {
		b.resetSession()
		b.replayMu.Lock()
		b.queuedEvents = nil
		b.replayMu.Unlock()
	}
	if event == "ability.changed" && b.emitAbilityChange() {
		return
	}
	msg, err := json.Marshal(Response{
		Event:  event,
		Data:   data,
		Source: "bridge",
	})
	if err != nil {
		return
	}
	if f, ok := data.(PendingLookFrame); event == "screen.lookFrame" && ok && b.sendLookFrame != nil {
		if b.CanPushLook() {
			b.sendLookFrame(f.RequestID, msg)
		}
		return
	}
	if !b.enableReplayBuffer {
		b.send(msg)
		return
	}
	now := b.nowFn()
	b.replayMu.Lock()
	if isStickyEvent(event) {
		b.stickyEvents[event] = msg
	}
	if !b.pageReady {
		// The mobile screen controller holds the authoritative status. Replaying
		// a previous session's result or end event can overwrite a newer look.
		if b.sendLookFrame != nil && (event == "screen.lookResult" || event == "screen.sessionEnded") {
			b.replayMu.Unlock()
			return
		}
		if isQueueableEvent(event) {
			b.pruneExpiredQueuedLocked(now)
			// Keep at most one queued screen.lookFrame so stale frames never pile up.
			if event == "screen.lookFrame" && len(b.queuedEvents) > 0 {
				kept := b.queuedEvents[:0]
				for _, ev := range b.queuedEvents {
					if ev.event != "screen.lookFrame" {
						kept = append(kept, ev)
					}
				}
				b.queuedEvents = kept
			}
			if len(b.queuedEvents) >= 32 {
				b.queuedEvents = b.queuedEvents[1:]
			}
			var exp time.Time
			if ttl := queuedEventTTL(event); ttl > 0 {
				exp = now.Add(ttl)
			}
			b.queuedEvents = append(b.queuedEvents, queuedBridgeEvent{
				event:     event,
				payload:   msg,
				expiresAt: exp,
			})
		}
		b.replayMu.Unlock()
		return
	}
	b.replayMu.Unlock()
	b.send(msg)
}

func allowedDownloadURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		h := strings.ToLower(u.Hostname())
		return h == "127.0.0.1" || h == "localhost"
	default:
		return false
	}
}

func validUpdateChannel(name string) bool {
	if len(name) == 0 || len(name) > 32 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case i > 0 && (c == '.' || c == '-' || c == '_'):
		default:
			return false
		}
	}
	return true
}

func unmarshalArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func errResp(code, msg string) Response {
	return Response{
		OK:    false,
		Error: &ErrorBody{Code: code, Message: msg},
	}
}
