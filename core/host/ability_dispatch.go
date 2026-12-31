package host

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
)

// The local WebView bootstrap supplies a private proof on trusted gestures.
// No MCP, generic configuration or file endpoint forwards these operations.
func (b *Bridge) dispatchAbility(req Request) Response {
	broker := b.broker
	if broker == nil {
		return errResp("unsupported", "broker unavailable")
	}
	ctx := context.Background()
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
		var q Invocation
		if err = unmarshalArgs(req.Args, &q); err == nil {
			result, err = broker.Prepare(ctx, q)
		}
	case "ability.resolve":
		var q Resolution
		if err = unmarshalArgs(req.Args, &q); err == nil {
			result, err = broker.Resolve(ctx, q, req.localUI)
		}
	case "ability.resume", "ability.cancel":
		var q struct {
			ContinuationID string `json:"continuationId"`
		}
		err = unmarshalArgs(req.Args, &q)
		if err == nil && req.Op == "ability.cancel" {
			err = broker.Cancel(ctx, q.ContinuationID)
		}
		if err == nil {
			result, err = broker.Resume(ctx, q.ContinuationID)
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
		if q.Minutes > 0 {
			a := broker.List(ctx, 0, "video.watch").Items[0]
			if a.State != "ready" {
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
