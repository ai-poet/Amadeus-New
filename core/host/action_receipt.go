package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/internal/actionreceipt"
)

// Kept under the same lock and in the same replacement file as local policy.
// Keys, targets and parameters are digests. Never journal arguments, clipboard
// contents, URLs, tokens, approval continuations or provider error strings.
type actionReceipt struct {
	Fingerprint string          `json:"fingerprint"`
	State       string          `json:"state"`
	Until       int64           `json:"until"`
	Code        string          `json:"code,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
}
type actionContext struct{ key, session string }
type actionKey struct{}

const receiptSlot = "$bridge.v2"
const handedOffMessage = "已交接，后续请在系统中取消"

func digest(parts ...string) string {
	raw, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
func retention(op string) time.Duration { return actionreceipt.Retention(op) }
func (r actionReceipt) final() bool     { return actionreceipt.Final(r.State) }
func uncertain() Response               { return errResp("RESULT_UNKNOWN", "结果待核，请先查询回执") }
func (r actionReceipt) replay() Response {
	if !r.final() {
		return uncertain()
	}
	if r.State == "cancelled" {
		return errResp(r.Code, "操作已取消")
	}
	return Response{OK: true, Result: r.Result}
}

func (b *PermissionBroker) restoreReceipts(rows map[string]actionReceipt) {
	for key, row := range rows {
		if row.State == "reserved" || row.State == "executing" {
			row.State = "unknown"
		}
		b.receipts[key] = row
	}
}

func fingerprint(raw json.RawMessage) string {
	var params map[string]any
	_ = json.Unmarshal(raw, &params)
	canonical, _ := json.Marshal(params)
	return digest(string(canonical))
}
func (b *PermissionBroker) lookupReceipt(session, role, op, id string, args json.RawMessage) Response {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.session != session || b.policyUnavailable {
		return uncertain()
	}
	row, ok := b.receipts[digest(b.profile, b.backend, b.account, role, op, id)]
	if ok && args != nil && row.Fingerprint != fingerprint(args) && !actionreceipt.Expired(row.State, row.Until, b.now().UnixMilli()) {
		return errResp("CONFLICT", "业务编号已绑定其他参数")
	}
	if !ok || !row.final() || row.Until <= b.now().UnixMilli() {
		return uncertain()
	}
	return Response{OK: true, Result: map[string]any{"state": row.State, "result": row.Result, "code": row.Code}}
}

func (b *PermissionBroker) reserve(ctx context.Context, session, role string, f EnvelopeV2) (actionContext, Response) {
	hash := fingerprint(f.Payload)
	b.mu.Lock()
	defer b.mu.Unlock()
	var empty actionContext
	if b.session != session || b.policyUnavailable || b.path == "" || ctx.Err() != nil {
		return empty, errResp("UNAVAILABLE", "本机回执不可用")
	}
	if b.lookupLocked(f.RequestID) != nil {
		return empty, errResp("INVALID_ID", "需要独立的业务编号")
	}
	now := b.now()
	for k, v := range b.receipts {
		if actionreceipt.Expired(v.State, v.Until, now.UnixMilli()) {
			delete(b.receipts, k)
		}
	}
	key := digest(b.profile, b.backend, b.account, role, f.Op, f.RequestID)
	if old, ok := b.receipts[key]; ok {
		return empty, previousAction(old, hash)
	}
	row := actionReceipt{Fingerprint: hash, State: "reserved", Until: now.Add(retention(f.Op)).UnixMilli()}
	for _, state := range []string{"reserved", "executing"} {
		row.State = state
		change := policyChange{key: key, before: b.receipts[key], after: row}
		if err := b.saveLocked(ctx, change); err != nil {
			var existing *receiptConflict
			if errors.As(err, &existing) {
				return empty, previousAction(existing.row, hash)
			}
			return empty, uncertain()
		}
		b.receipts[key] = row
	}
	return actionContext{key, session}, Response{}
}

func previousAction(old actionReceipt, hash string) Response {
	switch actionreceipt.Check(old.State, old.Fingerprint, hash) {
	case "RESULT_UNKNOWN":
		return uncertain()
	case "CONFLICT":
		return errResp("CONFLICT", "业务编号已绑定其他参数")
	}
	return old.replay()
}

func (b *PermissionBroker) finishAction(a actionContext, op string, res Response) Response {
	b.mu.Lock()
	defer b.mu.Unlock()
	row, ok := b.receipts[a.key]
	if !ok || a.session != b.session {
		return uncertain()
	}
	if row.State == "committed" {
		return row.replay()
	} // local transaction
	if row.State != "executing" {
		return uncertain()
	}
	row.Until = b.now().Add(retention(op)).UnixMilli()
	switch {
	case !res.OK:
		row.State = "unknown"
		if res.Error != nil && (op == "ability.setPolicy" || res.Error.Code == "denied" || res.Error.Code == "invalid_args" || res.Error.Code == "EXPIRED") {
			row.State = "cancelled"
			row.Code = res.Error.Code
		}
	case op == "appUpdate.install" || op == "appUpdate.downloadAndInstall":
		// Persist only coarse disposition. Release notes and URLs never enter receipts.
		result, ok := res.Result.(AppUpdateInstallResult)
		if !ok {
			result = AppUpdateInstallResult{OK: true, Mode: "install"}
		}
		row.State = "committed"
		if result.OK && result.Mode != "onQuit" {
			row.State = "handedOff"
		}
		disposition := row.State
		if result.OK && result.Mode == "onQuit" {
			disposition = "downloaded"
		}
		row.Result, _ = json.Marshal(map[string]any{"ok": result.OK, "state": disposition, "mode": result.Mode, "needsPermission": result.NeedsPermission})
	case op == "openUrl" || op == "notify":
		flags := res.Result.(map[string]any)
		if flags["opened"] == true || flags["shown"] == true {
			row.State = "handedOff"
			flags["state"] = row.State
			flags["message"] = handedOffMessage
			row.Result, _ = json.Marshal(flags)
		} else {
			row.State = "cancelled"
			row.Code = "NOT_ACCEPTED"
		}
	case op == "ability.execute":
		flags := res.Result.(map[string]string)
		row.State = flags["state"]
		row.Result, _ = json.Marshal(flags)
	case op == "clipboard.write":
		row.State = "committed"
		row.Result = json.RawMessage(`{"ok":true}`)
	default:
		row.State = "unknown"
	}
	// The provider may have completed even if the caller has gone away.
	if b.saveLocked(context.Background(), policyChange{key: a.key, before: b.receipts[a.key], after: row}) != nil {
		row.State = "unknown"
		b.receipts[a.key] = row
		return uncertain()
	}
	b.receipts[a.key] = row
	return row.replay()
}
