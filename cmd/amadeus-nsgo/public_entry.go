package main

import (
	"context"
	"errors"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

var _ host.PublicBackend = (*ScopeHost)(nil)

func (h *ScopeHost) OpenPublic(ctx context.Context, id string) (bool, error) {
	if ctx.Err() != nil || (id != "maps" && id != "dialer") || !h.HasAndroidHost() {
		return false, nil
	}
	var out struct{ Opened bool }
	err := h.callAndroidContext(ctx, "public.open/v1", map[string]string{"entryId": id}, &out)
	return out.Opened, err
}
func (h *ScopeHost) PublicBusy(ctx context.Context) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// Use only the application's existing focus and media state. DeviceStatus
	// can also probe foreground application data and is deliberately not used.
	return h.contactBusy(), nil
}

func (h *ScopeHost) Online(ctx context.Context) bool {
	ok, err := postAndWaitContext(ctx, h, h.timeout, "offline", func(ops *scopeOps, done func(bool)) { done(ops.online != nil && ops.online()) })
	return err == nil && ok
}

func (h *ScopeHost) CreateLocal(ctx context.Context, key, at, body string, granted bool) (bool, error) {
	sys := h.publicSystem
	if sys == nil || sys.reminders == nil || ctx.Err() != nil {
		return false, errors.New("unavailable")
	}
	owner := h.quoteSubject()
	r, err := sys.reminders.CreateLocal(system.CreateInput{At: at, Body: body, ClientRequestID: key}, granted)
	if err == nil {
		h.ownReminder(r.ID, owner)
	}
	return r.Enabled, err
}

// A transfer is paired to the receiving secure profile, never a package field,
// localStorage account name, or a reusable system permission.
func (h *ScopeHost) TransferProfile(ctx context.Context, subject, action string) (bool, error) {
	s := h.profiles.current.Load()
	if s == nil || s.ctx.Err() != nil || ctx.Err() != nil || !opaqueProfile.MatchString(subject) {
		return false, nil
	}
	switch action {
	case "import":
		return s.transferID == subject, nil
	case "export":
		hub := h.quoteHub()
		if hub == nil || h.contacts == nil {
			return false, nil
		}
		binding := hub.quoteBinding()
		if binding.Subject == "" || binding.Profile == "" {
			return false, nil
		}
		_, err := h.Contact(host.ContactCommand{Subject: binding.Subject, Op: "policy", Prefs: &host.ContactPrefs{Mode: "quiet"}})
		if err != nil {
			return false, err
		}
		if h.HasAndroidHost() {
			if _, err = h.VideoWatchLease(0); err != nil {
				return false, err
			}
		}
		return h.profiles.current.Load() == s && ctx.Err() == nil && s.ctx.Err() == nil, nil
	}
	return false, nil
}
