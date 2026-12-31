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
type Ability struct {
	Description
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
	Alternatives [][]string
	Optional     []string
}

var catalog struct {
	Keys map[string]struct {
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
	for _, d := range catalog.Items {
		for _, keys := range append(slices.Clone(d.Alternatives), d.Optional) {
			for _, k := range keys {
				if catalog.Keys[k].Kind == "" {
					panic("invalid ability key: " + k)
				}
			}
		}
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
	keys := []string{}
	status := "unavailable"
	var missing []string
	for _, branch := range branches {
		s := "ready"
		m := []string{}
		for _, n := range branch {
			if severity[n.SystemStatus] > severity[s] {
				s = n.SystemStatus
			}
			if n.SystemStatus != "ready" {
				m = append(m, n.Key)
			}
		}
		if missing == nil || severity[s] < severity[status] || (s == status && len(m) < len(missing)) {
			status, missing = s, m
			keys = keys[:0]
			for _, n := range branch {
				keys = append(keys, n.Key)
			}
		}
	}
	return status, missing, keys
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
		if k == "notification.listen" || k == "shizuku" || k == "accessibility" {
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
func (b *PermissionBroker) List(ctx context.Context, since uint64, only string) AbilityList {
	keys := []string{}
	var defs []definition
	for _, d := range catalog.Items {
		if only != "" && only != d.ID {
			continue
		}
		defs = append(defs, d)
		if !slices.Contains(d.Platforms, b.platform) {
			continue
		}
		for _, branch := range append(slices.Clone(d.Alternatives), d.Optional) {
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
	// Never call a platform callback under the broker lock.
	supported := map[string]bool{}
	for _, d := range defs {
		supported[d.ID] = slices.Contains(d.Platforms, b.platform) && (b.supports == nil || b.supports(d.ID))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := AbilityList{Revision: b.rev, Items: []Ability{}, Removed: []string{}}
	if since == b.rev {
		return out
	}
	for _, d := range defs {
		a := Ability{Description: d.Description, Revision: b.rev, Supported: supported[d.ID], Intent: "available", Optional: []Need{}}
		if p, ok := b.policies[d.ID]; ok {
			a.AgentPolicy = p.Value
			a.PolicyRevision = p.Revision
		}
		project := func(keys []string) []Need {
			needs := []Need{}
			for _, k := range keys {
				if !b.applicable(k) {
					continue
				}
				g, ok := b.grants[k]
				if !ok {
					g = GrantFor(k, "unknown")
				}
				if !a.Supported {
					g = GrantFor(k, "unavailable")
				}
				g.Revision = b.rev
				needs = append(needs, Need{g, catalog.Keys[k].Kind, action(g.Route)})
			}
			return needs
		}
		for _, branch := range d.Alternatives {
			a.Alternatives = append(a.Alternatives, project(branch))
		}
		a.Optional = project(d.Optional)
		a.SystemStatus, _ = best(a.Alternatives)
		if !a.Supported || a.SystemStatus == "unavailable" {
			a.Supported = false
			a.SystemStatus = "unavailable"
			a.State = "unsupported"
		} else if a.AgentPolicy == "off" {
			a.Intent = "paused"
			a.State = "paused"
		} else if a.SystemStatus != "ready" {
			a.State = "needs_action"
		} else {
			a.State = "ready"
		}
		out.Items = append(out.Items, a)
	}
	return out
}
