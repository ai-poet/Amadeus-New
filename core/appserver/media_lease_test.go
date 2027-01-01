package appserver

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestMediaSwitch100(t *testing.T) {
	var m MediaLeases
	for i := range 100 {
		acquire := func(resource, owner string) Lease {
			l, err := m.Acquire(t.Context(), resource, owner, fmt.Sprint(i), time.Now().Add(time.Minute), nil)
			if err != nil {
				t.Fatal(i, resource, owner, err)
			}
			return l
		}
		release := func(l Lease) {
			m.Stop(l)
			if !m.Released(l) {
				t.Fatal(i, "missing lease")
			}
		}
		release(acquire("mic", "record"))
		call := acquire("mic", "call")
		if call != acquire("mic", "call") {
			t.Fatal("duplicate capture")
		}
		camera := acquire("camera", "video")
		release(acquire("screen", "call"))
		if cur, ok := m.Current("mic"); !ok || cur != call {
			t.Fatal("look changed call audio")
		}
		release(camera)
		release(call)
		release(acquire("screen", "look"))
		incoming := acquire("mic", "incoming")
		if m.Released(call) {
			t.Fatal("late stop accepted")
		}
		release(incoming)
		if len(m.slots) != 0 {
			t.Fatal("leak")
		}
	}
}

func TestMediaConcurrentTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var m MediaLeases
		var stops int
		first, _ := m.Acquire(t.Context(), "mic", "record", "1", time.Now().Add(time.Hour), func(l Lease) { stops++ })
		var wg sync.WaitGroup
		grants := make(chan Lease, 12)
		for i := range 12 {
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if l, err := m.Acquire(ctx, "mic", "call", fmt.Sprint(i), time.Now().Add(time.Minute), nil); err == nil {
					grants <- l
				}
			})
		}
		synctest.Wait()
		if stops != 1 || len(grants) != 0 {
			t.Fatal("grant before release", stops)
		}
		if l, ok := m.Current("mic"); ok || l != first {
			t.Fatal("not stopping")
		}
		m.Released(first)
		wg.Wait()
		if len(grants) != 1 {
			t.Fatal("concurrent owners", len(grants))
		}
		m.Released(<-grants)
	})
}

func TestMediaTimeoutRevocationAndLateGrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var m MediaLeases
		stopped := make(chan Lease, 3)
		for _, why := range []string{"disconnect", "revoked", "expired"} {
			l, _ := m.Acquire(t.Context(), "camera", "video", why, time.Now().Add(time.Second), func(l Lease) { stopped <- l })
			if why == "expired" {
				time.Sleep(2 * time.Second)
			} else {
				m.StopAll()
			}
			if <-stopped != l {
				t.Fatal(why)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			if _, err := m.Acquire(ctx, "camera", "photo", "new", time.Now().Add(time.Minute), nil); err != ErrMediaBusy {
				t.Fatal("missing receipt")
			}
			if held, live := m.Current("camera"); live || held != l {
				t.Fatal("fake release")
			}
			m.Released(l)
			cancel()
			if _, err := m.Acquire(ctx, "camera", "photo", "late", time.Now().Add(time.Minute), nil); err == nil {
				t.Fatal("granted after cancel")
			}
		}
	})
}

func TestMediaWaitingGrantSealedByStopAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var m MediaLeases
		for _, revoke := range []bool{true, false} {
			old, _ := m.Acquire(t.Context(), "mic", "record", "old", time.Now().Add(time.Hour), nil)
			result := make(chan error, 1)
			go func() {
				_, err := m.Acquire(context.Background(), "mic", "call", "new", time.Now().Add(time.Hour), nil)
				result <- err
			}()
			synctest.Wait()
			if revoke {
				m.StopAll()
				m.Released(old)
			} else {
				time.Sleep(3 * time.Second)
			}
			if err := <-result; err != ErrMediaBusy {
				t.Fatal("stale waiter", err)
			}
			if !revoke && !m.Released(old) {
				t.Fatal("lost stopping slot")
			}
		}
	})
}

func TestMediaWaitingGrantPermissionChangeAndDuplicate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var m MediaLeases
		for _, revoke := range []bool{false, true} {
			old, _ := m.Acquire(t.Context(), "mic", "web", "old", time.Now().Add(time.Hour), nil)
			grants := make(chan Lease, 2)
			for range 2 {
				go func() {
					l, _ := m.Acquire(t.Context(), "mic", "native", "same", time.Now().Add(time.Hour), nil)
					grants <- l
				}()
			}
			synctest.Wait()
			if revoke {
				m.SetDenied("mic", true)
				m.SetDenied("mic", false)
			}
			m.Released(old)
			a, b := <-grants, <-grants
			if a != b || (a.Epoch == 0) != revoke {
				t.Fatal("duplicate or stale handoff", a, b)
			}
			if !revoke {
				m.Released(a)
			}
		}
	})
}
