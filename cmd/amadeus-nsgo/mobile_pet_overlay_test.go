package main

import (
	"context"
	"encoding/json"
	"math"
	"strings"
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
	const (
		screenW      = core.Points(390)
		screenH      = core.Points(844)
		w            = mobileOverlayPhoneW     // 112
		h            = mobileOverlayPhoneH     // 194
		margin       = mobileOverlayEdgeMargin // 8
		topMargin    = mobileOverlayTopMargin
		bottomMargin = mobileOverlayBottomMargin
		maxX         = screenW - w - margin // 268
		maxY         = screenH - h - bottomMargin
	)

	// clampMobileOverlayX clamps out-of-bounds values to safe horizontal margins
	// while keeping any in-bounds value (including near-edge values) untouched.
	if got := clampMobileOverlayX(-40, w, screenW, margin); got != margin {
		t.Fatalf("clamp left OOB = %v, want %v", got, margin)
	}
	if got := clampMobileOverlayX(20, w, screenW, margin); got != 20 {
		t.Fatalf("clamp near-left = %v, want 20", got)
	}
	if got := clampMobileOverlayX(140, w, screenW, margin); got != 140 {
		t.Fatalf("clamp middle = %v, want 140", got)
	}
	if got := clampMobileOverlayX(250, w, screenW, margin); got != 250 {
		t.Fatalf("clamp near-right = %v, want 250", got)
	}
	if got := clampMobileOverlayX(500, w, screenW, margin); got != maxX {
		t.Fatalf("clamp right OOB = %v, want %v", got, maxX)
	}
	if got := clampMobileOverlayX(100, w, 100, margin); got != margin {
		t.Fatalf("clamp narrow screen = %v, want %v", got, margin)
	}
	if got := clampMobileOverlayX(-10, w, 0, margin); got != margin {
		t.Fatalf("clamp unknown screen left = %v, want %v", got, margin)
	}
	if got := clampMobileOverlayX(150, w, 0, margin); got != 150 {
		t.Fatalf("clamp unknown screen free = %v, want 150", got)
	}

	// snapMobileOverlayX: middle positions stay free (no forced edge snap).
	for _, freeX := range []core.Points{
		margin + mobileOverlayEdgeSnapThreshold + 1, // just outside left snap zone
		60,
		140,
		220,
		maxX - mobileOverlayEdgeSnapThreshold - 1, // just outside right snap zone
	} {
		if got := snapMobileOverlayX(freeX, w, screenW, margin); got != freeX {
			t.Fatalf("free middle snap(%v) = %v, want %v", freeX, got, freeX)
		}
	}

	// Positions within <= 32pt of left safe edge snap to left margin.
	for _, nearLeft := range []core.Points{
		margin,
		20,
		margin + mobileOverlayEdgeSnapThreshold, // 40: exact threshold
	} {
		if got := snapMobileOverlayX(nearLeft, w, screenW, margin); got != margin {
			t.Fatalf("left snap(%v) = %v, want %v", nearLeft, got, margin)
		}
	}

	// Positions within <= 32pt of right safe edge snap to maxX.
	for _, nearRight := range []core.Points{
		maxX - mobileOverlayEdgeSnapThreshold, // exact threshold
		maxX - 10,
		maxX,
	} {
		if got := snapMobileOverlayX(nearRight, w, screenW, margin); got != maxX {
			t.Fatalf("right snap(%v) = %v, want %v", nearRight, got, maxX)
		}
	}

	// Out-of-bounds values clamp to safe margins.
	if got := snapMobileOverlayX(-50, w, screenW, margin); got != margin {
		t.Fatalf("left OOB snap = %v, want %v", got, margin)
	}
	if got := snapMobileOverlayX(500, w, screenW, margin); got != maxX {
		t.Fatalf("right OOB snap = %v, want %v", got, maxX)
	}

	// Narrow screen where left/right snap zones overlap snaps to the closer edge.
	if got := snapMobileOverlayX(15, w, 160, margin); got != margin {
		t.Fatalf("narrow overlap closer-left snap = %v, want %v", got, margin)
	}
	if got := snapMobileOverlayX(30, w, 160, margin); got != 160-w-margin {
		t.Fatalf("narrow overlap closer-right snap = %v, want %v", got, 160-w-margin)
	}

	// Y clamped within safe vertical margins, middle untouched.
	if got := clampMobileOverlayY(topMargin-1, h, screenH, topMargin, bottomMargin); got != topMargin {
		t.Fatalf("top clamp = %v, want %v", got, topMargin)
	}
	if got := clampMobileOverlayY(300, h, screenH, topMargin, bottomMargin); got != 300 {
		t.Fatalf("middle Y = %v, want 300", got)
	}
	if got := clampMobileOverlayY(800, h, screenH, topMargin, bottomMargin); got != maxY {
		t.Fatalf("bottom clamp = %v, want %v", got, maxY)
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

	// 1. Show opens the red phone frame as the only overlay style (112x194).
	st := runControl(host.PetControlRequest{Action: host.PetControlActionShow})
	if !st.Supported || !st.Visible || st.Mode != "overlay" || st.Style != mobileOverlayStylePhone {
		t.Fatalf("unexpected initial show status: %+v", st)
	}
	if app.Overlay == nil || app.Overlay.Closed || !app.Overlay.Visible {
		t.Fatalf("expected live nsgotest overlay, got %+v", app.Overlay)
	}
	if app.Overlay.Frame.Width != mobileOverlayPhoneW || app.Overlay.Frame.Height != mobileOverlayPhoneH {
		t.Fatalf("phone frame = %+v, want %vx%v", app.Overlay.Frame, mobileOverlayPhoneW, mobileOverlayPhoneH)
	}

	attached := true
	st = runControl(host.PetControlRequest{Action: host.PetControlActionShow, Passive: &attached, ClickThroughLocked: &attached})
	if st.Passive || app.Overlay.Passive || !st.Visible {
		t.Fatal("show must not implicitly enable passive mode")
	}

	// 2. Legacy "frameless" style requests migrate to the phone frame.
	framelessStyle := "frameless"
	st = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Style: &framelessStyle})
	if st.Style != mobileOverlayStylePhone {
		t.Fatalf("legacy style = %q, want phone", st.Style)
	}
	if app.Overlay.Frame.Width != mobileOverlayPhoneW || app.Overlay.Frame.Height != mobileOverlayPhoneH {
		t.Fatalf("phone frame after style update = %+v, want %vx%v", app.Overlay.Frame, mobileOverlayPhoneW, mobileOverlayPhoneH)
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

	// The red phone frame renders the portrait and its independent More target.
	app.Find("id:mobile-pet-phone")
	app.Find("id:mobile-pet-phone-bezel")
	for _, id := range []string{"mobile-pet-capsule", "mobile-pet-open-chat", "mobile-pet-phone-realtime", "mobile-pet-look-btn"} {
		if app.Query("id:"+id) != nil {
			t.Fatalf("retired direct key %s", id)
		}
	}
	more := app.Find("id:mobile-pet-menu-btn")
	if more.Frame.Size.Height < 48 || more.Frame.Size.Width < 48 {
		t.Fatalf("more target %+v", more.Frame)
	}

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

	// Opening menu button mounts menu; there is no style switch entry any more
	// because the phone frame is the only overlay style.
	app.Press("id:mobile-pet-menu-btn")
	app.Find("id:mobile-pet-menu")
	if app.Query("id:mobile-pet-menu-style") != nil {
		t.Fatal("style switch entry must be removed")
	}
	if app.Query("id:mobile-pet-phone") != nil {
		t.Fatal("menu must own its touches")
	}

	// Tapping open-chat from menu brings main app to /chat and shrinks overlay back.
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

	// Toggle (legacy) styles/mute/temporarily-hide on engine while background readers run.
	for i := range 6 {
		style := mobileOverlayStylePhone
		if i%2 == 1 {
			style = "frameless"
		}
		_ = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Style: &style})
		app.Post(func() {
			ctrl.SetMutedOnEngine(i%2 == 0)
		})
		app.Settle()
	}

	// C13: Open menu (expands to 156x252) -> openMainChatOnEngine shrinks back to base size.
	app.Post(func() {
		ctrl.SetPassiveOnEngine(false)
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

	// A timeout cancels queued work even when the caller has not yet restored.
	restoreA, err := ctrl.hideForCapture(context.Background())
	app.Settle()
	if err == nil || !ctrl.IsVisible() {
		t.Fatal("late hide must fail closed and leave the window visible")
	}
	restoreA()
	app.Settle()
	if !ctrl.IsVisible() {
		t.Fatal("C12: timed-out TemporarilyHideForCapture restore left overlay permanently hidden (Case A)")
	}

	// Case B: TemporarilyHideForCapture times out AND caller invokes restore BEFORE
	// the queued hide ever reaches the engine -> queued hide MUST be cancelled so
	// overlay stays visible.
	restoreB, _ := ctrl.hideForCapture(context.Background())
	restoreB()
	app.Settle()
	if !ctrl.IsVisible() {
		t.Fatal("C12: timed-out TemporarilyHideForCapture queued hide was not cancelled by early restore (Case B)")
	}
}

func TestMobileOverlayPanelPlacementAvoidsSoftKeyboard(t *testing.T) {
	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx})
		return core.View{}
	}, nsgotest.Environment(androidOverlayEnv(390, 844)))
	app.Post(func() {
		ctrl.panelOpenSig.Set(true)
		ctrl.updatePanelAnchorOnEngine(268, 520, 112)
		area := overlayArea{width: 390, height: 844}
		right := ctrl.requestedFrame(area, 300)
		if right.X != 390-mobileOverlayPanelW-8 || right.Y+right.Height > 844-300-8 || right.Height != mobileOverlayPanelH {
			t.Fatalf("right / IME: %+v", right)
		}
		ctrl.updatePanelAnchorOnEngine(1, 1, 112)
		left := ctrl.requestedFrame(area, 0)
		if left.X != 8 || left.Y != 8 {
			t.Fatalf("left: %+v", left)
		}
		small := ctrl.requestedFrame(overlayArea{width: 220, height: 420}, 130)
		if small.Width != 204 || small.Height != 274 || small.Y != 8 {
			t.Fatalf("compressed: %+v", small)
		}
	})
	app.Settle()
}

func TestMobileOverlayPanelInteractiveFlowIMEAndBackPress(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var mu sync.Mutex
	var events []map[string]any
	var shownMainCount int
	var navHistory []string
	var lookCount int
	var hub *StageStateHub
	var ctrl *mobilePetOverlayController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope:      cx,
			WebFS:      webFS,
			Hub:        hub,
			ShowMain:   func() { shownMainCount++ },
			NavigateTo: func(p string) { navHistory = append(navHistory, p) },
			OnLookOnce: func() { lookCount++ },
			EmitEvent: func(ev string, data any) {
				if m, ok := data.(map[string]any); ok {
					cp := map[string]any{"event": ev}
					for k, v := range m {
						cp[k] = v
					}
					mu.Lock()
					events = append(events, cp)
					mu.Unlock()
				}
			},
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(mobileOverlayPanelW, mobileOverlayPanelH))

	// 1. Tap the phone expands the interactive panel with all controls.
	app.Find("id:mobile-pet-phone")
	app.Press("id:mobile-pet-phone")
	app.Find("id:mobile-pet-panel")
	app.Find("id:mobile-pet-panel-input")
	app.Find("id:mobile-pet-panel-send")
	app.Find("id:mobile-pet-panel-realtime")
	app.Find("id:mobile-pet-panel-look")
	if got := app.Find("id:mobile-pet-panel-realtime").Props.Label; got != "通话" {
		t.Fatalf("realtime button label = %q, want 实时通话", got)
	}
	if got := app.Find("id:mobile-pet-panel-look").Props.Label; got != "截屏说话" {
		t.Fatalf("look button label = %q, want 截屏说话", got)
	}
	if got := app.Find("id:mobile-pet-panel-permissions").Props.Label; got != "权限与功能" {
		t.Fatalf("permissions button label = %q, want 权限与功能", got)
	}
	app.Find("id:mobile-pet-panel-collapse")

	// 2. Empty / whitespace input does not send.
	app.Type("id:mobile-pet-panel-input", "   ")
	app.Press("id:mobile-pet-panel-send")
	mu.Lock()
	emptyCount := len(events)
	mu.Unlock()
	if emptyCount != 0 {
		t.Fatalf("whitespace submit must not emit event, got %+v", events)
	}

	// 3. Normal text send emits pet.quickAction(sendText, source=overlay), clears draft, shows waiting status.
	app.Clear("id:mobile-pet-panel-input")
	app.Type("id:mobile-pet-panel-input", "今天的实验还顺利吗")
	app.Press("id:mobile-pet-panel-send")
	mu.Lock()
	var sendEv map[string]any
	for _, ev := range events {
		if ev["event"] == "pet.quickAction" && ev["action"] == "sendText" {
			sendEv = ev
		}
	}
	mu.Unlock()
	if sendEv == nil || sendEv["text"] != "今天的实验还顺利吗" || sendEv["source"] != "overlay" {
		t.Fatalf("expected sendText overlay event, got %+v", events)
	}
	if gotDraft := ctrl.draftSig.GetUntracked(); gotDraft != "" {
		t.Fatalf("draft not cleared after send: %q", gotDraft)
	}
	app.Find("id:mobile-pet-panel-last-user")
	app.Find("text:你：今天的实验还顺利吗")
	if got := app.Find("id:mobile-pet-panel-status").Text; got != "正在回应…" {
		t.Fatalf("panel status = %q, want 正在回应…", got)
	}
	if got := app.Find("id:mobile-pet-panel-reply-text").Text; got != "正在回应…" {
		t.Fatalf("panel reply = %q, want 正在回应…", got)
	}

	// 4. Reply from StageStateHub clears waiting state and shows reply inside panel.
	reply := "才刚把时间机器参数调稳呢。"
	speaking := true
	hub.ApplyPatch(host.StageStatePayload{
		Expression: "happy",
		Speaking:   &speaking,
		Subtitle:   &reply,
	})
	app.Settle()
	if ctrl.sendingSig.GetUntracked() {
		t.Fatal("expected sendingSig to clear after hub subtitle arrived")
	}
	app.Find("text:才刚把时间机器参数调稳呢。")

	// 5. IME composition guard: pressing Send while composing does NOT misfire until composition commits.
	mu.Lock()
	events = nil
	mu.Unlock()
	app.Compose("id:mobile-pet-panel-input", "nihao")
	app.Press("id:mobile-pet-panel-send")
	mu.Lock()
	midComposeLen := len(events)
	mu.Unlock()
	if midComposeLen != 0 {
		t.Fatalf("must not emit sendText while IME is composing, got %+v", events)
	}
	app.Commit("id:mobile-pet-panel-input", "你好红莉栖")
	mu.Lock()
	gotCommitted := len(events) == 1 &&
		events[0]["event"] == "pet.quickAction" &&
		events[0]["action"] == "sendText" &&
		events[0]["text"] == "你好红莉栖" &&
		events[0]["source"] == "overlay"
	mu.Unlock()
	if !gotCommitted {
		t.Fatalf("expected deferred IME commit to emit sendText, got %+v", events)
	}

	// 6. Error bubble pushed from frontend via Control(bubble, emotion=error) renders inside panel even when muted.
	app.Post(func() { ctrl.SetMutedOnEngine(true) })
	app.Settle()
	errText := "请先登录后再与红莉栖对话"
	errEmo := "error"
	errCh := make(chan error, 1)
	go func() {
		_, e := ctrl.Control(host.PetControlRequest{
			Action:  host.PetControlActionBubble,
			Text:    &errText,
			Emotion: &errEmo,
		})
		errCh <- e
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.Settle()
		select {
		case e := <-errCh:
			if e != nil {
				t.Fatalf("Control(bubble) err: %v", e)
			}
			goto bubbleDone
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Fatal("Control(bubble) timed out")
bubbleDone:
	if ctrl.draftSig.GetUntracked() != "你好红莉栖" {
		t.Fatal("send failure lost committed draft")
	}
	app.Find("id:mobile-pet-panel-error")
	app.Find("text:请先登录后再与红莉栖对话")

	// 7.「截屏说话」button invokes existing L1 onLookOnce callback, honors busy state, and displays commentary.
	app.Press("id:mobile-pet-panel-look")
	if lookCount != 1 {
		t.Fatalf("lookCount = %d, want 1", lookCount)
	}
	ctrl.SetLookBusy(true)
	app.Settle()
	if got := app.Find("id:mobile-pet-panel-look").Props.Label; got != "正在看画面…" {
		t.Fatalf("busy look button label = %q, want 正在看画面…", got)
	}
	if got := app.Find("id:mobile-pet-panel-status").Text; got != "正在看画面…" {
		t.Fatalf("busy panel status = %q, want 正在看画面…", got)
	}
	// Duplicate tap while busy is ignored.
	app.Press("id:mobile-pet-panel-look")
	if lookCount != 1 {
		t.Fatalf("busy look tap should be ignored, got lookCount=%d", lookCount)
	}
	ctrl.SetLookBusy(false)
	ctrl.ShowAlertBubble("你又在刷猫猫视频啊？", "happy", "", 6*time.Second, true, "/chat")
	app.Settle()
	app.Find("text:你又在刷猫猫视频啊？")

	// 8.「权限与功能」collapses panel and navigates to /permissions.
	app.Press("id:mobile-pet-panel-permissions")
	if app.Query("id:mobile-pet-panel") != nil {
		t.Fatal("expected panel to collapse after tapping 权限与功能")
	}
	app.Find("id:mobile-pet-phone")
	if len(navHistory) == 0 || navHistory[len(navHistory)-1] != "/permissions" {
		t.Fatalf("expected navigate(/permissions), got %v", navHistory)
	}

	// 9. Tapping portrait opens panel again;「实时通话」collapses panel, calls showMain + navigate(/voice) + startRealtime.
	app.Press("id:mobile-pet-phone")
	app.Find("id:mobile-pet-panel")
	mu.Lock()
	events = nil
	mu.Unlock()
	prevShown := shownMainCount
	ctrl.callHost = func(_ string, _ any, _ time.Duration, done func([]byte, error)) {
		done([]byte(`{"state":"ready"}`), nil)
	}
	app.Press("id:mobile-pet-panel-realtime")
	if app.Query("id:mobile-pet-panel") != nil {
		t.Fatal("expected panel to collapse after tapping 实时通话")
	}
	if shownMainCount != prevShown+1 {
		t.Fatalf("expected showMain to be called, count=%d prev=%d", shownMainCount, prevShown)
	}
	if len(navHistory) == 0 || navHistory[len(navHistory)-1] != "/voice" {
		t.Fatalf("expected navigate(/voice), got %v", navHistory)
	}
	mu.Lock()
	gotRealtime := false
	for _, ev := range events {
		if ev["event"] == "pet.quickAction" && ev["action"] == "startRealtime" {
			gotRealtime = true
		}
	}
	mu.Unlock()
	if !gotRealtime {
		t.Fatalf("expected pet.quickAction(startRealtime), got %+v", events)
	}

	// 10. Collapse button & Back press close panel and menu cleanly.
	app.Press("id:mobile-pet-phone")
	app.Find("id:mobile-pet-panel")
	app.Press("id:mobile-pet-panel-collapse")
	if app.Query("id:mobile-pet-panel") != nil {
		t.Fatal("collapse button did not close panel")
	}
	app.Find("id:mobile-pet-phone")

	app.Press("id:mobile-pet-phone")
	app.Find("id:mobile-pet-panel")
	app.Back()
	if app.Query("id:mobile-pet-panel") != nil {
		t.Fatal("Back press did not collapse open panel")
	}
	app.Find("id:mobile-pet-phone")

	// Back press also closes quick menu when menu is open.
	app.Press("id:mobile-pet-menu-btn")
	app.Find("id:mobile-pet-menu")
	app.Back()
	if app.Query("id:mobile-pet-menu") != nil {
		t.Fatal("Back press did not close open menu")
	}
}

func TestMobileOverlayFocusableTogglePassiveGuardBackAndRevokeReset(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	var mu sync.Mutex
	var activeEvents []bool
	var ctrl *mobilePetOverlayController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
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

	// 1. Initial show opens collapsed non-focusable overlay.
	st := runControl(host.PetControlRequest{Action: host.PetControlActionShow})
	if !st.Visible || app.Overlay == nil || app.Overlay.Closed {
		t.Fatalf("expected live overlay, status=%+v overlay=%+v", st, app.Overlay)
	}
	if app.Overlay.Focusable {
		t.Fatal("collapsed overlay must have Focusable=false")
	}

	// Clear active history after initial show; panel open/close/style/passive must never emit active=false.
	mu.Lock()
	activeEvents = nil
	mu.Unlock()

	// 2. Opening panel recreates overlay with Focusable=true and panel dimensions clamped near top.
	var openedPanel bool
	app.Post(func() { openedPanel = ctrl.openPanelOnEngine() })
	app.Settle()
	if !openedPanel {
		t.Fatal("expected openPanelOnEngine to succeed")
	}
	if app.Overlay == nil || app.Overlay.Closed || !app.Overlay.Focusable {
		t.Fatalf("expanded panel must set Focusable=true, got %+v", app.Overlay)
	}
	if app.Overlay.Frame.Width != mobileOverlayPanelW || app.Overlay.Frame.Height != mobileOverlayPanelH {
		t.Fatalf("expanded panel frame = %+v, want %vx%v", app.Overlay.Frame, mobileOverlayPanelW, mobileOverlayPanelH)
	}
	if app.Overlay.Frame.Y+app.Overlay.Frame.Height > 844-mobileOverlayBottomMargin {
		t.Fatalf("expanded panel Y = %v, expected clamped near top to avoid IME", app.Overlay.Frame.Y)
	}

	// 3. Updating style while panel is open preserves panel size and Focusable=true.
	phoneStyle := mobileOverlayStylePhone
	st = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Style: &phoneStyle})
	if st.Style != mobileOverlayStylePhone || !app.Overlay.Focusable || app.Overlay.Frame.Width != mobileOverlayPanelW {
		t.Fatalf("style update while panel open broke panel state: st=%+v overlay=%+v", st, app.Overlay)
	}

	// 4. TriggerBack on the real overlay surface collapses panel and restores Focusable=false + phone base size!
	app.Post(func() {
		ctrl.mu.RLock()
		w := ctrl.win
		ctrl.mu.RUnlock()
		if w != nil && w.Scope() != nil {
			core.TriggerBack(w.Scope())
		}
	})
	app.Settle()
	if ctrl.panelOpenSig.GetUntracked() {
		t.Fatal("TriggerBack on live overlay did not collapse panel")
	}
	if app.Overlay == nil || app.Overlay.Closed || app.Overlay.Focusable {
		t.Fatalf("collapsed overlay after Back must restore Focusable=false, got %+v", app.Overlay)
	}
	if app.Overlay.Frame.Width != mobileOverlayPhoneW || app.Overlay.Frame.Height != mobileOverlayPhoneH {
		t.Fatalf("collapsed frame = %+v, want phone %vx%v", app.Overlay.Frame, mobileOverlayPhoneW, mobileOverlayPhoneH)
	}

	// 5. Enabling Passive while panel is open collapses panel and keeps Focusable=false without emitting active=false.
	app.Post(func() { ctrl.openPanelOnEngine() })
	app.Settle()
	if !app.Overlay.Focusable {
		t.Fatal("expected Focusable=true before passive toggle")
	}
	passiveOn := true
	st = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Passive: &passiveOn})
	if !st.Passive || !st.Visible || app.Overlay.Focusable || !app.Overlay.Passive {
		t.Fatalf("passive toggle must collapse panel and keep Focusable=false: st=%+v overlay=%+v", st, app.Overlay)
	}
	if ctrl.panelOpenSig.GetUntracked() {
		t.Fatal("panelOpenSig must be false when Passive=true")
	}

	// 6. Attempting to open panel under Passive=true is refused and sets a helpful bubble.
	app.Post(func() { openedPanel = ctrl.openPanelOnEngine() })
	app.Settle()
	if openedPanel || ctrl.panelOpenSig.GetUntracked() || app.Overlay.Focusable {
		t.Fatalf("Passive=true must forbid expanding panel, opened=%v overlay=%+v", openedPanel, app.Overlay)
	}
	if !ctrl.localBubbleForcedSig.GetUntracked() || ctrl.localBubbleSig.GetUntracked() == "" {
		t.Fatal("expected forced hint bubble when panel open is blocked by Passive mode")
	}

	// Assert active=false was NEVER emitted during any panel/style/passive reopen.
	mu.Lock()
	for _, ev := range activeEvents {
		if !ev {
			mu.Unlock()
			t.Fatalf("panel/style/passive transitions must not emit active=false (would kill L1 projection): %v", activeEvents)
		}
	}
	mu.Unlock()

	// 7. Revoking overlay permission while panel is open resets panel/menu/draft/error state cleanly.
	passiveOff := false
	_ = runControl(host.PetControlRequest{Action: host.PetControlActionUpdate, Passive: &passiveOff})
	app.Post(func() {
		ctrl.openPanelOnEngine()
		ctrl.draftSig.Set("未发送的草稿")
		ctrl.panelErrorSig.Set("临时错误")
	})
	app.Settle()
	if !ctrl.panelOpenSig.GetUntracked() || !app.Overlay.Focusable {
		t.Fatal("expected panel open before permission revoke")
	}
	app.RevokeOverlayPermission()
	if ctrl.panelOpenSig.GetUntracked() || ctrl.menuOpenSig.GetUntracked() || ctrl.draftSig.GetUntracked() != "" || ctrl.panelErrorSig.GetUntracked() != "" {
		t.Fatalf("revoke must reset panel/menu/draft/error, got panel=%v menu=%v draft=%q err=%q",
			ctrl.panelOpenSig.GetUntracked(), ctrl.menuOpenSig.GetUntracked(), ctrl.draftSig.GetUntracked(), ctrl.panelErrorSig.GetUntracked())
	}
}

func androidOverlayEnv(screenW, screenH core.Points) core.Environment {
	bounds := core.Bounds{Size: core.Size{Width: screenW, Height: screenH}}
	return core.Environment{
		OS:        core.OSAndroid,
		DisplayID: "main",
		Displays: []core.DisplayInfo{
			{
				ID:           "main",
				Main:         true,
				Frame:        bounds,
				VisibleFrame: bounds,
			},
		},
	}
}

func readStoredMobileOverlayPrefs(t *testing.T, app *nsgotest.App) mobileOverlayPrefs {
	t.Helper()
	raw, ok := app.Storage().GetItem(mobileOverlayPrefsStorageKey)
	if !ok || raw == "" {
		t.Fatalf("storage missing key %q", mobileOverlayPrefsStorageKey)
	}
	var prefs mobileOverlayPrefs
	if err := json.Unmarshal([]byte(raw), &prefs); err != nil {
		t.Fatalf("unmarshal stored prefs %q: %v", raw, err)
	}
	return prefs
}

func setFrameRequestsSince(reqs []nsgotest.WindowRequest, start int) []core.WindowFrame {
	var out []core.WindowFrame
	for _, r := range reqs[start:] {
		if r.Action == nsgotest.WindowSetFrame {
			out = append(out, r.Frame)
		}
	}
	return out
}

func approxPoints(a, b core.Points) bool {
	return math.Abs(float64(a-b)) <= 0.5
}

func assertFrameWithinSafeArea(t *testing.T, label string, f core.WindowFrame, screenW, screenH core.Points) {
	t.Helper()
	minX := mobileOverlayEdgeMargin
	maxX := screenW - f.Width - mobileOverlayEdgeMargin
	if maxX < minX {
		maxX = minX
	}
	minY := mobileOverlayTopMargin
	maxY := screenH - f.Height - mobileOverlayBottomMargin
	if maxY < minY {
		maxY = minY
	}
	if f.X < minX || f.X > maxX {
		t.Fatalf("%s: X=%v outside safe horizontal range [%v, %v] (frame=%+v)", label, f.X, minX, maxX, f)
	}
	if f.Y < minY || f.Y > maxY {
		t.Fatalf("%s: Y=%v outside safe vertical range [%v, %v] (frame=%+v)", label, f.Y, minY, maxY, f)
	}
}

func TestMobileOverlayDragFreePositionEdgeSnapAndSafeClamp(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	const (
		screenW = core.Points(390)
		screenH = core.Points(844)
		w       = mobileOverlayPhoneW     // 114
		h       = mobileOverlayPhoneH     // 172
		minX    = mobileOverlayEdgeMargin // 8
		maxX    = screenW - w - minX      // 268
		minY    = mobileOverlayTopMargin  // 48
		maxY    = screenH - h - mobileOverlayBottomMargin
	)

	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
			Hub:   hub,
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(androidOverlayEnv(screenW, screenH)), nsgotest.Size(w, h))

	defaultY := clampMobileOverlayY(screenH*0.56-h/2, h, screenH, minY, mobileOverlayBottomMargin)

	// 1. Free drag sprite into screen middle: keeps free horizontal coordinate (non-edge, in safe bounds).
	before := len(app.Window)
	app.Drag("id:mobile-pet-phone", core.Point{X: -120, Y: -80})
	frames := setFrameRequestsSince(app.Window, before)
	if len(frames) == 0 {
		t.Fatal("expected WindowSetFrame requests during free drag")
	}
	for i, f := range frames {
		assertFrameWithinSafeArea(t, "free-drag step", f, screenW, screenH)
		if f.Width != w || f.Height != h {
			t.Fatalf("free-drag step %d size = %vx%v, want %vx%v", i, f.Width, f.Height, w, h)
		}
	}
	wantMidX := maxX - 120 // 148
	wantMidY := defaultY - 80
	last := frames[len(frames)-1]
	if !approxPoints(last.X, wantMidX) || !approxPoints(last.Y, wantMidY) {
		t.Fatalf("free drag final frame = (%v, %v), want (%v, %v)", last.X, last.Y, wantMidX, wantMidY)
	}
	if last.X <= minX+mobileOverlayEdgeSnapThreshold || last.X >= maxX-mobileOverlayEdgeSnapThreshold {
		t.Fatalf("free drag should remain in middle zone, not edge-snapped: X=%v", last.X)
	}

	// Saved prefs carry HasPosition=true and the free coordinate; reopening a real overlay restores it without snapping.
	savedMid := readStoredMobileOverlayPrefs(t, app)
	if !savedMid.HasPosition || !approxPoints(core.Points(savedMid.X), wantMidX) || !approxPoints(core.Points(savedMid.Y), wantMidY) {
		t.Fatalf("stored prefs after free drag = %+v, want HasPosition=true (%v, %v)", savedMid, wantMidX, wantMidY)
	}
	savedMid.Enabled = true
	rawMid, err := json.Marshal(savedMid)
	if err != nil {
		t.Fatalf("marshal savedMid: %v", err)
	}
	var restoredScope *core.Scope
	restoreApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		restoredScope = cx
		return core.View{Children: []core.Node{core.Text{Content: "host"}}}
	}, nsgotest.Environment(androidOverlayEnv(screenW, screenH)), nsgotest.Size(screenW, screenH),
		nsgotest.Storage(map[string]string{mobileOverlayPrefsStorageKey: string(rawMid)}))
	restoreApp.OverlayPermission = core.OverlayGranted
	restoreApp.Post(func() {
		newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: restoredScope,
			WebFS: webFS,
		})
	})
	restoreApp.Settle()
	if restoreApp.Overlay == nil || restoreApp.Overlay.Closed || !restoreApp.Overlay.Visible {
		t.Fatalf("expected restored live overlay, got %+v", restoreApp.Overlay)
	}
	if !approxPoints(restoreApp.Overlay.Frame.X, wantMidX) || !approxPoints(restoreApp.Overlay.Frame.Y, wantMidY) {
		t.Fatalf("restored Overlay.Frame = (%v, %v), want free position (%v, %v)",
			restoreApp.Overlay.Frame.X, restoreApp.Overlay.Frame.Y, wantMidX, wantMidY)
	}

	// 2. Drag root near left edge (within <= 32pt threshold): snaps cleanly to left edgeMargin.
	before = len(app.Window)
	app.Drag("id:mobile-pet-phone", core.Point{X: -125, Y: 0}) // 148 - 125 = 23 (distLeft=15 <= 32)
	frames = setFrameRequestsSince(app.Window, before)
	if len(frames) == 0 {
		t.Fatal("expected WindowSetFrame requests during near-left drag")
	}
	last = frames[len(frames)-1]
	if last.X != minX {
		t.Fatalf("near-left drag final X = %v, want snapped %v", last.X, minX)
	}
	savedLeft := readStoredMobileOverlayPrefs(t, app)
	if !savedLeft.HasPosition || core.Points(savedLeft.X) != minX {
		t.Fatalf("stored prefs after left snap = %+v, want X=%v", savedLeft, minX)
	}

	// 3. Drag near right edge (within <= 32pt threshold): snaps cleanly to maxX.
	before = len(app.Window)
	app.Drag("id:mobile-pet-phone", core.Point{X: 245, Y: 0}) // 8 + 245 = 253 (distRight=15 <= 32)
	frames = setFrameRequestsSince(app.Window, before)
	if len(frames) == 0 {
		t.Fatal("expected WindowSetFrame requests during near-right drag")
	}
	last = frames[len(frames)-1]
	if last.X != maxX {
		t.Fatalf("near-right drag final X = %v, want snapped %v", last.X, maxX)
	}
	savedRight := readStoredMobileOverlayPrefs(t, app)
	if !savedRight.HasPosition || core.Points(savedRight.X) != maxX {
		t.Fatalf("stored prefs after right snap = %+v, want X=%v", savedRight, maxX)
	}

	// 4. Huge out-of-bounds drag toward top-left: every real-time step and final frame clamp to [minX, maxX] x [minY, maxY].
	before = len(app.Window)
	app.Drag("id:mobile-pet-phone", core.Point{X: -900, Y: -900})
	frames = setFrameRequestsSince(app.Window, before)
	if len(frames) == 0 {
		t.Fatal("expected WindowSetFrame requests during huge top-left drag")
	}
	for _, f := range frames {
		assertFrameWithinSafeArea(t, "huge top-left drag", f, screenW, screenH)
	}
	last = frames[len(frames)-1]
	if last.X != minX || last.Y != minY {
		t.Fatalf("huge top-left drag final = (%v, %v), want (%v, %v)", last.X, last.Y, minX, minY)
	}

	// 5. Huge out-of-bounds drag toward bottom-right: every real-time step and final frame clamp safely.
	before = len(app.Window)
	app.Drag("id:mobile-pet-phone", core.Point{X: 900, Y: 900})
	frames = setFrameRequestsSince(app.Window, before)
	if len(frames) == 0 {
		t.Fatal("expected WindowSetFrame requests during huge bottom-right drag")
	}
	for _, f := range frames {
		assertFrameWithinSafeArea(t, "huge bottom-right drag", f, screenW, screenH)
	}
	last = frames[len(frames)-1]
	if last.X != maxX || last.Y != maxY {
		t.Fatalf("huge bottom-right drag final = (%v, %v), want (%v, %v)", last.X, last.Y, maxX, maxY)
	}
}

func TestMobileOverlayPositionPrefsSaveRestoreAndRotationClamp(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	const (
		screenW = core.Points(390)
		screenH = core.Points(844)
		w       = mobileOverlayPhoneW     // 114
		h       = mobileOverlayPhoneH     // 172
		minX    = mobileOverlayEdgeMargin // 8
		maxX    = screenW - w - minX      // 268
		minY    = mobileOverlayTopMargin  // 48
		maxY    = screenH - h - mobileOverlayBottomMargin
	)

	startWithSeededPrefs := func(t *testing.T, prefs mobileOverlayPrefs) (*nsgotest.App, *mobilePetOverlayController) {
		t.Helper()
		raw, err := json.Marshal(prefs)
		if err != nil {
			t.Fatalf("marshal prefs: %v", err)
		}
		var rootScope *core.Scope
		var ctrl *mobilePetOverlayController
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			rootScope = cx
			return core.View{Children: []core.Node{core.Text{Content: "root"}}}
		}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(screenW, screenH),
			nsgotest.Storage(map[string]string{mobileOverlayPrefsStorageKey: string(raw)}))
		app.OverlayPermission = core.OverlayGranted
		app.Post(func() {
			ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
				Scope: rootScope,
				WebFS: webFS,
			})
		})
		app.Settle()
		return app, ctrl
	}

	// 1. Seeded free middle position restores exact coordinates without forcing edge snap.
	t.Run("restore_free_middle_without_snap", func(t *testing.T) {
		p := defaultMobileOverlayPrefs()
		p.Enabled = true
		p.HasPosition = true
		p.X = 132
		p.Y = 280
		app, _ := startWithSeededPrefs(t, p)
		if app.Overlay == nil || app.Overlay.Closed || !app.Overlay.Visible {
			t.Fatalf("expected live overlay, got %+v", app.Overlay)
		}
		if app.Overlay.Frame.X != 132 || app.Overlay.Frame.Y != 280 {
			t.Fatalf("Overlay.Frame = (%v, %v), want free (132, 280)", app.Overlay.Frame.X, app.Overlay.Frame.Y)
		}
		if app.Overlay.Frame.Width != w || app.Overlay.Frame.Height != h {
			t.Fatalf("Overlay.Frame size = %vx%v, want %vx%v", app.Overlay.Frame.Width, app.Overlay.Frame.Height, w, h)
		}
	})

	// 2. Seeded near-edge position is clamped only (not force-snapped on restore).
	t.Run("restore_near_edge_not_force_snapped", func(t *testing.T) {
		p := defaultMobileOverlayPrefs()
		p.Enabled = true
		p.HasPosition = true
		p.X = 24 // within 32pt of left edge, but startup restore must clamp without forcing snap
		p.Y = 200
		app, _ := startWithSeededPrefs(t, p)
		if app.Overlay == nil || app.Overlay.Closed {
			t.Fatalf("expected live overlay, got %+v", app.Overlay)
		}
		if app.Overlay.Frame.X != 24 || app.Overlay.Frame.Y != 200 {
			t.Fatalf("Overlay.Frame = (%v, %v), want unclamped-free (24, 200)", app.Overlay.Frame.X, app.Overlay.Frame.Y)
		}
	})

	// 3. Seeded out-of-bounds coordinates clamp into safe margins on startup.
	t.Run("restore_out_of_bounds_clamps", func(t *testing.T) {
		pHigh := defaultMobileOverlayPrefs()
		pHigh.Enabled = true
		pHigh.HasPosition = true
		pHigh.X = 900
		pHigh.Y = 950
		appHigh, _ := startWithSeededPrefs(t, pHigh)
		if appHigh.Overlay == nil || appHigh.Overlay.Closed {
			t.Fatalf("expected live overlay, got %+v", appHigh.Overlay)
		}
		if appHigh.Overlay.Frame.X != maxX || appHigh.Overlay.Frame.Y != maxY {
			t.Fatalf("high OOB restore Overlay.Frame = (%v, %v), want (%v, %v)",
				appHigh.Overlay.Frame.X, appHigh.Overlay.Frame.Y, maxX, maxY)
		}

		pLow := defaultMobileOverlayPrefs()
		pLow.Enabled = true
		pLow.HasPosition = true
		pLow.X = -120
		pLow.Y = -10
		appLow, _ := startWithSeededPrefs(t, pLow)
		if appLow.Overlay == nil || appLow.Overlay.Closed {
			t.Fatalf("expected live overlay, got %+v", appLow.Overlay)
		}
		if appLow.Overlay.Frame.X != minX || appLow.Overlay.Frame.Y != minY {
			t.Fatalf("low OOB restore Overlay.Frame = (%v, %v), want (%v, %v)",
				appLow.Overlay.Frame.X, appLow.Overlay.Frame.Y, minX, minY)
		}
	})

	// 4. Screen rotation / resize re-clamps live overlay into the rotated safe area.
	t.Run("rotation_reclamps_live_overlay", func(t *testing.T) {
		p := defaultMobileOverlayPrefs()
		p.Enabled = true
		p.HasPosition = true
		p.X = 132
		p.Y = 520
		app, _ := startWithSeededPrefs(t, p)
		if app.Overlay == nil || app.Overlay.Closed {
			t.Fatalf("expected live overlay, got %+v", app.Overlay)
		}
		if app.Overlay.Frame.X != 132 || app.Overlay.Frame.Y != 520 {
			t.Fatalf("initial Overlay.Frame = (%v, %v), want (132, 520)", app.Overlay.Frame.X, app.Overlay.Frame.Y)
		}

		// Rotate from 390x844 portrait to 844x390 landscape.
		app.Resize(844, 390)
		p0 := overlayArea{width: 390, height: 844}
		p1 := overlayArea{width: 844, height: 390}
		mapped := p1.restore(p0.anchor(core.WindowFrame{X: 132, Y: 520, Width: w, Height: h}), w, h)
		if !approxPoints(mapped.X, app.Overlay.Frame.X) || !approxPoints(mapped.Y, app.Overlay.Frame.Y) {
			t.Fatalf("rotated frame %+v want %+v", app.Overlay.Frame, mapped)
		}

	})
}

func TestMobileOverlayDragTapConflictAndPanelHeaderDragCollapse(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	const (
		screenW = core.Points(390)
		screenH = core.Points(844)
	)

	var shownMainCount int
	var navHistory []string
	var ctrl *mobilePetOverlayController
	clock := core.NewManualClock(time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC))

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope:      cx,
			WebFS:      webFS,
			Hub:        hub,
			ShowMain:   func() { shownMainCount++ },
			NavigateTo: func(p string) { navHistory = append(navHistory, p) },
			Now:        clock.Now,
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Clock(clock), nsgotest.Environment(androidOverlayEnv(screenW, screenH)),
		nsgotest.Size(mobileOverlayPanelW, mobileOverlayPanelH))

	// 1. Dragging sprite past slop (>8pt, e.g. 100pt+) moves overlay and saves prefs
	// without opening panel, menu, or main app.
	app.Drag("id:mobile-pet-phone", core.Point{X: -100, Y: -40})
	if ctrl.panelOpenSig.GetUntracked() {
		t.Fatal("dragging sprite must not expand panel")
	}
	if ctrl.menuOpenSig.GetUntracked() {
		t.Fatal("dragging sprite must not open menu")
	}
	if shownMainCount != 0 || len(navHistory) != 0 {
		t.Fatalf("dragging sprite must not open main app, got shownMain=%d nav=%v", shownMainCount, navHistory)
	}
	if app.Query("id:mobile-pet-panel") != nil || app.Query("id:mobile-pet-menu") != nil {
		t.Fatal("panel/menu views must remain unmounted after sprite drag")
	}
	savedSprite := readStoredMobileOverlayPrefs(t, app)
	wantSpriteX := screenW - mobileOverlayPhoneW - mobileOverlayEdgeMargin - 100 // 168
	if !savedSprite.HasPosition || !approxPoints(core.Points(savedSprite.X), wantSpriteX) {
		t.Fatalf("sprite drag prefs = %+v, want HasPosition=true X=%v", savedSprite, wantSpriteX)
	}

	// Stray release press/long-press without a fresh OnPressDown within cooldown are suppressed.
	rootView := app.Find("id:mobile-pet-phone")
	app.Report(nsgotest.Event{Kind: nsgotest.EventPress, ID: rootView.ID, Count: 1})
	app.Report(nsgotest.Event{Kind: nsgotest.EventLongPress, ID: rootView.ID})
	if ctrl.panelOpenSig.GetUntracked() || ctrl.menuOpenSig.GetUntracked() || shownMainCount != 0 {
		t.Fatalf("stray post-drag press/long-press must be suppressed: panel=%v menu=%v main=%d",
			ctrl.panelOpenSig.GetUntracked(), ctrl.menuOpenSig.GetUntracked(), shownMainCount)
	}

	// 2. A fresh tap on sprite expands the panel normally.
	app.Press("id:mobile-pet-phone")
	if !ctrl.panelOpenSig.GetUntracked() {
		t.Fatal("tapping sprite after drag did not open panel")
	}
	app.Find("id:mobile-pet-panel")
	app.Find("id:mobile-pet-panel-header")

	// 3. Dragging panel header moves panel, saves prefs, and does NOT collapse panel.
	before := len(app.Window)
	app.Drag("id:mobile-pet-panel-header", core.Point{X: -60, Y: 110})
	if !ctrl.panelOpenSig.GetUntracked() || app.Query("id:mobile-pet-panel") == nil {
		t.Fatal("dragging panel header must not collapse panel")
	}
	if shownMainCount != 0 {
		t.Fatalf("dragging panel header must not open main app, shownMain=%d", shownMainCount)
	}
	panelFrames := setFrameRequestsSince(app.Window, before)
	if len(panelFrames) == 0 {
		t.Fatal("expected WindowSetFrame requests when dragging panel header")
	}
	for _, f := range panelFrames {
		assertFrameWithinSafeArea(t, "panel header drag", f, screenW, screenH)
		if f.Width != mobileOverlayPanelW || f.Height != mobileOverlayPanelH {
			t.Fatalf("panel header drag size = %vx%v, want %vx%v", f.Width, f.Height, mobileOverlayPanelW, mobileOverlayPanelH)
		}
	}
	lastPanelFrame := panelFrames[len(panelFrames)-1]
	// Initial panel frame anchored from savedSprite (168, ~346.64) is X=142, Y=126.4;
	// dragging (-60, +110) lands at free middle X=82, Y=236.4.
	wantPanelX := screenW - mobileOverlayPanelW - mobileOverlayEdgeMargin - 60 // 82
	wantPanelY := screenH - mobileOverlayPanelH - mobileOverlayBottomMargin    // 236.4
	if !approxPoints(lastPanelFrame.X, wantPanelX) || !approxPoints(lastPanelFrame.Y, wantPanelY) {
		t.Fatalf("panel header drag final = (%v, %v), want (%v, %v)",
			lastPanelFrame.X, lastPanelFrame.Y, wantPanelX, wantPanelY)
	}
	savedPanel := readStoredMobileOverlayPrefs(t, app)
	if !savedPanel.HasPosition ||
		!approxPoints(core.Points(savedPanel.X), lastPanelFrame.X) ||
		!approxPoints(core.Points(savedPanel.Y), lastPanelFrame.Y) {
		t.Fatalf("panel header drag did not persist position: prefs=%+v frame=%+v", savedPanel, lastPanelFrame)
	}

	// Dragging on collapse is isolated from header pan
	// without firing collapse.
	before = len(app.Window)
	app.Drag("id:mobile-pet-panel-collapse", core.Point{X: -24, Y: 40})
	if !ctrl.panelOpenSig.GetUntracked() || app.Query("id:mobile-pet-panel") == nil {
		t.Fatal("dragging from collapse button inside panel header must not collapse panel")
	}
	if len(setFrameRequestsSince(app.Window, before)) != 0 {
		t.Fatal("collapse must not drag the window")
	}

	// Multi-step Pan on panel header to extreme bottom-right clamps safely and persists.
	before = len(app.Window)
	app.Pan("id:mobile-pet-panel-header", core.Point{X: 40, Y: 120}, core.Point{X: 600, Y: 700})
	if !ctrl.panelOpenSig.GetUntracked() {
		t.Fatal("panning panel header must not collapse panel")
	}
	panFrames := setFrameRequestsSince(app.Window, before)
	if len(panFrames) == 0 {
		t.Fatal("expected WindowSetFrame requests during panel header Pan")
	}
	for _, f := range panFrames {
		assertFrameWithinSafeArea(t, "panel header pan", f, screenW, screenH)
	}
	savedExtreme := readStoredMobileOverlayPrefs(t, app)
	wantPanelMaxX := screenW - mobileOverlayPanelW - mobileOverlayEdgeMargin   // 142
	wantPanelMaxY := screenH - mobileOverlayPanelH - mobileOverlayBottomMargin // 400
	if !savedExtreme.HasPosition ||
		!approxPoints(core.Points(savedExtreme.X), wantPanelMaxX) ||
		!approxPoints(core.Points(savedExtreme.Y), wantPanelMaxY) {
		t.Fatalf("extreme panel header pan prefs = %+v, want (%v, %v)", savedExtreme, wantPanelMaxX, wantPanelMaxY)
	}

	// 4. Tapping「收起」still collapses the panel cleanly.
	app.Press("id:mobile-pet-panel-collapse")
	if ctrl.panelOpenSig.GetUntracked() || app.Query("id:mobile-pet-panel") != nil {
		t.Fatal("tapping collapse button after header drag did not collapse panel")
	}
	app.Find("id:mobile-pet-phone")

	// 5. Verify real mobile.OpenOverlay frame after panel drag + collapse:
	// collapsed sprite frame preserves saved free position and clamps to sprite bounds.
	var hostCtrl *mobilePetOverlayController
	hostApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hostCtrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
		})
		return core.View{Children: []core.Node{core.Text{Content: "host"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(screenW, screenH))
	hostApp.OverlayPermission = core.OverlayGranted
	hostApp.Post(func() { hostCtrl.openOverlayOnEngine() })
	hostApp.Settle()

	verifyCollapseAt := func(label string, panelX, panelY, wantX, wantY core.Points) {
		t.Helper()
		hostApp.Post(func() {
			hostCtrl.openPanelOnEngine()
			hostCtrl.updatePanelAnchorOnEngine(panelX, panelY, mobileOverlayPanelW)
			hostCtrl.recordPositionOnEngine(float32(panelX), float32(panelY))
		})
		hostApp.Settle()
		if hostApp.Overlay == nil || hostApp.Overlay.Closed || !hostApp.Overlay.Focusable {
			t.Fatalf("%s: expected open focusable panel overlay, got %+v", label, hostApp.Overlay)
		}
		hostApp.Post(func() { hostCtrl.closePanelOnEngine() })
		hostApp.Settle()
		if hostApp.Overlay == nil || hostApp.Overlay.Closed || hostApp.Overlay.Focusable {
			t.Fatalf("%s: expected collapsed non-focusable overlay, got %+v", label, hostApp.Overlay)
		}
		got := hostApp.Overlay.Frame
		if got.Width != mobileOverlayPhoneW || got.Height != mobileOverlayPhoneH {
			t.Fatalf("%s: collapsed size = %vx%v, want %vx%v",
				label, got.Width, got.Height, mobileOverlayPhoneW, mobileOverlayPhoneH)
		}
		assertFrameWithinSafeArea(t, label, got, screenW, screenH)
		if !approxPoints(got.X, wantX) || !approxPoints(got.Y, wantY) {
			t.Fatalf("%s: collapsed Overlay.Frame = (%v, %v), want (%v, %v)", label, got.X, got.Y, wantX, wantY)
		}
	}

	// Free middle position from panel header drag survives collapse intact.
	verifyCollapseAt("collapse_middle", core.Points(savedPanel.X), core.Points(savedPanel.Y),
		core.Points(savedPanel.X), core.Points(savedPanel.Y))
	// Bottom-right panel drag position stays inside sprite safe bounds.
	verifyCollapseAt("collapse_bottom_right", core.Points(savedExtreme.X), core.Points(savedExtreme.Y),
		core.Points(savedExtreme.X), core.Points(savedExtreme.Y))
	// Out-of-bounds panel position (e.g. from wider landscape display) clamps cleanly to sprite bounds.
	verifyCollapseAt("collapse_clamped_oob", 350, 750,
		screenW-mobileOverlayPhoneW-mobileOverlayEdgeMargin,
		screenH-mobileOverlayPhoneH-mobileOverlayBottomMargin)
}

// The red phone frame must open the interactive panel from a single tap on the
// phone body, without any reaction cooldown swallowing the primary entry.
func TestMobileOverlayPhoneTapOpensHomeStylePanelAndControls(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var mu sync.Mutex
	var events []map[string]any
	var lookCount, shownMain int
	var navHistory []string
	var ctrl *mobilePetOverlayController
	var hub *StageStateHub

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub = newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope:      cx,
			WebFS:      webFS,
			Hub:        hub,
			ShowMain:   func() { shownMain++ },
			NavigateTo: func(p string) { navHistory = append(navHistory, p) },
			OnLookOnce: func() { lookCount++ },
			EmitEvent: func(ev string, data any) {
				if m, ok := data.(map[string]any); ok {
					cp := map[string]any{"event": ev}
					for k, v := range m {
						cp[k] = v
					}
					mu.Lock()
					events = append(events, cp)
					mu.Unlock()
				}
			},
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(mobileOverlayPanelW, mobileOverlayPanelH))

	// Phone style ships visible controls inside the red frame (even collapsed).
	app.Find("id:mobile-pet-phone")
	for _, id := range []string{"mobile-pet-capsule", "mobile-pet-open-chat", "mobile-pet-phone-realtime", "mobile-pet-look-btn"} {
		if app.Query("id:"+id) != nil {
			t.Fatalf("retired direct key %s", id)
		}
	}
	more := app.Find("id:mobile-pet-menu-btn")
	if more.Frame.Size.Height < 48 || more.Frame.Size.Width < 48 {
		t.Fatalf("more target %+v", more.Frame)
	}

	app.Find("id:mobile-pet-menu-btn")

	// Single tap on the phone opens the panel (no multi-tap requirement here).
	app.Press("id:mobile-pet-phone")
	app.Find("id:mobile-pet-panel")
	// Home-style layout: portrait above, conversation + input below.
	app.Find("id:mobile-pet-panel-sprite")
	app.Find("id:mobile-pet-sprite")
	app.Find("id:mobile-pet-panel-messages")
	app.Find("id:mobile-pet-panel-reply")
	app.Find("id:mobile-pet-panel-input")
	app.Find("id:mobile-pet-panel-send")
	app.Find("id:mobile-pet-panel-realtime")
	app.Find("id:mobile-pet-panel-look")
	if app.Query("id:mobile-pet-panel-style") != nil {
		t.Fatal("panel must not expose the removed style switch")
	}

	// Typing and sending from the panel works.
	app.Type("id:mobile-pet-panel-input", "在吗")
	app.Press("id:mobile-pet-panel-send")
	mu.Lock()
	foundSend := false
	for _, ev := range events {
		if ev["event"] == "pet.quickAction" && ev["action"] == "sendText" && ev["text"] == "在吗" {
			foundSend = true
		}
	}
	mu.Unlock()
	if !foundSend {
		t.Fatalf("expected sendText event from panel, got %+v", events)
	}

	// Realtime entry from the panel works (collapse + navigate /voice + event).
	prevShown := shownMain
	ctrl.callHost = func(_ string, _ any, _ time.Duration, done func([]byte, error)) {
		done([]byte(`{"state":"ready"}`), nil)
	}
	app.Press("id:mobile-pet-panel-realtime")
	if app.Query("id:mobile-pet-panel") != nil {
		t.Fatal("panel must collapse after starting realtime call")
	}
	if shownMain != prevShown+1 || len(navHistory) == 0 || navHistory[len(navHistory)-1] != "/voice" {
		t.Fatalf("realtime route failed: shownMain=%d nav=%v", shownMain, navHistory)
	}
	app.Find("id:mobile-pet-phone")

	// Screenshot commentary entry from the expanded panel works.
	app.Press("id:mobile-pet-phone")
	app.Press("id:mobile-pet-panel-look")
	if lookCount != 1 {
		t.Fatalf("lookCount = %d, want 1", lookCount)
	}
}

// On mobile a single portrait tap must not trigger a reaction; a short
// multi-tap burst does, and drags reset the burst.
func TestMobileTapReactionRequiresMultiTapAndDragResets(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	now := time.Unix(1000, 0)
	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope: cx,
			WebFS: webFS,
			Hub:   hub,
			Now:   func() time.Time { return now },
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(mobileOverlayPhoneW, mobileOverlayPhoneH))

	doTap := func() {
		app.Post(func() { ctrl.triggerTapReactionOnEngine() })
		app.Settle()
	}

	// 1. Single tap does nothing (no quip, no clip).
	doTap()
	if got := ctrl.localBubbleSig.GetUntracked(); got != "" {
		t.Fatalf("single tap must not trigger reaction, got %q", got)
	}
	if ctrl.lastTapIdx != 0 {
		t.Fatalf("single tap must not advance quips, lastTapIdx=%d", ctrl.lastTapIdx)
	}

	// 2. Second tap inside the window fires the reaction once.
	now = now.Add(200 * time.Millisecond)
	doTap()
	if got := ctrl.localBubbleSig.GetUntracked(); got == "" {
		t.Fatal("second tap within window must trigger reaction")
	}
	if ctrl.lastTapIdx != 1 {
		t.Fatalf("lastTapIdx = %d, want 1", ctrl.lastTapIdx)
	}

	// 3. Burst resets after firing: next single tap is inert again.
	now = now.Add(200 * time.Millisecond)
	doTap()
	if ctrl.lastTapIdx != 1 {
		t.Fatalf("tap after burst must not trigger immediately, lastTapIdx=%d", ctrl.lastTapIdx)
	}

	// 4. Taps separated by more than the window never fire.
	now = now.Add(mobileTapMultiClickWindow + 10*time.Millisecond)
	doTap()
	now = now.Add(mobileTapMultiClickWindow + 10*time.Millisecond)
	doTap()
	if ctrl.lastTapIdx != 1 {
		t.Fatalf("taps outside window must not trigger, lastTapIdx=%d", ctrl.lastTapIdx)
	}

	// 5. A drag resets an in-progress burst.
	now = now.Add(mobileTapMultiClickWindow + 10*time.Millisecond)
	doTap() // first tap of a new burst
	app.Post(func() { ctrl.resetTapBurstOnEngine() })
	app.Settle()
	now = now.Add(50 * time.Millisecond)
	doTap() // would have been second
	if ctrl.lastTapIdx != 1 {
		t.Fatalf("drag must reset tap burst, lastTapIdx=%d", ctrl.lastTapIdx)
	}

	// A clock adjustment cannot turn the previous tap into a double tap.
	now = now.Add(-time.Hour)
	doTap()
	if ctrl.lastTapIdx != 1 || ctrl.tapBurstCount != 1 {
		t.Fatalf("clock rollback must begin a fresh burst, lastTapIdx=%d count=%d", ctrl.lastTapIdx, ctrl.tapBurstCount)
	}

	// 6. Desktop keeps single-click reaction semantics.
	now = now.Add(time.Second)
	app.Post(func() {
		ctrl.isAndroidOS = false
		ctrl.triggerTapReactionOnEngine()
	})
	app.Settle()
	if ctrl.lastTapIdx != 2 {
		t.Fatalf("desktop single tap should trigger reaction, lastTapIdx=%d", ctrl.lastTapIdx)
	}
}

// Phone-only drag: panning the red phone moves it, snaps to the edge, clamps to
// the safe area and persists the position for restore.
func TestMobileOverlayPhoneDragSnapClampAndPersist(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	const screenW, screenH = core.Points(390), core.Points(844)
	var ctrl *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx, WebFS: webFS, Hub: hub})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(androidOverlayEnv(screenW, screenH)), nsgotest.Size(mobileOverlayPhoneW, mobileOverlayPhoneH))
	app.OverlayPermission = core.OverlayGranted
	app.Settle()

	// Drive the mounted test phone. A separate overlay would retire this epoch.
	// Drag far to the left edge -> snap to left margin and persist.
	before := len(app.Window)
	app.Drag("id:mobile-pet-phone", core.Point{X: -500, Y: 100})
	app.Settle()
	frames := setFrameRequestsSince(app.Window, before)
	if len(frames) == 0 {
		t.Fatal("expected WindowSetFrame requests during phone drag")
	}
	frame := frames[len(frames)-1]
	if !frame.Move || frame.Width != mobileOverlayPhoneW || frame.Height != mobileOverlayPhoneH {
		t.Fatalf("phone drag frame = %+v", frame)
	}
	if frame.X != mobileOverlayEdgeMargin {
		t.Fatalf("phone X after drag/snap = %v, want left margin %v", frame.X, mobileOverlayEdgeMargin)
	}
	if frame.Y < mobileOverlayTopMargin || frame.Y+frame.Height > screenH-mobileOverlayBottomMargin {
		t.Fatalf("phone Y not clamped to safe area: %+v", frame)
	}
	saved := readStoredMobileOverlayPrefs(t, app)
	if !saved.HasPosition || !approxPoints(core.Points(saved.X), frame.X) || !approxPoints(core.Points(saved.Y), frame.Y) {
		t.Fatalf("phone drag did not persist position: prefs=%+v frame=%+v", saved, frame)
	}

	// Drag beyond bottom-right clamps inside safe bounds.
	maxX := screenW - mobileOverlayPhoneW - mobileOverlayEdgeMargin
	maxY := screenH - mobileOverlayPhoneH - mobileOverlayBottomMargin
	before = len(app.Window)
	app.Drag("id:mobile-pet-phone", core.Point{X: 900, Y: 900})
	app.Settle()
	frames = setFrameRequestsSince(app.Window, before)
	if len(frames) == 0 {
		t.Fatal("expected WindowSetFrame requests during extreme phone drag")
	}
	frame = frames[len(frames)-1]
	if frame.X != maxX || frame.Y != maxY {
		t.Fatalf("extreme drag frame = (%v,%v), want (%v,%v)", frame.X, frame.Y, maxX, maxY)
	}

	// Restart controller with the saved prefs: position is restored and clamped on screen.
	savedExtreme := readStoredMobileOverlayPrefs(t, app)
	if !savedExtreme.HasPosition || core.Points(savedExtreme.X) != maxX || core.Points(savedExtreme.Y) != maxY {
		t.Fatalf("saved phone position = %+v, want (%v,%v)", savedExtreme, maxX, maxY)
	}
	rawExtreme, err := json.Marshal(savedExtreme)
	if err != nil {
		t.Fatalf("marshal savedExtreme: %v", err)
	}
	var ctrl2 *mobilePetOverlayController
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl2 = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx, WebFS: webFS, Hub: hub})
		return ctrl2.renderOverlayContent(cx)
	}, nsgotest.Environment(androidOverlayEnv(screenW, screenH)), nsgotest.Size(mobileOverlayPhoneW, mobileOverlayPhoneH),
		nsgotest.Storage(map[string]string{mobileOverlayPrefsStorageKey: string(rawExtreme)}))
	app2.OverlayPermission = core.OverlayGranted
	app2.Settle()
	app2.Post(func() { ctrl2.openOverlayOnEngine() })
	app2.Settle()
	if app2.Overlay == nil || app2.Overlay.Closed {
		t.Fatal("expected restored overlay open")
	}
	app2.Post(func() {
		ctrl2.mu.RLock()
		prefs := ctrl2.prefs
		ctrl2.mu.RUnlock()
		if !prefs.HasPosition || core.Points(prefs.X) != maxX || core.Points(prefs.Y) != maxY {
			t.Fatalf("restored phone prefs = %+v, want (%v,%v)", prefs, maxX, maxY)
		}
		if prefs.Style != mobileOverlayStylePhone {
			t.Fatalf("restored style = %q, want phone", prefs.Style)
		}
	})
	app2.Settle()
}

// Legacy stored prefs ("frameless"/empty) must migrate to the red phone frame.
func TestMobileOverlayLegacyPrefsMigrateToPhone(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	for _, raw := range []string{
		`{"enabled":false,"style":"frameless","skin":"default"}`,
		`{"enabled":false,"style":"","skin":"default"}`,
		`{"enabled":false,"skin":"default"}`,
	} {
		var ctrl *mobilePetOverlayController
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			hub := newStageStateHub(cx)
			ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx, WebFS: webFS, Hub: hub})
			return ctrl.renderOverlayContent(cx)
		}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(mobileOverlayPhoneW, mobileOverlayPhoneH),
			nsgotest.Storage(map[string]string{mobileOverlayLegacyKey: raw}))
		app.Settle()
		if got := ctrl.Status().Style; got != mobileOverlayStylePhone {
			t.Fatalf("legacy prefs %s migrated style = %q, want phone", raw, got)
		}
		app.Post(func() {
			ctrl.mu.RLock()
			style := ctrl.prefs.Style
			ctrl.mu.RUnlock()
			if style != mobileOverlayStylePhone {
				t.Fatalf("controller prefs style = %q, want phone", style)
			}
		})
		app.Settle()
		if got := normalizeMobileOverlayStyle("frameless"); got != mobileOverlayStylePhone {
			t.Fatalf("normalize frameless = %q", got)
		}
	}
}

func TestOverlayPositionByDisplayRotationAndIME(t *testing.T) {
	env := androidOverlayEnv(390, 844)
	app, c := overlayHarness(t, env, true)
	portrait := overlayArea{"main", 0, 0, 390, 844}
	landscape := overlayArea{"main", 0, 0, 844, 390}
	if f := c.phoneFrame(portrait); f.X != 270 || !approxPoints(f.Y, 375.64) || c.prefs.HasPosition {
		t.Fatalf("unexpected initial position %+v", f)
	}
	app.Drag("id:mobile-pet-phone", core.Point{X: -500, Y: -20})
	p := readStoredMobileOverlayPrefs(t, app).Positions[portrait.key()]
	if p.Dock != "left" || p.X != 0 {
		t.Fatalf("left snap %+v", p)
	}
	app.SetEnvironment(androidOverlayEnv(844, 390))
	app.Drag("id:mobile-pet-phone", core.Point{X: 1500, Y: 70})
	l := readStoredMobileOverlayPrefs(t, app).Positions[landscape.key()]
	if l.Dock != "right" || l.X != 1 {
		t.Fatalf("right snap %+v", l)
	}
	for range 4 {
		for _, a := range []overlayArea{portrait, landscape} {
			app.SetEnvironment(androidOverlayEnv(a.width, a.height))
			want := p
			if a == landscape {
				want = l
			}
			f := c.phoneFrame(a)
			if got := a.anchor(f); got.Dock != want.Dock || math.Abs(float64(got.Y-want.Y)) > 1e-5 {
				t.Fatalf("rotation %+v want %+v", got, want)
			}
		}
	}
	// A replacement screen maps the matching orientation, ignoring old pixels.
	for _, a := range []overlayArea{{"replacement", 12, 20, 310, 440}, {"replacement", 25, 14, 420, 280}, {"main", 0, 0, 140, 230}} {
		f := c.phoneFrame(a)
		left, top, right, bottom := a.bounds(f.Width, f.Height)
		if f.Y < top || f.Y > bottom || a.width > a.height && f.X != right || a.width < a.height && f.X != left {
			t.Fatalf("remap %+v to %+v", a, f)
		}
	}
	app.SetEnvironment(env)
	app.Press("id:mobile-pet-phone")
	env.KeyboardHeight = 320
	app.SetEnvironment(env)
	before := readStoredMobileOverlayPrefs(t, app)
	app.Drag("id:mobile-pet-panel-header", core.Point{X: 90, Y: 150})
	after := readStoredMobileOverlayPrefs(t, app)
	if after.Positions[portrait.key()] != p || after.Positions[landscape.key()] != l || before.LastDisplay != after.LastDisplay {
		t.Fatal("IME overwrote anchor")
	}
	if f := c.requestedFrame(portrait, 320); f.Y+f.Height > 844-320-8 {
		t.Fatalf("IME covers input %+v", f)
	}
	c.mu.Lock()
	c.prefs = defaultMobileOverlayPrefs()
	c.mu.Unlock()
	if f := c.phoneFrame(portrait); f.X != 270 || !approxPoints(f.Y, 375.64) {
		t.Fatal("reset retained old position")
	}
}

func TestOverlayCapsuleLargeTextAndCurrentTarget(t *testing.T) {
	env := androidOverlayEnv(2400, 420)
	env.FontScale = 2
	app, c := overlayHarness(t, env, true)
	frame := c.phoneFrame(overlayArea{"main", 0, 0, 2400, 420})
	if frame.Width != mobileOverlayPhoneW {
		t.Fatal("unbounded phone width")
	}
	app.Resize(272, 400)
	app.Press("id:mobile-pet-phone")
	var route string
	c.navigateTo = func(s string) { route = s }
	app.Type("id:mobile-pet-panel-input", strings.Repeat("长文字", 32))
	for _, task := range []string{"one", "two"} {
		c.ShowAlertBubble("可见任务 "+task, "", "", time.Minute, true, "/chat?session="+task)
		app.Settle()
		input := app.Find("id:mobile-pet-panel-input").Bounds()
		send := app.Find("id:mobile-pet-panel-send").Bounds()
		if send.Size.Width < 48 || send.Size.Height < 48 || send.Origin.X+send.Size.Width > 272 || send.Origin.Y+send.Size.Height > 400 || input.Origin.X+input.Size.Width > send.Origin.X {
			t.Fatalf("clipped input=%+v send=%+v", input, send)
		}
		app.Find("text:可见任务 " + task)
	}
	app.Press("id:mobile-pet-bubble-route")
	if route != "/chat?session=two" {
		t.Fatalf("stale route %s", route)
	}
	app.Press("id:mobile-pet-phone")
	app.Post(func() { c.showLocalBubbleOnEngine("新的普通消息", "", time.Second, true) })
	app.Settle()
	if app.Query("id:mobile-pet-bubble-route") != nil {
		t.Fatal("unrelated message retained previous action")
	}
}

func TestOverlayPanelIMERefAndSendTimeout(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), true)
	const field = "id:mobile-pet-panel-input"
	app.Press("id:mobile-pet-phone")
	app.Press(field)
	input := app.Find(field)
	ref := c.input
	if ref == nil || !input.Focused {
		t.Fatal("input press did not focus")
	}
	app.Type(field, "保留")
	app.Submit(field)
	if c.draftSig.GetUntracked() != "保留" || c.sendingSig.GetUntracked() {
		t.Fatal("missing sender lost draft")
	}
	app.Clear(field)
	var sent []string
	c.emitEvent = func(_ string, payload any) { sent = append(sent, payload.(map[string]any)["text"].(string)) }
	app.Compose(field, "xuan")
	app.Press("id:mobile-pet-panel-send")
	app.Press("id:mobile-pet-panel-send")
	app.Post(func() { c.SetMutedOnEngine(true); c.lookBusySig.Set(true); c.projectionActiveSig.Set(true) })
	app.Settle()
	if len(sent) != 0 || c.input != ref || app.Find(field).ID != input.ID {
		t.Fatal("preedit submitted or input remounted")
	}
	app.Commit(field, "选")
	if len(sent) != 1 || sent[0] != "选" {
		t.Fatalf("composition %v", sent)
	}
	old := c.sendSeq
	app.Type(field, "新的")
	app.Submit(field)
	if len(sent) != 2 || sent[1] != "新的" {
		t.Fatal("IME submit missed")
	}
	app.Post(func() { c.sendTimedOut(old) })
	app.Settle()
	if !c.sendingSig.GetUntracked() || c.panelErrorSig.GetUntracked() != "" {
		t.Fatal("old timeout finished new send")
	}
	app.Advance(mobileOverlaySendTimeout)
	if c.sendingSig.GetUntracked() || c.draftSig.GetUntracked() != "新的" || c.panelErrorSig.GetUntracked() == "" {
		t.Fatal("timeout did not preserve draft")
	}
	app.Submit(field)
	app.Type(field, "更新的")
	app.Advance(mobileOverlaySendTimeout)
	if c.draftSig.GetUntracked() != "更新的" {
		t.Fatal("timeout overwrote subsequent input")
	}
}

func TestOverlayClockCompletionAndLinger(t *testing.T) {
	now := time.Unix(100, 0)
	h := newStageStateHub(nil)
	h.now = func() time.Time { return now }
	off, on := false, true
	h.presence(&off, &on, nil, nil)
	h.ApplyPatch(host.StageStatePayload{Clip: "wave_hello"})
	start := h.Snapshot()
	now = now.Add(-time.Second)
	if s := h.Snapshot(); s.Cue.ElapsedMs != 0 || s.Cue.Action != "start" {
		t.Fatalf("future clock %+v", s.Cue)
	}
	h.finishPetClip(start.OwnerEpoch, start.ClipSeq, true, time.Second)
	now = now.Add(time.Hour)
	done := h.Snapshot()
	h.finishPetClip(start.OwnerEpoch, start.ClipSeq, true, time.Second)
	if s := h.Snapshot(); s.Clip != "" || s.Cue.Action != "stop" || s.Cue.ElapsedMs != 0 || s.ClipSeq != done.ClipSeq {
		t.Fatal("late completion resurrected clip")
	}
	h.ApplyPatch(host.StageStatePayload{Clip: "wave_hello"})
	h.finishPetClip(start.OwnerEpoch, start.ClipSeq, true, time.Second)
	if h.Snapshot().Clip == "" {
		t.Fatal("late completion stopped replacement")
	}

	clock := core.NewManualClock(now)
	var c *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		c = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx, Now: clock.Now})
		return c.renderOverlayContent(cx)
	}, nsgotest.Environment(androidOverlayEnv(390, 844)), nsgotest.Clock(clock))
	c.ShowAlertBubble("旧提示", "", "", time.Second, true, "/chat?session=old")
	app.Settle()
	app.Advance(900 * time.Millisecond)
	c.ShowAlertBubble("新提示", "", "", time.Second, true, "/chat?session=new")
	app.Settle()
	app.Advance(200 * time.Millisecond)
	app.Find("text:新提示")
	app.Advance(time.Second)
	if app.Query("id:mobile-pet-bubble") != nil {
		t.Fatal("linger did not expire")
	}
}

func TestOverlayPositionRestartDoesNotResumePassive(t *testing.T) {
	for _, key := range []string{mobileOverlayLegacyKey, mobileOverlayPrefsStorageKey} {
		var root *core.Scope
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node { root = cx; return core.View{} }, nsgotest.Environment(androidOverlayEnv(390, 844)), nsgotest.Storage(map[string]string{key: `{"enabled":true,"passive":true,"clickThroughLocked":true}`}))
		app.OverlayPermission = core.OverlayGranted
		var c *mobilePetOverlayController
		app.Post(func() { c = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: root}) })
		app.Settle()
		if c.actual != "phone" || c.Status().Passive || app.Overlay.Passive {
			t.Fatal("restart silently resumed passive")
		}
		app.Post(func() { c.SetPassiveOnEngine(true); c.SetMutedOnEngine(true) })
		app.Settle()
		if readStoredMobileOverlayPrefs(t, app).Passive {
			t.Fatal("settings write persisted passive")
		}
	}
}

func TestOverlayPositionRestartRatioAndSplitScreen(t *testing.T) {
	// A saved screen may have a different density, orientation, or usable area
	// on restart. The old absolute position must never win over an anchor.
	const saved = `{"enabled":true,"hasPosition":true,"x":999,"y":999,
		"lastDisplay":"old/landscape","positions":{
			"old/portrait":{"xRatio":0.25,"yRatio":0.75,"dock":"free"},
			"old/landscape":{"xRatio":1,"yRatio":0.5,"dock":"right"}}}`
	for _, screen := range []struct {
		id    string
		w, h  core.Points
		scale float32
	}{
		{"old", 390, 844, 2},
		{"old", 184, 310, 3},
		{"new", 320, 640, 3.5},
		{"new", 640, 320, 3.5},
	} {
		env := androidOverlayEnv(screen.w, screen.h)
		env.DisplayID, env.Displays[0].ID, env.Displays[0].Scale = screen.id, screen.id, screen.scale
		var root *core.Scope
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node { root = cx; return core.View{} },
			nsgotest.Environment(env), nsgotest.Size(screen.w, screen.h),
			nsgotest.Storage(map[string]string{mobileOverlayPrefsStorageKey: saved}))
		app.OverlayPermission = core.OverlayGranted
		app.Post(func() { newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: root}) })
		app.Settle()
		x, y := core.Points(.25), core.Points(.75)
		if screen.w > screen.h {
			x, y = 1, .5
		}
		f := app.Overlay.Frame
		wantX := 8 + x*(screen.w-mobileOverlayPhoneW-16)
		wantY := 8 + y*(screen.h-mobileOverlayPhoneH-16)
		if !approxPoints(f.X, wantX) || !approxPoints(f.Y, wantY) {
			t.Fatalf("screen %+v frame %+v want %v,%v", screen, f, wantX, wantY)
		}
		if raw, _ := app.Storage().GetItem(mobileOverlayPrefsStorageKey); raw != saved {
			t.Fatal("automatic remapping overwrote the saved position")
		}
	}
}
