package host

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/ai-poet/amadeus-system-new/contracts"
)

type GrantState struct {
	Key          string `json:"key"`
	State        string `json:"state"`
	SystemStatus string `json:"systemStatus"`
	Reason       string `json:"reason,omitempty"`
	Route        string `json:"route"`
	CheckedAt    int64  `json:"checkedAt"`
	Revision     uint64 `json:"revision"`
}
type Need struct {
	GrantState
	Kind   string `json:"kind"`
	Action string `json:"action"`
}
type Description struct {
	Risk        string   `json:"risk"`
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Scene       string   `json:"scene"`
	Example     string   `json:"example"`
	Purpose     string   `json:"purpose"`
	Destination string   `json:"destination"`
	Fallback    string   `json:"fallback"`
	Route       string   `json:"route"`
	Platforms   []string `json:"platforms"`
	Operations  []string `json:"operations"`
	AgentPolicy string   `json:"agentPolicy"`
}

// Available describes device readiness. It never confers business consent.
// Needs is one complete branch's missing prerequisites. EffectiveOps are
// eligible for preflight, including tasks still awaiting an OS grant.
type Ability struct {
	Description
	Version        int      `json:"version"`
	Available      bool     `json:"available"`
	Needs          []Need   `json:"needs"`
	Policy         string   `json:"policy"`
	EffectiveOps   []string `json:"effectiveOps"`
	Supported      bool     `json:"supported"`
	SystemStatus   string   `json:"systemStatus"`
	PolicyRevision uint64   `json:"policyRevision"`
	Intent         string   `json:"intent"`
	State          string   `json:"state"`
	Alternatives   [][]Need `json:"alternatives"`
	Optional       []Need   `json:"optional"`
	Reason         string   `json:"reason,omitempty"`
	Revision       uint64   `json:"revision"`
}
type definition struct {
	Description
	Version         *int
	BranchPlatforms [][]string
	BridgeOps       []string
	ManualOnly      bool
	Alternatives    [][]string
	Optional        []string
}

var catalog abilityCatalog

type abilityCatalog struct {
	Version int
	Keys    map[string]struct {
		Kind      string
		Platforms []string
	}
	Items []definition
	Types struct{ Grant, Route, DeviceField, Reason []string }
}

func init() {
	if err := json.Unmarshal(contracts.Abilities, &catalog); err != nil {
		panic(err)
	}
	var err error
	registered, err = compileCatalog(catalog)
	if err != nil {
		panic(err)
	}
}

type PermissionAdapter interface {
	Probe(context.Context, []string) ([]GrantState, error)
	Request(context.Context, string, string) (GrantState, error)
	OpenSettings(context.Context, string) (bool, error)
	Changes() <-chan GrantState
}
type AbilityList struct {
	Revision uint64    `json:"revision"`
	Items    []Ability `json:"items"`
	Removed  []string  `json:"removed"`
}
type ProbeList struct {
	Revision uint64       `json:"revision"`
	Items    []GrantState `json:"items"`
}

func GrantFor(k, state string) GrantState {
	g := GrantState{Key: k, State: state, CheckedAt: time.Now().UnixMilli(), Route: "none"}
	switch state {
	case "not-asked", "prompt":
		g.State = "prompt"
		g.SystemStatus = "action"
		g.Route = "request"
	case "denied", "blocked":
		g.SystemStatus = "action"
		g.Route = "app_info"
		g.Reason = "os_denied"
	case "unavailable":
		g.SystemStatus = "unavailable"
	case "granted", "not-gated":
		g.SystemStatus = "ready"
	default:
		g.SystemStatus = "degraded"
		g.Route = "retry"
		if !slices.Contains(catalog.Types.Grant, state) {
			g.State = "unknown"
		}
	}
	return g
}
func action(route string) string {
	switch route {
	case "request", "retry":
		return route
	case "app_info", "special_settings":
		return "settings"
	}
	return "none"
}

var severity = map[string]int{"ready": 0, "action": 1, "degraded": 2, "unavailable": 3}

// An AND branch is only as strong as its weakest need. Prefer the cheapest
// complete OR branch, then the one with fewer missing prerequisites.
func best(branches [][]Need) (string, []string) {
	status, missing, _ := bestBranch(branches)
	return status, missing
}

func bestBranch(branches [][]Need) (string, []string, []string) {
	status, branch := chosenBranch(branches)
	missing, keys := []string{}, []string{}
	for _, n := range branch {
		keys = append(keys, n.Key)
		if n.SystemStatus != "ready" {
			missing = append(missing, n.Key)
		}
	}
	return status, missing, keys
}
func chosenBranch(branches [][]Need) (string, []Need) {
	var selected []Need
	cost := -1
	status := "unavailable"
	for _, branch := range branches {
		s := "ready"
		m := 0
		for _, n := range branch {
			if _, ok := severity[n.SystemStatus]; !ok {
				s = "unavailable"
			} else if severity[n.SystemStatus] > severity[s] {
				s = n.SystemStatus
			}
			if n.SystemStatus != "ready" {
				m++
			}
		}
		if cost < 0 || severity[s] < severity[status] || (s == status && m < cost) {
			status, selected, cost = s, branch, m
		}
	}
	return status, selected
}

func (b *PermissionBroker) ProbeMany(ctx context.Context, keys []string) (ProbeList, error) {
	if len(keys) == 0 || len(keys) > 32 {
		return ProbeList{}, errors.New("expected 1–32 permission keys")
	}
	for _, k := range keys {
		if _, ok := catalog.Keys[k]; !ok {
			return ProbeList{}, errors.New("unknown permission")
		}
	}
	b.probing.Lock()
	defer b.probing.Unlock()
	results := map[string]GrantState{}
	if b.adapter != nil {
		states, err := b.adapter.Probe(ctx, keys)
		if err == nil {
			for _, v := range states {
				_, ok := severity[v.SystemStatus]
				if !ok || (v.Reason != "" && !slices.Contains(catalog.Types.Reason, v.Reason)) || !slices.Contains(catalog.Types.Grant, v.State) || !slices.Contains(catalog.Types.Route, v.Route) || v.CheckedAt <= 0 {
					continue
				}
				if v.SystemStatus == "ready" && v.State != "granted" && v.State != "not-gated" {
					continue
				}
				// Conflicting evidence from a single probe must never turn a
				// denial into a grant, regardless of adapter result order.
				if prev, exists := results[v.Key]; exists && prev.SystemStatus != "ready" && v.SystemStatus == "ready" {
					continue
				}
				results[v.Key] = v
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := ProbeList{}
	for _, k := range keys {
		v, ok := results[k]
		if !ok {
			v = GrantFor(k, "unknown")
			v.Reason = "probe_failed"
		}
		if !b.applicable(k) || k == "notification.listen" || k == "shizuku" || k == "accessibility" {
			v = GrantFor(k, "unavailable")
		}
		prev := b.grants[k]
		if v.State != prev.State || v.Route != prev.Route || v.SystemStatus != prev.SystemStatus || v.Reason != prev.Reason {
			b.rev++
			if prev.SystemStatus == "ready" && v.SystemStatus != "ready" {
				b.revokeLocked(k)
			}
		}
		b.grants[k] = v
		out.Items = append(out.Items, v)
	}
	out.Revision = b.rev
	for i := range out.Items {
		out.Items[i].Revision = b.rev
	}
	return out, nil
}

func (b *PermissionBroker) applicable(k string) bool {
	p := catalog.Keys[k].Platforms
	return len(p) == 0 || slices.Contains(p, b.platform)
}
func (d definition) branches(platform string) [][]string {
	var branches [][]string
	for i, branch := range d.Alternatives {
		if len(d.BranchPlatforms) == 0 || slices.Contains(d.BranchPlatforms[i], platform) {
			branches = append(branches, branch)
		}
	}
	return branches
}
func (b *PermissionBroker) List(ctx context.Context, since uint64, only string) AbilityList {
	keys := []string{}
	var defs []definition
	supported := map[string][]string{}
	reasons := map[string]string{}
	for _, d := range catalog.Items {
		if only != "" && only != d.ID {
			continue
		}
		defs = append(defs, d)
		supported[d.ID], reasons[d.ID] = b.supportedOps(ctx, d)
		if len(supported[d.ID]) == 0 {
			continue
		}
		for _, branch := range append(d.branches(b.platform), d.Optional) {
			for _, k := range branch {
				if b.applicable(k) && !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
		}
	}
	if len(keys) > 0 {
		_, _ = b.ProbeMany(ctx, keys)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// A disappearing provider or a reduced advertisement also changes deltas.
	access, bridge := ctx.Value(accessKey{}).(access)
	for _, d := range defs {
		k := d.ID
		if bridge {
			k = "bridge/" + k
		}
		if access.remote {
			k = "remote/" + k
		}
		signature := append([]string{reasons[d.ID]}, supported[d.ID]...)
		if prev, ok := b.observed[k]; !ok || !slices.Equal(prev, signature) {
			b.observed[k] = signature
			b.rev++
		}
	}
	out := AbilityList{Revision: b.rev, Items: []Ability{}, Removed: []string{}}
	if since == b.rev {
		return out
	}
	for _, d := range defs {
		a := b.projectLocked(d, supported[d.ID], reasons[d.ID], b.rev)
		out.Items = append(out.Items, a)
	}
	return out
}

// Policy and receipt use the same projection as the live directory.
func (b *PermissionBroker) projectLocked(d definition, supported []string, reason string, revision uint64) Ability {
	a := Ability{
		Description: d.Description, Version: catalog.Version, Revision: revision,
		Supported: len(supported) > 0, Reason: reason, Intent: "available",
		Optional: []Need{}, Needs: []Need{}, EffectiveOps: []string{},
	}
	if p, ok := b.policies[d.ID]; ok {
		a.AgentPolicy = p.Value
		a.PolicyRevision = p.Revision
	}
	a.Policy = a.AgentPolicy
	project := func(keys []string) []Need {
		needs := []Need{}
		for _, k := range keys {
			g, ok := b.grants[k]
			if !ok {
				g = GrantFor(k, "unknown")
			}
			if !a.Supported || !b.applicable(k) {
				g = GrantFor(k, "unavailable")
			}
			g.Revision = revision
			needs = append(needs, Need{g, catalog.Keys[k].Kind, action(g.Route)})
		}
		return needs
	}
	for _, branch := range d.branches(b.platform) {
		a.Alternatives = append(a.Alternatives, project(branch))
	}
	if len(a.Alternatives) == 0 {
		a.Alternatives = [][]Need{{}}
		a.Supported = false
	}
	for _, k := range d.Optional {
		if b.applicable(k) {
			a.Optional = append(a.Optional, project([]string{k})...)
		}
	}
	status, branch := chosenBranch(a.Alternatives)
	a.SystemStatus = status
	for _, n := range branch {
		if n.SystemStatus != "ready" {
			a.Needs = append(a.Needs, n)
		}
	}
	switch {
	case !a.Supported || status == "unavailable":
		a.Supported = false
		a.SystemStatus = "unavailable"
		a.State = "unsupported"
		if a.Reason == "" {
			a.Reason = "unavailable"
		}
	case a.Policy == "off":
		a.Intent = "paused"
		a.State = "paused"
		a.Reason = "level_not_allowed"
	default:
		a.EffectiveOps = supported
		a.Available = status == "ready" && a.Reason != "feature_disabled"
		a.State = "ready"
		if !a.Available {
			a.State = "needs_action"
			if len(a.Needs) > 0 && a.Reason != "feature_disabled" {
				a.Reason = a.Needs[0].Reason
				if a.Reason == "" {
					a.Reason = "manual_check"
				}
			}
		}
	}
	return a
}
