package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/companion"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/memory"
	"github.com/google/uuid"
)

type profileRuntime struct {
	current     atomic.Pointer[profileSession]
	bindFailure atomic.Value // fixed memory.Code, even when no session can be issued
	mu          sync.Mutex
	hub         *StageStateHub
	broker      *host.PermissionBroker
	registry    *mcp.Registry
}
type grant struct {
	connection string
	ctx        context.Context
	session    string
	append     bool
}
type profileSession struct {
	transferID string
	alias      string
	principal  memory.Principal
	store      *memory.Store
	progress   *companion.Store
	ctx        context.Context
	cancel     context.CancelFunc
	primary    atomic.Bool
	takeover   sync.Mutex
	grant      atomic.Pointer[grant]
	claim      atomic.Pointer[grant]
	pending    atomic.Pointer[companion.Event]
}

func (r *profileRuntime) bind(ctx context.Context, root, profile string, secure config.SecretStore) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.current.Swap(nil); old != nil {
		old.cancel()
		old.grant.Store(nil)
		old.primary.Store(false)
	}
	r.project(nil, companion.Snapshot{})
	defer r.registry.Refresh()
	r.bindFailure.Store(memory.Code("LOCKED"))
	k, err := provision(root, profile, secure)
	if err != nil {
		if err == memory.Code("NOT_READY") || err == memory.Code("BUSY") {
			r.bindFailure.Store(err)
		}
		return
	}
	key, err := k.get("companion.v1")
	if err != nil {
		return
	}
	progress, err := companion.New(root, profile, key)
	if err != nil {
		return
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &profileSession{principal: memory.Principal{ProfileID: profile, Actor: "ui", SessionID: uuid.NewString()}, ctx: lifetime, cancel: cancel, progress: progress, store: memory.New(root, k)}
	receipt, err := k.ReceiptKey()
	if err != nil {
		cancel()
		return
	}
	alias := sha256.Sum256(append([]byte("origin-claim/"), receipt...))
	s.alias = hex.EncodeToString(alias[:])
	dest := sha256.Sum256(append([]byte("transfer-destination/v1/"), receipt...))
	s.transferID = hex.EncodeToString(dest[:])
	s.refreshPrimary(lifetime)
	r.bindFailure.Store(memory.Code(""))
	r.current.Store(s)
}

// The same authenticated check gates startup, UI refresh and publication.
// A grant belongs to one live session and cannot survive a failed check.
func (s *profileSession) refreshPrimary(ctx context.Context) memory.Object {
	s.takeover.Lock()
	defer s.takeover.Unlock()
	result := s.store.Status(ctx, s.principal)
	reason := "UNMIGRATED"
	switch {
	case s.ctx.Err() != nil:
		result = memory.Error("FORBIDDEN")
		reason = "FORBIDDEN"
	case result["ok"] != true:
		reason = result["code"].(string)
	case result["pendingMigration"] == true:
		reason = "MIGRATING"
	case result["primary"] == true:
		reason = "PRIMARY"
	}
	s.primary.Store(reason == "PRIMARY")
	if !s.primary.Load() {
		s.grant.Store(nil)
	}
	result["takeover"] = reason
	result["alias"] = s.alias
	return result
}
func (r *profileRuntime) Enabled() bool {
	s := r.current.Load()
	if s == nil || !s.primary.Load() || s.ctx.Err() != nil {
		return false
	}
	g := s.grant.Load()
	return g != nil && g.ctx.Err() == nil && r.broker.MemoryEnabled()
}
func (r *profileRuntime) bindMemory(connection string) func(context.Context) context.Context {
	s := r.current.Load()
	return func(ctx context.Context) context.Context {
		if s == nil || s != r.current.Load() {
			return ctx
		}
		g := s.grant.Load()
		if g == nil || g.connection != connection || connection == "" || g.ctx.Err() != nil {
			return ctx
		}
		return mcp.WithMemoryPrincipal(ctx, memory.Principal{ProfileID: s.principal.ProfileID, Actor: "model", SessionID: g.session})
	}
}
func (r *profileRuntime) MemoryPrincipal() memory.Principal {
	s := r.current.Load()
	if s == nil {
		return memory.Principal{}
	}
	g := s.grant.Load()
	if g == nil {
		return memory.Principal{}
	}
	return memory.Principal{ProfileID: s.principal.ProfileID, Actor: "model", SessionID: g.session}
}
func (r *profileRuntime) Run(ctx context.Context, p memory.Principal, name string, raw json.RawMessage) (json.RawMessage, error) {
	s := r.current.Load()
	if s == nil || !r.Enabled() || p != r.MemoryPrincipal() {
		return json.Marshal(memory.Error("FORBIDDEN"))
	}
	g := s.grant.Load()
	if g == nil || p.SessionID != g.session || !g.append && name != "memory_search" && name != "memory_read" && name != "memory_list" {
		return json.Marshal(memory.Error("FORBIDDEN"))
	}
	data, changed, err := s.store.RunAction(memory.WithAuthorization(ctx, func() bool { return s == r.current.Load() && g == s.grant.Load() && r.Enabled() }), p, name, raw)
	if changed && r.hub != nil && r.hub.emit != nil && (name == "memory_append" || name == "memory_write") {
		r.hub.emit("archive.changed", nil)
	}
	return data, err
}
func (r *profileRuntime) project(s *profileSession, x companion.Snapshot) {
	h := r.hub
	if h == nil {
		return
	}
	h.mu.Lock()
	if r.current.Load() != s || s != nil && h.snap.CompanionRevision >= x.State.Revision {
		h.mu.Unlock()
		return
	}
	h.snap.CompanionRevision = x.State.Revision
	h.snap.CompanionStep = ""
	if !x.State.Paused && !x.State.Closed {
		h.snap.CompanionStep = map[string]string{"focus": "继续专注", "music": "继续听歌", "quiz": "继续答题"}[x.State.Checkpoint]
	}
	next, listeners := h.snap, h.snapshotListenersLocked()
	h.mu.Unlock()
	h.publishAndNotify(next, listeners)
	if h.emit != nil && s != nil {
		h.emit("companion.changed", map[string]uint64{"revision": x.State.Revision})
	}
}
func companionView(x companion.Snapshot, pending bool) memory.Object {
	a := x.State
	recent := a.Activities
	view := memory.Object{"ok": true, "pending": pending, "revision": a.Revision, "checkpoint": a.Checkpoint, "paused": a.Paused, "closed": a.Closed, "days": x.Days}
	if len(recent) > 32 {
		// A busy day can push this week's choices out of the activity window.
		// Project only their IDs from live records, never from deletion tombstones.
		var ids []string
		for i := len(recent) - 33; i >= 0 && len(ids) < 32; i-- {
			item := recent[i]
			if item.Kind == "egg" && item.Result == 1 && strings.HasPrefix(item.ID, "smallthing-") {
				ids = append(ids, item.ID)
			}
		}
		if len(ids) != 0 {
			view["smallThingIds"] = ids
		}
		recent = recent[len(recent)-32:]
	}
	view["activities"] = recent
	return view
}
func (h *ScopeHost) ProfileData(page context.Context, q host.ProfileRequest) any {
	r := &h.profiles
	s := r.current.Load()
	if s == nil || s.ctx.Err() != nil {
		result := memory.Error("NOT_READY")
		if reason, ok := r.bindFailure.Load().(memory.Code); ok && reason != "" {
			result["takeover"] = string(reason)
		}
		return result
	}
	p := s.principal
	if q.Action == "open" {
		return memory.Object{"ok": true, "session": p.SessionID}
	}
	if q.Session != p.SessionID {
		return memory.Error("FORBIDDEN")
	}
	ctx := memory.WithAuthorization(page, func() bool { return s == r.current.Load() && s.ctx.Err() == nil })
	switch q.Action {
	case "transferSettings":
		h.mu.RLock()
		overlay := h.transferOverlay
		h.mu.RUnlock()
		if overlay == nil {
			return memory.Error("UNSUPPORTED")
		}
		overlay.mu.Lock()
		pos, ok := overlay.prefs.Positions[overlay.prefs.LastDisplay]
		skin := overlay.prefs.Skin
		overlay.mu.Unlock()
		if !ok || (pos.Dock != "left" && pos.Dock != "right") {
			return memory.Error("UNSUPPORTED")
		}
		return memory.Object{"ok": true, "settings": memory.Object{"xRatio": pos.X, "yRatio": pos.Y, "dock": pos.Dock, "skin": skin}}
	case "transferIdentity":
		return memory.Object{"ok": true, "subject": s.transferID}
	case "status":
		return s.refreshPrimary(ctx)
	case "maintain", "rotateKey":
		if !s.primary.Load() || !r.broker.MemoryEnabled() {
			return memory.Error("FORBIDDEN")
		}
		authorized := memory.WithAuthorization(page, func() bool {
			return s == r.current.Load() && s.ctx.Err() == nil && s.primary.Load() && r.broker.MemoryEnabled()
		})
		if q.Action == "maintain" {
			return s.store.Maintain(authorized, p)
		}
		return s.store.RotateKey(authorized, p)
	case "claim":
		if status := s.refreshPrimary(ctx); status["ok"] != true {
			return status
		}
		if s.primary.Load() || q.Value == "" {
			return memory.Error("CONFLICT")
		}
		s.claim.Store(&grant{ctx: page, session: q.Value})
		return memory.Object{"ok": true}
	case "chunk", "publish", "cancel":
		g := s.claim.Load()
		if g == nil || g.ctx != page || g.session != q.Migration.ID {
			return memory.Error("FORBIDDEN")
		}
		result := s.store.Migrate(memory.WithAuthorization(ctx, func() bool { return s == r.current.Load() && s.claim.Load() == g && s.ctx.Err() == nil }), p, q.Action, q.Migration)
		if q.Action == "cancel" || result["primary"] == true {
			s.claim.CompareAndSwap(g, nil)
		}
		if result["primary"] == true {
			return s.refreshPrimary(ctx)
		}
		return result
	case "grant", "revoke":
		s.grant.Store(nil)
		defer r.registry.Refresh()
		if q.Action == "grant" {
			if _, err := uuid.Parse(q.Connection); err != nil || s.refreshPrimary(ctx)["takeover"] != "PRIMARY" || !r.broker.MemoryEnabled() {
				return memory.Error("FORBIDDEN")
			}
			s.grant.Store(&grant{connection: q.Connection, ctx: page, session: uuid.NewString(), append: q.Value == "append"})
		}
		return memory.Object{"ok": true}
	case "clear":
		if !s.primary.Load() {
			return memory.Error("NOT_READY")
		}
		return s.store.ClearArchiveAction(ctx, p, q.Revision, q.RequestID)
	case "read", "write", "approve":
		if !s.primary.Load() {
			return memory.Error("NOT_READY")
		}
		read := q.Tool == "memory_read" || q.Tool == "memory_search" || q.Tool == "memory_list"
		if read != (q.Action == "read") {
			return memory.Error("FORBIDDEN")
		}
		if q.Action == "approve" {
			if err := s.store.Approve(p, q.Tool, q.Input); err != nil {
				return memory.Error("INVALID_ARGUMENT")
			}
		}
		data, _, err := s.store.RunAction(ctx, p, q.Tool, q.Input)
		if err != nil {
			return memory.Error("IO_ERROR")
		}
		return data
	}
	c, cancel := context.WithCancel(page)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if q.Revision == 0 && q.Action != "resume" && q.Action != "close" && q.Action != "snapshot" && q.Action != "progress" && q.Action != "settle" {
		return memory.Error("FORBIDDEN")
	}
	var x companion.Snapshot
	var err error
	switch q.Action {
	case "snapshot", "progress":
		x, err = s.progress.Read(c)
	case "settle":
		if q.Event.Kind == "video" || q.Event.ExpectedRevision == 0 {
			return memory.Error("FORBIDDEN")
		}
		x, err = s.progress.Settle(c, q.Event)
	default:
		x, err = s.progress.Control(c, q.Revision, q.Action, q.Value)
	}
	if errors.Is(err, companion.ErrConflict) {
		return memory.Error("CONFLICT")
	}
	if err != nil || s != r.current.Load() {
		return memory.Error("LOCKED")
	}
	if q.Action == "progress" {
		// S10 accepts aggregate progress only, never activity IDs, dates,
		// calls, video usage, message references or deleted activities.
		var focus, music, completed int
		for _, item := range x.State.Activities {
			switch item.Kind {
			case "focus":
				focus += item.Result
			case "music":
				music += item.Result
			default:
				continue
			}
			completed++
		}
		return memory.Object{"ok": true, "progress": memory.Object{"focusSeconds": focus, "musicSeconds": music, "completed": completed, "checkpoint": x.State.Checkpoint}}
	}
	// A previous process may have ended during a watch lease. Do not show
	// video activity until this boot holds fresh evidence for the same owner.
	h.mu.RLock()
	ctrl := h.videoWatchCtrl
	h.mu.RUnlock()
	lease := ctrl.authorizedVideo(s)
	first := s.pending.Load()
	if first != nil && first.Kind == "video" && (lease == "" || !strings.HasPrefix(first.ActivityID, lease)) {
		s.pending.CompareAndSwap(first, nil)
		first = nil
	}
	if q.Action == "close" {
		s.pending.Store(nil)
	} else if q.Action == "resume" && first != nil && s.pending.CompareAndSwap(first, nil) {
		r.record(s, *first)
		x, err = s.progress.Read(c)
		if err != nil || s != r.current.Load() {
			return memory.Error("LOCKED")
		}
	}
	r.project(s, x)
	return companionView(x.VideoLease(ctrl.authorizedVideo(s)), x.State.Revision == 0 && s.pending.Load() != nil)
}

// Native callbacks never wait on disk on the engine thread.
func (r *profileRuntime) record(s *profileSession, e companion.Event) {
	if s == nil {
		return
	}
	for range 3 {
		x, err := s.progress.Read(s.ctx)
		if err != nil {
			return
		}
		if x.State.Revision == 0 {
			// Keep only the first result in this session until the user opts in.
			if e.Kind == "revokeVideo" {
				if prev := s.pending.Load(); prev != nil && prev.Kind == "video" && strings.HasPrefix(prev.ActivityID, e.ActivityID) {
					s.pending.CompareAndSwap(prev, nil)
				}
			} else if !s.pending.CompareAndSwap(nil, &e) {
				return
			}
			if r.hub != nil && r.hub.emit != nil && r.current.Load() == s {
				r.hub.emit("companion.changed", map[string]uint64{"revision": 0})
			}
			return
		}
		e.ExpectedRevision = x.State.Revision
		if e.Kind == "revokeVideo" {
			x, err = s.progress.Control(s.ctx, e.ExpectedRevision, "revokeVideo", e.ActivityID)
		} else {
			x, err = s.progress.Settle(s.ctx, e)
		}
		if errors.Is(err, companion.ErrConflict) {
			continue
		}
		if err == nil {
			r.project(s, x)
		}
		return
	}
}
func (r *profileRuntime) call(id string, answered bool) {
	kind := "missed"
	if answered {
		kind = "answered"
	}
	go r.record(r.current.Load(), companion.Event{EventID: uuid.NewString(), ActivityID: "call-" + id, Source: "call", Kind: kind, Result: 1, At: time.Now().UnixMilli(), Zone: "Local"})
}
