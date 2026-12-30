package main

import (
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/project"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestNsgoYAMLValidatesWidgetsAndOverlayPermission(t *testing.T) {
	cfg, err := project.Load(".")
	if err != nil {
		t.Fatalf("project.Load(cmd/amadeus-nsgo): %v", err)
	}
	if len(cfg.Widgets) == 0 {
		t.Fatal("nsgo.yaml must declare at least one widget kind")
	}
	if cfg.Widgets[0].Kind != amadeusWidgetKind {
		t.Fatalf("widget kind = %q, want %q", cfg.Widgets[0].Kind, amadeusWidgetKind)
	}
	hasSmall, hasMedium := false, false
	for _, f := range cfg.Widgets[0].Families {
		if f == "small" {
			hasSmall = true
		}
		if f == "medium" {
			hasMedium = true
		}
	}
	if !hasSmall || !hasMedium {
		t.Fatalf("widget families = %v, want small and medium", cfg.Widgets[0].Families)
	}
	hasOverlayPerm := false
	for _, p := range cfg.Android.Permissions {
		if p == "android.permission.SYSTEM_ALERT_WINDOW" {
			hasOverlayPerm = true
		}
	}
	if !hasOverlayPerm {
		t.Fatalf("android.permissions missing SYSTEM_ALERT_WINDOW: %v", cfg.Android.Permissions)
	}
}

func TestSnapMobileOverlayEdgeAndClampY(t *testing.T) {
	// Left half snaps to left margin.
	if got := snapMobileOverlayX(60, 114, 390, 8); got != 8 {
		t.Fatalf("left snap = %v, want 8", got)
	}
	// Right half snaps to right edge minus width minus margin.
	if got := snapMobileOverlayX(220, 114, 390, 8); got != 390-114-8 {
		t.Fatalf("right snap = %v, want %v", got, 390-114-8)
	}
	// Y clamped within safe vertical margins.
	if got := clampMobileOverlayY(10, 172, 844, 48, 64); got != 48 {
		t.Fatalf("top clamp = %v, want 48", got)
	}
	if got := clampMobileOverlayY(800, 172, 844, 48, 64); got != 844-172-64 {
		t.Fatalf("bottom clamp = %v, want %v", got, 844-172-64)
	}
}

func TestMobileOverlayPermissionDeniedDegradesGracefully(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
			Hub:   hub,
		})
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))
	app.OverlayPermission = core.OverlayDenied
	app.Settle()

	resCh := make(chan host.PetStatus, 1)
	go func() {
		st, _ := ctrl.Control(host.PetControlRequest{Action: host.PetControlActionShow})
		resCh <- st
	}()
	var st host.PetStatus
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.Settle()
		select {
		case st = <-resCh:
			goto done
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Fatal("timed out waiting for denied Show control")
done:
	if st.Visible || st.Enabled {
		t.Fatalf("expected denied overlay to stay closed, got %+v", st)
	}
	if st.Permission != "denied" {
		t.Fatalf("Permission = %q, want denied", st.Permission)
	}
	if st.Reason == "" {
		t.Fatal("expected non-empty guidance reason when permission is denied")
	}
}

func TestMobileOverlayStateMachineStylePassiveAndRevocation(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var mu sync.Mutex
	var activeHistory []bool
	var endEvents []map[string]any
	var ctrl *mobilePetOverlayController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
			Hub:   hub,
			OnActiveChange: func(active bool) {
				mu.Lock()
				activeHistory = append(activeHistory, active)
				mu.Unlock()
			},
			EmitEvent: func(ev string, data any) {
				if ev == "pet.overlayEnded" {
					if m, ok := data.(map[string]any); ok {
						mu.Lock()
						endEvents = append(endEvents, m)
						mu.Unlock()
					}
				}
			},
		})
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))
	app.OverlayPermission = core.OverlayGranted
	app.Settle()

	runControl := func(req host.PetControlRequest) host.PetStatus {
		t.Helper()
		ch := make(chan host.PetStatus, 1)
		errCh := make(chan error, 1)
		go func() {
			s, e := ctrl.Control(req)
			if e != nil {
				errCh <- e
				return
			}
			ch <- s
		}()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			app.Settle()
			select {
			case e := <-errCh:
				t.Fatalf("Control(%+v) error: %v", req, e)
			case s := <-ch:
				app.Settle()
				return s
			default:
				time.Sleep(10 * time.Millisecond)
			}
		}
		t.Fatalf("Control(%+v) timed out", req)
		return host.PetStatus{}
	}

	// 1. Show opens default frameless overlay (114x172).
	st := runControl(host.PetControlRequest{Action: host.PetControlActionShow})
	if !st.Supported || !st.Visible || st.Mode != "overlay" || st.Style != mobileOverlayStyleFrameless {
		t.Fatalf("unexpected initial show status: %+v", st)
	}
	if app.Overlay == nil || app.Overlay.Closed || !app.Overlay.Visible {
		t.Fatalf("expected live nsgotest overlay, got %+v", app.Overlay)
	}
	if app.Overlay.Frame.Width != mobileOverlayFramelessW || app.Overlay.Frame.Height != mobileOverlayFramelessH {
		t.Fatalf("frameless frame = %+v, want %vx%v", app.Overlay.Frame, mobileOverlayFramelessW, mobileOverlayFramelessH)
	}

	// 2. Switch style to mini red phone frame (112x194).
	phoneStyle := mobileOverlayStylePhone
	st = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Style: &phoneStyle})
	if st.Style != mobileOverlayStylePhone {
		t.Fatalf("style = %q, want phone", st.Style)
	}
	if app.Overlay.Frame.Width != mobileOverlayPhoneW || app.Overlay.Frame.Height != mobileOverlayPhoneH {
		t.Fatalf("phone frame = %+v, want %vx%v", app.Overlay.Frame, mobileOverlayPhoneW, mobileOverlayPhoneH)
	}

	// 3. Toggle Passive (click-through) reopens overlay with Passive=true.
	passiveOn := true
	st = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Passive: &passiveOn})
	if !st.Passive || !st.ClickThroughLocked {
		t.Fatalf("expected passive=true, got %+v", st)
	}
	if app.Overlay == nil || app.Overlay.Closed || !app.Overlay.Passive {
		t.Fatalf("expected nsgotest overlay Passive=true, got %+v", app.Overlay)
	}

	// 4. Revoking permission gracefully closes overlay and emits pet.overlayEnded without panic.
	app.RevokeOverlayPermission()
	if !app.Overlay.Closed || app.Overlay.Ended != core.OverlayEndRevoked {
		t.Fatalf("expected revoked overlay end, got %+v", app.Overlay)
	}
	afterRevoke := ctrl.Status()
	if afterRevoke.Visible || afterRevoke.Enabled || afterRevoke.Permission != "denied" {
		t.Fatalf("status after revoke = %+v", afterRevoke)
	}
	mu.Lock()
	gotRevokeEvent := len(endEvents) == 1 && endEvents[0]["reason"] == "revoked"
	gotActiveTransition := len(activeHistory) >= 2 && activeHistory[0] && !activeHistory[len(activeHistory)-1]
	mu.Unlock()
	if !gotRevokeEvent {
		t.Fatalf("expected pet.overlayEnded(revoked), got %+v", endEvents)
	}
	if !gotActiveTransition {
		t.Fatalf("expected active transition true->false, got %+v", activeHistory)
	}

	// 5. Re-granting permission and calling Show -> Hide works cleanly.
	app.OverlayPermission = core.OverlayGranted
	st = runControl(host.PetControlRequest{Action: host.PetControlActionShow})
	if !st.Visible {
		t.Fatalf("expected overlay visible after re-grant, got %+v", st)
	}
	st = runControl(host.PetControlRequest{Action: host.PetControlActionHide})
	if st.Visible || st.Enabled || !app.Overlay.Closed {
		t.Fatalf("expected overlay closed after Hide, status=%+v overlay=%+v", st, app.Overlay)
	}
}

func TestMobileOverlayUISyncsStageHubAndHandlesMenuInteractions(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var shownMain bool
	var navTarget string
	var hub *StageStateHub
	var ctrl *mobilePetOverlayController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope:      cx,
			WebFS:      webFS,
			Hub:        hub,
			ShowMain:   func() { shownMain = true },
			NavigateTo: func(p string) { navTarget = p },
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(156, 214))

	// Default frameless layout renders sprite + micro-capsule.
	app.Find("id:mobile-pet-frameless")
	app.Find("id:mobile-pet-capsule")
	app.Find("id:mobile-pet-layered")

	// StageStateHub subtitle + clip syncs into the overlay.
	sub := "别刷太久手机啦。"
	speaking := true
	hub.ApplyPatch(host.StageStatePayload{
		Expression: "happy",
		Speaking:   &speaking,
		Subtitle:   &sub,
		Clip:       "wave_hello",
	})
	app.Advance(80 * time.Millisecond)
	app.Find("id:mobile-pet-bubble")
	app.Find("text:别刷太久手机啦。")
	app.Find("id:mobile-pet-clip")

	// Unknown/missing clip degrades silently back to layered sprite without error.
	hub.ApplyPatch(host.StageStatePayload{Clip: "nonexistent_clip_id"})
	app.Advance(80 * time.Millisecond)
	app.Find("id:mobile-pet-layered")

	// Opening menu button mounts menu and lets user switch to mini red phone style.
	app.Press("id:mobile-pet-menu-btn")
	app.Find("id:mobile-pet-menu")
	app.Press("id:mobile-pet-menu-style")
	app.Find("id:mobile-pet-phone")
	app.Find("id:mobile-pet-phone-bezel")

	// Tapping open-chat from menu brings main app to /chat and shrinks overlay back.
	app.Post(func() { ctrl.toggleMenuOnEngine() })
	app.Settle()
	app.Find("id:mobile-pet-menu")
	app.Press("id:mobile-pet-menu-chat")
	if !shownMain || navTarget != "/chat" {
		t.Fatalf("expected showMain+navigate(/chat), got shownMain=%v navTarget=%q", shownMain, navTarget)
	}
}

func TestMobileOverlayConcurrentStatusNoRaceAndPassivePreservesActive(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var mu sync.Mutex
	var activeEvents []bool
	var ctrl *mobilePetOverlayController
	var hub *StageStateHub

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
			Hub:   hub,
			OnActiveChange: func(active bool) {
				mu.Lock()
				activeEvents = append(activeEvents, active)
				mu.Unlock()
			},
		})
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))
	app.OverlayPermission = core.OverlayGranted
	app.Settle()

	runControl := func(req host.PetControlRequest) host.PetStatus {
		t.Helper()
		ch := make(chan host.PetStatus, 1)
		go func() {
			s, _ := ctrl.Control(req)
			ch <- s
		}()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			app.Settle()
			select {
			case s := <-ch:
				app.Settle()
				return s
			default:
				time.Sleep(5 * time.Millisecond)
			}
		}
		t.Fatalf("Control(%+v) timed out", req)
		return host.PetStatus{}
	}

	// Open overlay, then verify Passive toggle does NOT emit active=false (C12).
	st := runControl(host.PetControlRequest{Action: host.PetControlActionShow})
	if !st.Visible {
		t.Fatalf("expected visible overlay, got %+v", st)
	}
	mu.Lock()
	activeEvents = nil
	mu.Unlock()

	passiveOn := true
	st = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Passive: &passiveOn})
	if !st.Passive || !st.Visible {
		t.Fatalf("expected visible passive overlay, got %+v", st)
	}
	mu.Lock()
	for _, ev := range activeEvents {
		if !ev {
			mu.Unlock()
			t.Fatalf("C12: toggling Passive must not emit active=false (would kill L1 projection): %v", activeEvents)
		}
	}
	mu.Unlock()

	// C13: Main-stage skin change syncs through hub into overlay Status().Skin.
	hub.ApplyPatch(host.StageStatePayload{Skin: "christmas"})
	app.Settle()
	if got := ctrl.Status().Skin; got != "christmas" {
		t.Fatalf("C13: main stage skin change did not sync to overlay, got %q", got)
	}

	// C4: Hammer Status(), IsVisible(), IsMuted(), CapabilitySnapshot() concurrently from
	// background goroutines while the engine goroutine mutates overlay state & hides/shows.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = ctrl.Status()
					_ = ctrl.IsVisible()
					_ = ctrl.IsMuted()
					_ = ctrl.CapabilitySnapshot()
				}
			}
		}()
	}

	// Toggle styles/mute/temporarily-hide on engine while background readers run.
	for i := range 6 {
		style := mobileOverlayStyleFrameless
		if i%2 == 1 {
			style = mobileOverlayStylePhone
		}
		_ = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Style: &style})
		app.Post(func() {
			ctrl.SetMutedOnEngine(i%2 == 0)
		})
		app.Settle()
	}

	// C13: Open menu (expands to 156x252) -> openMainChatOnEngine shrinks back to base size.
	app.Post(func() {
		ctrl.toggleMenuOnEngine()
	})
	app.Settle()
	if app.Overlay.Frame.Width != mobileOverlayMenuW || app.Overlay.Frame.Height != mobileOverlayMenuH {
		t.Fatalf("expected expanded menu frame %vx%v, got %+v", mobileOverlayMenuW, mobileOverlayMenuH, app.Overlay.Frame)
	}
	app.Post(func() {
		ctrl.openMainChatOnEngine()
	})
	app.Settle()
	baseW, baseH := mobileOverlayBaseSize(ctrl.Status().Style)
	if app.Overlay.Frame.Width != baseW || app.Overlay.Frame.Height != baseH {
		t.Fatalf("C13: openMainChatOnEngine did not shrink overlay back to %vx%v, got %+v", baseW, baseH, app.Overlay.Frame)
	}

	close(stop)
	wg.Wait()
}

func TestMobileOverlayMutedForcedBubbleAndAutoExpiryAndShySprite(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	// C13: "shy" resolves to blush / xmas_blush instead of falling back to eyes_closed.
	sprites := newPetSpriteLibrary(webFS)
	if fr := sprites.ResolveFrame("default", "shy", false, 0); fr.ExpressionKey != "blush" {
		t.Fatalf("C13: default shy resolved to %q, want blush", fr.ExpressionKey)
	}
	if fr := sprites.ResolveFrame("christmas", "shy", false, 0); fr.ExpressionKey != "xmas_blush" {
		t.Fatalf("C13: christmas shy resolved to %q, want xmas_blush", fr.ExpressionKey)
	}

	var nowMu sync.Mutex
	curNow := time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}
	advanceClock := func(d time.Duration) {
		nowMu.Lock()
		curNow = curNow.Add(d)
		nowMu.Unlock()
	}

	var hub *StageStateHub
	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
			Hub:   hub,
			Now:   getNow,
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(156, 252))

	// C9: Mute overlay, then show forced L1 bubble -> MUST be visible, then auto-expire.
	app.Post(func() {
		ctrl.SetMutedOnEngine(true)
	})
	app.Settle()

	// Non-forced bubble stays suppressed while muted.
	ctrl.ShowAlertBubble("静默测试", "happy", "", 4*time.Second, false, "/chat")
	app.Settle()
	if app.Query("id:mobile-pet-bubble") != nil {
		t.Fatal("non-forced bubble should stay suppressed while muted")
	}

	// Forced L1 bubble shows even while muted.
	ctrl.ShowAlertBubble("红莉栖强制点评！", "happy", "", 3*time.Second, true, "/chat")
	app.Settle()
	app.Find("id:mobile-pet-bubble")
	app.Find("text:红莉栖强制点评！")

	// After 4s expiry, forced bubble auto-clears.
	advanceClock(4 * time.Second)
	app.Advance(100 * time.Millisecond)
	if app.Query("id:mobile-pet-bubble") != nil {
		t.Fatal("C9: forced bubble should auto-expire after duration")
	}

	// C13: Reminder bubble auto-expires after 12s.
	app.Post(func() {
		ctrl.SetMutedOnEngine(false)
		hub.mu.Lock()
		hub.snap.ReminderText = "喝水提醒"
		hub.snap.ReminderAt = getNow()
		snap := hub.snap
		hub.mu.Unlock()
		hub.sig.Set(snap)
	})
	app.Advance(100 * time.Millisecond)
	app.Find("text:⏰ 喝水提醒")

	advanceClock(13 * time.Second)
	app.Advance(100 * time.Millisecond)
	if app.Query("id:mobile-pet-bubble") != nil {
		t.Fatal("C13: reminder bubble should auto-expire after 12s")
	}
}

func TestTemporarilyHideForCaptureTimeoutNeverLeavesOverlayHidden(t *testing.T) {
	oldWait := captureHideWaitTimeout
	captureHideWaitTimeout = 20 * time.Millisecond
	defer func() { captureHideWaitTimeout = oldWait }()

	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
		})
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))
	app.OverlayPermission = core.OverlayGranted
	app.Settle()

	app.Post(func() {
		ctrl.openOverlayOnEngine()
	})
	app.Settle()
	if !ctrl.IsVisible() {
		t.Fatal("expected overlay to start visible")
	}

	// Case A: TemporarilyHideForCapture times out before engine runs hide;
	// engine runs queued hide first, then restore runs -> overlay MUST be visible again.
	restoreA := ctrl.TemporarilyHideForCapture()
	// Flush engine so the delayed hide executes AFTER the 20ms timeout.
	app.Settle()
	if ctrl.IsVisible() {
		t.Fatal("expected queued hide to execute when engine settled before restore")
	}
	restoreA()
	app.Settle()
	if !ctrl.IsVisible() {
		t.Fatal("C12: timed-out TemporarilyHideForCapture restore left overlay permanently hidden (Case A)")
	}

	// Case B: TemporarilyHideForCapture times out AND caller invokes restore BEFORE
	// the queued hide ever reaches the engine -> queued hide MUST be cancelled so
	// overlay stays visible.
	restoreB := ctrl.TemporarilyHideForCapture()
	restoreB()
	app.Settle()
	if !ctrl.IsVisible() {
		t.Fatal("C12: timed-out TemporarilyHideForCapture queued hide was not cancelled by early restore (Case B)")
	}
}
