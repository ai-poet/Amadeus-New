//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

const windowFrameStorageKey = "desktop.window.frame.v1"

type persistedWindowFrame struct {
	X      float32 `json:"x"`
	Y      float32 `json:"y"`
	Width  float32 `json:"width"`
	Height float32 `json:"height"`
}

// desktopRuntime holds the desktop-only local host services (ReminderService,
// built-in MCP server/client, fail-safe local config, ScopeHost, and tray).
type desktopRuntime struct {
	scopeHost   *ScopeHost
	sysHost     *shellSystemHost
	reminderSvc *system.ReminderService
	reminders   reminderStarter
	mcpClient   *mcp.Client
}

// prepareDesktopRuntime boots the desktop-only host services preserving all
// P3-P0 fail-safe config, atomic capabilities snapshot, and pinned MCP invariants.
func prepareDesktopRuntime(ctx context.Context, configPath string) *desktopRuntime {
	provider := config.LocalConfigProvider{Path: configPath}

	var sysHost *shellSystemHost
	scopeHost := newScopeHost(func() host.CapabilitiesSnapshot {
		if sysHost != nil {
			return sysHost.Capabilities()
		}
		return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: host.CurrentPlatform()}
	})

	var onRemChange func([]system.Reminder)
	var onRemFailed func(string)

	boot := prepareReminders(ctx, reminderBootOptions{
		provider: provider,
		host:     host.NewReminderHost(scopeHost),
		onChange: func(list []system.Reminder) {
			log.Printf("amadeus-nsgo: reminders updated (total=%d)", len(list))
			if onRemChange != nil {
				onRemChange(list)
			}
		},
		onFailed: func(id string) {
			log.Printf("amadeus-nsgo: reminder %s notification failed", id)
			if onRemFailed != nil {
				onRemFailed(id)
			}
		},
		logf: log.Printf,
	})
	reminderSvc := boot.service
	capsHolder := boot.capsHolder
	sc := boot.capsHolder.Load().caps
	if boot.configInvalid {
		log.Printf("amadeus-nsgo: local config is invalid; reminder storage is left untouched until it is fixed (fix the file and restart the app)")
	}

	mcpReg := mcp.NewRegistry()
	captureCaps := func() any {
		if st := capsHolder.Load(); st != nil {
			return st
		}
		return newCapabilitiesState(config.DefaultSystemCapabilities(), 0)
	}
	pinnedCaps := func(ctx context.Context) config.SystemCapabilities {
		gen, ok := mcp.Pinned(ctx)
		if ok {
			if st, isState := gen.(*capabilitiesState); isState && st != nil {
				return st.caps
			}
		}
		if st, isState := captureCaps().(*capabilitiesState); isState && st != nil {
			return st.caps
		}
		return config.DefaultSystemCapabilities()
	}
	mcp.RegisterReminderTools(mcpReg, reminderMCPAdapter{svc: reminderSvc}, mcp.PinningGate(func(gen any, pinned bool) bool {
		if pinned {
			if st, isState := gen.(*capabilitiesState); isState && st != nil {
				return st.caps.Reminders.Enabled
			}
		}
		if st := capsHolder.Load(); st != nil {
			return st.caps.Reminders.Enabled
		}
		return true
	}))
	mcpSrv := mcp.NewServer(mcp.ServerOptions{
		Registry:        mcpReg,
		ServerName:      sc.MCP.ServerName,
		ServerVersion:   sc.MCP.ServerVersion,
		ProtocolVersion: sc.MCP.ProtocolVersion,
		Capture:         captureCaps,
		EnabledCtx: func(ctx context.Context) bool {
			return pinnedCaps(ctx).MCP.Enabled
		},
		OnLog: log.Printf,
	})
	mcpClient := mcp.NewClientWithOptions(mcp.ClientOptions{
		Server: mcpSrv,
		OnLog:  log.Printf,
	})

	mcpInitOK := false
	mcpLastErr := ""
	initCtx, initCancel := context.WithTimeout(ctx, 3*time.Second)
	if err := mcpClient.Initialize(initCtx); err != nil {
		mcpLastErr = err.Error()
		log.Printf("amadeus-nsgo: local MCP initialize warning: %v", err)
	} else {
		mcpInitOK = true
		if tools, err := mcpClient.ListTools(initCtx); err != nil {
			mcpLastErr = err.Error()
			log.Printf("amadeus-nsgo: local MCP tools/list warning: %v", err)
		} else {
			log.Printf("amadeus-nsgo: built-in MCP ready (%d tools)", len(tools))
		}
	}
	initCancel()

	sysHost = &shellSystemHost{
		provider:      provider,
		capsHolder:    capsHolder,
		reminders:     reminderSvc,
		mcpRegistry:   mcpReg,
		mcpServer:     mcpSrv,
		mcpClient:     mcpClient,
		scopeHost:     scopeHost,
		platform:      host.CurrentPlatform(),
		configInvalid: boot.configInvalid,
		configProblem: boot.configProblem,
	}
	sysHost.setMCPState(mcpInitOK, mcpLastErr)
	onRemChange = sysHost.emitRemindersChanged
	onRemFailed = sysHost.emitDeliveryFailed

	return &desktopRuntime{
		scopeHost:   scopeHost,
		sysHost:     sysHost,
		reminderSvc: reminderSvc,
		reminders:   boot.starter,
		mcpClient:   mcpClient,
	}
}

func (r *desktopRuntime) Hooks() *appstate.DesktopHostHooks {
	if r == nil || r.sysHost == nil {
		return nil
	}
	sh := r.sysHost
	return &appstate.DesktopHostHooks{
		PlatformName:   host.CurrentPlatform(),
		LocalMCPClient: r.mcpClient,
		ListReminders: func() []system.Reminder {
			return sh.ListReminders()
		},
		CreateReminder: func(rem system.Reminder) (system.Reminder, error) {
			return sh.CreateReminder(system.CreateInput{
				Title:   rem.Title,
				Body:    rem.Body,
				At:      rem.At,
				Repeat:  rem.Repeat,
				Weekday: rem.Weekday,
			})
		},
		DeleteReminder: func(id string) error {
			return sh.DeleteReminder(id)
		},
		RetryReminder: func(id string) (string, error) {
			r, err := sh.RetryReminder(id)
			if err != nil {
				return "", err
			}
			if r.Repeat == "once" && r.DeliveryStatus == "" && r.Enabled {
				return "已重新安排该提醒（1 分钟后重试）", nil
			}
			return "已重新发送提醒（原计划不变）", nil
		},
		GetCapabilities: func() (config.SystemCapabilities, bool, string) {
			return sh.currentCaps(), sh.configInvalid, sh.configProblem
		},
		SetCapabilities: func(next config.SystemCapabilities) error {
			patch := map[string]any{
				"mcp":           map[string]any{"enabled": next.MCP.Enabled},
				"reminders":     map[string]any{"enabled": next.Reminders.Enabled, "sound": next.Reminders.Sound},
				"screenCapture": map[string]any{"enabled": next.ScreenCapture.Enabled},
				"inputControl":  map[string]any{"enabled": next.InputControl.Enabled},
			}
			_, err := sh.UpdateCapabilities(patch)
			return err
		},
	}
}

func (r *desktopRuntime) AttachToScope(cx *core.Scope, kv stage.KVStore, noTray bool, onNavigate func(path string)) {
	if r == nil || cx == nil {
		return
	}

	var trayOK atomic.Bool
	trayVisible := func() bool { return trayOK.Load() }

	if r.scopeHost != nil {
		r.scopeHost.Attach(opsFromScope(cx, trayVisible))
	}

	showWindow := func() {
		if w := cx.MainWindow(); w != nil {
			w.Show()
			w.Focus()
		}
	}
	navigateTo := func(path string) {
		if onNavigate != nil {
			onNavigate(path)
		}
	}

	// Restore persisted window geometry when the platform supports window placement.
	if kv != nil && desktop.CanPlaceWindows(cx) {
		if raw, ok := kv.GetString(windowFrameStorageKey); ok && raw != "" {
			var f persistedWindowFrame
			if json.Unmarshal([]byte(raw), &f) == nil && f.Width >= 320 && f.Height >= 480 {
				desktop.SetMainWindowFrame(cx, desktop.WindowFrame{
					X:      core.Points(f.X),
					Y:      core.Points(f.Y),
					Move:   true,
					Width:  core.Points(f.Width),
					Height: core.Points(f.Height),
				})
			}
		}
	}

	var tray *desktop.Tray
	if !noTray {
		tray = setupTray(cx, showWindow, navigateTo)
	}
	if tray != nil {
		cx.Effect(func() {
			trayOK.Store(tray.Visible())
		})
	} else {
		trayOK.Store(false)
	}

	cx.OnNotificationPress(func(id string) {
		if strings.HasPrefix(id, "amadeus:reminder:") {
			showWindow()
			navigateTo("/reminders")
		}
	})

	if w := cx.MainWindow(); w != nil {
		w.OnClosing(cx, func(c *core.WindowClosing) {
			if kv != nil {
				frame := desktop.Frame(cx)
				if frame.Width >= 320 && frame.Height >= 480 {
					if raw, err := json.Marshal(persistedWindowFrame{
						X:      float32(frame.X),
						Y:      float32(frame.Y),
						Width:  float32(frame.Width),
						Height: float32(frame.Height),
					}); err == nil {
						kv.SetString(windowFrameStorageKey, string(raw))
					}
				}
			}
			if !noTray && tray != nil && tray.Visible() {
				c.Cancel()
				w.Hide()
			}
		})
	}

	if r.reminders != nil {
		go r.reminders.Start()
	}
}

func (r *desktopRuntime) Close() {
	if r == nil {
		return
	}
	if r.mcpClient != nil {
		_ = r.mcpClient.Close()
	}
	if r.reminderSvc != nil {
		r.reminderSvc.Close()
	}
}

// loadInitialSystemCapabilities reads systemCapabilities from the local config.
// Missing config file uses defaults; invalid config returns fail-safe (every switch off) + configInvalid.
func loadInitialSystemCapabilities(ctx context.Context, provider config.LocalConfigProvider) (sc config.SystemCapabilities, invalid bool, problem string) {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cfg, err := provider.GetUserConfigWithContext(readCtx, config.UserConfigRequest{DeviceID: "amadeus-nsgo", AgentID: "local"})
	if err != nil {
		path, perr := provider.ResolvedPath()
		if perr == nil {
			if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
				log.Printf("amadeus-nsgo: no local config yet, using default systemCapabilities (%v)", err)
				return config.DefaultSystemCapabilities(), false, ""
			}
		}
		log.Printf("amadeus-nsgo: local config is invalid (%v); systemCapabilities are disabled until it is fixed", err)
		return failSafeSystemCapabilities(), true, err.Error()
	}
	return cfg.SystemCapabilities.Normalized(), false, ""
}

// failSafeSystemCapabilities switches every gated capability off while local config is invalid.
func failSafeSystemCapabilities() config.SystemCapabilities {
	sc := config.DefaultSystemCapabilities()
	sc.ScreenCapture.Enabled = false
	sc.InputControl.Enabled = false
	sc.Reminders.Enabled = false
	sc.MCP.Enabled = false
	return sc
}
