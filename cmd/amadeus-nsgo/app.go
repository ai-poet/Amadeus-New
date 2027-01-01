package main

import (
	"context"
	"encoding/json"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

// JS can cancel an activation before its reply arrives. Queue these RPCs on
// the engine goroutine in delivery order, but never block the engine waiting
// for Android (it also has to deliver the replies).
type audioCommandQueue struct{ tail <-chan struct{} }

func (q *audioCommandQueue) enqueue(command func()) {
	prev, done := q.tail, make(chan struct{})
	q.tail = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		command()
	}()
}

func isQuoteCommand(data string) bool {
	var req host.Request
	if !strings.Contains(data, "quote.sync") && !strings.Contains(data, "alarm.") && !strings.Contains(data, "call.consumePending") && !strings.Contains(data, "contact") {
		return false
	}
	if json.Unmarshal([]byte(data), &req) != nil {
		return false
	}
	return req.Op == "quote.sync" || req.Op == "alarm.sync" || req.Op == "alarm.capabilities" || req.Op == "call.consumePending" || req.Op == "stage.syncState"
}

func isAudioCommand(data string) bool {
	if !strings.Contains(data, "audioBg.") {
		return false
	}
	var req host.Request
	if json.Unmarshal([]byte(data), &req) != nil {
		return false
	}
	switch req.Op {
	case "audioBg.startBackground", "audioBg.activateCapture", "audioBg.deactivateCapture", "audioBg.stopBackground", "audioBg.getStatus":
		return true
	}
	return false
}

// makeApp builds the five-platform NSGo App callback mounting the embedded Vue
// frontend inside core.WebView with full native capability bridging.
func makeApp(opts appOptions) func(cx *core.Scope) {
	return func(cx *core.Scope) {
		runtimeID, _ := host.NewToken()
		var visiblePage atomic.Pointer[webAttempt]
		pip := core.NewSignal(cx, false)
		authorizations := core.NewSignal(cx, 0)
		nav := newNavDispatcher()
		stageHub := newStageStateHub(cx)

		var audioCommands, quoteCommands audioCommandQueue
		var trayOK atomic.Bool
		trayVisible := func() bool { return trayOK.Load() }

		nativeBridge := platform.NewNativeBridge(cx)
		var bridgePtr atomic.Pointer[host.Bridge]

		emitEvent := func(event string, data any) {
			if b := bridgePtr.Load(); b != nil {
				b.EmitEvent(event, data)
			}
		}

		stageHub.emit = emitEvent
		cx.Effect(func() {
			env := cx.Env()
			b := env.Battery()
			reduced := env.ReduceMotion() || env.LowPowerMode() == core.LowPowerOn || env.ThermalState() >= core.ThermalSerious ||
				(b.State == core.BatteryUnplugged && b.Level >= 0 && b.Level <= .15)
			stageHub.presence(nil, nil, nil, &reduced)
		})
		navigateTo := func(path string) {
			nav.set(path)
			if a := visiblePage.Load(); a != nil {
				nav.send(&a.ref)
			}
		}

		var ownedRT atomic.Pointer[bootedRuntime]

		exitRecovery := func() { platformRecoveryExit(cx) }
		showWindow := attachPlatformChrome(cx, opts.NoTray, navigateTo, func() {
			emitEvent("app.backButton", map[string]any{"source": "android"})
		}, &trayOK)

		cx.OnNotificationPress(func(id string) {
			if !strings.HasPrefix(id, "amadeus:reminder:") && id != petCallNotificationID && !strings.HasPrefix(id, "amadeus:videowatch:") {
				return
			}
			stageHub.mu.RLock()
			snap, match := stageHub.snap, stageHub.quotes.notification == id
			stageHub.mu.RUnlock()
			showWindow()
			if match && snap.validQuote(stageHub.now()) {
				event := "reminder.stageNotice"
				if snap.Quote.Kind == "call" {
					event = petCallEvent
				}
				emitEvent(event, map[string]any{"projection": snap.Quote})
			}
			navigateTo("/")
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
			front := computeInFront()
			appInFront.Store(front)
			stageHub.presence(&front, nil, nil, nil)
			if active != lastActive {
				if !active && authorizations.GetUntracked() == 0 {
					if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil {
						rt.scopeHost.stopMedia()
					}
				}
				lastActive = active
				emitEvent("app.stateChange", map[string]any{"active": active})
			}
		})

		cx.OnNetworkChange(func(n core.Network) {
			netType := "offline"
			if !n.Online {
				if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil {
					rt.scopeHost.stopMedia()
				}
			}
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
					if call.Answered {
						rt.petCalls.RecordAnsweredDelivery(call.Message)
					} else {
						rt.petCalls.RecordExternalDelivery(call.Message)
					}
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
			if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil {
				if l, ok := rt.scopeHost.media.Current("mic"); ok && l.Owner == "native" && l.Epoch == frame.Epoch {
					emitEvent("audioBg.pcmFrame", frame)
				}
			}
		})
		nativeBridge.OnAudioBgError(func(epoch uint64) {
			if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil {
				h := rt.scopeHost
				if l, ok := h.media.Current("mic"); ok && l.Owner == "native" && l.Epoch == epoch {
					h.media.Stop(l)
					emitEvent("audioBg.captureError", map[string]any{"message": "后台录音已中断", "epoch": epoch})
				}
			}
		})
		cx.OnHostEvent("call.started", func(data any) {
			var ev struct {
				QuoteProjection
				BindingRevision uint64 `json:"bindingRevision"`
			}
			raw, _ := json.Marshal(data)
			if json.Unmarshal(raw, &ev) == nil {
				stageHub.startAlarmInvitation(ev.QuoteProjection, ev.BindingRevision)
			}
		})
		cx.OnHostEvent("call.shown", func(data any) {
			var ev QuoteProjection
			raw, _ := json.Marshal(data)
			q := stageHub.Snapshot().Quote
			if json.Unmarshal(raw, &ev) != nil || q.Kind != "call" || q.Subject != ev.Subject || q.Revision != ev.Revision || q.OccurrenceID != ev.OccurrenceID || q.InvitationID != ev.InvitationID || q.ActionID != ev.ActionID {
				return
			}
			if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil && rt.scopeHost.contacts != nil {
				go rt.scopeHost.contacts.mark(host.ContactIDs{OccurrenceID: ev.OccurrenceID, InvitationID: ev.InvitationID, ActionID: ev.ActionID}, "shown")
			}
		})
		cx.OnHostEvent("call.ended", func(data any) {
			var ev struct {
				QuoteProjection
				Answered bool `json:"answered"`
				Missed   bool `json:"missed"`
			}
			raw, _ := json.Marshal(data)
			if json.Unmarshal(raw, &ev) != nil {
				return
			}
			if stageHub.finishInvitation(ev.QuoteProjection, ev.Answered) {
				if rt := ownedRT.Load(); rt != nil && rt.scopeHost != nil && rt.scopeHost.contacts != nil {
					state := "declined"
					if ev.Answered {
						state = "accepted"
					} else if ev.Missed {
						state = "missed"
					}
					go rt.scopeHost.contacts.mark(host.ContactIDs{OccurrenceID: ev.OccurrenceID, InvitationID: ev.InvitationID, ActionID: ev.ActionID}, state)
				}
			}
		})
		nativeBridge.OnDeepLink(func(path string) {
			if path == "/voice" {
				path = "/voice?from=call"
			}
			cx.Post(func() {
				showWindow()
				navigateTo(path)
			})
		})
		nativeBridge.OnPipModeChanged(func(active bool) {
			cx.Post(func() { pip.Set(active) })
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
				quoteCommands.enqueue(rt.scopeHost.syncCurrentQuoteBinding)
			}
			emitEvent("host.ready", map[string]any{
				"androidHost":   true,
				"callPip":       runtime.GOOS == "android",
				"videoWatch":    runtime.GOOS == "android",
				"screenCapture": runtime.GOOS == "android",
			})
			emitEvent("system.capabilities", map[string]any{"changed": true})
		})

		var diagnostics *diag.Store
		mountWebView := func(scope *core.Scope, pageURL string, initJS func() string, scopeHost *ScopeHost, sysHost *shellSystemHost, reminders reminderStarter) core.Node {
			if scopeHost == nil {
				scopeHost = newScopeHost(nil)
			}
			scopeHost.mu.Lock()
			scopeHost.authorization = func(delta int) {
				cx.Post(func() { authorizations.Set(authorizations.GetUntracked() + delta) })
			}
			scopeHost.mediaEvent = emitEvent
			scopeHost.mu.Unlock()
			scopeHost.SetNativeBridge(nativeBridge)
			scopeHost.SetStageHub(stageHub)
			scopeHost.SetDropQueuedEvent(func(ev string) {
				if b := bridgePtr.Load(); b != nil {
					b.DropQueuedEvent(ev)
				}
			})
			scopeHost.Attach(opsFromScopeFor(cx, scopeHost, trayVisible))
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

			var b *host.Bridge
			b = host.NewBridge(host.BridgeOptions{
				Host: scopeHost, Role: "main", Ticket: scopeHost.bridgeTicket, RuntimeID: runtimeID,
				Takeover: func(ctx context.Context, sid string, rev int64) (string, bool) {
					if scopeHost.server == nil {
						return "", false
					}
					return scopeHost.server.WriterTicket(ctx, sid, rev)
				},
				Broker: scopeHost.broker, UIProof: scopeHost.uiProof, Diagnostics: diagnostics,
				Capabilities:       capsFn,
				AllowedOrigins:     allowedOrigins,
				EnableReplayBuffer: true,
				SendLookFrame: func(id string, msg []byte) {
					page := b.PageContext()
					a := visiblePage.Load()
					if a == nil {
						return
					}
					a.scope.Post(func() {
						if !a.live() || page.Err() != nil {
							return
						}
						scopeHost.mu.RLock()
						ctrl := scopeHost.mobileScreenCtrl
						scopeHost.mu.RUnlock()
						if ctrl != nil {
							ctrl.sendClaimedFrame(id, func() { a.ref.PostMessage(string(msg)) })
						}
					})
				},
				Send: func(msg []byte) {
					page := b.PageContext()
					payload := string(msg)
					if a := visiblePage.Load(); a != nil {
						a.scope.Post(func() {
							if a.live() && page.Err() == nil {
								a.ref.PostMessage(payload)
							}
						})
					}
				},
				OnLog: diag.Callback("bridge"),
			})
			bridgePtr.Store(b)
			if sysHost != nil {
				sysHost.setBridge(b)
			}

			if reminders != nil {
				go reminders.Start()
			}

			surface := &webSurface{
				processExited: scopeHost.releaseExitedWebProcess,
				journal:       opts.journal, exit: exitRecovery,
				paused: func() bool { return pip.Get() || authorizations.Get() > 0 },
				retire: func(a *webAttempt) {
					visiblePage.CompareAndSwap(a, nil)
					b.ResetReady()
					scopeHost.stopMedia()
					resetQuotes := func() {
						scopeHost.revokeQuotes()
						stageHub.mu.Lock()
						stageHub.quotes.input = 0
						stageHub.mu.Unlock()
					}
					// With no page writers there is no pending bind to drain.
					// Invalidate immediately, without delaying renderer recovery.
					if a.writers == 0 {
						resetQuotes()
					} else {
						quoteCommands.enqueue(a.writer(resetQuotes))
					}
					// The lost JS context cannot release its microphone. Drain
					// preceding audio commands before letting a new page start.
					if !cx.Disposed() && scopeHost.HasAndroidHost() {
						audioCommands.enqueue(a.writer(func() { _, _ = scopeHost.AudioBgDeactivateCapture() }))
					}
				},
			}
			surface.mount = func(a *webAttempt) core.Node {
				b.ResetReady()
				visiblePage.Store(a)
				wvOpts := []webviewOpt{
					withWebViewRef(&a.ref),
					withWebViewMessageOrigins(allowedOrigins),
					withWebViewMessageFrom(func(msg core.WebMessage) {
						if !a.live() || nav.handleMessage(msg.Data) {
							return
						}
						startCtx := scopeHost.media.StartContext()
						// NSGo WebMessage is top-frame-only after MessageOrigins.
						run := b.PrepareMessage(startCtx, msg.Origin, msg.Data, true)
						handle := a.writer(func() { run() })
						if isQuoteCommand(msg.Data) {
							quoteCommands.enqueue(handle)
							return
						}
						if isAudioCommand(msg.Data) {
							audioCommands.enqueue(handle)
							return
						}
						go handle()
					}),
					func(c *webviewConfig) {
						c.OnLoadStart = func(n core.WebNavigation) {
							if a.live() && n.URL != "about:blank" {
								b.ResetReady()
							}
						}
					},
					withWebViewOnLoad(func(n core.WebNavigation) {
						if a.live() && !n.Loading && n.URL != "about:blank" {
							u, err := url.Parse(n.URL)
							if err != nil || !b.OriginAllowed(u.Scheme+"://"+u.Host) {
								b.ResetReady()
								return
							}
							a.loaded()
							nav.send(&a.ref)
						}
					}),
					withWebViewOnError(a.loadError),
					withWebViewOpenWindow(func(req core.WebWindowRequest) {
						if a.live() && req.UserInitiated && host.AllowedURL(req.URL) {
							cx.OpenURL(req.URL, nil)
						}
					}),
				}
				if !isMobileOS() {
					wvOpts = append(wvOpts, withWebViewFileDrop(
						func(uris []string) {
							if !a.live() {
								return
							}
							emitEvent("file.dragState", map[string]any{"active": false})
							go a.writer(func() { handleDroppedFiles(scopeHost, uris, emitEvent) })()
						},
						func() {
							emitEvent("file.dragState", map[string]any{"active": true})
						},
						func() {
							emitEvent("file.dragState", map[string]any{"active": false})
						},
					))
				}

				return newRoot(pageURL, initJS(), wvOpts...)(a.scope)
			}
			return surface.render(scope)
		}

		// Pre-wired mode (unit tests): mount WebView synchronously.
		if opts.URL != "" {
			nsgo.SetMainView(cx, func(scope *core.Scope) core.Node {
				applyDefaultWindowTitle(scope)
				return mountWebView(scope, opts.URL, func() string { return opts.InitJS }, opts.ScopeHost, opts.SysHost, opts.Reminders)
			})
			return
		}

		// Production self-boot mode: boot appserver + reminders + MCP off the engine goroutine.
		type readyPayload struct {
			rt      *bootedRuntime
			message string
		}
		readySig := core.NewSignal[*readyPayload](cx, nil)
		dataRoot := defaultDataRoot(cx)
		stateDir := hostStateDir(dataRoot)
		appCtx := cx.Context()
		keychainStore := cx.Secrets()
		petSupported := platformPetSupported(cx)
		if opts.journal == nil {
			opts.journal = beginBoot(stateDir)
		}
		// Keep the writer lock through shutdown, even if the host closes
		// while the background boot is still acquiring resources.
		var bootDone <-chan struct{}
		cx.Cleanup(func() {
			closeRuntime := func() {
				ownedRT.Swap(nil).close()
				opts.journal.close(true)
			}
			if bootDone != nil {
				select {
				case <-bootDone:
				default:
					go func() { <-bootDone; closeRuntime() }()
					return
				}
			}
			closeRuntime()
		})

		start := func(manual bool) {
			acquiring := manual && opts.journal.busy
			if acquiring {
				opts.journal = beginBoot(stateDir)
			}
			if opts.journal.busy {
				readySig.Set(&readyPayload{message: "Amadeus 仍在运行，请先退出原来的应用。"})
				return
			}
			if !manual || acquiring {
				diagnostics = configureDiagnostics(dataRoot, opts.LocalDiagnostics)
				opts.journal.reportResume()
			}
			if !manual && opts.journal.repeated {
				opts.journal.fail("recovery_page")
				diag.Warn("boot", "recovery_page")
				readySig.Set(&readyPayload{message: "上次启动异常，请重新打开。"})
				return
			}
			done := make(chan struct{})
			bootDone = done
			go func() {
				defer close(done)
				attemptCtx, cancel := context.WithCancel(appCtx)
				rt, err := bootEmbeddedRuntime(
					attemptCtx, opts, dataRoot, nativeBridge, keychainStore, stageHub, petSupported,
					func(ev appserver.BackendChangedEvent) { emitEvent("backend.changed", ev) },
				)
				if err != nil {
					cancel()
					opts.journal.fail("startup_failed")
					diag.Crash("boot", "startup_failed")
					diag.Warn("boot", "recovery_page")
					cx.Post(func() {
						readySig.Set(&readyPayload{message: "启动异常，请重新打开。"})
					})
					return
				}
				ownedRT.Store(rt)
				cx.Post(func() {
					cx.Cleanup(cancel)
					pendingCallsMu.Lock()
					pendingCalls := append([]string(nil), pendingExternalCallBodies...)
					pendingExternalCallBodies = nil
					pendingCallsMu.Unlock()
					attachProactiveCallService(cx, rt, stageHub, nativeBridge, emitEvent, appInFront.Load, pendingCalls)
					attachPlatformServices(cx, rt, stageHub, showWindow, navigateTo, emitEvent)
					readySig.Set(&readyPayload{rt: rt})
				})
			}()
		}
		start(false)
		nsgo.SetMainView(cx, func(scope *core.Scope) core.Node {
			applyDefaultWindowTitle(scope)
			return core.Show{
				When: func() bool { return readySig.Get() != nil },
				Then: func(s *core.Scope) core.Node {
					p := readySig.GetUntracked()
					if p.rt == nil {
						return recoveryPage(s, p.message, false, func() {
							if readySig.GetUntracked() != p {
								return
							}
							readySig.Set(nil)
							start(true)
						}, exitRecovery)
					}
					rt := p.rt
					return mountWebView(s, rt.url, rt.initJS, rt.scopeHost, rt.sysHost, rt.reminders)
				},
				Else: func(*core.Scope) core.Node {
					return core.View{Style: core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: core.RGB(0x010004)}}
				},
			}
		})
	}
}
