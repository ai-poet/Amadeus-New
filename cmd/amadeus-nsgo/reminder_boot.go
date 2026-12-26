//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

// reminderBootOptions carries the inputs of prepareReminders (the reminder
// half of main's boot sequence). loadConfig is the real config reader by
// default (loadInitialSystemCapabilities); tests may inject their own.
type reminderBootOptions struct {
	provider   config.LocalConfigProvider
	host       system.Host
	after      func(d time.Duration, fn func()) (stop func())
	now        func() time.Time
	onChange   func(list []system.Reminder)
	onFailed   func(id string)
	logf       func(format string, args ...any)
	loadConfig func(ctx context.Context, provider config.LocalConfigProvider) (config.SystemCapabilities, bool, string)
}

// reminderBoot is the result of prepareReminders: the reminder service, the
// capabilities holder shared with the shell host, and the starter the app
// lifecycle may Start (nil when the config is invalid).
type reminderBoot struct {
	service       *system.ReminderService
	capsHolder    *atomic.Pointer[capabilitiesState]
	starter       reminderStarter
	configInvalid bool
	configProblem string
}

// prepareReminders is main's reminder initialization step. It is production
// code called by main (and exercised directly by the tests, so a regression of
// the invalid-config decision cannot hide behind a test-local copy of it):
//
//  1. read the capabilities: the user's config, or — when it exists but cannot
//     be parsed/validated — the fail-safe snapshot (every switch off) plus
//     configInvalid;
//  2. publish that snapshot as ONE immutable capabilitiesState (revision +
//     capabilities, single atomic Store);
//  3. invalid config: the reminder file (its path comes from the snapshot) is
//     neither read nor written — no Load, no Start (starter is nil); the
//     service exists only so the exit path can Close it;
//  4. valid config: Load the reminder file; the service is returned as the
//     app-lifecycle starter (makeApp runs Start once the NSGo scope exists).
//
// The reminder service reads the master switch / sound flag straight from the
// published capabilities snapshot, so a capability PUT takes effect without a
// restart.
func prepareReminders(ctx context.Context, opts reminderBootOptions) reminderBoot {
	loadConfig := opts.loadConfig
	if loadConfig == nil {
		loadConfig = loadInitialSystemCapabilities
	}
	sc, invalid, problem := loadConfig(ctx, opts.provider)
	holder := &atomic.Pointer[capabilitiesState]{}
	holder.Store(newCapabilitiesState(sc, 0))

	var svc *system.ReminderService
	svc = system.NewReminderService(system.ReminderOptions{
		Host: opts.host,
		Path: sc.Reminders.PersistTo,
		Enabled: func() bool {
			if st := holder.Load(); st != nil {
				return st.caps.Reminders.Enabled
			}
			return true
		},
		Sound: func() bool {
			if st := holder.Load(); st != nil {
				return st.caps.Reminders.Sound
			}
			return true
		},
		MissedPolicy: sc.Reminders.MissedPolicy,
		Now:          opts.now,
		After:        opts.after,
		OnChange: func() {
			if opts.onChange != nil {
				opts.onChange(svc.List())
			}
		},
		OnDeliveryFailed: opts.onFailed,
		OnLog:            opts.logf,
	})
	boot := reminderBoot{service: svc, capsHolder: holder, configInvalid: invalid, configProblem: problem}
	if invalid {
		// The local config is invalid: never touch the reminder file (no Load,
		// no Start, no missed catch-up persist). Reminder writes are refused by
		// the system host until the config is fixed and the app restarted.
		return boot
	}
	if err := svc.Load(); err != nil {
		// Load keeps the previous (empty) list and reports the parse/read
		// error; the reminder service stays read-only for the corrupt file
		// until it is fixed.
		if opts.logf != nil {
			opts.logf("amadeus-nsgo: load reminders warning: %v", err)
		}
	}
	boot.starter = svc
	return boot
}
