// Package companion stores local progress. Never put quotes, package names,
// titles or conversation text in an event.
package companion

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/ai-poet/amadeus-system-new/internal/filelock"
	"github.com/google/uuid"
)

var (
	ErrLocked   = errors.New("LOCKED")
	ErrConflict = errors.New("CONFLICT")
	ErrInvalid  = errors.New("INVALID_ARGUMENT")
	ErrMismatch = errors.New("IDEMPOTENCY_MISMATCH")
	ErrPaused   = errors.New("PAUSED")
	ErrBusy     = errors.New("BUSY")
	opaque      = regexp.MustCompile("^[a-f0-9]{64}$")
	id          = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
)

type Event struct {
	EventID          string `json:"eventId"`
	ActivityID       string `json:"activityId"`
	Kind             string `json:"kind"`
	Source           string `json:"source"`
	At               int64  `json:"at"`
	Zone             string `json:"zone"`
	Result           int    `json:"result"` // elapsed seconds, or 1 for a discrete outcome
	ExpectedRevision uint64 `json:"expectedRevision"`
}
type Activity struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	At     int64  `json:"at"`
	Day    string `json:"day"`
	Result int    `json:"result"`
}
type State struct {
	Revision     uint64            `json:"revision"`
	Checkpoint   string            `json:"checkpoint"`
	CompletedIDs map[string]bool   `json:"completedIds"`
	Unlocks      []string          `json:"unlocks"`
	Paused       bool              `json:"paused"`
	Closed       bool              `json:"closed"`
	Events       map[string]string `json:"events"`
	Activities   []Activity        `json:"activities"`
}
type Days struct {
	Revision        uint64         `json:"revision"`
	LocalDay        string         `json:"localDay"`
	Zone            string         `json:"zone"`
	Counters        map[string]int `json:"counters"`
	LastActivityRef string         `json:"lastActivityRef"`
}
type Snapshot struct {
	State State
	Days  Days
}
type Store struct {
	mu            sync.Mutex
	root, profile string
	vault         cipher.AEAD
	fault         func(*os.Root, string) error
}

func New(root, profile string, key []byte) (*Store, error) {
	if !filepath.IsAbs(root) || !opaque.MatchString(profile) || len(key) != 32 {
		return nil, ErrLocked
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	v, err := cipher.NewGCMWithRandomNonce(b)
	return &Store{root: root, profile: profile, vault: v}, err
}
func (s *Store) open() (*os.Root, error) {
	info, err := os.Lstat(s.root)
	if err != nil || !info.IsDir() {
		return nil, ErrLocked
	}
	r, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	for _, p := range []string{"companion", "v1", s.profile} {
		err = r.Mkdir(p, 0700)
		if err == nil {
			err = filelock.SyncDir(r, ".")
		}
		fi, e := r.Lstat(p)
		if err != nil && !errors.Is(err, os.ErrExist) || e != nil || !fi.IsDir() {
			r.Close()
			return nil, ErrLocked
		}
		next, e := r.OpenRoot(p)
		r.Close()
		if e != nil {
			return nil, e
		}
		r = next
	}
	return r, nil
}
func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

const maxSize = 32 << 20

func (s *Store) read(r *os.Root, name string, out any) error {
	fi, err := r.Lstat(name)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxSize {
		return ErrLocked
	}
	f, err := r.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return err
	}
	raw, err := s.vault.Open(nil, nil, data, []byte(s.profile+"/"+name))
	if err != nil || json.Unmarshal(raw, out) != nil {
		return ErrLocked
	}
	return nil
}

type head struct {
	Revision    uint64
	State, Days string
}

func encoded(v any) []byte { b, _ := json.Marshal(v); return b }
func names(rev uint64) (string, string) {
	if rev%2 == 1 {
		return "state.bin", "days.bin"
	}
	return "state.prev.bin", "days.prev.bin"
}
func (s *Store) verify(r *os.Root, h head) (Snapshot, error) {
	a, b := names(h.Revision)
	var x Snapshot
	if h.Revision == 0 || s.read(r, a, &x.State) != nil || s.read(r, b, &x.Days) != nil ||
		x.State.Revision != h.Revision || x.Days.Revision != h.Revision ||
		hash(encoded(x.State)) != h.State || hash(encoded(x.Days)) != h.Days {
		return Snapshot{}, ErrLocked
	}
	return x, nil
}
func emptySnapshot() Snapshot {
	return Snapshot{State: State{CompletedIDs: map[string]bool{}, Events: map[string]string{}, Unlocks: []string{}}, Days: Days{Counters: map[string]int{}}}
}
func (s *Store) load(r *os.Root) (Snapshot, error) {
	var h head
	err := s.read(r, "HEAD", &h)
	if errors.Is(err, os.ErrNotExist) {
		// A lost pointer must never turn confirmed progress into a fresh profile.
		for _, n := range []string{"state.bin", "days.bin", "state.prev.bin", "days.prev.bin"} {
			if _, e := r.Lstat(n); !errors.Is(e, os.ErrNotExist) {
				return Snapshot{}, ErrLocked
			}
		}
		return emptySnapshot(), nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	if h == (head{}) {
		return emptySnapshot(), nil
	}
	return s.verify(r, h)
}
func (s *Store) write(ctx context.Context, r *os.Root, name string, data []byte) error {
	tmp := uuid.NewString()
	f, err := r.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer r.Remove(tmp)
	sealed := s.vault.Seal(nil, nil, data, []byte(s.profile+"/"+name))
	if len(sealed) > maxSize {
		f.Close()
		return ErrInvalid
	}
	if _, err = f.Write(sealed); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if s.fault != nil {
		if err = s.fault(r, name); err != nil {
			return err
		}
	}
	if name == "HEAD" {
		got, e := r.ReadFile(tmp)
		if e != nil || hash(got) != hash(sealed) {
			return ErrLocked
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = r.Rename(tmp, name); err != nil {
		return err
	}
	return filelock.SyncDir(r, ".")
}
func (s *Store) save(ctx context.Context, r *os.Root, x Snapshot) error {
	// An authenticated empty HEAD distinguishes a failed first write from
	// a lost pointer. Never infer ownership from unpublished slots.
	if x.State.Revision == 0 {
		if err := s.write(ctx, r, "HEAD", encoded(head{})); err != nil {
			return err
		}
	}
	x.State.Revision++
	x.Days.Revision = x.State.Revision
	a, b := names(x.State.Revision)
	state, days := encoded(x.State), encoded(x.Days)
	h := head{x.State.Revision, hash(state), hash(days)}
	if err := s.write(ctx, r, a, state); err != nil {
		return err
	}
	if err := s.write(ctx, r, b, days); err != nil {
		return err
	}
	if _, err := s.verify(r, h); err != nil {
		return err
	}
	return s.write(ctx, r, "HEAD", encoded(h))
}
func (s *Store) transaction(ctx context.Context, change func(*Snapshot) (bool, error)) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.open()
	if err != nil {
		return Snapshot{}, err
	}
	defer r.Close()
	if fi, e := r.Lstat("writer"); e == nil && !fi.Mode().IsRegular() {
		return Snapshot{}, ErrLocked
	}
	f, err := r.OpenFile("writer", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return Snapshot{}, err
	}
	defer f.Close()
	if filelock.Lock(f) != nil {
		return Snapshot{}, ErrBusy
	}
	x, err := s.load(r)
	if err != nil {
		return Snapshot{}, err
	}
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	if change != nil {
		dirty, e := change(&x)
		if e != nil {
			return Snapshot{}, e
		}
		if dirty {
			x.recount()
			if e = s.save(ctx, r, x); e != nil {
				return Snapshot{}, e
			}
			return s.load(r)
		}
	}
	return x, nil
}
func (x *Snapshot) recount() {
	d := &x.Days
	d.Counters = map[string]int{}
	d.LastActivityRef = ""
	var latest int64
	for _, a := range x.State.Activities {
		if a.At >= latest {
			latest = a.At
			d.LastActivityRef = a.ID
		}
		if a.Day == d.LocalDay {
			d.Counters[a.Kind] += a.Result
		}
	}
}
func (s *Store) Read(ctx context.Context) (Snapshot, error) { return s.transaction(ctx, nil) }
func (s *Store) State(ctx context.Context) (State, error)   { x, e := s.Read(ctx); return x.State, e }
func (s *Store) Days(ctx context.Context) (Days, error)     { x, e := s.Read(ctx); return x.Days, e }

func (s *Store) Settle(ctx context.Context, e Event) (Snapshot, error) {
	return s.transaction(ctx, func(x *Snapshot) (bool, error) {
		a := &x.State
		fingerprint := hash(encoded(e))
		if old, ok := a.Events[e.EventID]; ok {
			if old != fingerprint {
				return false, ErrMismatch
			}
			return false, nil
		}
		if a.Revision != e.ExpectedRevision {
			return false, ErrConflict
		}
		if a.Paused || a.Closed {
			return false, ErrPaused
		}
		zone, err := time.LoadLocation(e.Zone)
		if err != nil || e.Zone == "" || !id.MatchString(e.EventID) || !id.MatchString(e.ActivityID) || e.At <= 0 || e.At > 253402300799999 || e.Result <= 0 || e.Result > 86400 {
			return false, ErrInvalid
		}
		switch e.Kind {
		case "focus", "music", "video":
			if e.Source != e.Kind {
				return false, ErrInvalid
			}
		case "answered", "missed":
			if e.Source != "call" || e.Result != 1 {
				return false, ErrInvalid
			}
		case "pet", "outfit", "egg":
			if e.Source != "stage" || e.Result != 1 {
				return false, ErrInvalid
			}
		default:
			return false, ErrInvalid
		}
		a.Events[e.EventID] = fingerprint
		if a.CompletedIDs[e.ActivityID] {
			return true, nil
		}
		a.CompletedIDs[e.ActivityID] = true
		day := time.UnixMilli(e.At).In(zone).Format(time.DateOnly)
		latest := true
		for _, entry := range a.Activities {
			if entry.At > e.At {
				latest = false
				break
			}
		}
		a.Activities = append(a.Activities, Activity{e.ActivityID, e.Kind, e.At, day, e.Result})
		if latest {
			x.Days.LocalDay, x.Days.Zone = day, e.Zone
		}
		return true, nil
	})
}
func (s *Store) Control(ctx context.Context, rev uint64, op, value string) (Snapshot, error) {
	return s.transaction(ctx, func(x *Snapshot) (bool, error) {
		a := &x.State
		if a.Revision != rev {
			return false, ErrConflict
		}
		switch op {
		case "pause":
			a.Paused = true
		case "resume":
			a.Paused = false
			a.Closed = false
		case "close":
			a.Closed = true
		case "choose":
			if a.Closed || a.Paused {
				return false, ErrPaused
			}
			if value != "" && value != "focus" && value != "music" && value != "quiz" {
				return false, ErrInvalid
			}
			a.Checkpoint = value
		case "delete", "revokeVideo":
			keep := a.Activities[:0]
			for _, v := range a.Activities {
				if op == "delete" && v.ID == value || op == "revokeVideo" && v.Kind == "video" && strings.HasPrefix(v.ID, value) {
					continue
				}
				keep = append(keep, v)
			}
			if len(keep) == len(a.Activities) {
				return false, nil
			}
			a.Activities = keep
		default:
			return false, ErrInvalid
		}
		return true, nil
	})
}
func (s *Store) Delete(c context.Context, r uint64, id string) (Snapshot, error) {
	return s.Control(c, r, "delete", id)
}
func (s *Store) Pause(c context.Context, r uint64) (Snapshot, error) {
	return s.Control(c, r, "pause", "")
}
func (s *Store) Resume(c context.Context, r uint64) (Snapshot, error) {
	return s.Control(c, r, "resume", "")
}
func (s *Store) Close(c context.Context, r uint64) (Snapshot, error) {
	return s.Control(c, r, "close", "")
}

// VideoLease excludes previous or revoked leases even after an interrupted
// purge. An empty prefix never exposes a video activity.
func (x Snapshot) VideoLease(prefix string) Snapshot {
	var keep []Activity
	for _, a := range x.State.Activities {
		if a.Kind != "video" || prefix != "" && strings.HasPrefix(a.ID, prefix) {
			keep = append(keep, a)
		}
	}
	x.State.Activities = keep
	x.recount()
	return x
}
