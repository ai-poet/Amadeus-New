package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/contracts"
	"github.com/ai-poet/amadeus-system-new/core/internal/actionreceipt"
	"github.com/google/uuid"
)

const day = 24 * time.Hour

func digest(args ...any) string {
	b, _ := json.Marshal(args)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func (d document) meta(path string) Object {
	return Object{"path": path, "fileRevision": d.Revision, "bytes": d.Bytes, "modifiedAtMs": d.Modified}
}

// Approve is local UI only. Call after presenting the validated action and diff.
// No ticket is accepted from a tool argument or returned to the model.
func (s *Store) Approve(p Principal, name string, raw json.RawMessage) error {
	args, c := Parse(name, raw)
	if c != "" {
		return c
	}
	if args["requestId"] == nil {
		return Code("INVALID_ARGUMENT")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, t := range s.tickets {
		if t <= now.UnixMilli() {
			delete(s.tickets, k)
		}
	}
	s.tickets[digest(p, name, args)] = now.Add(time.Minute).UnixMilli()
	return nil
}

func (s *Store) change(ctx context.Context, p Principal, v *snapshot, name string, a Object) (Object, error) {
	now := s.now()
	path := a["path"].(string)
	id := a["requestId"].(string)
	expected := uint64(a["ifRevision"].(float64))
	action, replay := s.lookupAction(v, p, name, id, a)
	if replay != nil {
		delete(s.tickets, digest(p, name, a))
		return replay, nil
	}
	doc, exists := v.Files[path]
	if exists && expected == 0 {
		return Error("ALREADY_EXISTS"), nil
	}
	if !exists && expected > 0 {
		return Error("NOT_FOUND"), nil
	}
	if doc.Revision != expected {
		result := Error("CONFLICT")
		result["currentRevision"] = doc.Revision
		return result, nil
	}
	if !exists && topic(path) {
		n := 0
		for k := range v.Files {
			if topic(k) {
				n++
			}
		}
		if n >= 256 {
			return Error("TOO_LARGE"), nil
		}
	}
	// Conservative policy: all user-profile changes require approval.
	dangerous := name == "memory_delete" || name == "memory_rename" || name == "memory_write" && exists || path == "memories/user.md"
	ticket := digest(p, name, a)
	if dangerous && s.tickets[ticket] <= now.UnixMilli() {
		return Error("NEED_CONFIRMATION"), nil
	}
	if v.Revision >= 1<<53-1 {
		return Error("TOO_LARGE"), nil
	}
	paths := []string{path}
	var body string
	if name != "memory_delete" {
		if name == "memory_rename" {
			to := a["to"].(string)
			if _, exists := v.Files[to]; exists {
				return Error("ALREADY_EXISTS"), nil
			}
			var e error
			body, e = v.body(doc)
			if e != nil {
				return nil, e
			}
			path = to
			paths = append(paths, to)
		} else {
			body = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(a["content"].(string))
			if name == "memory_append" {
				old, e := v.body(doc)
				if e != nil {
					return nil, e
				}
				if old != "" && !strings.HasSuffix(old, "\n") && !strings.HasPrefix(body, "\n") {
					old += "\n"
				}
				body = old + body
			}
		}
		if code := checkBody(path, body); code != "" {
			return Error(code), nil
		}
	}
	delete(s.tickets, ticket)
	if err := action.begin(ctx, v); err != nil {
		return nil, err
	}
	v.Revision++
	var out Object
	if name == "memory_delete" {
		deletion := uuid.NewString()
		until := now.Add(30 * day).UnixMilli()
		v.Trash[deletion] = tombstone{path, doc, until}
		delete(v.Files, path)
		out = Object{"deleteId": deletion, "restoreUntilMs": until, "path": path}
	} else {
		if name == "memory_rename" {
			delete(v.Files, paths[0])
		}
		updated, e := v.put(path, body, now.UnixMilli())
		if e != nil {
			return nil, Code("RESULT_UNKNOWN")
		}
		out = updated.meta(path)
		if name == "memory_rename" {
			out["from"] = paths[0]
		}
	}
	out["ok"] = true
	out["revision"] = v.Revision
	out["requestId"] = id
	if !contracts.ValidRecord(name, a, out) {
		return Error("RESULT_UNKNOWN"), nil
	}
	v.record(p, name, paths, now, dangerous)
	if e := action.finish(ctx, v, s.now(), out); e != nil {
		return nil, e
	}
	s.notify(v.Profile, v.Revision, paths)
	return out, nil
}
func (v *snapshot) put(path, body string, at int64) (document, error) {
	doc := document{uuid.NewString(), v.Revision, len(body), at}
	if e := v.writeObject(doc, body); e != nil {
		return document{}, e
	}
	v.Files[path] = doc
	return doc, nil
}
func (v *snapshot) writeObject(doc document, body string) error {
	data := v.vault.Seal([]byte(body), aad(v.Profile, "object", doc.ID, doc.Revision))
	if e := immutable(v.root, "objects", doc.ID+".bin", data); e != nil {
		return e
	}
	if got, e := v.body(doc); e != nil || got != body {
		return Code("CORRUPT")
	}
	return nil
}
func (v *snapshot) record(p Principal, name string, paths []string, now time.Time, confirmed bool) {
	v.prune(now)
	v.Audit = append(v.Audit, audit{now.UnixMilli(), digest(p.Actor), name, digest(paths), v.Revision, confirmed})
}
func (v *snapshot) prune(now time.Time) bool {
	before := len(v.Receipts) + len(v.Trash) + len(v.Audit)
	for k, r := range v.Receipts {
		if actionreceipt.Expired(r.state(), r.Until, now.UnixMilli()) {
			delete(v.Receipts, k)
		}
	}
	for k, t := range v.Trash {
		if t.Until <= now.UnixMilli() {
			delete(v.Trash, k)
		}
	}
	cutoff := now.Add(-90 * day).UnixMilli()
	v.Audit = slices.DeleteFunc(v.Audit, func(a audit) bool { return a.At <= cutoff })
	return before != len(v.Receipts)+len(v.Trash)+len(v.Audit)
}

// Restore is not registered as a model tool. It never replaces a recreated name.
func (s *Store) Restore(ctx context.Context, p Principal, id string) Object {
	return s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		now := s.now()
		t, ok := v.Trash[id]
		if !ok || t.Until <= now.UnixMilli() {
			return Error("NOT_FOUND"), nil
		}
		if _, ok := v.Files[t.Path]; ok {
			return Error("ALREADY_EXISTS"), nil
		}
		count := 0
		for path := range v.Files {
			if topic(path) {
				count++
			}
		}
		if count >= 256 {
			return Error("TOO_LARGE"), nil
		}
		text, e := v.body(t.Doc)
		if e != nil {
			return nil, e
		}
		v.Revision++
		doc, e := v.put(t.Path, text, now.UnixMilli())
		if e != nil {
			return nil, e
		}
		delete(v.Trash, id)
		paths := []string{t.Path}
		v.record(p, "restore", paths, now, true)
		if e = v.save(ctx); e != nil {
			return nil, e
		}
		s.notify(v.Profile, v.Revision, paths)
		out := doc.meta(t.Path)
		out["ok"] = true
		out["revision"] = v.Revision
		return out, nil
	})
}
