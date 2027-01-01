package host

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The local WebView bootstrap supplies a private proof on trusted gestures.
// No MCP, generic configuration or file endpoint forwards these operations.
func (b *Bridge) dispatchAbility(req Request) Response {
	broker := b.broker
	if broker == nil {
		return errResp("unsupported", "broker unavailable")
	}
	ctx := b.abilityContext(req)
	if req.remote && req.Op != "ability.list" {
		return errResp("denied", "local role required")
	}
	advertised := ctx.Value(accessKey{}).(access).ops
	if req.Op != "ability.list" && req.Op != "ability.cancel" && req.Op != "videoWatch.lease" && !slices.Contains(advertised, req.Op) {
		return errResp("unsupported", "operation unavailable")
	}
	var result any
	var err error
	switch req.Op {
	case "ability.list":
		var q struct {
			SinceRevision uint64 `json:"sinceRevision"`
		}
		if err = unmarshalArgs(req.Args, &q); err == nil {
			result = broker.List(ctx, q.SinceRevision, "")
		}
	case "permission.probeMany":
		var q struct {
			Keys []string `json:"keys"`
		}
		if err = unmarshalArgs(req.Args, &q); err == nil {
			result, err = broker.ProbeMany(ctx, q.Keys)
		}
	case "ability.prepare":
		var q struct {
			Invocation
			Version *int `json:"version"`
		}
		if err = unmarshalArgs(req.Args, &q); err == nil {
			if q.Version != nil && *q.Version != catalog.Version {
				return errResp("unsupported", "unsupported ability version")
			}
			result, err = broker.prepare(ctx, q.Invocation, false)
		}
	case "ability.resolve":
		var q Resolution
		if err = unmarshalArgs(req.Args, &q); err == nil {
			result, err = broker.Resolve(ctx, q, req.localUI)
		}
	case "ability.resume", "ability.cancel":
		var q struct {
			ContinuationID string      `json:"continuationId"`
			Consume        *Invocation `json:"consume,omitempty"`
		}
		err = unmarshalArgs(req.Args, &q)
		if err == nil && req.Op == "ability.cancel" {
			err = broker.Cancel(ctx, q.ContinuationID)
		}
		if err == nil {
			if req.Op == "ability.resume" && q.Consume != nil {
				result, err = broker.consumeApproved(ctx, q.ContinuationID, *q.Consume)
			} else {
				result, err = broker.Resume(ctx, q.ContinuationID)
			}
		}
	case "ability.setPolicy":
		var q PolicyUpdate
		if err = unmarshalArgs(req.Args, &q); err == nil {
			result, err = broker.SetPolicy(ctx, q, req.localUI)
		}
	case "videoWatch.lease":
		var q struct {
			Minutes int `json:"minutes"`
		}
		ctrl, ok := b.host.(interface {
			VideoWatchLease(int) (VideoWatchStatusResult, error)
		})
		if !req.localUI || !ok || json.Unmarshal(req.Args, &q) != nil {
			return errResp("denied", "local task required")
		}
		if q.Minutes < 0 || q.Minutes > 120 {
			return errResp("invalid_args", "invalid lease duration")
		}
		if q.Minutes > 0 {
			// The trusted Start button approves this exact duration. Stop remains
			// available after a pause, OS revocation or advertisement change.
			in := Invocation{"watch/" + req.ID, "video.watch", "videoWatch.lease", req.Args}
			out, e := broker.Prepare(ctx, in)
			if e == nil && out.State == "pending_user" && out.Reason == "confirm" {
				out, e = broker.Resolve(ctx, Resolution{RequestID: in.RequestID, Action: "confirm"}, req.localUI)
			}
			if e != nil || out.State != "ready" || broker.ConsumeApproved(ctx, out.ContinuationID, in) != nil {
				return errResp("denied", "usage permission or policy required")
			}
		}
		result, err = ctrl.VideoWatchLease(q.Minutes)
	case "device.summary":
		var q DeviceQuery
		if json.Unmarshal(req.Args, &q) != nil {
			q = DeviceQuery{}
		}
		if q.RequestID == "" {
			q.RequestID = req.ID
		}
		reader, _ := b.host.(SummaryReader)
		result = broker.Summary(ctx, q, reader)
	default:
		err = errors.New("unknown operation")
	}
	if err != nil {
		return errResp("failed", err.Error())
	}
	return Response{OK: true, Result: result}
}

func localOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
}

// The provider reconstructs the approved scope from the actual final target.
// Never accept an invocation or a replacement URL from a confirmation event.
func (b *Bridge) consumeTarget(req Request, id, ability, op string, scope map[string]string) bool {
	if b.broker == nil {
		return true
	}
	if req.remote || id == "" {
		return false
	}
	args, err := json.Marshal(scope)
	if err != nil {
		return false
	}
	broker := b.broker
	broker.mu.Lock()
	token := ""
	if p := broker.requests[id]; p != nil {
		token = p.outcome.ContinuationID
	}
	broker.mu.Unlock()
	return token != "" && broker.ConsumeApproved(b.abilityContext(req), token, Invocation{id, ability, op, args}) == nil
}

var phoneTarget = regexp.MustCompile(`^\+?[0-9 ()-]{3,24}$`)

func (b *Bridge) approvedURL(req Request, id, target string) bool {
	if b.broker == nil {
		return true
	}
	target = strings.TrimSpace(target)
	if strings.HasPrefix(strings.ToLower(target), "tel:") {
		number := strings.TrimPrefix(target, "tel:")
		digits := 0
		for _, c := range number {
			if c >= '0' && c <= '9' {
				digits++
			}
		}
		return digits >= 3 && digits <= 15 && phoneTarget.MatchString(number) && b.consumeTarget(req, id, "dial", "self.phone.dial", map[string]string{"number": number})
	}
	const androidMaps = "https://www.google.com/maps/"
	const iosMaps = "https://maps.apple.com/"
	if id == "" && target != androidMaps && target != iosMaps {
		return true
	} // ordinary v1 links
	expected := androidMaps
	if b.broker.platform == "ios" {
		expected = iosMaps
	}
	return target == expected && b.consumeTarget(req, id, "app.open", "self.app.open", map[string]string{"target": "maps"})
}
