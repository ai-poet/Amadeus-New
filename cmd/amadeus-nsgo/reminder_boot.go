package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

type reminderBootOptions struct {
	provider           config.LocalConfigProvider
	host               system.Host
	defaultPersistPath string
	agentName          func() string
	after              func(d time.Duration, fn func()) (stop func())
	now                func() time.Time
	onChange           func(list []system.Reminder)
	onFailed           func(id string)
	logf               func(format string, args ...any)
	loadConfig         func(ctx context.Context, provider config.LocalConfigProvider) (config.SystemCapabilities, bool, string)
}

type reminderBoot struct {
	service       *system.ReminderService
	capsHolder    *atomic.Pointer[capabilitiesState]
	starter       reminderStarter
	configInvalid bool
	configProblem string
}

func prepareReminders(ctx context.Context, opts reminderBootOptions) reminderBoot {
	loadConfig := opts.loadConfig
	if loadConfig == nil {
		loadConfig = loadInitialSystemCapabilities
	}
	sc, invalid, problem := loadConfig(ctx, opts.provider)

	// On mobile platforms where os.UserHomeDir() is unusable, redirect the
	// default "~/.amadeus/reminders.json" path into the app's writable DataDir.
	persistPath := sc.Reminders.PersistTo
	if opts.defaultPersistPath != "" && (strings.TrimSpace(persistPath) == "" || strings.HasPrefix(strings.TrimSpace(persistPath), "~/")) {
		persistPath = opts.defaultPersistPath
		sc.Reminders.PersistTo = persistPath
	}

	holder := &atomic.Pointer[capabilitiesState]{}
	holder.Store(newCapabilitiesState(sc, 0))

	var svc *system.ReminderService
	svc = system.NewReminderService(system.ReminderOptions{
		Host: opts.host,
		Path: persistPath,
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
		NotifyVoice: func() bool {
			if st := holder.Load(); st != nil {
				return st.caps.Fun.NotifyVoice.Enabled
			}
			return true
		},
		AgentName:    opts.agentName,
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
		return boot
	}
	if err := svc.Load(); err != nil {
		if opts.logf != nil {
			opts.logf("amadeus-nsgo: load reminders warning: %v", err)
		}
	}
	boot.starter = svc
	return boot
}

func loadInitialSystemCapabilities(ctx context.Context, provider config.LocalConfigProvider) (sc config.SystemCapabilities, invalid bool, problem string) {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cfg, err := provider.GetUserConfigWithContext(readCtx, config.UserConfigRequest{DeviceID: "amadeus-nsgo", AgentID: "local"})
	if err != nil {
		path, perr := provider.ResolvedPath()
		if perr == nil {
			if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
				// No config.json (fresh mobile install / cloud-only providers.json mode):
				// restore persisted capabilities from capabilities.json sidecar if present.
				sidecar, found, sErr := provider.LoadSystemCapabilitiesSidecar()
				if sErr != nil {
					if strings.Contains(sErr.Error(), "invalid capabilities sidecar JSON") {
						backupPath, bErr := provider.BackupCorruptCapabilitiesSidecar()
						if bErr != nil {
							log.Printf("amadeus-nsgo: corrupt capabilities sidecar (%v), backup failed: %v", sErr, bErr)
							return failSafeSystemCapabilities(), true, fmt.Sprintf("%v (backup failed: %v)", sErr, bErr)
						}
						log.Printf("amadeus-nsgo: corrupt capabilities sidecar (%v), backed up to %s and reset to fail-safe defaults", sErr, backupPath)
						return failSafeSystemCapabilities(), false, ""
					}
					log.Printf("amadeus-nsgo: failed to read capabilities sidecar: %v", sErr)
					return failSafeSystemCapabilities(), true, sErr.Error()
				}
				if found {
					return sidecar.Normalized(), false, ""
				}
				return config.DefaultSystemCapabilities(), false, ""
			}
		} else {
			// Cannot resolve home dir (e.g. mobile without explicit config): treat as first-run defaults.
			return config.DefaultSystemCapabilities(), false, ""
		}
		return failSafeSystemCapabilities(), true, err.Error()
	}
	// config.json is present and valid: remove any stale capabilities.json sidecar
	// so deleting config.json later can never silently resurrect obsolete sidecar settings.
	if rmErr := provider.RemoveSystemCapabilitiesSidecar(); rmErr != nil {
		log.Printf("amadeus-nsgo: remove obsolete capabilities sidecar warning: %v", rmErr)
	}
	return cfg.SystemCapabilities.Normalized(), false, ""
}

func failSafeSystemCapabilities() config.SystemCapabilities {
	sc := config.DefaultSystemCapabilities()
	sc.ScreenCapture.Enabled = false
	sc.InputControl.Enabled = false
	sc.Reminders.Enabled = false
	sc.MCP.Enabled = false
	sc.Fun.PetBubbles.Enabled = false
	sc.Fun.NotifyVoice.Enabled = false
	return sc
}

func resolvePlatformPaths(explicitConfig, dataRoot string) (configPath, defaultRemindersPath string) {
	if strings.TrimSpace(explicitConfig) != "" {
		return strings.TrimSpace(explicitConfig), ""
	}
	if strings.TrimSpace(dataRoot) != "" {
		return filepath.Join(dataRoot, "config.json"), filepath.Join(dataRoot, "reminders.json")
	}
	return "", ""
}
