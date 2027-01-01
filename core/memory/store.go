package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type authorizationKey struct{}

// WithAuthorization rechecks live revocation after acquiring the writer lock
// and again immediately before switching HEAD.
func WithAuthorization(ctx context.Context, allowed func() bool) context.Context {
	return context.WithValue(ctx, authorizationKey{}, allowed)
}
func checkAccess(ctx context.Context) error {
	if ctx.Err() != nil {
		return Code("CANCELLED")
	}
	if allowed, ok := ctx.Value(authorizationKey{}).(func() bool); ok && !allowed() {
		return Code("FORBIDDEN")
	}
	return nil
}

type Principal struct{ ProfileID, Actor, SessionID string }
type MemoryChange struct {
	Revision uint64
	Paths    []string
}
type Store struct {
	fault    func(*os.Root, string) error
	root     string
	keys     KeyProvider
	now      func() time.Time
	mu       sync.Mutex
	tickets  map[string]int64
	cursors  map[string]cursor
	watchers map[chan MemoryChange]string
}

func New(root string, keys KeyProvider) *Store {
	return &Store{root: root, keys: keys, now: time.Now, tickets: map[string]int64{}, cursors: map[string]cursor{}, watchers: map[chan MemoryChange]string{}}
}

type document struct {
	ID       string
	Revision uint64
	Bytes    int
	Modified int64
}
type receipt struct {
	State  string `json:",omitempty"`
	Digest string
	Until  int64
	Result Object
}
type tombstone struct {
	Path  string
	Doc   document
	Until int64
}
type audit struct {
	At                  int64
	Actor, Tool, Target string
	Revision            uint64
	Confirmed           bool
}
type commit struct {
	ReceiptBinding  string `json:",omitempty"`
	MigrationID     string `json:",omitempty"`
	SchemaVersion   int
	Profile, Parent string
	Revision        uint64
	Files           map[string]document
	Receipts        map[string]receipt
	Trash           map[string]tombstone
	Audit           []audit
}
type snapshot struct {
	*commit
	root  *os.Root
	vault Vault
	id    string
	fault func(*os.Root, string) error
}

var profileRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,64}$`)

func privateRoot(root, profile string) (*os.Root, error) {
	if !filepath.IsAbs(root) {
		return nil, Code("NOT_READY")
	}
	if fi, err := os.Lstat(root); err != nil || !fi.IsDir() {
		return nil, Code("PATH_DENIED")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { r.Close() }()
	for _, segment := range []string{"memory", "v2", profile} {
		if err = r.Mkdir(segment, 0700); err == nil {
			if err = syncDir(r, "."); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if fi, e := r.Lstat(segment); e != nil || !fi.IsDir() {
			return nil, Code("PATH_DENIED")
		}
		child, e := r.OpenRoot(segment)
		if e != nil {
			return nil, e
		}
		r.Close()
		r = child
	}
	for _, dir := range []string{"objects", "commits", "locks", "staging", "indexes", "migration", "trash"} {
		if err = r.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if fi, e := r.Lstat(dir); e != nil || !fi.IsDir() {
			return nil, Code("PATH_DENIED")
		}
	}
	return r.OpenRoot(".")
}

func regular(r *os.Root, name string) error {
	fi, e := r.Lstat(name)
	if e != nil {
		return e
	}
	if !fi.Mode().IsRegular() {
		return Code("PATH_DENIED")
	}
	return nil
}
func read(r *os.Root, name string, limit int64) ([]byte, error) {
	if err := regular(r, name); err != nil {
		return nil, err
	}
	f, e := r.Open(name)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, Code("CORRUPT")
	}
	return b, e
}
func immutable(r *os.Root, dir, name string, data []byte) error {
	f, e := r.OpenFile(dir+"/"+name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return syncDir(r, dir)
}
func (v *snapshot) load(profile string) error {
	head, e := read(v.root, "HEAD", 36)
	if errors.Is(e, os.ErrNotExist) {
		if _, err := v.root.Lstat("published"); !errors.Is(err, os.ErrNotExist) {
			return Code("LOCKED")
		}
		v.commit = &commit{SchemaVersion: 2, Profile: profile, Files: map[string]document{}, Trash: map[string]tombstone{}, Receipts: map[string]receipt{}}
		return nil
	}
	if e != nil {
		return e
	}
	return v.loadCommit(profile, string(head))
}
func (v *snapshot) loadCommit(profile, id string) error {
	v.id = id
	if !validID(v.id) {
		return Code("CORRUPT")
	}
	b, e := read(v.root, "commits/"+v.id+".json", 32<<20)
	if e != nil {
		return Code("CORRUPT")
	}
	var sealed []byte
	if json.Unmarshal(b, &sealed) != nil {
		return Code("CORRUPT")
	}
	plain, e := v.vault.Open(sealed, aad(profile, "commit", v.id, 0))
	if e != nil {
		return Code("LOCKED")
	}
	if json.Unmarshal(plain, &v.commit) != nil || v.commit == nil || v.Profile != profile || v.Files == nil || v.Trash == nil || v.Receipts == nil {
		return Code("CORRUPT")
	}
	if v.SchemaVersion != 2 {
		return Code("UNSUPPORTED_VERSION")
	}
	return nil
}
func validID(id string) bool { u, e := uuid.Parse(id); return e == nil && u.String() == id }
func (v *snapshot) body(doc document) (string, error) {
	if !validID(doc.ID) {
		return "", Code("CORRUPT")
	}
	raw, e := read(v.root, "objects/"+doc.ID+".bin", 65536+64)
	if e != nil {
		return "", Code("CORRUPT")
	}
	b, e := v.vault.Open(raw, aad(v.Profile, "object", doc.ID, doc.Revision))
	if e != nil || len(b) != doc.Bytes || !utf8.Valid(b) {
		return "", Code("CORRUPT")
	}
	return string(b), nil
}
func (v *snapshot) save(ctx context.Context) error {
	return v.publish(ctx, false)
}

// Republish maintenance changes without a logical write. Verify the entire
// object graph immediately before Rename, then reopen from the real pointer
// before deleting any key or ciphertext.
func (v *snapshot) republish(ctx context.Context) error {
	if err := v.publish(ctx, true); err != nil {
		return err
	}
	disk := &snapshot{root: v.root, vault: v.vault}
	if err := disk.load(v.Profile); err != nil {
		return err
	}
	if disk.id != v.id {
		return Code("CORRUPT")
	}
	return disk.verifyObjects()
}
func (v *snapshot) publish(ctx context.Context, verifyAll bool) error {
	id := uuid.NewString()
	v.Parent = v.id
	raw, e := json.Marshal(v.commit)
	if e != nil {
		return e
	}
	b, _ := json.Marshal(v.vault.Seal(raw, aad(v.Profile, "commit", id, 0)))
	if len(b) > 32<<20 {
		return Code("QUOTA_EXCEEDED")
	}
	if e = immutable(v.root, "commits", id+".json", b); e != nil {
		return e
	}
	if v.fault != nil {
		if e = v.fault(v.root, id); e != nil {
			return e
		}
	}
	// Verify the bytes actually persisted, including the authenticated commit.
	disk, err := read(v.root, "commits/"+id+".json", 32<<20)
	var sealed []byte
	if err != nil || json.Unmarshal(disk, &sealed) != nil {
		return Code("CORRUPT")
	}
	plain, err := v.vault.Open(sealed, aad(v.Profile, "commit", id, 0))
	if err != nil || !bytes.Equal(raw, plain) {
		return Code("CORRUPT")
	}
	if verifyAll {
		if e = v.verifyObjects(); e != nil {
			return e
		}
	}
	if e = immutable(v.root, "staging", id, []byte(id)); e != nil {
		return e
	}
	if ptr, err := read(v.root, "staging/"+id, 36); err != nil || string(ptr) != id {
		return Code("CORRUPT")
	}
	if e := checkAccess(ctx); e != nil {
		return e
	}
	if e = v.root.Rename("staging/"+id, "HEAD"); e != nil {
		return e
	}
	if e = syncDir(v.root, "."); e != nil {
		return e
	}
	if v.id == "" {
		if e = immutable(v.root, ".", "published", []byte("2")); e != nil {
			return e
		}
	}
	v.id = id
	return nil
}

func errorResult(e error) Object {
	var code Code
	if errors.As(e, &code) {
		return Error(code)
	}
	if errors.Is(e, syscall.ENOSPC) {
		return Error("QUOTA_EXCEEDED")
	}
	return Error("IO_ERROR")
}
func (s *Store) transaction(ctx context.Context, p Principal, fn func(*snapshot) (Object, error)) Object {
	if !profileRE.MatchString(p.ProfileID) || p.Actor == "" || p.SessionID == "" {
		return Error("FORBIDDEN")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := checkAccess(ctx); e != nil {
		return errorResult(e)
	}
	if s.keys == nil {
		return Error("LOCKED")
	}
	root, e := privateRoot(s.root, p.ProfileID)
	if e != nil {
		return errorResult(e)
	}
	defer root.Close()
	const writer = "locks/writer"
	if e = regular(root, writer); e != nil && !errors.Is(e, os.ErrNotExist) {
		return errorResult(e)
	}
	f, e := root.OpenFile(writer, os.O_RDWR|os.O_CREATE, 0600)
	if e != nil {
		return errorResult(e)
	}
	defer f.Close()
	if lock(f) != nil {
		return Error("BUSY")
	}
	v := &snapshot{root: root, fault: s.fault}
	if e = s.openHead(ctx, p.ProfileID, v); e != nil {
		return errorResult(e)
	}
	if e := checkAccess(ctx); e != nil {
		return errorResult(e)
	}
	result, e := fn(v)
	if e != nil {
		return errorResult(e)
	}
	return result
}
func (s *Store) Run(ctx context.Context, p Principal, name string, raw json.RawMessage) (json.RawMessage, error) {
	data, _, err := s.run(ctx, p, name, raw, false)
	return data, err
}

// RunAction applies B2 error codes at the host boundary. The second result
// distinguishes a new commit from a replay for one-shot UI notifications.
func (s *Store) RunAction(ctx context.Context, p Principal, name string, raw json.RawMessage) (json.RawMessage, bool, error) {
	return s.run(ctx, p, name, raw, true)
}

func (s *Store) run(ctx context.Context, p Principal, name string, raw json.RawMessage, business bool) (json.RawMessage, bool, error) {
	a, code := Parse(name, raw)
	if code != "" {
		data, err := json.Marshal(Error(code))
		return data, false, err
	}
	changed := false
	result := s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		path, _ := a["path"].(string)
		switch name {
		case "memory_read":
			doc, ok := v.Files[path]
			if !ok {
				return Error("NOT_FOUND"), nil
			}
			text, e := v.body(doc)
			out := doc.meta(path)
			out["ok"] = true
			out["revision"] = v.Revision
			out["content"] = text
			return out, e
		case "memory_list", "memory_search":
			return s.page(ctx, p, v, name, a)
		default:
			before := v.Revision
			out, err := s.change(ctx, p, v, name, a)
			changed = err == nil && out["ok"] == true && v.Revision > before
			return out, err
		}
	})
	if e := checkAccess(ctx); e != nil {
		result = errorResult(e)
		changed = false
	} else if business && result["code"] == "IDEMPOTENCY_MISMATCH" {
		result = Error("CONFLICT")
	}
	data, err := json.Marshal(result)
	return data, changed, err
}

func (s *Store) Watch(ctx context.Context, p Principal, after uint64) (<-chan MemoryChange, error) {
	if !profileRE.MatchString(p.ProfileID) || p.Actor == "" || p.SessionID == "" {
		return nil, Code("FORBIDDEN")
	}
	ch := make(chan MemoryChange, 1)
	result := s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		s.watchers[ch] = p.ProfileID
		if v.Revision > after {
			ch <- MemoryChange{Revision: v.Revision}
		}
		return Object{"ok": true}, nil
	})
	if result["ok"] != true {
		return nil, Code(result["code"].(string))
	}
	go func() { <-ctx.Done(); s.mu.Lock(); defer s.mu.Unlock(); delete(s.watchers, ch); close(ch) }()
	return ch, nil
}
func (s *Store) notify(profile string, rev uint64, paths []string) {
	for ch, owner := range s.watchers {
		if owner != profile {
			continue
		}
		select {
		case ch <- MemoryChange{rev, paths}:
		default:
			// A missed delta invalidates the whole view.
			select {
			case <-ch:
			default:
			}
			ch <- MemoryChange{Revision: rev}
		}
	}
}

// Recover validates the authenticated HEAD under the same writer lock as
// ordinary reads. A crash before Rename can leave a candidate pointer in
// staging. Never roll it forward, scan other profiles, or repair a bad HEAD.
func (s *Store) Recover(ctx context.Context, p Principal) error {
	result := s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		if v.id == "" {
			return nil, Code("NOT_READY")
		}
		dir, err := v.root.Open("staging")
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		for {
			names, err := dir.Readdirnames(32)
			for _, name := range names {
				if !validID(name) {
					continue
				}
				data, e := read(v.root, "staging/"+name, 36)
				if e != nil || string(data) != name {
					continue
				}
				if e = checkAccess(ctx); e != nil {
					return nil, e
				}
				if e = v.root.Remove("staging/" + name); e != nil {
					return nil, e
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
		}
		return Object{"ok": true}, nil
	})
	if result["ok"] != true {
		return Code(result["code"].(string))
	}
	return nil
}
