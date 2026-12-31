package host

import (
	"context"
	"errors"
	"slices"
	"time"
)

// These interfaces are host-internal. No production UI automation backend or
// bridge operation is registered. Targets are opaque refs, never coordinates.
type Observation struct {
	ID, App, Fingerprint string
	CapturedAt           time.Time
	Targets              []Target
	Sensitive            bool
}
type Target struct{ Ref, Role, Label string }
type Step struct{ ID, SnapshotID, Op, TargetRef, Value string }
type Driver interface {
	Available(context.Context) ([]string, error)
	Observe(context.Context, bool) (Observation, error)
	Execute(context.Context, Step) (Observation, error)
	Stop(context.Context) error
}
type WaitRequest struct {
	SnapshotID, Kind, TargetRef, SelectorRef string
	QuietMS, TimeoutMS                       int
}
type UIEvent struct {
	Seq              uint64
	AtMS             int64
	Kind, SnapshotID string
	DisplayID        int
}
type UIStateDriver interface {
	Driver
	Wait(context.Context, WaitRequest) (Observation, error)
	Events(context.Context, string, uint64) (<-chan UIEvent, error)
}

// RunGuidedSteps is deliberately limited to navigation. The trusted caller
// owns application scope and authorization, including the final policy check
// after each observation. Text in a snapshot never registers a new action.
func RunGuidedSteps(ctx context.Context, d Driver, app string, plan func(Observation) (Step, bool), authorize func(Step) bool) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	defer d.Stop(context.WithoutCancel(ctx))
	if app == "" || authorize == nil || plan == nil {
		return errors.New("missing task scope")
	}
	ops, err := d.Available(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	unchanged := 0
	valid := func(o Observation) bool {
		age := time.Since(o.CapturedAt)
		return !o.Sensitive && o.App == app && o.ID != "" && o.Fingerprint != "" && age >= 0 && age <= 2*time.Second
	}
	for range 8 {
		if err := ctx.Err(); err != nil {
			return err
		}
		o, err := d.Observe(ctx, false)
		if err != nil {
			return err
		}
		if !valid(o) {
			return errors.New("stale or sensitive context")
		}
		copyForPlanner := o
		copyForPlanner.Targets = slices.Clone(o.Targets)
		step, done := plan(copyForPlanner)
		if done || step.Op == "task.stop" {
			return nil
		}
		if step.ID == "" || seen[step.ID] || step.SnapshotID != o.ID || step.Value != "" || !slices.Contains(ops, step.Op) {
			return errors.New("invalid step")
		}
		switch step.Op {
		case "ui.back":
			if step.TargetRef != "" {
				return errors.New("unexpected target")
			}
		case "ui.scroll":
			if step.TargetRef == "" || !slices.ContainsFunc(o.Targets, func(t Target) bool { return t.Ref == step.TargetRef && t.Role == "list" }) {
				return errors.New("unknown target")
			}
		default:
			return errors.New("manual action required")
		}
		if !authorize(step) || !valid(o) || ctx.Err() != nil {
			return errors.New("authorization expired")
		}
		seen[step.ID] = true
		after, err := d.Execute(ctx, step)
		if err != nil {
			return err
		}
		if !valid(after) {
			return errors.New("context changed")
		}
		if after.Fingerprint == o.Fingerprint {
			unchanged++
			if unchanged >= 2 {
				return errors.New("no progress")
			}
		} else {
			unchanged = 0
		}
	}
	return errors.New("step budget exhausted")
}
