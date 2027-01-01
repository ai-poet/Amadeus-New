package main

import (
	"reflect"

	"github.com/nsgo-dev/nsgo/core"
)

// Engine-owned ring. Keep only counters, never a window, event, text or callback.
// The pinned Android fork registers one-shot overlay IDs at generation zero.
// Controller epochs also advance across failed opens, so they are NOT surface IDs.
type overlayTraceRow struct {
	epoch, generation                                uint64
	surfaceID                                        uint32
	state, presented, down, event, permits, dispatch uint32
	endReason                                        core.OverlayEnd
	closed                                           bool
}

type overlayTrace struct {
	rows [16]overlayTraceRow
	next int
}

func (t *overlayTrace) begin(epoch uint64) {
	t.rows[t.next] = overlayTraceRow{epoch: epoch}
	t.next = (t.next + 1) % len(t.rows)
}

func (t *overlayTrace) current(epoch uint64) *overlayTraceRow {
	row := &t.rows[(t.next+len(t.rows)-1)%len(t.rows)]
	if row.epoch != epoch || epoch == 0 || row.closed {
		return nil
	}
	return row
}

func (t *overlayTrace) end(epoch uint64, reason core.OverlayEnd) {
	if row := t.current(epoch); row != nil {
		row.closed, row.endReason = true, reason
	}
}

func (t *overlayTrace) snapshot() []overlayTraceRow {
	var result []overlayTraceRow
	for i := range t.rows {
		if row := t.rows[(t.next+i)%len(t.rows)]; row.epoch != 0 {
			result = append(result, row)
		}
	}
	return result
}

func (r overlayTraceRow) firstGap() string {
	for i, count := range [...]uint32{r.state, r.presented, r.down, r.event, r.permits, r.dispatch} {
		if count == 0 {
			return [...]string{"STATE", "presented", "DOWN", "EVENT", "permits", "Dispatch"}[i]
		}
	}
	return ""
}

// Window has no public Tree accessor in amadeus.2. Read just its numeric ID,
// guarded against layout changes. Zero means unknown and never gates input.
func overlaySurfaceID(w *core.Window) uint32 {
	if w != nil {
		tree := reflect.ValueOf(w).Elem().FieldByName("t")
		if tree.Kind() == reflect.Pointer && !tree.IsNil() && tree.Elem().Kind() == reflect.Struct {
			if id := tree.Elem().FieldByName("id"); id.Kind() == reflect.Uint32 {
				return uint32(id.Uint())
			}
		}
	}
	return 0
}
