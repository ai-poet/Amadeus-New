package system

import (
	"path/filepath"
	"testing"
	"time"
)

func TestContactSkippedOccurrenceCannotCatchUp(t *testing.T) {
	clock := newFakeClock(time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC))
	var attempts []string
	opts := ReminderOptions{Path: filepath.Join(t.TempDir(), "r.json"), Now: clock.Now, After: clock.After, Host: hostFuncNotify(func(n Notification) error { attempts = append(attempts, n.Occurrence); return ErrDeliverySkipped })}
	svc := NewReminderService(opts)
	svc.Start()
	r, err := svc.Create(CreateInput{Body: "scheduled", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	x, _ := svc.Get(r.ID)
	if x.Enabled || x.DeliveryStatus != "skipped" || x.LastFiredAt != "" || len(attempts) != 1 || attempts[0] != r.At {
		t.Fatalf("%+v %v", x, attempts)
	}
	svc.Close()
	svc = NewReminderService(opts)
	defer svc.Close()
	if err = svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start()
	clock.Advance(time.Hour)
	if len(attempts) != 1 {
		t.Fatal("replayed")
	}
}
