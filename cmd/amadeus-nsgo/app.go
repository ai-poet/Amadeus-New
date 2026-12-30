package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

type appOptions struct {
	// Self-boot mode (default in production across desktop & mobile):
	// makeApp starts appserver + reminders + MCP using cx.DataDir() on mobile.
	ConfigPath  string
	WebDir      string
	ListenAddr  string
	BackendMode string
	// CloudManagerURL / CloudWSURL override the built-in cloud endpoints
	// (D-01: -cloud-url / -cloud-ws flags or AMADEUS_CLOUD_MANAGER_URL /
	// AMADEUS_CLOUD_WS_URL). Empty keeps the cyberspirit.io defaults.
	CloudManagerURL string
	CloudWSURL      string
	NoTray          bool

	// Pre-wired mode (used by unit/nsgotest tests that start their own server/host):
	URL       string
	InitJS    string
	ScopeHost *ScopeHost
	SysHost   *shellSystemHost
	Reminders reminderStarter
	WebFS     fs.FS
}

type reminderStarter interface {
	Start()
}

type bootedRuntime struct {
	srv                *appserver.Server
	url                string
	initJS             string
	scopeHost          *ScopeHost
	sysHost            *shellSystemHost
	reminderSvc        *system.ReminderService
	reminderBubbleHost *reminderBubbleHost
	reminders          reminderStarter
	mcpClient          *mcp.Client
	providers          *config.ProviderManager
	webFS              fs.FS
	petBubbleStatePath string
	// petCallStatePath is ~/.amadeus/pet-calls.json (beside pet-bubbles.json).
	petCallStatePath string
	agentNameFn      func() string
	petBubbles       *petBubbleScheduler
	petCalls         *petCallScheduler
}

func (b *bootedRuntime) close() {
	if b == nil {
		return
	}
	if b.petBubbles != nil {
		b.petBubbles.Close()
	}
	if b.petCalls != nil {
		b.petCalls.Close()
	}
	if b.srv != nil {
		if err := b.srv.Close(); err != nil {
			log.Printf("amadeus-nsgo: server shutdown: %v", err)
		}
	}
	if b.mcpClient != nil {
		_ = b.mcpClient.Close()
	}
	if b.reminderSvc != nil {
		b.reminderSvc.Close()
	}
}

func bootEmbeddedRuntime(
	ctx context.Context,
	opts appOptions,
	dataRoot string,
	nativeBridge *platform.NativeBridge,
	keychainStore config.SecretStore,
	stageHub *StageStateHub,
	petSupported bool,
	onBackendChanged func(appserver.BackendChangedEvent),
) (*bootedRuntime, error) {
	webFS := opts.WebFS
	if webFS == nil {
		var err error
		webFS, err = resolveWebFS(opts.WebDir)
		if err != nil {
			return nil, err
		}
	}

	cfgPath, defaultRemindersPath := resolvePlatformPaths(opts.ConfigPath, dataRoot)
	provider := config.LocalConfigProvider{Path: cfgPath}

	var providersPath string
	if strings.TrimSpace(dataRoot) != "" {
		providersPath = filepath.Join(dataRoot, "providers.json")
	}
	// P2: plaintext keys no longer sit next to an arbitrary -config file or
	// in the mobile DataDir. On desktop the fallback store is always
	// ~/.amadeus/secrets.json; the old locations (config/DataDir directory)
	// are only consulted as read-only fallbacks so keys saved by older builds
	// keep working until they are re-saved.
	var legacySecretPaths []string
	if providersPath == "" {
		if resolvedCfg, rErr := provider.ResolvedPath(); rErr == nil && resolvedCfg != "" {
			providersPath = filepath.Join(filepath.Dir(resolvedCfg), "providers.json")
			legacySecretPaths = append(legacySecretPaths, filepath.Join(filepath.Dir(resolvedCfg), "secrets.json"))
		}
	}
	fallbackSecretsPath := homeAmadeusSecretsPath()
	if dataRoot != "" {
		fallbackSecretsPath = filepath.Join(dataRoot, "secrets.json")
		legacySecretPaths = append(legacySecretPaths, filepath.Join(dataRoot, "secrets.json"))
	}
	if fallbackSecretsPath == "" {
		fallbackSecretsPath = filepath.Join(filepath.Dir(providersPath), "secrets.json")
	}
	// Chain: keychain → ~/.amadeus/secrets.json → legacy locations (read-only
	// fallbacks keep keys saved by older builds working until they are
	// re-saved).
	fileChain := config.SecretStore(&config.FileSecretStore{Path: fallbackSecretsPath})
	for _, legacy := range legacySecretPaths {
		if legacy == "" || legacy == fallbackSecretsPath {
			continue
		}
		fileChain = &config.FallbackSecretStore{
			Primary:   fileChain,
			Secondary: &readOnlySecretStore{inner: &config.FileSecretStore{Path: legacy}},
		}
	}
	var secretStore config.SecretStore = fileChain
	if keychainStore != nil {
		secretStore = &config.FallbackSecretStore{
			Primary:   keychainStore,
			Secondary: fileChain,
		}
	}
	mode := strings.TrimSpace(opts.BackendMode)
	if mode == "" {
		mode = appserver.BackendModeAuto
	}
	providerMgr, err := config.NewProviderManager(config.ProviderManagerOptions{
		ProvidersPath:          providersPath,
		LegacyConfigPath:       cfgPath,
		Secrets:                secretStore,
		DefaultCloudManagerURL: opts.cloudManagerOrDefault(),
		DefaultCloudWSURL:      opts.cloudWSOrDefault(),
		InitialMode:            mode,
	})
	if err != nil {
		log.Printf("amadeus-nsgo: provider manager init warning: %v", err)
	}

	token, err := host.NewToken()
	if err != nil {
		return nil, err
	}

	// Probe OS screen capture support on this background boot goroutine so
	// Linux D-Bus/GStreamer discovery never blocks the NSGo engine goroutine.
	warmPlatformScreenCaptureSupport()

	var sysHost *shellSystemHost
	scopeHost := newScopeHost(func() host.CapabilitiesSnapshot {
		if sysHost != nil {
			return sysHost.Capabilities()
		}
		return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: host.CurrentPlatform()}
	})
	scopeHost.SetNativeBridge(nativeBridge)
	scopeHost.SetStageHub(stageHub)

	var onRemChanged func([]system.Reminder)
	var onRemFailed func(string)

	agentNameFn := func() string {
		if cfg, err := provider.GetUserConfigWithContext(context.Background(), config.UserConfigRequest{DeviceID: "amadeus-nsgo", AgentID: "local"}); err == nil {
			if name := strings.TrimSpace(cfg.RoleName); name != "" {
				return name
			}
		}
		return config.DefaultRole().Name
	}

	petBubbleStatePath := "~/.amadeus/pet-bubbles.json"
	if defaultRemindersPath != "" {
		petBubbleStatePath = filepath.Join(filepath.Dir(defaultRemindersPath), "pet-bubbles.json")
	} else if resolvedCfg, rErr := provider.ResolvedPath(); rErr == nil && resolvedCfg != "" {
		petBubbleStatePath = filepath.Join(filepath.Dir(resolvedCfg), "pet-bubbles.json")
	}
	petCallStatePath := filepath.Join(filepath.Dir(petBubbleStatePath), "pet-calls.json")

	reminderHost := host.NewReminderHost(scopeHost)
	bubbleHost := newReminderBubbleHost(reminderHost, stageHub)
	boot := prepareReminders(ctx, reminderBootOptions{
		provider:           provider,
		host:               bubbleHost,
		defaultPersistPath: defaultRemindersPath,
		agentName:          agentNameFn,
		onChange: func(list []system.Reminder) {
			log.Printf("amadeus-nsgo: reminders updated (total=%d)", len(list))
			if onRemChanged != nil {
				onRemChanged(list)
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
		log.Printf("amadeus-nsgo: local config is invalid; reminder storage is left untouched until it is fixed")
	}

	mcpReg := mcp.NewRegistry()
	captureCaps := func() any {
		if st := capsHolder.Load(); st != nil {
			return st
		}
		return newCapabilitiesState(config.DefaultSystemCapabilities(), 0)
	}
	pinnedCaps := func(c context.Context) config.SystemCapabilities {
		if gen, ok := mcp.Pinned(c); ok {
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
	mcp.RegisterScreenTools(mcpReg, screenCaptureMCPAdapter{
		scopeHost: scopeHost,
		caps: func() config.SystemCapabilities {
			if st := capsHolder.Load(); st != nil {
				return st.caps
			}
			return config.DefaultSystemCapabilities()
		},
	}, mcp.PinningGate(func(gen any, pinned bool) bool {
		if !scopeHost.ScreenCaptureSupported() {
			return false
		}
		if pinned {
			if st, isState := gen.(*capabilitiesState); isState && st != nil {
				return st.caps.ScreenCapture.Enabled
			}
		}
		if st := capsHolder.Load(); st != nil {
			return st.caps.ScreenCapture.Enabled
		}
		return false
	}))
	mcpSrv := mcp.NewServer(mcp.ServerOptions{
		Registry:        mcpReg,
		ServerName:      sc.MCP.ServerName,
		ServerVersion:   sc.MCP.ServerVersion,
		ProtocolVersion: sc.MCP.ProtocolVersion,
		Capture:         captureCaps,
		EnabledCtx: func(c context.Context) bool {
			return pinnedCaps(c).MCP.Enabled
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
	onRemChanged = sysHost.emitRemindersChanged
	onRemFailed = sysHost.emitDeliveryFailed

	pickedStore := appserver.NewPickedStore()
	scopeHost.SetPickedStore(pickedStore)

	listen := strings.TrimSpace(opts.ListenAddr)
	if listen == "" {
		listen = defaultListenAddr
	}

	srv, resolvedListen, err := startAppServer(ctx, listen, appserver.Options{
		ConfigProvider:  provider,
		ProviderManager: providerMgr,
		WebFS:           webFS,
		SystemHost:      sysHost,
		SystemToken:     token,
		PickedStore:     pickedStore,
		BackendMode:     mode,
		CloudManagerURL: opts.CloudManagerURL,
		CloudWSURL:      opts.CloudWSURL,
		SessionOptions:  session.Options{MCP: mcpClient},
		Platform:        host.CurrentPlatform(),
		OnBackendChanged: func(ev appserver.BackendChangedEvent) {
			if stageHub != nil {
				stageHub.SetBackendName(ev.ProfileName)
			}
			if onBackendChanged != nil {
				onBackendChanged(ev)
			}
		},
	})
	if err != nil {
		_ = mcpClient.Close()
		reminderSvc.Close()
		return nil, err
	}

	activeEv := srv.ActiveBackendEvent()
	activeMode := activeEv.Mode
	if stageHub != nil && activeEv.ProfileName != "" {
		stageHub.SetBackendName(activeEv.ProfileName)
	}
	log.Printf("amadeus-nsgo: serving UI at %s (platform=%s, backend=%s, profile=%s)", srv.URL, host.CurrentPlatform(), activeMode, activeEv.ProfileName)
	warnIfExposed(resolvedListen)

	// Wait for android-host ping probe (up to 1500ms; returns immediately on reply or non-embedded builds)
	// so __AMADEUS_NATIVE__.capabilities.androidHost is accurate on first load even on slower devices.
	androidHost := false
	if nativeBridge != nil {
		androidHost = nativeBridge.WaitEmbeddedHost(1500 * time.Millisecond)
		if runtime.GOOS == "android" && androidHost {
			cachedPlatformScreenCap.Store(true)
		}
	}

	bridgeJS := NativeBridgeScript(BridgeScriptOptions{
		Version:            host.FormatVersion,
		Platform:           host.CurrentPlatform(),
		Token:              token,
		OS:                 runtime.GOOS,
		AppVersion:         appVersion,
		AppBuild:           appBuild,
		DeviceID:           "amadeus-nsgo",
		BackendMode:        activeMode,
		ProfileID:          activeEv.ProfileID,
		ProfileName:        activeEv.ProfileName,
		ProviderKind:       string(activeEv.Kind),
		SupportsVoiceInput: activeEv.SupportsVoiceInput,
		SupportsTTS:        activeEv.SupportsTTS,
		TTSMode:            string(activeEv.TTSMode),
		AndroidHost:            androidHost,
		PetSupported:           petSupported,
		ScreenCaptureSupported: scopeHost.ScreenCaptureSupported(),
	})
	initJS := bridgeJS
	if activeMode == appserver.BackendModeLocal {
		initJS = srv.AutoLoginScript() + "\n" + bridgeJS
	}

	return &bootedRuntime{
		srv:                srv,
		url:                srv.URL,
		initJS:             initJS,
		scopeHost:          scopeHost,
		sysHost:            sysHost,
		reminderSvc:        reminderSvc,
		reminderBubbleHost: bubbleHost,
		reminders:          boot.starter,
		mcpClient:          mcpClient,
		providers:          providerMgr,
		webFS:              webFS,
		petBubbleStatePath: petBubbleStatePath,
		petCallStatePath:   petCallStatePath,
		agentNameFn:        agentNameFn,
	}, nil
}

type reminderBubbleHost struct {
	system.Host
	hub *StageStateHub

	mu     sync.Mutex
	recent map[string]system.Notification
	call   *petCallNotice
}

// rememberCall stores the latest "她主动来电" notice copy (used when a test
// or a replayed press needs the copy without a lookup).
func (r *reminderBubbleHost) rememberCall(n petCallNotice) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.call = &n
	r.mu.Unlock()
}

// Call returns the latest "她主动来电" notice copy, if any.
func (r *reminderBubbleHost) Call() (title, body string, ok bool) {
	if r == nil {
		return "", "", false
	}
	r.mu.Lock()
	c := r.call
	r.mu.Unlock()
	if c == nil {
		return "", "", false
	}
	return c.Title, c.Body, true
}

func newReminderBubbleHost(h system.Host, hub *StageStateHub) *reminderBubbleHost {
	return &reminderBubbleHost{
		Host:   h,
		hub:    hub,
		recent: make(map[string]system.Notification),
	}
}

func (r *reminderBubbleHost) Notify(n system.Notification) error {
	if n.ID == petCallNotificationID {
		// 2-1 她主动来电：记下这通来电的通知文案（点通知时舞台卡片要用），
		// 并顺手在桌宠头顶冒一下同样的话。
		r.mu.Lock()
		r.call = &petCallNotice{Title: n.Title, Body: n.Body}
		r.mu.Unlock()
		if r.hub != nil {
			r.hub.SetReminderBubble(n.Title, n.Body)
		}
	}
	if strings.HasPrefix(n.ID, "amadeus:reminder:") {
		remID := strings.TrimSpace(strings.TrimPrefix(n.ID, "amadeus:reminder:"))
		if remID != "" {
			r.mu.Lock()
			if len(r.recent) >= 64 {
				clear(r.recent)
			}
			r.recent[remID] = n
			r.mu.Unlock()
		}
	}
	if r.hub != nil {
		r.hub.SetReminderBubble(n.Title, n.Body)
	}
	return r.Host.Notify(n)
}

func (r *reminderBubbleHost) Lookup(remID string) (title, body string, ok bool) {
	if r == nil || remID == "" {
		return "", "", false
	}
	r.mu.Lock()
	n, found := r.recent[remID]
	r.mu.Unlock()
	if !found {
		return "", "", false
	}
	return n.Title, n.Body, true
}

type notificationPressAction struct {
	Handled       bool
	Path          string
	ReminderID    string
	ReminderTitle string
	ReminderBody  string
	// CallMe is true when the pressed notification is her proactive incoming
	// call (amadeus:callme): the stage shows a call card instead of a reminder.
	CallMe bool
	// VideoWatch is true when the pressed notification is an L0 short-video
	// duration alert (amadeus:videowatch:*).
	VideoWatch bool
}

// resolveNotificationPress maps a clicked OS notification ID to its target
// in-app route and reminder copy. Known reminders open the stage ("/") and
// surface the reminder message via stage_hub; unknown/deleted reminders fall
// back to "/reminders". Her proactive call (amadeus:callme) opens the stage
// ("/") with a call card. L0 short-video alerts (amadeus:videowatch:*) open
// the stage ("/chat") with the latest alert copy.
func resolveNotificationPress(id string, lookup func(remID string) (title, body string, ok bool)) notificationPressAction {
	if id == petCallNotificationID {
		return notificationPressAction{Handled: true, Path: "/", CallMe: true}
	}
	if strings.HasPrefix(id, "amadeus:videowatch:") {
		return notificationPressAction{Handled: true, Path: "/chat", VideoWatch: true}
	}
	if !strings.HasPrefix(id, "amadeus:reminder:") {
		return notificationPressAction{}
	}
	remID := strings.TrimSpace(strings.TrimPrefix(id, "amadeus:reminder:"))
	if remID == "" {
		return notificationPressAction{Handled: true, Path: "/reminders"}
	}
	if lookup != nil {
		if title, body, ok := lookup(remID); ok && (strings.TrimSpace(title) != "" || strings.TrimSpace(body) != "") {
			return notificationPressAction{
				Handled:       true,
				Path:          "/",
				ReminderID:    remID,
				ReminderTitle: title,
				ReminderBody:  body,
			}
		}
	}
	return notificationPressAction{
		Handled:    true,
		Path:       "/reminders",
		ReminderID: remID,
	}
}

// incomingCallNavigationTarget computes the single WebView route for a native
// incoming call deep link. Calls already answered on native lock-screen
// IncomingCallActivity (answered=1) go straight to /voice?from=call without
// landing on /call to ring a second time (H5).
func incomingCallNavigationTarget(call platform.IncomingCall) string {
	if call.Answered {
		return "/voice?from=call"
	}
	q := url.Values{}
	if call.Message != "" {
		q.Set("message", call.Message)
	}
	if call.Source != "" {
		q.Set("source", call.Source)
	}
	if call.AlarmID != "" {
		q.Set("alarmId", call.AlarmID)
	}
	target := "/call"
	if enc := q.Encode(); enc != "" {
		target += "?" + enc
	}
	return target
}

// makeApp builds the five-platform NSGo App callback mounting the embedded Vue
// frontend inside core.WebView with full native capability bridging.
func makeApp(opts appOptions) func(cx *core.Scope) {
	return func(cx *core.Scope) {
		ref := &core.Ref{}
		nav := newNavDispatcher()
		stageHub := newStageStateHub(cx)
		recovery := newWebProcessRecovery()
		var trayOK atomic.Bool
		trayVisible := func() bool { return trayOK.Load() }

		nativeBridge := platform.NewNativeBridge(cx)
		var bridgePtr atomic.Pointer[host.Bridge]

		emitEvent := func(event string, data any) {
			if b := bridgePtr.Load(); b != nil {
				b.EmitEvent(event, data)
			}
		}

		navigateTo := func(path string) {
			nav.set(path)
			nav.send(ref)
		}

		var ownedRT atomic.Pointer[bootedRuntime]

		showWindow := attachPlatformChrome(cx, opts.NoTray, navigateTo, func() {
			emitEvent("app.backButton", map[string]any{"source": "android"})
		}, &trayOK)

		cx.OnNotificationPress(func(id string) {
			agentName := ""
			if rt := ownedRT.Load(); rt != nil && rt.agentNameFn != nil {
				agentName = rt.agentNameFn()
			}
			lookup := func(remID string) (string, string, bool) {
				if rt := ownedRT.Load(); rt != nil {
					if rt.reminderBubbleHost != nil {
						if title, body, ok := rt.reminderBubbleHost.Lookup(remID); ok {
							return title, body, true
						}
					}
					if rt.reminderSvc != nil {
						if rem, ok := rt.reminderSvc.Get(remID); ok {
							voiceOn := true
							if rt.sysHost != nil {
								voiceOn = rt.sysHost.currentCaps().Fun.NotifyVoice.Enabled
							}
							remAgentName := agentName
							if remAgentName == "" && rt.agentNameFn != nil {
								remAgentName = rt.agentNameFn()
							}
							t, b := system.FormatReminderNotification(rem, voiceOn, remAgentName)
							return t, b, true
						}
					}
				}
				return "", "", false
			}
			act := resolveNotificationPress(id, lookup)
			if !act.Handled {
				return
			}
			showWindow()
			if act.CallMe {
				// 2-1 点「她主动来电」通知：唤起主窗 → 舞台（/）→ 舞台来电卡片。
				title, body, ok := "", "", false
				if rt := ownedRT.Load(); rt != nil && rt.reminderBubbleHost != nil {
					title, body, ok = rt.reminderBubbleHost.Call()
				}
				if !ok || (strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "") {
					title, body = defaultPetCallNotice(agentName)
				}
				text := stageHub.SetReminderBubble(title, body)
				emitEvent(petCallEvent, map[string]any{
					"title": title,
					"body":  body,
					"text":  text,
				})
			} else if act.VideoWatch {
				alertText := ""
				if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil {
					alertText = strings.TrimSpace(rt.scopeHost.LastVideoWatchAlert())
				}
				if alertText != "" {
					text := stageHub.SetReminderBubble("刷视频提醒", alertText)
					emitEvent("reminder.stageNotice", map[string]any{
						"id":    id,
						"title": "刷视频提醒",
						"body":  alertText,
						"text":  text,
					})
				}
			} else if act.Path == "/" {
				text := stageHub.SetReminderBubble(act.ReminderTitle, act.ReminderBody)
				emitEvent("reminder.stageNotice", map[string]any{
					"id":    act.ReminderID,
					"title": act.ReminderTitle,
					"body":  act.ReminderBody,
					"text":  text,
				})
			}
			navigateTo(act.Path)
		})

		// Push native lifecycle, network, and soft-keyboard changes to the page,
		// and mirror foreground state atomically so background goroutines (such as
		// petCallScheduler) never read cx.Env() or MainWindow().Visible() off-engine.
		var appInFront atomic.Bool
		computeInFront := func() bool {
			active := cx.Env().Lifecycle() == core.LifecycleActive
			if !active {
				return false
			}
			if isMobileOS() {
				return true
			}
			w := cx.MainWindow()
			return w != nil && w.Visible()
		}
		lastActive := cx.Env().Lifecycle() == core.LifecycleActive
		appInFront.Store(computeInFront())
		cx.Effect(func() {
			active := cx.Env().Lifecycle() == core.LifecycleActive
			appInFront.Store(computeInFront())
			if active != lastActive {
				lastActive = active
				emitEvent("app.stateChange", map[string]any{"active": active})
			}
		})

		cx.OnNetworkChange(func(n core.Network) {
			netType := "offline"
			if n.Online {
				if n.Expensive {
					netType = "cellular"
				} else {
					netType = "wifi"
				}
			}
			emitEvent("network.change", map[string]any{
				"connected": n.Online,
				"type":      netType,
				"metered":   n.Expensive,
			})
		})

		var lastKB core.Points = -1
		cx.Effect(func() {
			h := cx.Env().KeyboardHeight()
			if h != lastKB {
				lastKB = h
				emitEvent("keyboard.change", map[string]any{"height": float64(h)})
			}
		})

		attachUpdaterObserver(cx, emitEvent)

		// Forward embedded android-host events (incoming call + lock-screen AudioRecord PCM) into the WebView.
		var pendingCallsMu sync.Mutex
		var pendingExternalCallBodies []string
		nativeBridge.OnIncomingCall(func(call platform.IncomingCall) {
			if strings.EqualFold(call.Source, proactiveCallSource) || call.AlarmID == petCallNotificationID {
				recorded := false
				if rt := ownedRT.Load(); rt != nil && rt.petCalls != nil {
					rt.petCalls.RecordExternalDelivery(call.Message)
					recorded = true
				}
				if !recorded {
					// Cold-start offline call arrived before bootEmbeddedRuntime finished:
					// buffer so attachProactiveCallService records it BEFORE Start() schedules.
					pendingCallsMu.Lock()
					pendingExternalCallBodies = append(pendingExternalCallBodies, call.Message)
					pendingCallsMu.Unlock()
				}
			}
			// H5: Route via single navDispatcher channel (which persists across cold/warm
			// loads until amadeus.navigate.ack) instead of concurrently pushing both
			// emitEvent("amadeusIncomingCall") and navigateTo(...). Answered lock-screen
			// calls land directly on /voice?from=call to prevent double-ringing on /call.
			target := incomingCallNavigationTarget(call)
			cx.Post(func() {
				showWindow()
				navigateTo(target)
			})
		})
		nativeBridge.OnAudioBgPCM(func(frame platform.PcmFramePayload) {
			emitEvent("audioBg.pcmFrame", frame)
		})
		nativeBridge.OnAudioBgError(func(msg string) {
			emitEvent("audioBg.captureError", map[string]any{"message": msg})
		})
		nativeBridge.OnDeepLink(func(path string) {
			cx.Post(func() {
				showWindow()
				navigateTo(path)
			})
		})
		nativeBridge.OnPipModeChanged(func(active bool) {
			if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil {
				rt.scopeHost.UpdateCachedPipActive(active)
			}
			emitEvent("pip.modeChanged", map[string]any{"active": active})
		})
		nativeBridge.OnEmbeddedHostReady(func() {
			if runtime.GOOS == "android" {
				cachedPlatformScreenCap.Store(true)
			}
			if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil {
				rt.scopeHost.WarmAndroidHostCaches()
			}
			emitEvent("host.ready", map[string]any{
				"androidHost":   true,
				"callPip":       runtime.GOOS == "android",
				"videoWatch":    runtime.GOOS == "android",
				"screenCapture": runtime.GOOS == "android",
			})
			emitEvent("system.capabilities", map[string]any{"changed": true})
		})

		mountWebView := func(pageURL, initJS string, scopeHost *ScopeHost, sysHost *shellSystemHost, reminders reminderStarter) core.Node {
			if scopeHost != nil {
				scopeHost.SetNativeBridge(nativeBridge)
				scopeHost.SetStageHub(stageHub)
				scopeHost.SetDropQueuedEvent(func(ev string) {
					if b := bridgePtr.Load(); b != nil {
						b.DropQueuedEvent(ev)
					}
				})
				scopeHost.Attach(opsFromScopeFor(cx, scopeHost, trayVisible))
			}
			if sysHost != nil && sysHost.mcpRegistry != nil {
				sysHost.mcpRegistry.Refresh()
			}

			var capsFn func() host.CapabilitiesSnapshot
			if sysHost != nil {
				capsFn = sysHost.Capabilities
			}
			allowedOrigins := []string{"http://127.0.0.1:", "http://localhost:"}
			if u, err := url.Parse(pageURL); err == nil && u.Scheme != "" && u.Host != "" {
				allowedOrigins = []string{u.Scheme + "://" + u.Host}
			}

			b := host.NewBridge(host.BridgeOptions{
				Host:               scopeHost,
				Capabilities:       capsFn,
				AllowedOrigins:     allowedOrigins,
				EnableReplayBuffer: true,
				Send: func(msg []byte) {
					payload := string(msg)
					cx.Post(func() {
						ref.PostMessage(payload)
					})
				},
				OnLog: log.Printf,
			})
			bridgePtr.Store(b)
			if sysHost != nil {
				sysHost.setBridge(b)
			}

			if reminders != nil {
				go reminders.Start()
			}

			wvOpts := []webviewOpt{
				withWebViewRef(ref),
				withWebViewMessageOrigins(allowedOrigins),
				withWebViewMessageFrom(func(msg core.WebMessage) {
					if nav.handleMessage(msg.Data) {
						return
					}
					go b.HandleMessage(msg.Origin, msg.Data)
				}),
				withWebViewOnLoad(func(_ core.WebNavigation) {
					nav.send(ref)
				}),
				withWebViewOnError(func(err error) {
					if !errors.Is(err, core.ErrWebProcessGone) {
						return
					}
					delay, ok := recovery.nextDelay()
					if !ok {
						log.Printf("amadeus-nsgo: webview recovery exhausted (3 crashes in 60s)")
						return
					}
					log.Printf("amadeus-nsgo: scheduling webview auto-reload in %v", delay)
					b.ResetReady()
					cx.AfterFunc(delay, func() {
						if !cx.Disposed() {
							ref.Reload()
						}
					})
				}),
				withWebViewOpenWindow(func(req core.WebWindowRequest) {
					if req.UserInitiated && host.AllowedURL(req.URL) {
						cx.OpenURL(req.URL, nil)
					}
				}),
			}
			if !isMobileOS() && scopeHost != nil {
				wvOpts = append(wvOpts, withWebViewFileDrop(
					func(uris []string) {
						emitEvent("file.dragState", map[string]any{"active": false})
						go handleDroppedFiles(scopeHost, uris, emitEvent)
					},
					func() {
						emitEvent("file.dragState", map[string]any{"active": true})
					},
					func() {
						emitEvent("file.dragState", map[string]any{"active": false})
					},
				))
			}

			return newRoot(pageURL, initJS, wvOpts...)(cx)
		}

		// Pre-wired mode (unit tests): mount WebView synchronously.
		if opts.URL != "" {
			nsgo.SetMainView(cx, func(scope *core.Scope) core.Node {
				applyDefaultWindowTitle(scope)
				return mountWebView(opts.URL, opts.InitJS, opts.ScopeHost, opts.SysHost, opts.Reminders)
			})
			return
		}

		// Production self-boot mode: boot appserver + reminders + MCP off the engine goroutine.
		type readyPayload struct {
			rt  *bootedRuntime
			err error
		}
		readySig := core.NewSignal[*readyPayload](cx, nil)
		dataRoot := defaultDataRoot(cx)
		appCtx := cx.Context()
		keychainStore := cx.Secrets()
		petSupported := platformPetSupported(cx)

		cx.Cleanup(func() {
			if rt := ownedRT.Swap(nil); rt != nil {
				rt.close()
			}
		})

		go func() {
			rt, err := bootEmbeddedRuntime(
				appCtx,
				opts,
				dataRoot,
				nativeBridge,
				keychainStore,
				stageHub,
				petSupported,
				func(ev appserver.BackendChangedEvent) {
					emitEvent("backend.changed", ev)
				},
			)
			if err != nil {
				log.Printf("amadeus-nsgo: startup failed: %v", err)
				cx.Post(func() {
					readySig.Set(&readyPayload{err: err})
				})
				return
			}
			if cx.Disposed() {
				rt.close()
				return
			}
			ownedRT.Store(rt)
			cx.Post(func() {
				pendingCallsMu.Lock()
				pendingCalls := append([]string(nil), pendingExternalCallBodies...)
				pendingExternalCallBodies = nil
				pendingCallsMu.Unlock()
				attachProactiveCallService(cx, rt, stageHub, nativeBridge, emitEvent, appInFront.Load, pendingCalls)
				attachDesktopServices(cx, rt, stageHub, showWindow, navigateTo, emitEvent)
				readySig.Set(&readyPayload{rt: rt})
			})
		}()

		nsgo.SetMainView(cx, func(scope *core.Scope) core.Node {
			// 必须在主视图挂载作用域内调用（cx.tree() 非空），否则 SetTitle 会被静默丢弃。
			applyDefaultWindowTitle(scope)
			return core.Show{
				When: func() bool { return readySig.Get() != nil },
				Then: func(s *core.Scope) core.Node {
					p := readySig.GetUntracked()
					if p == nil || p.err != nil {
						msg := "Amadeus 启动失败"
						if p != nil && p.err != nil {
							msg += ": " + p.err.Error()
						}
						return core.View{
							Style: core.Style{
								Width:      core.Pct(100),
								Height:     core.Pct(100),
								Background: core.RGB(0x010004),
								Padding:    core.All(core.Points(24)),
							},
							Children: []core.Node{
								core.Text{
									Content: msg,
									Style:   core.Style{Color: core.RGB(0xF49717)},
								},
							},
						}
					}
					return mountWebView(p.rt.url, p.rt.initJS, p.rt.scopeHost, p.rt.sysHost, p.rt.reminders)
				},
				Else: func(*core.Scope) core.Node {
					return core.View{
						Style: core.Style{
							Width:      core.Pct(100),
							Height:     core.Pct(100),
							Background: core.RGB(0x010004),
						},
					}
				},
			}
		})
	}
}
