package companion

import (
	"context"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Store, Event) {
	t.Helper()
	s, err := New(t.TempDir(), strings.Repeat("a", 64), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s, Event{"e1", "focus1", "focus", "focus", time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC).UnixMilli(), "UTC", 900, 0}
}
func TestSettlement(t *testing.T) {
	s, e := fixture(t)
	c := t.Context()
	other, _ := New(s.root, s.profile, make([]byte, 32))
	for range 10 {
		x, err := other.Settle(c, e)
		if err != nil || x.Days.Counters["focus"] != 900 || x.State.Revision != 1 {
			t.Fatal(x, err)
		}
	}
	e.Zone = "America/New_York"
	if _, err := s.Settle(c, e); err != ErrMismatch {
		t.Fatal(err)
	}
	e.EventID = "e2"
	if _, err := s.Settle(c, e); err != ErrConflict {
		t.Fatal(err)
	}
	e.ExpectedRevision = 1
	x, err := s.Settle(c, e)
	if err != nil || len(x.State.Activities) != 1 {
		t.Fatal(err)
	}
	if _, err = s.Delete(c, 2, e.ActivityID); err != nil {
		t.Fatal(err)
	}
	e.EventID = "again"
	e.ExpectedRevision = 3
	x, err = s.Settle(c, e)
	if err != nil || x.Days.LastActivityRef != "" || len(x.Days.Counters) != 0 {
		t.Fatal(err)
	}
	if _, err = s.Pause(c, 4); err != nil {
		t.Fatal(err)
	}
	e.ExpectedRevision = 5
	e.EventID = "new"
	if _, err = s.Settle(c, e); err != ErrPaused {
		t.Fatal(err)
	}
	if _, err = s.Resume(c, 5); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Close(c, 6); err != nil {
		t.Fatal(err)
	}
	e.ExpectedRevision = 7
	if _, err = s.Settle(c, e); err != ErrPaused {
		t.Fatal(err)
	}
}
func TestSources(t *testing.T) {
	s, e := fixture(t)
	c := t.Context()
	for i, k := range []string{"focus", "music", "video", "answered", "missed", "pet", "outfit", "egg", "draft"} {
		e.Source = []string{"focus", "music", "video", "call", "call", "stage", "stage", "stage", "stage"}[i]
		e.EventID = k
		e.ActivityID = k
		e.Kind = k
		e.Result = 1
		e.ExpectedRevision = uint64(i)
		x, err := s.Settle(c, e)
		if k == "draft" {
			if err != ErrInvalid {
				t.Fatal(err)
			}
			break
		}
		if err != nil || x.Days.Counters[k] != 1 {
			t.Fatal(x, err)
		}
	}
	x, err := s.Control(c, 8, "revokeVideo", "")
	if err != nil || x.Days.Counters["video"] != 0 || len(x.State.Activities) != 7 {
		t.Fatal(err)
	}
}
func TestInterrupt200(t *testing.T) {
	s, e := fixture(t)
	c := t.Context()
	if _, err := s.Settle(c, e); err != nil {
		t.Fatal(err)
	}
	other, _ := New(s.root, strings.Repeat("b", 64), make([]byte, 32))
	wrong, _ := New(s.root, s.profile, []byte(strings.Repeat("x", 32)))
	e.EventID = "two"
	e.ActivityID = "two"
	e.ExpectedRevision = 1
	for i := range 200 {
		ctx, cancel := context.WithCancel(c)
		s.fault = func(r *os.Root, name string) error {
			switch i % 5 {
			case 0:
				if name == "state.prev.bin" {
					return syscall.ENOSPC
				}
			case 1:
				if name == "days.prev.bin" {
					return syscall.EIO
				}
			case 2:
				if name == "days.prev.bin" {
					return r.WriteFile("state.prev.bin", []byte{1}, 0600)
				}
			case 3:
				if name == "days.prev.bin" {
					b, _ := r.ReadFile("state.prev.bin")
					b[len(b)-1] ^= 1
					return r.WriteFile("state.prev.bin", b, 0600)
				}
			case 4:
				if name == "HEAD" {
					cancel()
				}
			}
			return nil
		}
		if _, err := s.Settle(ctx, e); err == nil {
			t.Fatal(i)
		}
		cancel()
		reopened, _ := New(s.root, s.profile, make([]byte, 32))
		x, err := reopened.Read(c)
		if err != nil || x.State.Revision != 1 || x.Days.Counters["focus"] != 900 {
			t.Fatal(i, err)
		}
		if x, err := other.Read(c); err != nil || x.State.Revision != 0 {
			t.Fatal(i, err)
		}
		if _, err := wrong.Settle(c, e); err != ErrLocked {
			t.Fatal(i, err)
		}
	}
}
func TestFirstWriteFailure(t *testing.T) {
	s, e := fixture(t)
	s.fault = func(_ *os.Root, name string) error {
		if name == "days.bin" {
			return syscall.ENOSPC
		}
		return nil
	}
	if _, err := s.Settle(t.Context(), e); err == nil {
		t.Fatal("expected failure")
	}
	s.fault = nil
	if x, err := s.Read(t.Context()); err != nil || x.State.Revision != 0 {
		t.Fatal(x, err)
	}
	if _, err := s.Settle(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

func TestTimezoneAndWeekBoundary(t *testing.T) {
	s, e := fixture(t)
	if _, err := s.Settle(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	e.EventID = "retry"
	e.At += int64((8 * 24 * time.Hour) / time.Millisecond)
	e.Zone = "America/New_York"
	e.ExpectedRevision = 1
	x, err := s.Settle(t.Context(), e)
	if err != nil || x.Days.LocalDay != "2027-01-04" || x.Days.Counters["focus"] != 900 {
		t.Fatal(x, err)
	}
	e.EventID = "next"
	e.ActivityID = "another"
	e.ExpectedRevision = 2
	x, err = s.Settle(t.Context(), e)
	if err != nil || x.Days.LocalDay != "2027-01-11" || x.Days.Counters["focus"] != 900 || len(x.State.Activities) != 2 {
		t.Fatal(x, err)
	}
}
