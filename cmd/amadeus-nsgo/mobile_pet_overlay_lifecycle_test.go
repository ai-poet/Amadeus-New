package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func overlayHarness(t *testing.T, env core.Environment, content bool) (*nsgotest.App, *mobilePetOverlayController) {
	t.Helper()
	var c *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		c = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx})
		if content {
			return c.renderOverlayContent(cx)
		}
		return core.View{}
	}, nsgotest.Environment(env), nsgotest.Size(390, 844))
	app.OverlayPermission = core.OverlayGranted
	app.Settle()
	return app, c
}

func TestOverlayEpochOccupiedAndLateEnd(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
	var active []bool
	c.onActiveChange = func(v bool) { active = append(active, v) }
	open := c.opener
	var oldEnd func(core.OverlayEnd)
	calls := 0
	c.opener = func(cx *core.Scope, o mobile.OverlayOptions, render func(*core.Scope) core.Node) *mobile.Overlay {
		calls++
		if calls == 1 {
			oldEnd = o.OnEnd
		}
		if calls == 2 {
			return nil
		}
		return open(cx, o, render)
	}
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	app.Post(func() { c.draftSig.Set("保留草稿"); c.openPanelOnEngine() })
	app.Settle()
	if c.desired != "panel" || c.actual != "" || !c.active || c.IsVisible() {
		t.Fatal("occupied gap")
	}
	app.Advance(70 * time.Millisecond)
	app.Post(func() { oldEnd(core.OverlayEndRevoked) })
	app.Settle()
	if calls != 3 || c.actual != "panel" || !app.Overlay.Focusable || c.draftSig.GetUntracked() != "保留草稿" {
		t.Fatalf("replacement calls=%d actual=%s", calls, c.actual)
	}
	c.opener = func(*core.Scope, mobile.OverlayOptions, func(*core.Scope) core.Node) *mobile.Overlay {
		calls++
		return nil
	}
	app.Post(func() { c.closePanelOnEngine() })
	app.Settle()
	for range 8 {
		app.Advance(70 * time.Millisecond)
	}
	if calls != 10 || c.win != nil || c.desired != "" || !reflect.DeepEqual(active, []bool{true, false}) {
		t.Fatalf("calls=%d active=%v desired=%q", calls, active, c.desired)
	}
	app.Post(func() { c.openOverlayOnEngine(); c.closeOverlayOnEngine(true, true) })
	app.Settle()
	app.Advance(time.Second)
	if calls != 11 || len(active) != 2 {
		t.Fatalf("cancelled retry ran: %d %v", calls, active)
	}
}

func TestOverlayVisibilityDeadlineAndDenied(t *testing.T) {
	env := androidOverlayEnv(390, 844)
	env.Lifecycle = core.LifecycleBackground
	app, c := overlayHarness(t, env, false)
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	app.Advance(999 * time.Millisecond)
	if c.win == nil || c.actual != "" || c.IsVisible() {
		t.Fatal("accepted treated as presented")
	}
	if gap := c.trace.snapshot()[0].firstGap(); gap != "presented" {
		t.Fatalf("first frame not committed, got %s", gap)
	}
	app.Advance(time.Millisecond)
	if c.win != nil || !app.Overlay.Closed || c.Status().Reason == "" {
		t.Fatalf("visibility deadline: %+v", c.Status())
	}
	app.OverlayPermission = core.OverlayDenied
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	if c.win != nil || c.reopenRetryStop != nil || c.Status().Permission != "denied" {
		t.Fatalf("denied retried: %+v", c.Status())
	}
}

func TestOverlayGestureOwnerAndThreshold(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), true)
	phone := app.Find("id:mobile-pet-phone")
	for _, id := range []string{"mobile-pet-phone-sprite", "mobile-pet-phone-bezel", "mobile-pet-phone-bg"} {
		if app.Find("id:"+id).Events != 0 {
			t.Fatalf("%s owns an event", id)
		}
	}
	// The same gesture reports cumulative translations including the final UP.
	pan := func(phase core.GesturePhase, x, y core.Points) {
		app.Report(nsgotest.Event{ID: phone.ID, Kind: nsgotest.EventPan, Phase: phase, Point: core.Point{X: x, Y: y}})
	}
	before := len(app.Window)
	pan(core.GestureBegan, -8, 8)
	if len(setFrameRequestsSince(app.Window, before)) != 0 {
		t.Fatal("subthreshold move")
	}
	pan(core.GestureChanged, -9, 9)
	pan(core.GestureChanged, -60, 12)
	pan(core.GestureEnded, -80, 20)
	frames := setFrameRequestsSince(app.Window, before)
	if len(frames) != 3 || frames[2].X != 390-8-mobileOverlayPhoneW-80 {
		t.Fatalf("cumulative displacement %+v", frames)
	}
	pan(core.GestureBegan, 18, 30)
	pan(core.GestureCancelled, 180, 300)
	app.Report(nsgotest.Event{Kind: nsgotest.EventPress, ID: phone.ID})
	if c.draggingOnEngine || c.panelOpenSig.GetUntracked() || c.menuOpenSig.GetUntracked() {
		t.Fatal("cancel leaked click")
	}
	app.LongPress("id:mobile-pet-phone")
	if !c.menuOpenSig.GetUntracked() || c.panelOpenSig.GetUntracked() {
		t.Fatal("long press consumed incorrectly")
	}
	app.Back()
	app.Press("id:mobile-pet-phone")
	if !c.panelOpenSig.GetUntracked() || c.menuOpenSig.GetUntracked() {
		t.Fatal("fresh down suppressed")
	}
	app.Press("id:mobile-pet-panel-more")
	if !c.menuOpenSig.GetUntracked() || c.panelOpenSig.GetUntracked() {
		t.Fatal("panel More")
	}
}

func TestOverlayV1MigrationAndPassiveRecovery(t *testing.T) {
	var cx *core.Scope
	app := nsgotest.Start(t, func(scope *core.Scope) core.Node { cx = scope; return core.View{} },
		nsgotest.Environment(androidOverlayEnv(390, 844)), nsgotest.Size(390, 844), nsgotest.Storage(map[string]string{mobileOverlayLegacyKey: `{"style":"unknown","muted":true,"clickThroughLocked":true,"hasPosition":true,"x":90,"y":260}`}))
	app.OverlayPermission = core.OverlayGranted
	var c *mobilePetOverlayController
	app.Post(func() { c = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx}) })
	app.Settle()
	if _, ok := app.Storage().GetItem(mobileOverlayPrefsStorageKey); ok {
		t.Fatal("migration before layout")
	}
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	p := readStoredMobileOverlayPrefs(t, app)
	if p.Style != "phone" || !p.Muted || !p.Passive || p.Positions["main/portrait"].Dock != "free" || !app.Overlay.Passive {
		t.Fatalf("migration: %+v", p)
	}
	app.Advance(30 * time.Second)
	if c.Status().Passive || app.Overlay.Passive || !c.IsVisible() {
		t.Fatal("no recovery without notification")
	}
	a := overlayArea{"external", 14, 22, 700, 500}
	f := a.place(core.WindowFrame{X: 54, Y: 1, Width: 112, Height: 194}, true)
	if f.X != 22 || f.Y != 30 || a.anchor(f).Dock != "left" {
		t.Fatalf("safe bounds: %+v", f)
	}
	f.X = 55
	if a.place(f, true).X != 55 {
		t.Fatal("snap beyond 32dp")
	}
}

func TestOverlayVoiceSingleConsumption(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), true)
	var actions []string
	var replies []func([]byte, error)
	c.callHost = func(_ string, _ any, _ time.Duration, reply func([]byte, error)) { replies = append(replies, reply) }
	c.navigateTo = func(s string) { actions = append(actions, s) }
	c.emitEvent = func(name string, data any) {
		m := data.(map[string]any)
		if m["requestId"] == "" || m["requestId"] == nil {
			t.Fatal("missing id")
		}
		actions = append(actions, name)
	}
	app.Press("id:mobile-pet-phone")
	app.Press("id:mobile-pet-panel-realtime")
	id := c.voiceID
	app.Post(func() { replies[0]([]byte(`{"state":"pending"}`), nil); c.finishVoice("wrong", "ready") })
	app.Settle()
	if len(actions) != 0 {
		t.Fatal("recording before visible")
	}
	app.Post(func() { c.finishVoice(id, "ready"); c.finishVoice(id, "ready") })
	app.Settle()
	if !reflect.DeepEqual(actions, []string{"/voice", "pet.quickAction"}) {
		t.Fatalf("actions %v", actions)
	}
	app.Press("id:mobile-pet-phone")
	app.Press("id:mobile-pet-panel-realtime")
	app.Post(func() { replies[1]([]byte(`{"state":"microphone"}`), nil) })
	app.Settle()
	if len(actions) != 3 || actions[2] != "/voice" {
		t.Fatal("recording without permission")
	}
}

func TestOverlayCapturePrivacyAndBarrier(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	allowed := false
	c.callHost = func(method string, _ any, _ time.Duration, reply func([]byte, error)) {
		raw, _ := json.Marshal(map[string]any{"allowed": allowed, "code": "blocked_sensitive"})
		reply(raw, nil)
	}
	if _, err := c.prepareCapture(context.Background()); err == nil || !c.IsVisible() {
		t.Fatal("sensitive capture")
	}
	allowed = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		restore, err := c.prepareCapture(ctx)
		if restore != nil {
			restore()
			restore()
		}
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for c.IsVisible() && time.Now().Before(deadline) {
		app.Settle()
		time.Sleep(time.Millisecond)
	}
	if c.IsVisible() {
		cancel()
		t.Fatal("never hidden")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("capture without frame confirmation")
	}
	app.Settle()
	if !app.Overlay.Visible || !c.IsVisible() {
		t.Fatal("failed to restore")
	}
}

func TestOverlayCaptureBarrierStopsPipeline(t *testing.T) {
	captures, restores := 0, 0
	ctrl := newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Supported: func() bool { return true }, Enabled: func() bool { return true },
		HideOverlayForCapture: func(context.Context) (func(), error) { return func() { restores++ }, context.Canceled },
		CaptureScreen: func(context.Context, host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			captures++
			return host.ScreenCaptureResult{}, nil
		},
	})
	ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if captures != 0 || restores != 1 {
		t.Fatalf("captures %d restores %d", captures, restores)
	}
}

func TestOverlayFocusWaitsForActiveAndBackDismissesIMEFirst(t *testing.T) {
	env := androidOverlayEnv(390, 844)
	env.Lifecycle = core.LifecycleInactive
	env.CanPlaceWindows = true
	env.WindowFrame = core.WindowFrame{Move: true, Width: 272, Height: 452}
	app, c := overlayHarness(t, env, true)
	app.Press("id:mobile-pet-phone")
	input := app.Find("id:mobile-pet-panel-input")
	if input.Focused {
		t.Fatal("focused before window gained focus")
	}
	env.Lifecycle = core.LifecycleActive
	app.SetEnvironment(env)
	if !input.Focused {
		t.Fatal("active panel did not focus")
	}
	app.Type("id:mobile-pet-panel-input", "草稿")
	env.KeyboardHeight = 300
	app.SetEnvironment(env)
	app.Back()
	if input.Focused || !c.panelOpenSig.GetUntracked() {
		t.Fatal("first back must only dismiss IME")
	}
	env.KeyboardHeight = 0
	app.SetEnvironment(env)
	app.Back()
	if c.panelOpenSig.GetUntracked() || c.draftSig.GetUntracked() != "草稿" {
		t.Fatal("collapse lost draft")
	}
	app.Press("id:mobile-pet-menu-btn")
	app.Back()
	if c.menuOpenSig.GetUntracked() {
		t.Fatal("menu still open")
	}
}

func TestOverlayMoreAndAccessibleDock(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), true)
	more := app.Find("id:mobile-pet-menu-btn").Bounds()
	portrait := app.Find("id:mobile-pet-phone-sprite").Bounds()
	if more.Size.Width < 48 || more.Size.Height < 48 || portrait.Origin.Y+portrait.Size.Height > more.Origin.Y {
		t.Fatalf("overlap or small target: %+v %+v", more, portrait)
	}
	for _, dock := range []string{"left", "right"} {
		app.Press("id:mobile-pet-menu-btn")
		app.Press("id:mobile-pet-menu-" + dock)
		if c.menuOpenSig.GetUntracked() || readStoredMobileOverlayPrefs(t, app).Positions["main/portrait"].Dock != dock {
			t.Fatalf("dock %s", dock)
		}
	}
}

func TestOverlayNotificationRecoveryAndReplay(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
	c.callHost = func(_ string, _ any, _ time.Duration, reply func([]byte, error)) {
		reply([]byte(`{"recovery":true}`), nil)
	}
	app.Post(func() { c.SetPassiveOnEngine(true); c.openOverlayOnEngine() })
	app.Settle()
	app.Advance(31 * time.Second)
	if !c.Status().Passive || !app.Overlay.Passive {
		t.Fatal("should retain explicit preference with notification")
	}
	restore := map[string]any{"requestId": "1", "action": "restore"}
	closeEvent := map[string]any{"requestId": "2", "action": "close"}
	app.Post(func() { c.handleHostControl(restore) })
	app.Settle()
	if c.Status().Passive || app.Overlay.Passive {
		t.Fatal("restore did not restore interaction")
	}
	app.Post(func() { c.handleHostControl(closeEvent) })
	app.Settle()
	if c.IsVisible() {
		t.Fatal("close ignored")
	}
	app.Post(func() { c.SetPassiveOnEngine(true); c.openOverlayOnEngine() })
	app.Settle()
	app.Post(func() { c.handleHostControl(closeEvent); c.handleHostControl(restore) })
	app.Settle()
	if !c.IsVisible() || !app.Overlay.Passive {
		t.Fatal("replayed token affected a new window")
	}
}

func TestOverlayCaptureRequiresMatchingFrame(t *testing.T) {
	env := androidOverlayEnv(390, 844)
	app, c := overlayHarness(t, env, false)
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	type result struct {
		restore func()
		err     error
	}
	done := make(chan result, 1)
	go func() { restore, err := c.hideForCapture(ctx); done <- result{restore, err} }()
	for c.IsVisible() && ctx.Err() == nil {
		app.Settle()
		time.Sleep(time.Millisecond)
	}
	// nsgotest applies Hide without a compositor. Supply the fork's explicit STATE.
	env.OverlayHidden = true
	app.SetEnvironment(env)
	app.Post(func() { c.reportWindow(c.epoch-1, c.cx.Env()) })
	app.Settle()
	if c.hiddenAck == nil {
		t.Fatal("late frame acknowledged new hide")
	}
	app.Post(func() { c.reportWindow(c.epoch, c.cx.Env()) })
	app.Settle()
	r := <-done
	if r.err != nil || c.IsVisible() || app.Overlay.Visible {
		t.Fatalf("hidden: %v", r.err)
	}
	r.restore()
	r.restore()
	app.Settle()
	if !app.Overlay.Visible || !c.IsVisible() {
		t.Fatal("failed to restore")
	}
}

func TestOverlayRevocationDuringRetry(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	calls := 0
	c.opener = func(*core.Scope, mobile.OverlayOptions, func(*core.Scope) core.Node) *mobile.Overlay {
		calls++
		return nil
	}
	app.Post(func() { c.openPanelOnEngine(); c.updatePermission(core.OverlayDenied) })
	app.Settle()
	app.Advance(time.Second)
	if calls != 1 || c.active || c.desired != "" || c.Status().Permission != "denied" {
		t.Fatalf("revoked: %d %+v", calls, c.Status())
	}
}

func TestOverlayMenuLookWaitsForVisiblePhone(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
	calls := 0
	c.SetLookHandlers(func() {
		calls++
		if !c.IsVisible() || c.actual != "phone" {
			t.Fatal("capture before replacement shown")
		}
	}, nil)
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	app.Post(c.toggleMenuOnEngine)
	app.Settle()
	if c.actual != "menu" {
		t.Fatal("menu not shown")
	}
	app.Post(c.triggerLookOnceOnEngine)
	app.Settle()
	if calls != 1 {
		t.Fatalf("capture count %d", calls)
	}
}

func TestOverlayCompactPanelKeepsActionsAndDraft(t *testing.T) {
	for _, height := range []core.Points{240, 295, 360, 400, 452} {
		env := androidOverlayEnv(844, 390)
		app, c := overlayHarness(t, env, true)
		app.Resize(272, height)
		app.Press("id:mobile-pet-phone")
		app.Type("id:mobile-pet-panel-input", "不要丢")
		ids := []string{"mobile-pet-panel-input", "mobile-pet-panel-send", "mobile-pet-panel-more", "mobile-pet-panel-look", "mobile-pet-panel-realtime", "mobile-pet-panel-messages"}
		if height >= 295 {
			app.Post(func() { c.recordingSig.Set(true); c.projectionActiveSig.Set(true); c.SetMutedOnEngine(true) })
			app.Settle()
			ids = append(ids, "mobile-pet-stop-recording", "mobile-pet-panel-stop-proj")
		}
		for _, id := range ids {
			b := app.Find("id:" + id).Bounds()
			if b.Origin.Y < 0 || b.Size.Height < 20 || b.Origin.Y+b.Size.Height > height || b.Origin.X+b.Size.Width > 272 {
				t.Errorf("height=%v %s clipped: %+v", height, id, b)
			}
		}
		if c.draftSig.GetUntracked() != "不要丢" {
			t.Fatal("draft lost")
		}
	}
}

func TestOverlayExtremeLandscapeFallbackRetainsDraft(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(740, 220), false)
	var route string
	c.navigateTo = func(path string) { route = path }
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	app.Post(func() { c.draftSig.Set("保留文字"); c.openPanelOnEngine() })
	app.Settle()
	if route != "/chat" || c.actual != "phone" || c.draftSig.GetUntracked() != "保留文字" {
		t.Fatalf("route=%s actual=%s", route, c.actual)
	}
}

func TestOverlayExplicitStopsWhileMuted(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), true)
	var stop, proj int
	c.SetLookHandlers(nil, func() { proj++ })
	c.callHost = func(method string, payload any, _ time.Duration, reply func([]byte, error)) {
		if method != "audioBg.deactivateCapture" || payload.(map[string]any)["requestId"] == "" {
			t.Fatal(method)
		}
		stop++
		reply(nil, nil)
	}
	c.ShowAlertBubble("已截屏", "happy", "", time.Minute, true, "/chat")
	app.Post(func() { c.SetMutedOnEngine(true); c.recordingSig.Set(true); c.projectionActiveSig.Set(true) })
	app.Settle()
	app.Find("text:已截屏")
	app.Press("id:mobile-pet-phone")
	app.Find("text:正在录音和投屏")
	app.Press("id:mobile-pet-stop-recording")
	app.Press("id:mobile-pet-panel-stop-proj")
	if stop != 1 || proj != 1 || c.recordingSig.GetUntracked() {
		t.Fatal("stop actions lost or duplicated")
	}
}

func TestOverlayTracePresentationAndClose(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
	app.Post(func() {
		c.openOverlayOnEngine()
		if c.actual != "" || c.IsVisible() || c.visibleStop == nil {
			t.Fatal("published before STATE")
		}
		if gap := c.trace.current(c.epoch).firstGap(); gap != "STATE" {
			t.Fatalf("before placement, got %s", gap)
		}
	})
	app.Settle()
	first := c.trace.snapshot()[0]
	if first.surfaceID == 0 || first.generation != 0 || first.firstGap() != "DOWN" || first.presented != 1 {
		t.Fatalf("missing native identity or frame %+v", first)
	}
	firstWindow := c.win
	app.Post(func() {
		for i, want := range []string{"EVENT", "permits"} {
			c.handleHostControl(map[string]any{"action": "trace", "epoch": strconv.FormatUint(c.epoch, 10), "down": float64(1), "event": float64(i)})
			if got := c.trace.current(c.epoch).firstGap(); got != want {
				t.Fatalf("gap %s want %s", got, want)
			}
		}
		sample := c.trace.snapshot()[0]
		sample.permits++
		if sample.firstGap() != "Dispatch" {
			t.Fatal("lost dispatch undetected")
		}
		sample.dispatch++
		if sample.firstGap() != "" {
			t.Fatal("complete chain reported as missing")
		}
		c.openPanelOnEngine()
	})
	app.Settle()
	rows := c.trace.snapshot()
	if len(rows) != 2 || !rows[0].closed || rows[1].surfaceID == first.surfaceID || !firstWindow.Closed() || c.input == nil || c.actual != "panel" {
		t.Fatalf("replacement %+v", rows)
	}
	app.Post(func() {
		c.closeOverlayOnEngine(true, true)
		epoch := c.epoch
		c.closeOverlayOnEngine(true, true)
		if c.epoch != epoch || c.input != nil || c.win != nil || c.active || c.visibleStop != nil || c.cancelGesture != nil {
			t.Fatal("close was not idempotent")
		}
	})
	app.Settle()
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	app.RevokeOverlayPermission()
	rows = c.trace.snapshot()
	if !rows[2].closed || rows[2].endReason != core.OverlayEndRevoked {
		t.Fatalf("end %+v", rows)
	}
	var ring overlayTrace
	for i := uint64(1); i <= 128; i++ {
		ring.begin(i)
		ring.end(i, core.OverlayEndRemoved)
	}
	got := ring.snapshot()
	if len(got) != 16 || got[0].epoch != 113 || got[15].epoch != 128 {
		t.Fatalf("ring overflow %+v", got)
	}
	got[0].epoch = 0
	if ring.snapshot()[0].epoch == 0 {
		t.Fatal("snapshot aliases live ring")
	}
}

func TestOverlayGestureCancellationAndTrace(t *testing.T) {
	var c *mobilePetOverlayController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		c = newMobilePetOverlayController(mobileOverlayControllerOptions{Scope: cx, Hub: newStageStateHub(cx)})
		c.epoch = 1
		c.trace.begin(c.epoch)
		return c.renderOverlayContent(cx)
	}, nsgotest.Environment(androidOverlayEnv(390, 844)), nsgotest.Size(272, 452))
	phone := "id:mobile-pet-phone"
	id := app.Find(phone).ID
	for _, kind := range []string{"second", "cancel", "incoming", "call"} {
		f := app.Touch(phone, core.Point{X: 25, Y: 22})
		f.Move(core.Point{X: 55, Y: 52})
		switch kind {
		case "second":
			second := app.Touch(phone, core.Point{X: 52, Y: 16})
			second.Lift()
		case "cancel":
			f.Cancel()
		case "incoming":
			app.Post(func() { c.handleHostControl(map[string]any{"action": "interrupt", "epoch": "1"}) })
			app.Settle()
		case "call":
			on := true
			c.hub.ApplyPatch(host.StageStatePayload{InCall: &on})
			app.Settle()
		}
		if kind != "cancel" {
			f.Lift()
		}
		app.Report(nsgotest.Event{Kind: nsgotest.EventPress, ID: id})
		app.Report(nsgotest.Event{Kind: nsgotest.EventLongPress, ID: id})
		if c.draggingOnEngine || c.mode() != "phone" || c.prefs.HasPosition {
			t.Fatalf("%s leaked drag or tap", kind)
		}
	}
	if row := c.trace.snapshot()[0]; row.down < 4 || row.event < 4 || row.permits < 4 || row.dispatch < 4 {
		t.Fatalf("trace missing delivered touches %+v", row)
	}
	app.Press(phone)
	before := len(app.Window)
	app.Drag("id:mobile-pet-panel-messages", core.Point{Y: -80})
	app.Type("id:mobile-pet-panel-input", "保留文字")
	app.Select("id:mobile-pet-panel-input", 0, 2)
	app.Drag("id:mobile-pet-panel-collapse", core.Point{X: -30, Y: 10})
	if len(setFrameRequestsSince(app.Window, before)) > 0 || c.mode() != "panel" || c.prefs.HasPosition {
		t.Fatal("child control moved the overlay")
	}
}

func TestOverlayPassiveLingerAndManualRetry(t *testing.T) {
	app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
	var failures []string
	var reply func([]byte, error)
	c.callHost = func(method string, payload any, _ time.Duration, done func([]byte, error)) {
		data := payload.(map[string]any)
		switch method {
		case "overlay.mode":
			if data["mode"] == "passive" {
				reply = done
				return
			}
		case "overlay.failure":
			failures = append(failures, data["reason"].(string))
		}
		done([]byte(`{"bound":true}`), nil)
	}
	event := func(epoch uint64, action string) {
		c.handleHostControl(map[string]any{"epoch": strconv.FormatUint(epoch, 10), "action": action, "requestId": action})
	}
	app.Post(func() { c.openOverlayOnEngine() })
	app.Settle()
	app.Post(func() { c.SetPassiveOnEngine(true) })
	app.Settle()
	old := c.epoch
	late := reply
	app.Post(func() { c.SetPassiveOnEngine(false) })
	app.Settle()
	app.Post(func() { c.SetPassiveOnEngine(true) })
	app.Settle()
	current := c.epoch
	app.Post(func() {
		late([]byte(`{"recovery":true}`), nil)
		event(old, "timeout")
		event(old, "unreachable")
		event(old, "close")
		if c.passiveStop == nil || c.actual != "passive" {
			t.Fatal("stale callbacks affected replacement")
		}
		reply([]byte(`{"bound":true,"recovery":true}`), nil)
		if c.passiveStop != nil || c.passiveDeadline == nil {
			t.Fatal("alarm handoff failed")
		}
		event(current, "unreachable")
	})
	app.Settle()
	if c.IsVisible() || c.Status().Passive || c.Status().Reason == "" || c.passiveDeadline != nil || !reflect.DeepEqual(failures, []string{"notification"}) {
		t.Fatalf("unreachable %+v %v", c.Status(), failures)
	}
	failed := c.epoch
	app.Post(func() { event(failed, "retry") })
	app.Settle()
	if c.actual != "phone" || app.Overlay.Passive || !c.IsVisible() {
		t.Fatal("manual retry did not show touchable phone")
	}
	app.Post(func() { c.SetPassiveOnEngine(true) })
	app.Settle()
	app.Advance(500 * time.Millisecond)
	app.Post(func() {
		reply([]byte(`{"recovery":true,"bound":true}`), nil)
		c.reportMode(c.epoch)
		c.handleHostControl(map[string]any{"action": "close", "requestId": "unbound"})
	})
	app.Settle()
	app.Advance(29499 * time.Millisecond)
	if c.actual != "passive" || c.passiveStop != nil {
		t.Fatal("duplicate report reset recovery or stale close was accepted")
	}
	app.Advance(time.Millisecond)
	if c.actual != "phone" || c.Status().Passive {
		t.Fatal("lost notification callback left a permanent passive window")
	}
	app.Post(func() { c.SetPassiveOnEngine(true) })
	app.Settle()
	stopped := c.epoch
	app.Post(func() {
		c.closeOverlayOnEngine(true, true)
		event(stopped, "timeout")
		event(failed, "retry")
		reply([]byte(`{"recovery":true}`), nil)
	})
	app.Settle()
	app.Advance(time.Minute)
	if c.win != nil || c.desired != "" || c.Status().Passive || c.passiveStop != nil || c.passiveDeadline != nil {
		t.Fatal("manual stop resurrected")
	}
}

func TestOverlayPassiveRestoreFailureAndRevocation(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		app, c := overlayHarness(t, androidOverlayEnv(390, 844), false)
		app.Post(func() { c.openOverlayOnEngine() })
		app.Settle()
		app.Post(func() { c.SetPassiveOnEngine(true) })
		app.Settle()
		app.Advance(29999 * time.Millisecond)
		if c.actual != "passive" {
			t.Fatal("premature timeout")
		}
		if revoke {
			app.RevokeOverlayPermission()
		} else {
			c.opener = func(*core.Scope, mobile.OverlayOptions, func(*core.Scope) core.Node) *mobile.Overlay { return nil }
			app.Advance(time.Millisecond)
			for range 7 {
				app.Advance(70 * time.Millisecond)
			}
		}
		app.Advance(time.Minute)
		if c.win != nil || c.active || c.passiveStop != nil || c.passiveDeadline != nil || c.Status().Reason == "" || c.retryEpoch == 0 || c.Status().Passive {
			t.Fatalf("failure revoke=%t %+v", revoke, c.Status())
		}
	}
}
