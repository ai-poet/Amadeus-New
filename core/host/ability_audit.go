package host

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Separate from diagnostics and never exported. File dates are UTC retention
// buckets. A permit handoff says nothing about delivery by another process.
type abilityAudit struct {
	dir, day string
}

func (a *abilityAudit) rotate(now time.Time) {
	if a.dir == "" {
		return
	}
	today := now.UTC().Format(time.DateOnly)
	if a.day == today {
		return
	}
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		date, ok := strings.CutPrefix(name, "ability-audit-")
		if !ok || !strings.HasSuffix(date, ".jsonl") || entry.IsDir() {
			continue
		}
		day, err := time.Parse(time.DateOnly, strings.TrimSuffix(date, ".jsonl"))
		if err == nil && !day.AddDate(0, 0, 14).After(now) {
			_ = os.Remove(filepath.Join(a.dir, name))
		}
	}
	a.day = today
}

// Called under broker.mu. Never serialize the caller's request ID, target,
// parameters, raw errors or identity. Only the host generates continuations.
func (b *PermissionBroker) recordLocked(p *pending, result string) {
	if p.recorded || b.audit.dir == "" || len(p.outcome.ContinuationID) < 8 {
		return
	}
	switch result {
	case "denied", "cancelled", "failed", "unsupported", "handed_off", "idle", "busy", "draft", "manual", "todo", "scheduled", "verified", "selected", "plan_one", "plan_few", "plan_many":
	default:
		return
	}
	op := p.scope.Operation
	if _, ok := registered[operationKey{p.scope.Ability, catalog.Version, op}]; !ok {
		return
	}
	p.recorded = true
	now := b.now()
	elapsed := now.Sub(p.until.Add(-approvalLifetime))
	bucket := "under_1s"
	if elapsed >= 10*time.Second {
		bucket = "over_10s"
	} else if elapsed >= time.Second {
		bucket = "1_to_10s"
	}
	if os.MkdirAll(b.audit.dir, 0700) != nil {
		return
	}
	b.audit.rotate(now)
	if b.audit.day == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(b.audit.dir, "ability-audit-"+b.audit.day+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	short := sha256.Sum256([]byte(p.outcome.ContinuationID))
	_ = json.NewEncoder(f).Encode(map[string]string{"id": hex.EncodeToString(short[:4]), "op": p.scope.Ability + "/" + op, "result": result, "duration": bucket})
}
