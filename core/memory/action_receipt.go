package memory

import (
	"context"
	"math"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/internal/actionreceipt"
)

// Legacy commits stored only successful receipts. The encrypted HEAD and
// writer lock cover both the reservation and the final document change.
func (r receipt) state() string {
	if r.State == "" && r.Result["ok"] == true {
		return "committed"
	}
	return r.State
}

type memoryAction struct{ key, fingerprint, op string }

func (s *Store) bindReceipts(v *snapshot) error {
	// A native receipt key must not silently disappear or change on a rebind.
	// Bind the ledger inside the authenticated commit, never to a UI session.
	if keys, ok := s.keys.(interface{ ReceiptKey() ([]byte, error) }); ok {
		secret, err := keys.ReceiptKey()
		if err != nil || len(secret) != 32 {
			return Code("LOCKED")
		}
		binding := digest("receipt.v2", v.Profile, secret)
		if v.ReceiptBinding != "" && v.ReceiptBinding != binding {
			return Code("LOCKED")
		}
		v.ReceiptBinding = binding
	}
	return nil
}
func (s *Store) lookupAction(v *snapshot, p Principal, op, id string, args Object) (memoryAction, Object) {
	if _, ok := s.keys.(interface{ ReceiptKey() ([]byte, error) }); !ok && v.ReceiptBinding != "" {
		return memoryAction{}, Error("LOCKED")
	}
	a := memoryAction{digest(p.ProfileID, p.Actor, op, id), digest(args), op}
	r, ok := v.Receipts[a.key]
	if !ok || actionreceipt.Expired(r.state(), r.Until, s.now().UnixMilli()) {
		return a, nil
	}
	switch actionreceipt.Check(r.state(), r.Digest, a.fingerprint) {
	case "CONFLICT":
		return a, Error("IDEMPOTENCY_MISMATCH")
	case "RESULT_UNKNOWN":
		return a, Error("RESULT_UNKNOWN")
	}
	if r.Result["ok"] != true {
		return a, Error("RESULT_UNKNOWN")
	}
	return a, r.Result
}

// Reserve under the writer lock after validation and confirmation, before
// creating an object or changing a revision. An interrupted execution remains
// pending even to older readers. Only the final HEAD makes it replayable.
func (a memoryAction) begin(ctx context.Context, v *snapshot) error {
	v.Receipts[a.key] = receipt{State: "executing", Digest: a.fingerprint, Until: math.MaxInt64, Result: Error("RESULT_UNKNOWN")}
	return v.saveAction(ctx)
}

func (a memoryAction) finish(ctx context.Context, v *snapshot, now time.Time, out Object) error {
	v.Receipts[a.key] = receipt{State: "committed", Digest: a.fingerprint, Until: now.Add(actionreceipt.Retention(a.op)).UnixMilli(), Result: out}
	return v.saveAction(ctx)
}

func (v *snapshot) saveAction(ctx context.Context) error {
	if err := v.save(ctx); err != nil {
		if denied := checkAccess(ctx); denied != nil {
			return denied
		}
		return Code("RESULT_UNKNOWN")
	}
	return nil
}
