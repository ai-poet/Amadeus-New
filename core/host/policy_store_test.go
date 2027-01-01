package host

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/filelock"
)

const policyRounds = 5

func policySession(t *testing.T, dir string) *PermissionBroker {
	t.Helper()
	b := NewPermissionBroker("android", nil, nil, nil)
	if err := b.BeginSession("shared", dir); err != nil {
		t.Fatal(err)
	}
	return b
}

func waitPolicyFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("policy barrier timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPolicyHelperProcess(t *testing.T) {
	dir := os.Getenv("AMADEUS_POLICY_TEST_DIR")
	if dir == "" {
		return
	}
	b := policySession(t, dir)
	id := os.Getenv("AMADEUS_POLICY_WORKER")
	signal := func(prefix, value string) {
		if err := os.WriteFile(filepath.Join(dir, prefix+id), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	signal("ready-", "")
	waitPolicyFile(t, filepath.Join(dir, "start"))
	ctx := t.Context()
	if os.Getenv("AMADEUS_POLICY_RACE") == "1" {
		before := b.policies["clipboard"]
		if before.Revision != 1 || before.Value != "off" {
			t.Fatal("wrong initial revision")
		}
		_, err := b.SetPolicy(ctx, PolicyUpdate{"clipboard", id, 1}, true)
		if err == nil {
			signal("winner-", id)
		} else if err.Error() != "stale policy" || b.policies["clipboard"].Revision != 1 || b.Discoverable("clipboard") {
			t.Fatal("stale writer did not roll back", err)
		}
		return
	}
	for rev := range uint64(policyRounds) {
		f := EnvelopeV2{Op: "ability.setPolicy", RequestID: id + string(rune('a'+rev)), Payload: json.RawMessage(`{}`)}
		a, prior := b.reserve(ctx, b.session, "main", f)
		if a.key == "" {
			t.Fatal("reservation failed", prior)
		}
		out, err := b.SetPolicy(context.WithValue(ctx, actionKey{}, a), PolicyUpdate{id, "off", rev}, true)
		if err != nil || out.PolicyRevision != rev+1 || !b.finishAction(a, f.Op, success(out)).OK {
			t.Fatal("policy transaction failed", rev, err)
		}
	}
	// All stale snapshots race to reserve the same business ID as well.
	f := EnvelopeV2{Op: "clipboard.write", RequestID: "once", Payload: json.RawMessage(`{}`)}
	a, prior := b.reserve(ctx, b.session, "main", f)
	if a.key != "" {
		signal("effect-", id)
		if !b.finishAction(a, f.Op, success(nil)).OK {
			t.Fatal("lost reservation")
		}
	} else if !prior.OK && (prior.Error == nil || prior.Error.Code != "RESULT_UNKNOWN") {
		t.Fatal(prior)
	}
}

func runPolicyWorkers(t *testing.T, dir string, race bool, ids ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	results := make(chan string, len(ids))
	for _, id := range ids {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPolicyHelperProcess$")
		cmd.Env = append(os.Environ(), "AMADEUS_POLICY_TEST_DIR="+dir, "AMADEUS_POLICY_WORKER="+id)
		if race {
			cmd.Env = append(cmd.Env, "AMADEUS_POLICY_RACE=1")
		}
		go func() {
			if out, err := cmd.CombinedOutput(); err != nil {
				results <- err.Error() + string(out)
			} else {
				results <- ""
			}
		}()
	}
	for _, id := range ids {
		waitPolicyFile(t, filepath.Join(dir, "ready-"+id))
	}
	if err := os.WriteFile(filepath.Join(dir, "start"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for range ids {
		if failure := <-results; failure != "" {
			t.Error(failure)
		}
	}
}

func TestPolicyMultiProcessMerge(t *testing.T) {
	dir := t.TempDir()
	ids := []string{"clipboard", "location", "screen.look", "realtime.voice"}
	runPolicyWorkers(t, dir, false, ids...)
	b := policySession(t, dir)
	for _, id := range ids {
		if p := b.policies[id]; p.Value != "off" || p.Revision != policyRounds {
			t.Fatalf("lost %s: %+v", id, p)
		}
		for rev := range policyRounds {
			key := digest(b.profile, b.backend, b.account, "main", "ability.setPolicy", id+string(rune('a'+rev)))
			r := b.receipts[key]
			var a Ability
			if r.State != "committed" || json.Unmarshal(r.Result, &a) != nil || a.ID != id || a.PolicyRevision != uint64(rev+1) {
				t.Fatalf("lost receipt for %s revision %d", id, rev+1)
			}
		}
	}
	effects, _ := filepath.Glob(filepath.Join(dir, "effect-*"))
	if len(effects) != 1 || !b.lookupReceipt(b.session, "main", "clipboard.write", "once", nil).OK {
		t.Fatal("shared business ID executed", len(effects), "times")
	}
	raw, err := os.ReadFile(b.path)
	if err != nil || !json.Valid(raw) {
		t.Fatal("invalid policy JSON", err)
	}
	for _, name := range []string{b.path, b.path + ".lock"} {
		if fi, err := os.Lstat(name); err != nil || !fi.Mode().IsRegular() || runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
			t.Fatal("file mode", fi, err)
		}
	}
	for _, pattern := range []string{"*.tmp", ".receipt-*"} {
		if files, _ := filepath.Glob(filepath.Join(dir, pattern)); len(files) > 0 {
			t.Fatal("temporary files left behind")
		}
	}
}

func TestPolicyMultiProcessRevision(t *testing.T) {
	dir := t.TempDir()
	if _, err := policySession(t, dir).SetPolicy(t.Context(), PolicyUpdate{"clipboard", "off", 0}, true); err != nil {
		t.Fatal(err)
	}
	runPolicyWorkers(t, dir, true, "on", "ask")
	winners, _ := filepath.Glob(filepath.Join(dir, "winner-*"))
	if len(winners) != 1 {
		t.Fatal("winner count", len(winners))
	}
	value, err := os.ReadFile(winners[0])
	if p := policySession(t, dir).policies["clipboard"]; err != nil || p.Revision != 2 || p.Value != string(value) {
		t.Fatal("lost winner", p, err)
	}
}

func TestPolicySaveFailsClosed(t *testing.T) {
	dir := t.TempDir()
	b := policySession(t, dir)
	set := func(value string, revision uint64) error {
		_, err := b.SetPolicy(t.Context(), PolicyUpdate{"clipboard", value, revision}, true)
		return err
	}
	if err := set("off", 0); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		raw, err := os.ReadFile(b.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := set("on", 1); err == nil || err.Error() != "policy save failed" || b.Discoverable("clipboard") {
			t.Fatal("lost pause", err)
		}
		got, err := os.ReadFile(b.path)
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatal("overwrote storage")
		}
	}
	name := b.path + ".lock"
	f, err := os.OpenFile(name, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := filelock.Lock(f); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	check()
	if elapsed := time.Since(start); elapsed < time.Second || elapsed > 5*time.Second {
		t.Fatal("unbounded or immediate lock failure", elapsed)
	}
	f.Close()
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	check()
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(b.path, name); err != nil {
			t.Fatal(err)
		}
		check()
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"null", "{", `{"clipboard":{"Value":"off","Value":"on","Revision":1}}`, `{"$bridge.v2":{"Value":"off","receipts":{"bad":{}}}}`} {
		if err := os.WriteFile(b.path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		check()
	}
}

func TestPolicyPendingReceiptConflict(t *testing.T) {
	dir := t.TempDir()
	owner, other := policySession(t, dir), policySession(t, dir)
	f := EnvelopeV2{Op: "clipboard.write", RequestID: "pending", Payload: json.RawMessage(`{}`)}
	a, _ := owner.reserve(t.Context(), owner.session, "main", f)
	if a.key == "" {
		t.Fatal("missing reservation")
	}
	for _, want := range []string{"RESULT_UNKNOWN", "CONFLICT"} {
		dup, prior := other.reserve(t.Context(), other.session, "main", f)
		if dup.key != "" || prior.Error == nil || prior.Error.Code != want {
			t.Fatal(prior)
		}
		f.Payload = json.RawMessage(`{"different":true}`)
	}
	// A restarted peer sees unknown and must neither publish a terminal
	// result nor downgrade the live owner's executing row on unrelated saves.
	peer := policySession(t, dir)
	prev := peer.receipts[a.key]
	committed := prev
	committed.State = "committed"
	if prev.State != "unknown" || peer.saveLocked(t.Context(), policyChange{key: a.key, before: prev, after: committed}) == nil {
		t.Fatal("overwrote pending receipt")
	}
	if _, err := peer.SetPolicy(t.Context(), PolicyUpdate{"location", "off", 0}, true); err != nil {
		t.Fatal(err)
	}
	if !owner.finishAction(a, f.Op, success(nil)).OK {
		t.Fatal("lost live receipt")
	}
	reloaded := policySession(t, dir)
	if reloaded.receipts[a.key].State != "committed" || reloaded.Discoverable("location") {
		t.Fatal("lost concurrent changes")
	}
}
