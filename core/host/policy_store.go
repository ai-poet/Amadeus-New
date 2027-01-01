package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/ai-poet/amadeus-system-new/core/internal/actionreceipt"
	"github.com/ai-poet/amadeus-system-new/internal/filelock"
)

var errStalePolicy = errors.New("stale policy")

type policyChange struct {
	ability       string
	revision      uint64
	key           string
	before, after actionReceipt
}

type receiptConflict struct{ row actionReceipt }

func (*receiptConflict) Error() string { return "receipt already reserved" }

// Validate the entire image before merging. Only a session restore may turn
// executing into unknown in memory. Another process may still own that action.
func readPolicies(root *os.Root, name string, now int64) (map[string]policy, error) {
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return map[string]policy{}, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("invalid policy file")
	}
	raw, err := root.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var policies map[string]policy
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !utf8.Valid(raw) || checkValue(d, 0) != nil || json.Unmarshal(raw, &policies) != nil || policies == nil {
		return nil, errors.New("invalid policy object")
	}
	for id, p := range policies {
		if !validPolicy(p.Value) || id == receiptSlot && p.Value != "off" {
			return nil, errors.New("invalid persisted policy")
		}
	}
	rows := policies[receiptSlot].Receipts
	for key, row := range rows {
		if len(key) != 64 || len(row.Fingerprint) != 64 || row.Until <= 0 {
			return nil, errors.New("invalid receipt")
		}
		switch row.State {
		case "reserved", "executing", "committed", "cancelled", "handedOff", "unknown":
		default:
			return nil, errors.New("invalid receipt state")
		}
		if actionreceipt.Expired(row.State, row.Until, now) {
			delete(rows, key)
		}
	}
	return policies, nil
}

// The lock inode must survive replacement of the JSON file. Never unlink it.
func lockPolicy(ctx context.Context, root *os.Root, name string) (*os.File, error) {
	invalid := errors.New("invalid policy lock")
	info, err := root.Lstat(name)
	if err == nil && !info.Mode().IsRegular() || err != nil && !os.IsNotExist(err) {
		return nil, invalid
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		f.Close()
		return nil, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for filelock.Lock(f) != nil {
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	info, err = root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, opened) || f.Chmod(0600) != nil {
		f.Close()
		return nil, invalid
	}
	return f, nil
}

// b.mu protects the local snapshot. Apply only the named changes to the
// latest disk image, committing a policy and its exact receipt together.
func (b *PermissionBroker) saveLocked(ctx context.Context, change policyChange) error {
	if b.path == "" || b.policyUnavailable {
		return errors.New("storage unavailable")
	}
	dir, name := filepath.Dir(b.path), filepath.Base(b.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockPolicy(ctx, root, name+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	latest, err := readPolicies(root, name, b.now().UnixMilli())
	if err != nil {
		return err
	}
	if id := change.ability; id != "" {
		if latest[id].Revision != change.revision {
			return errStalePolicy
		}
		latest[id] = b.policies[id]
	}
	if key := change.key; key != "" {
		rows := latest[receiptSlot].Receipts
		if rows == nil {
			rows = make(map[string]actionReceipt)
		}
		old, found := rows[key]
		prev := change.before
		if found && prev.State == "" {
			return &receiptConflict{old}
		}
		if (found && prev.State != "reserved" && prev.State != "executing") ||
			old.State != prev.State || old.Fingerprint != prev.Fingerprint || old.Until != prev.Until {
			return errors.New("stale receipt")
		}
		rows[key] = change.after
		latest[receiptSlot] = policy{Value: "off", Receipts: rows}
	}
	return replacePolicies(ctx, root, name, latest)
}

func replacePolicies(ctx context.Context, root *os.Root, name string, policies map[string]policy) error {
	raw, err := json.Marshal(policies)
	if err != nil {
		return err
	}
	token, err := NewToken()
	if err != nil {
		return err
	}
	temp := "." + token + ".tmp"
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = root.Rename(temp, name); err != nil {
		return err
	}
	return filelock.SyncDir(root, ".")
}
