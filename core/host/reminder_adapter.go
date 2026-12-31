package host

import (
	"fmt"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

// reminderHostAdapter bridges host.Backend to system.Host.
type reminderHostAdapter struct {
	backend Backend
}

// NewReminderHost adapts a host.Backend to system.Host for ReminderService.
func NewReminderHost(b Backend) system.Host {
	return reminderHostAdapter{backend: b}
}

// Notify forwards the full notification (including Silent/SoundName). A
// notification the OS did not take (shown=false) is reported as an error so the
// reminder scheduler records the delivery as failed instead of fired.
func (a reminderHostAdapter) Notify(n system.Notification) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	shown, err := a.backend.Notify(NotifyRequest{
		ID:        n.ID,
		Title:     n.Title,
		Body:      n.Body,
		Silent:    n.Silent,
		SoundName: n.SoundName,
	})
	if err != nil {
		return err
	}
	if !shown {
		return fmt.Errorf("notification was not shown (system refused or notification service unavailable)")
	}
	return nil
}

func (a reminderHostAdapter) NotificationPermission() (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.NotificationPermission()
}

func (a reminderHostAdapter) RequestNotificationPermission() (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.RequestNotificationPermission()
}

func (a reminderHostAdapter) PermissionStatus(name string) (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.PermissionStatus(name)
}

func (a reminderHostAdapter) RequestPermission(name string) (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.RequestPermission(name)
}

func (a reminderHostAdapter) OpenPermissionSettings(name string) (bool, error) {
	if a.backend == nil {
		return false, fmt.Errorf("host backend unavailable")
	}
	return a.backend.OpenPermissionSettings(name)
}

func (a reminderHostAdapter) OpenURL(u string) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	_, err := a.backend.OpenURL(u)
	return err
}

func (a reminderHostAdapter) ClipboardRead() (string, error) {
	if a.backend == nil {
		return "", fmt.Errorf("host backend unavailable")
	}
	return a.backend.ClipboardRead()
}

func (a reminderHostAdapter) ClipboardWrite(text string) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	return a.backend.ClipboardWrite(text)
}
