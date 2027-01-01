package platform

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync/atomic"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/google/uuid"
)

var hostSequence atomic.Int64
var invalidHostResponse = errors.New("invalid host response")

// Run on the engine queue, where sequence assignment follows actual dispatch.
// The private host method table is independent of WebView permissions and ops.
func (b *NativeBridge) callHostV2(ctx context.Context, deadline time.Time, epoch, method string, payload any, done func([]byte, error)) {
	args, err := json.Marshal(payload)
	if payload == nil {
		args = []byte("{}")
	}
	if err != nil || len(args) == 0 || args[0] != '{' {
		done(nil, errors.New("invalid host payload"))
		return
	}
	now := time.Now()
	left := min(deadline.Sub(now), 300*time.Second)
	if left < time.Millisecond {
		done(nil, context.DeadlineExceeded)
		return
	}
	req := host.EnvelopeV2{
		V: 2, ID: uuid.NewString(), Epoch: epoch, Seq: hostSequence.Add(1), TS: now.UnixMilli(),
		Kind: "request", Capability: "host", Op: method, TraceID: uuid.NewString(), TTL: left.Milliseconds(), Payload: args,
	}
	raw, err := json.Marshal(req)
	if err != nil || len(raw) > host.MaxBridgeFrame {
		done(nil, errors.New("invalid host frame"))
		return
	}
	b.cx.CallHostTimeout("amadeus.bridge/v2", string(raw), left, func(value any, err error) {
		if err != nil {
			done(nil, err)
			return
		}
		result, fallback, err := hostResult(req, value)
		if ctx.Err() != nil {
			done(nil, ctx.Err())
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			done(nil, context.DeadlineExceeded)
			return
		}
		if fallback {
			b.callHostV1(method, payload, remaining, done)
			return
		}
		done(result, err)
	})
}

// NSGo resolves host calls as JSON maps with float64 numbers. Validate the
// exact response fields before encoding just the result (possibly an image).
func hostResult(req host.EnvelopeV2, value any) ([]byte, bool, error) {
	r, ok := value.(map[string]any)
	id, _ := r["id"].(string)
	ts, _ := r["ts"].(float64)
	ttl, _ := r["ttl"].(float64)
	result, hasResult := r["result"]
	failure, hasError := r["error"]
	if !ok || len(r) != 12 || hasResult == hasError || r["v"] != float64(2) || r["kind"] != "response" ||
		r["capability"] != "host" || r["op"] != req.Op || id == "" || id == req.ID ||
		r["replyTo"] != req.ID || r["epoch"] != req.Epoch || r["traceId"] != req.TraceID ||
		r["seq"] != float64(req.Seq) || ts <= 0 || ts >= 1<<53 || ts != math.Trunc(ts) ||
		ttl < 1 || ttl > 300000 || ttl != math.Trunc(ttl) {
		return nil, false, invalidHostResponse
	}
	if hasResult {
		raw, err := json.Marshal(result)
		return raw, false, err
	}
	body, ok := failure.(map[string]any)
	code, _ := body["code"].(string)
	if !ok || code == "" {
		return nil, false, invalidHostResponse
	}
	// Require affirmative proof of non-dispatch. A rejection, transport
	// failure or ambiguous outcome must never start a second action.
	switch code {
	case "UNKNOWN_OP", "UNSUPPORTED":
		return nil, body["dispatched"] == false, errors.New(code)
	case "INVALID_FRAME", "EXPIRED", "STALE_EPOCH", "HANDLER_FAILED":
		return nil, false, errors.New(code)
	default:
		return nil, false, errors.New("host request failed")
	}
}
