package host

import (
	"context"
	"encoding/json"
	strict "encoding/json/v2"

	"github.com/ai-poet/amadeus-system-new/core/companion"
	"github.com/ai-poet/amadeus-system-new/core/memory"
)

// Local-only data plane. No caller-supplied account, file name or key.
type ProfileRequest struct {
	RequestID  string           `json:"requestId,omitempty"`
	Connection string           `json:"connection,omitempty"`
	Action     string           `json:"action"`
	Session    string           `json:"session,omitempty"`
	Migration  memory.Migration `json:"migration,omitempty"`
	Event      companion.Event  `json:"event,omitempty"`
	Revision   uint64           `json:"revision,omitempty"`
	Value      string           `json:"value,omitempty"`
	Tool       string           `json:"tool,omitempty"`
	Input      json.RawMessage  `json:"input,omitempty"`
}
type ProfileBackend interface {
	ProfileData(context.Context, ProfileRequest) any
}

func (b *Bridge) profile(req Request) Response {
	h, ok := b.host.(ProfileBackend)
	var q ProfileRequest
	if !ok || req.remote || !req.localUI || b.v2.role != "main" || req.ctx == nil || req.ctx.Err() != nil || len(req.Args) > 60<<10 ||
		strict.Unmarshal(req.Args, &q, strict.RejectUnknownMembers(true)) != nil || (q.RequestID != "" && q.Action != "clear") {
		return errResp("denied", "local profile required")
	}
	return success(h.ProfileData(req.ctx, q))
}

// Model memory grants are session-only. A policy of ask cannot authorize
// unattended reads or appends through a previously enabled grant.
func (b *PermissionBroker) MemoryEnabled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for scope, denied := range b.denied {
		if denied && scope.Session == b.session && scope.Ability == "memory.local" {
			return false
		}
	}
	value := b.policies["memory.local"].Value
	return !b.policyUnavailable && (value == "" || value == "on")
}
