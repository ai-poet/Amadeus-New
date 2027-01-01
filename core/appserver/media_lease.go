package appserver

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Each resource has its own receipt. A call can add or drop a screen slot
// without changing its microphone epoch or opening another audio stream.
type Lease struct {
	Owner     string    `json:"owner"`
	SessionID string    `json:"sessionId"`
	Epoch     uint64    `json:"epoch"`
	Resources [1]string `json:"resources"`
	Deadline  time.Time `json:"deadline"`
}

var ErrMediaBusy = errors.New("媒体正在使用或等待释放确认")

type mediaSlot struct {
	lease    Lease
	stop     func(Lease)
	stopping bool
	done     chan struct{}
	timer    *time.Timer
}

// MediaLeases is scoped to the host, across page reloads. Deadlines seal
// output and request shutdown. Only a matching receipt frees a slot.
type MediaLeases struct {
	mu           sync.Mutex
	next         uint64
	generation   uint64
	starts       context.Context
	cancelStarts context.CancelFunc
	slots        map[string]*mediaSlot
	denied       map[string]bool
	revoked      map[string]uint64
}

// StartContext is captured when the bridge receives a request, before
// the RPC can be queued or block on Android permission checks.
func (m *MediaLeases) StartContext() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.starts == nil {
		m.starts, m.cancelStarts = context.WithCancel(context.Background())
	}
	return m.starts
}

func (m *MediaLeases) Acquire(ctx context.Context, resource, owner, session string, deadline time.Time, stop func(Lease)) (Lease, error) {
	if (resource != "mic" && resource != "camera" && resource != "screen") || owner == "" || session == "" || deadline.IsZero() {
		return Lease{}, ErrMediaBusy
	}
	m.mu.Lock()
	if m.denied[resource] {
		m.mu.Unlock()
		return Lease{}, ErrMediaBusy
	}
	generation, revoked := m.generation, m.revoked[resource]
	if old := m.slots[resource]; old != nil {
		if old.lease.Owner == owner && old.lease.SessionID == session {
			defer m.mu.Unlock()
			if old.stopping || !time.Now().Before(old.lease.Deadline) || ctx.Err() != nil {
				return Lease{}, ErrMediaBusy
			}
			return old.lease, nil
		}
		if ctx.Err() != nil || !deadline.After(time.Now()) {
			m.mu.Unlock()
			return Lease{}, ErrMediaBusy
		}
		m.stopLocked(old)
		m.mu.Unlock()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, min(2*time.Second, time.Until(deadline)))
		defer cancel()
		select {
		case <-ctx.Done():
			return Lease{}, ErrMediaBusy
		case <-old.done:
		}
		m.mu.Lock()
	}
	defer m.mu.Unlock()
	if generation != m.generation || revoked != m.revoked[resource] || ctx.Err() != nil || !deadline.After(time.Now()) {
		return Lease{}, ErrMediaBusy
	}
	if current := m.slots[resource]; current != nil {
		if !current.stopping && current.lease.Owner == owner && current.lease.SessionID == session && time.Now().Before(current.lease.Deadline) {
			return current.lease, nil
		}
		return Lease{}, ErrMediaBusy
	}
	if m.slots == nil {
		m.slots = make(map[string]*mediaSlot)
	}
	// Keep epochs representable by JavaScript and distinct across engine restarts.
	m.next = max(m.next+1, uint64(time.Now().UnixMicro()))
	l := Lease{owner, session, m.next, [1]string{resource}, deadline}
	s := &mediaSlot{lease: l, done: make(chan struct{}), stop: stop}
	m.slots[resource] = s
	s.timer = time.AfterFunc(time.Until(deadline), func() { m.Stop(l) })
	return l, nil
}
func (m *MediaLeases) stopLocked(s *mediaSlot) {
	if !s.stopping {
		s.stopping = true
		if s.stop != nil {
			go s.stop(s.lease)
		}
	}
}
func (m *MediaLeases) Stop(l Lease) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.slots[l.Resources[0]]; s != nil && s.lease == l {
		m.stopLocked(s)
	}
}

// A permission change invalidates even a handoff already waiting for a
// receipt. A subsequent grant permits a new request, never the old waiter.
func (m *MediaLeases) SetDenied(resource string, denied bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !denied {
		delete(m.denied, resource)
		return
	}
	if m.denied == nil {
		m.denied = make(map[string]bool)
		m.revoked = make(map[string]uint64)
	}
	m.denied[resource] = true
	m.revoked[resource]++
	if s := m.slots[resource]; s != nil {
		m.stopLocked(s)
	}
}

func (m *MediaLeases) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
	if m.cancelStarts != nil {
		m.cancelStarts()
		m.starts, m.cancelStarts = nil, nil
	}
	for _, s := range m.slots {
		m.stopLocked(s)
	}
}
func (m *MediaLeases) Current(resource string) (Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.slots[resource]; s != nil {
		return s.lease, !s.stopping && time.Now().Before(s.lease.Deadline)
	}
	return Lease{}, false
}
func (m *MediaLeases) Released(l Lease) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := l.Resources[0]
	s := m.slots[r]
	if s == nil || s.lease != l {
		return false
	}
	s.timer.Stop()
	delete(m.slots, r)
	close(s.done)
	return true
}
