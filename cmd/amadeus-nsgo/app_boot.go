package main

import (
	"context"
	"io/fs"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

type appOptions struct {
	journal *bootJournal
	// Self-boot mode (default in production across desktop & mobile):
	// makeApp starts appserver + reminders + MCP using cx.DataDir() on mobile.
	LocalDiagnostics bool
	ConfigPath       string
	WebDir           string
	ListenAddr       string
	BackendMode      string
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
	initJS             func() string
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
			diag.Warn("boot", "shutdown_failed")
		}
	}
	if b.mcpClient != nil {
		_ = b.mcpClient.Close()
	}
	if b.reminderSvc != nil {
		b.reminderSvc.Close()
	}
}

// The desktop data root is independent of user-supplied config and web paths.
func configureDiagnostics(dataRoot string, enabled bool) *diag.Store {
	dataRoot = hostStateDir(dataRoot)
	if dataRoot == "" {
		return nil
	}
	store := diag.NewStore(dataRoot)
	if enabled {
		_ = store.SetEnabled(true)
	}
	diag.SetStore(store)
	return store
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
	opts.journal.stage(bootWebFS)
	webFS := opts.WebFS
	if webFS == nil {
		var err error
		webFS, err = resolveWebFS(opts.WebDir)
		if err != nil {
			return nil, err
		}
	}

	opts.journal.stage(bootConfig)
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
		diag.Warn("boot", "provider_init_failed")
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
			diag.Debug("reminder", "updated")
			if onRemChanged != nil {
				onRemChanged(list)
			}
		},
		onFailed: func(id string) {
			diag.Warn("reminder", "notify_failed")
			if onRemFailed != nil {
				onRemFailed(id)
			}
		},
		logf: diag.Callback("reminder"),
	})
	reminderSvc := boot.service
	capsHolder := boot.capsHolder
	sc := boot.capsHolder.Load().caps
	if boot.configInvalid {
		diag.Warn("boot", "invalid_config")
	}

	mcpReg := mcp.NewRegistry()
	scopeHost.uiProof, err = host.NewToken()
	if err != nil {
		reminderSvc.Close()
		return nil, err
	}
	scopeHost.policyDir = filepath.Dir(petCallStatePath)
	scopeHost.setupBroker(ctx, mcpReg, func(ev string, data any) {
		if sysHost != nil {
			sysHost.emit(ev, data)
		}
	}, petSupported)
	mcpReg.BeforeCall = scopeHost.prepareTool
	scopeHost.registerSummary(mcpReg)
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
	mcp.RegisterReminderTools(mcpReg, reminderMCPAdapter{svc: reminderSvc}, mcp.GateFunc(func() bool { return scopeHost.broker.Discoverable("reminder.local") }))
	mcp.RegisterScreenTools(mcpReg, screenCaptureMCPAdapter{
		scopeHost: scopeHost,
		caps: func() config.SystemCapabilities {
			if st := capsHolder.Load(); st != nil {
				return st.caps
			}
			return config.DefaultSystemCapabilities()
		},
	}, mcp.GateFunc(func() bool { return scopeHost.ScreenCaptureSupported() && scopeHost.broker.Discoverable("screen.look") }))
	mcpSrv := mcp.NewServer(mcp.ServerOptions{
		Registry:        mcpReg,
		ServerName:      sc.MCP.ServerName,
		ServerVersion:   sc.MCP.ServerVersion,
		ProtocolVersion: sc.MCP.ProtocolVersion,
		Capture:         captureCaps,
		EnabledCtx: func(c context.Context) bool {
			return pinnedCaps(c).MCP.Enabled
		},
		OnLog: diag.Callback("mcp"),
	})
	mcpClient := mcp.NewClientWithOptions(mcp.ClientOptions{
		Server: mcpSrv,
		OnLog:  diag.Callback("mcp"),
	})

	mcpInitOK := false
	mcpLastErr := ""
	initCtx, initCancel := context.WithTimeout(ctx, 3*time.Second)
	if err := mcpClient.Initialize(initCtx); err != nil {
		mcpLastErr = err.Error()
		diag.Warn("boot", "mcp_init_failed")
	} else {
		mcpInitOK = true
		if _, err := mcpClient.ListTools(initCtx); err != nil {
			mcpLastErr = err.Error()
			diag.Warn("boot", "mcp_list_failed")
		} else {
			diag.Info("boot", "mcp_ready")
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

	opts.journal.stage(bootServer)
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
			scopeHost.startPermissionSession(ev.ProfileID)
			scopeHost.broker.Invalidate("profile")
			if onBackendChanged != nil {
				onBackendChanged(ev)
			}
		},
	})
	if err != nil {
		pickedStore.Close()
		_ = mcpClient.Close()
		reminderSvc.Close()
		return nil, err
	}

	activeEv := srv.ActiveBackendEvent()
	if opts.journal != nil && providerMgr != nil && activeEv.Mode == appserver.BackendModeLocal {
		profile := checkpointProfile(activeEv, providerMgr.ActiveProfile())
		if opts.journal.bindSubject(profile) {
			resumeCheckpoint(ctx, hostStateDir(dataRoot), keychainStore, profile)
		}
	}
	scopeHost.startPermissionSession(activeEv.ProfileID)
	if stageHub != nil && activeEv.ProfileName != "" {
		stageHub.SetBackendName(activeEv.ProfileName)
	}
	diag.Info("boot", "ui_ready")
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

	// Rebuild from the live backend. A renderer may have switched
	// profiles since boot, including switching out of local auto-login.
	initJS := func() string {
		activeEv := srv.ActiveBackendEvent()
		activeMode := activeEv.Mode
		bridgeJS := NativeBridgeScript(BridgeScriptOptions{UIProof: scopeHost.uiProof,
			Version:                host.FormatVersion,
			Platform:               host.CurrentPlatform(),
			Token:                  token,
			OS:                     runtime.GOOS,
			AppVersion:             appVersion,
			AppBuild:               appBuild,
			DeviceID:               "amadeus-nsgo",
			BackendMode:            activeMode,
			ProfileID:              activeEv.ProfileID,
			ProfileName:            activeEv.ProfileName,
			ProviderKind:           string(activeEv.Kind),
			SupportsVoiceInput:     activeEv.SupportsVoiceInput,
			SupportsTTS:            activeEv.SupportsTTS,
			TTSMode:                string(activeEv.TTSMode),
			AndroidHost:            androidHost,
			PetSupported:           petSupported,
			ScreenCaptureSupported: scopeHost.ScreenCaptureSupported(),
		})
		if activeMode == appserver.BackendModeLocal {
			return srv.AutoLoginScript() + "\n" + bridgeJS
		}

		return bridgeJS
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
		// 并在下方统一推送到桌宠气泡。
		r.mu.Lock()
		r.call = &petCallNotice{Title: n.Title, Body: n.Body}
		r.mu.Unlock()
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
