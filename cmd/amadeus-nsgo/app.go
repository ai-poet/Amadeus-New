package main

import (
	"context"
	"io/fs"
	"log"
	"net/url"
	"runtime"
	"strings"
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
	NoTray      bool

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
	srv         *appserver.Server
	url         string
	initJS      string
	scopeHost   *ScopeHost
	sysHost     *shellSystemHost
	reminderSvc *system.ReminderService
	reminders   reminderStarter
	mcpClient   *mcp.Client
}

func (b *bootedRuntime) close() {
	if b == nil {
		return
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

func bootEmbeddedRuntime(ctx context.Context, opts appOptions, dataRoot string, nativeBridge *platform.NativeBridge) (*bootedRuntime, error) {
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

	token, err := host.NewToken()
	if err != nil {
		return nil, err
	}

	var sysHost *shellSystemHost
	scopeHost := newScopeHost(func() host.CapabilitiesSnapshot {
		if sysHost != nil {
			return sysHost.Capabilities()
		}
		return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: host.CurrentPlatform()}
	})
	scopeHost.SetNativeBridge(nativeBridge)

	var onRemChanged func([]system.Reminder)
	var onRemFailed func(string)

	boot := prepareReminders(ctx, reminderBootOptions{
		provider:           provider,
		host:               host.NewReminderHost(scopeHost),
		defaultPersistPath: defaultRemindersPath,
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
	mode := strings.TrimSpace(opts.BackendMode)
	if mode == "" {
		mode = appserver.BackendModeAuto
	}

	srv, resolvedListen, err := startAppServer(ctx, listen, appserver.Options{
		ConfigProvider: provider,
		WebFS:          webFS,
		SystemHost:     sysHost,
		SystemToken:    token,
		PickedStore:    pickedStore,
		BackendMode:    mode,
		SessionOptions: session.Options{MCP: mcpClient},
		Platform:       host.CurrentPlatform(),
	})
	if err != nil {
		_ = mcpClient.Close()
		reminderSvc.Close()
		return nil, err
	}

	activeMode := srv.ActiveBackendMode()
	log.Printf("amadeus-nsgo: serving UI at %s (platform=%s, backend=%s)", srv.URL, host.CurrentPlatform(), activeMode)
	warnIfExposed(resolvedListen)

	// Wait briefly (up to 150ms) for android-host ping probe so __AMADEUS_NATIVE__.capabilities.androidHost is accurate on first load.
	androidHost := false
	if nativeBridge != nil {
		androidHost = nativeBridge.WaitEmbeddedHost(150 * time.Millisecond)
	}

	bridgeJS := NativeBridgeScript(BridgeScriptOptions{
		Version:     host.FormatVersion,
		Platform:    host.CurrentPlatform(),
		Token:       token,
		OS:          runtime.GOOS,
		AppVersion:  appVersion,
		AppBuild:    appBuild,
		DeviceID:    "amadeus-nsgo",
		BackendMode: activeMode,
		AndroidHost: androidHost,
	})
	initJS := bridgeJS
	if activeMode == appserver.BackendModeLocal {
		initJS = srv.AutoLoginScript() + "\n" + bridgeJS
	}

	return &bootedRuntime{
		srv:         srv,
		url:         srv.URL,
		initJS:      initJS,
		scopeHost:   scopeHost,
		sysHost:     sysHost,
		reminderSvc: reminderSvc,
		reminders:   boot.starter,
		mcpClient:   mcpClient,
	}, nil
}

// makeApp builds the five-platform NSGo App callback mounting the embedded Vue
// frontend inside core.WebView with full native capability bridging.
func makeApp(opts appOptions) func(cx *core.Scope) {
	return func(cx *core.Scope) {
		ref := &core.Ref{}
		nav := newNavDispatcher()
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

		showWindow := attachPlatformChrome(cx, opts.NoTray, navigateTo, func() {
			emitEvent("app.backButton", map[string]any{"source": "android"})
		}, &trayOK)

		cx.OnNotificationPress(func(id string) {
			if strings.HasPrefix(id, "amadeus:reminder:") {
				showWindow()
				navigateTo("/reminders")
			}
		})

		// Push native lifecycle, network, and soft-keyboard changes to the page.
		lastActive := cx.Env().Lifecycle() == core.LifecycleActive
		cx.Effect(func() {
			active := cx.Env().Lifecycle() == core.LifecycleActive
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

		// Forward embedded android-host events (incoming call + lock-screen AudioRecord PCM) into the WebView.
		nativeBridge.OnIncomingCall(func(call platform.IncomingCall) {
			emitEvent("amadeusIncomingCall", call)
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

		mountWebView := func(pageURL, initJS string, scopeHost *ScopeHost, sysHost *shellSystemHost, reminders reminderStarter) core.Node {
			if scopeHost != nil {
				scopeHost.SetNativeBridge(nativeBridge)
				scopeHost.Attach(opsFromScope(cx, trayVisible))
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
				Host:           scopeHost,
				Capabilities:   capsFn,
				AllowedOrigins: allowedOrigins,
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

			return newRoot(
				pageURL,
				initJS,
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
				withWebViewOpenWindow(func(req core.WebWindowRequest) {
					if req.UserInitiated && host.AllowedURL(req.URL) {
						cx.OpenURL(req.URL, nil)
					}
				}),
			)(cx)
		}

		// Pre-wired mode (unit tests): mount WebView synchronously.
		if opts.URL != "" {
			nsgo.SetMainView(cx, func(*core.Scope) core.Node {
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

		var ownedRT atomic.Pointer[bootedRuntime]
		cx.Cleanup(func() {
			if rt := ownedRT.Swap(nil); rt != nil {
				rt.close()
			}
		})

		go func() {
			rt, err := bootEmbeddedRuntime(appCtx, opts, dataRoot, nativeBridge)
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
				readySig.Set(&readyPayload{rt: rt})
			})
		}()

		nsgo.SetMainView(cx, func(scope *core.Scope) core.Node {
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
