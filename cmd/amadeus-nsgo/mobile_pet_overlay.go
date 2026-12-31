package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const (
	mobileOverlayPrefsStorageKey = "mobile.pet.overlay.prefs.v1"

	// Two overlay styles:
	// - "frameless" (default): borderless translucent portrait + compact bottom micro-capsule (~112dp wide)
	// - "phone": classic Steins;Gate mini red phone bezel (112x194dp)
	mobileOverlayStyleFrameless = "frameless"
	mobileOverlayStylePhone     = "phone"

	mobileOverlayFramelessW = core.Points(114)
	mobileOverlayFramelessH = core.Points(172)

	mobileOverlayPhoneW = core.Points(112)
	mobileOverlayPhoneH = core.Points(194)

	mobileOverlayMenuW = core.Points(156)
	mobileOverlayMenuH = core.Points(252)

	mobileOverlayEdgeMargin   = core.Points(8)
	mobileOverlayTopMargin    = core.Points(48)
	mobileOverlayBottomMargin = core.Points(64)

	// ~15fps tick keeps 12fps pre-rendered WebP clips, breathing, blinking, and lip-sync fluid
	// while remaining battery-friendly on mobile.
	mobileOverlayAnimTick     = 66 * time.Millisecond
	mobileOverlayBubbleExpiry = 5 * time.Second
)

var mobileOverlayTapQuips = []string{
	"嗯？叫我出来有什么事吗？",
	"别光刷手机呀，有话直接点「对话」找我。",
	"才、才不是闲着没事才飘在屏幕上的。",
	"长按我可以静音、换红手机框或开启穿透哦。",
}

type mobileOverlayPrefs struct {
	Enabled     bool    `json:"enabled"`
	Style       string  `json:"style"`
	Muted       bool    `json:"muted"`
	Passive     bool    `json:"passive"`
	Skin        string  `json:"skin"`
	HasPosition bool    `json:"hasPosition,omitempty"`
	X           float32 `json:"x,omitempty"`
	Y           float32 `json:"y,omitempty"`
}

func defaultMobileOverlayPrefs() mobileOverlayPrefs {
	return mobileOverlayPrefs{
		Enabled: false,
		Style:   mobileOverlayStyleFrameless,
		Muted:   false,
		Passive: false,
		Skin:    "default",
	}
}

func normalizeMobileOverlayStyle(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case mobileOverlayStylePhone:
		return mobileOverlayStylePhone
	default:
		return mobileOverlayStyleFrameless
	}
}

func mobileOverlayBaseSize(style string) (core.Points, core.Points) {
	if normalizeMobileOverlayStyle(style) == mobileOverlayStylePhone {
		return mobileOverlayPhoneW, mobileOverlayPhoneH
	}
	return mobileOverlayFramelessW, mobileOverlayFramelessH
}

func snapMobileOverlayX(x, width, screenWidth, margin core.Points) core.Points {
	if screenWidth <= 0 {
		if x < margin {
			return margin
		}
		return x
	}
	if x+width/2 < screenWidth/2 {
		return margin
	}
	right := screenWidth - width - margin
	if right < margin {
		return margin
	}
	return right
}

func clampMobileOverlayY(y, height, screenHeight, topMargin, bottomMargin core.Points) core.Points {
	if y < topMargin {
		return topMargin
	}
	if screenHeight > 0 {
		maxY := screenHeight - height - bottomMargin
		if maxY < topMargin {
			maxY = topMargin
		}
		if y > maxY {
			return maxY
		}
	}
	return y
}

func mapOverlayPermissionString(p core.OverlayPermission) string {
	switch p {
	case core.OverlayGranted:
		return "granted"
	case core.OverlayUnavailable:
		return "unavailable"
	default:
		return "denied"
	}
}

func mobileOverlayEndMessage(reason core.OverlayEnd) string {
	switch reason {
	case core.OverlayEndDenied:
		return "尚未授予「悬浮窗 / 显示在其他应用上层」权限"
	case core.OverlayEndUnavailable:
		return "当前设备或安装包不支持系统悬浮窗"
	case core.OverlayEndRevoked:
		return "悬浮窗权限已被关闭，悬浮形象已自动收起"
	case core.OverlayEndRemoved:
		return "系统停止了悬浮窗保活服务，悬浮形象已自动收起"
	default:
		return "悬浮窗暂时无法显示，请检查权限与后台保活设置"
	}
}

type mobileOverlayControllerOptions struct {
	Scope            *core.Scope
	WebFS            fs.FS
	Sprites          *petSpriteLibrary
	Hub              *StageStateHub
	ShowMain         func()
	NavigateTo       func(string)
	EmitEvent        func(string, any)
	OnActiveChange   func(active bool)
	OnCapsChanged    func()
	OnLookOnce       func()
	OnStopProjection func()
	Now              func() time.Time
}

// mobilePetOverlayController manages the Android floating companion overlay
// (NSGo mobile.OpenOverlay), reusing petSpriteLibrary and StageStateHub.
type mobilePetOverlayController struct {
	cx               *core.Scope
	sprites          *petSpriteLibrary
	hub              *StageStateHub
	showMain         func()
	navigateTo       func(string)
	emitEvent        func(string, any)
	onActiveChange   func(bool)
	onCapsChanged    func()
	onLookOnce       func()
	onStopProjection func()
	nowFn            func() time.Time

	styleSig             *core.Signal[string]
	mutedSig             *core.Signal[bool]
	passiveSig           *core.Signal[bool]
	skinOverrideSig      *core.Signal[string]
	menuOpenSig          *core.Signal[bool]
	lookBusySig          *core.Signal[bool]
	projectionActiveSig  *core.Signal[bool]
	bubbleTapRouteSig    *core.Signal[string]
	localBubbleSig       *core.Signal[string]
	localBubbleForcedSig *core.Signal[bool]
	localEmotionSig      *core.Signal[string]
	localBubbleAt        *core.Signal[time.Time]
	bubbleExpireSig      *core.Signal[time.Time]

	// isAndroidOS is captured once on the engine goroutine at construction so
	// Status()/IsVisible() never read cx.Env() off-engine (C4).
	isAndroidOS bool

	mu               sync.RWMutex
	prefs            mobileOverlayPrefs
	win              *mobile.Overlay
	visibleMirror    bool
	hiddenForCapture bool
	permCache        core.OverlayPermission
	permKnown        bool
	lastEndReason    string
	lastTapIdx       int
	unsubHub         func()
}

func newMobilePetOverlayController(opts mobileOverlayControllerOptions) *mobilePetOverlayController {
	if opts.Scope == nil {
		return nil
	}
	cx := opts.Scope
	sprites := opts.Sprites
	if sprites == nil {
		sprites = newPetSpriteLibrary(opts.WebFS)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	prefs := loadMobileOverlayPrefs(cx)
	initialSkinOverride := prefs.Skin
	if opts.Hub != nil {
		// Follow StageStateHub skin so main-stage skin changes sync automatically;
		// seed hub if user previously picked christmas in overlay prefs.
		initialSkinOverride = ""
		if prefs.Skin == "christmas" && opts.Hub.Snapshot().Skin != "christmas" {
			opts.Hub.SetSkin("christmas")
		}
	}
	c := &mobilePetOverlayController{
		cx:                   cx,
		sprites:              sprites,
		hub:                  opts.Hub,
		showMain:             opts.ShowMain,
		navigateTo:           opts.NavigateTo,
		emitEvent:            opts.EmitEvent,
		onActiveChange:       opts.OnActiveChange,
		onCapsChanged:        opts.OnCapsChanged,
		onLookOnce:           opts.OnLookOnce,
		onStopProjection:     opts.OnStopProjection,
		nowFn:                nowFn,
		isAndroidOS:          cx.Env().OS() == core.OSAndroid,
		prefs:                prefs,
		permCache:            core.OverlayUnavailable,
		styleSig:             core.NewSignal(cx, prefs.Style),
		mutedSig:             core.NewSignal(cx, prefs.Muted),
		passiveSig:           core.NewSignal(cx, prefs.Passive),
		skinOverrideSig:      core.NewSignal(cx, initialSkinOverride),
		menuOpenSig:          core.NewSignal(cx, false),
		lookBusySig:          core.NewSignal(cx, false),
		projectionActiveSig:  core.NewSignal(cx, false),
		bubbleTapRouteSig:    core.NewSignal(cx, "/chat"),
		localBubbleSig:       core.NewSignal(cx, ""),
		localBubbleForcedSig: core.NewSignal(cx, false),
		localEmotionSig:      core.NewSignal(cx, ""),
		localBubbleAt:        core.NewSignal(cx, time.Time{}),
		bubbleExpireSig:      core.NewSignal(cx, time.Time{}),
	}

	if opts.Hub != nil {
		c.unsubHub = opts.Hub.AddListener(func(snap StageSnapshot) {
			nextSkin := snap.Skin
			if nextSkin != "christmas" {
				nextSkin = "default"
			}
			c.mu.Lock()
			if c.prefs.Skin != nextSkin {
				c.prefs.Skin = nextSkin
				c.mu.Unlock()
				if !cx.Disposed() {
					cx.Post(func() {
						if !cx.Disposed() {
							c.mu.Lock()
							c.savePrefsLocked()
							c.mu.Unlock()
						}
					})
				}
				return
			}
			c.mu.Unlock()
		})
	}

	cx.Cleanup(func() {
		c.mu.Lock()
		w := c.win
		c.win = nil
		c.visibleMirror = false
		c.hiddenForCapture = false
		unsub := c.unsubHub
		c.unsubHub = nil
		c.mu.Unlock()
		if unsub != nil {
			unsub()
		}
		if w != nil && !w.Closed() {
			w.Close()
		}
		if c.onActiveChange != nil {
			c.onActiveChange(false)
		}
	})

	// Probe overlay permission on startup and restore the overlay automatically
	// when the user previously enabled it and permission is still granted.
	mobile.OverlayPermission(cx, func(p core.OverlayPermission) {
		if cx.Disposed() {
			return
		}
		c.mu.Lock()
		c.permCache = p
		c.permKnown = true
		wantRestore := c.prefs.Enabled
		if wantRestore && p != core.OverlayGranted {
			c.prefs.Enabled = false
			c.savePrefsLocked()
			if p == core.OverlayDenied {
				c.lastEndReason = mobileOverlayEndMessage(core.OverlayEndDenied)
			}
		}
		c.mu.Unlock()
		if wantRestore && p == core.OverlayGranted {
			c.openOverlayOnEngine()
		}
		if c.onCapsChanged != nil {
			c.onCapsChanged()
		}
	})

	return c
}

func loadMobileOverlayPrefs(cx *core.Scope) mobileOverlayPrefs {
	def := defaultMobileOverlayPrefs()
	if cx == nil {
		return def
	}
	raw, ok := cx.Storage().GetItem(mobileOverlayPrefsStorageKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return def
	}
	var saved mobileOverlayPrefs
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return def
	}
	saved.Style = normalizeMobileOverlayStyle(saved.Style)
	if saved.Skin != "christmas" {
		saved.Skin = "default"
	}
	return saved
}

func (c *mobilePetOverlayController) savePrefsLocked() {
	if c.cx == nil || c.cx.Disposed() {
		return
	}
	if raw, err := json.Marshal(c.prefs); err == nil {
		_ = c.cx.Storage().SetItem(mobileOverlayPrefsStorageKey, string(raw))
	}
}

func (c *mobilePetOverlayController) screenBoundsOnEngine() (core.Points, core.Points) {
	if c.cx != nil && !c.cx.Disposed() {
		env := c.cx.Env()
		d := env.Display()
		if d.VisibleFrame.Size.Width > 0 && d.VisibleFrame.Size.Height > 0 {
			return d.VisibleFrame.Size.Width, d.VisibleFrame.Size.Height
		}
		if d.Frame.Size.Width > 0 && d.Frame.Size.Height > 0 {
			return d.Frame.Size.Width, d.Frame.Size.Height
		}
		if sz := env.Window(); sz.Width > 0 && sz.Height > 0 {
			return sz.Width, sz.Height
		}
	}
	return 390, 844
}

func (c *mobilePetOverlayController) defaultFrameOnEngine(w, h core.Points) core.WindowFrame {
	sw, sh := c.screenBoundsOnEngine()
	x := sw - w - mobileOverlayEdgeMargin
	if x < mobileOverlayEdgeMargin {
		x = mobileOverlayEdgeMargin
	}
	y := sh*0.56 - h/2
	y = clampMobileOverlayY(y, h, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
	return core.WindowFrame{
		X:      x,
		Y:      y,
		Move:   true,
		Width:  w,
		Height: h,
	}
}

func (c *mobilePetOverlayController) isAndroidSupportedOnEngine() bool {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return false
	}
	return c.isAndroidOS
}

func (c *mobilePetOverlayController) openOverlayOnEngine() bool {
	if !c.isAndroidSupportedOnEngine() {
		return false
	}

	c.mu.Lock()
	existing := c.win
	prefs := c.prefs
	c.mu.Unlock()

	w, h := mobileOverlayBaseSize(prefs.Style)
	if existing != nil && !existing.Closed() {
		existing.Show()
		c.mu.Lock()
		c.visibleMirror = existing.Visible()
		c.hiddenForCapture = false
		c.mu.Unlock()
		c.applyOverlaySizeOnEngine(existing, false)
		return true
	}

	frame := c.defaultFrameOnEngine(w, h)
	if prefs.HasPosition {
		sw, sh := c.screenBoundsOnEngine()
		frame = core.WindowFrame{
			X:      snapMobileOverlayX(core.Points(prefs.X), w, sw, mobileOverlayEdgeMargin),
			Y:      clampMobileOverlayY(core.Points(prefs.Y), h, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin),
			Move:   true,
			Width:  w,
			Height: h,
		}
	}

	var opened *mobile.Overlay
	opened = mobile.OpenOverlay(c.cx, mobile.OverlayOptions{
		Width:      w,
		Height:     h,
		Frame:      frame,
		Passive:    prefs.Passive,
		Accessible: true,
		OnEnd: func(reason core.OverlayEnd) {
			c.handleOverlayEndedOnEngine(opened, reason)
		},
	}, c.renderOverlayContent)

	if opened == nil {
		c.mu.Lock()
		c.visibleMirror = false
		c.lastEndReason = "当前环境无法打开系统悬浮窗"
		c.mu.Unlock()
		return false
	}

	isOpen := !opened.Closed()
	isVis := isOpen && opened.Visible()
	c.mu.Lock()
	if isOpen {
		c.win = opened
		c.visibleMirror = isVis
		c.hiddenForCapture = false
		c.lastEndReason = ""
		c.permCache = core.OverlayGranted
		c.permKnown = true
	} else {
		c.visibleMirror = false
	}
	c.mu.Unlock()

	if isOpen && c.onActiveChange != nil {
		c.onActiveChange(true)
	}
	return isOpen
}

func (c *mobilePetOverlayController) closeOverlayOnEngine(clearEnabled bool, notifyInactive bool) {
	c.mu.Lock()
	if clearEnabled {
		c.prefs.Enabled = false
		c.savePrefsLocked()
	}
	w := c.win
	c.win = nil
	c.visibleMirror = false
	c.hiddenForCapture = false
	c.mu.Unlock()

	c.menuOpenSig.Set(false)
	if w != nil && !w.Closed() {
		w.Close()
	}
	if notifyInactive && c.onActiveChange != nil {
		c.onActiveChange(false)
	}
}

// captureHideWaitTimeout bounds how long TemporarilyHideForCapture waits for the
// engine goroutine to execute Window.Hide(). Package var so unit tests can verify
// timeout recovery deterministically.
var captureHideWaitTimeout = 400 * time.Millisecond

// TemporarilyHideForCapture hides the floating overlay during L1 frame capture
// (without closing OverlayService or mutating prefs.Enabled) so Kurisu's bright
// overlay never defeats FLAG_SECURE black-screen checks or photobombs the frame.
// Returns an idempotent restore function that cancels or undoes the hide even if
// the initial 400ms wait timed out. Must NOT be called from the engine goroutine.
func (c *mobilePetOverlayController) TemporarilyHideForCapture() func() {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return func() {}
	}
	var restored atomic.Bool
	done := make(chan bool, 1)
	c.cx.Post(func() {
		if c.cx.Disposed() {
			done <- false
			return
		}
		// If restore already ran after a 400ms wait timeout before this queued hide
		// reached the engine goroutine, cancel the hide so the overlay never stays hidden.
		if restored.Load() {
			done <- false
			return
		}
		c.mu.Lock()
		w := c.win
		wasVis := w != nil && !w.Closed() && w.Visible()
		if wasVis {
			c.hiddenForCapture = true
		}
		c.mu.Unlock()
		if wasVis {
			w.Hide()
			c.mu.Lock()
			c.visibleMirror = false
			c.mu.Unlock()
		}
		done <- wasVis
	})
	hid := false
	timedOut := false
	select {
	case hid = <-done:
	case <-time.After(captureHideWaitTimeout):
		timedOut = true
	}
	if hid {
		// Brief settle so SurfaceFlinger composites without the overlay surface.
		time.Sleep(80 * time.Millisecond)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			restored.Store(true)
			if (!hid && !timedOut) || c.cx == nil || c.cx.Disposed() {
				return
			}
			c.cx.Post(func() {
				if c.cx.Disposed() {
					return
				}
				c.mu.Lock()
				w := c.win
				shouldShow := c.hiddenForCapture && w != nil && !w.Closed()
				c.hiddenForCapture = false
				c.mu.Unlock()
				if shouldShow {
					w.Show()
					c.mu.Lock()
					c.visibleMirror = w.Visible()
					c.mu.Unlock()
				}
			})
		})
	}
}

func (c *mobilePetOverlayController) handleOverlayEndedOnEngine(source *mobile.Overlay, reason core.OverlayEnd) {
	msg := mobileOverlayEndMessage(reason)
	log.Printf("amadeus-nsgo: mobile overlay ended (%s): %s", reason.String(), msg)

	c.mu.Lock()
	if source == nil || c.win == source {
		c.win = nil
		c.visibleMirror = false
		c.hiddenForCapture = false
	}
	switch reason {
	case core.OverlayEndDenied, core.OverlayEndRevoked:
		c.permCache = core.OverlayDenied
		c.permKnown = true
	case core.OverlayEndUnavailable:
		c.permCache = core.OverlayUnavailable
		c.permKnown = true
	}
	c.lastEndReason = msg
	c.prefs.Enabled = false
	c.savePrefsLocked()
	c.mu.Unlock()

	c.menuOpenSig.Set(false)
	if c.onActiveChange != nil {
		c.onActiveChange(false)
	}
	if c.emitEvent != nil {
		c.emitEvent("pet.overlayEnded", map[string]any{
			"reason":  reason.String(),
			"message": msg,
		})
	}
	if c.onCapsChanged != nil {
		c.onCapsChanged()
	}
}

func (c *mobilePetOverlayController) applyOverlaySizeOnEngine(win *mobile.Overlay, menuOpen bool) {
	if win == nil || win.Closed() {
		return
	}
	c.mu.RLock()
	style := c.prefs.Style
	c.mu.RUnlock()

	w, h := mobileOverlayBaseSize(style)
	if menuOpen {
		if mobileOverlayMenuW > w {
			w = mobileOverlayMenuW
		}
		if mobileOverlayMenuH > h {
			h = mobileOverlayMenuH
		}
	}
	cur := win.Frame()
	sw, sh := c.screenBoundsOnEngine()
	x := cur.X
	y := cur.Y
	if !cur.Move {
		f := c.defaultFrameOnEngine(w, h)
		x, y = f.X, f.Y
	} else {
		// Keep anchored near whichever edge the overlay sits on when expanding/collapsing.
		if cur.X+cur.Width/2 >= sw/2 {
			x = sw - w - mobileOverlayEdgeMargin
		} else {
			x = mobileOverlayEdgeMargin
		}
		y = clampMobileOverlayY(y, h, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
	}
	win.SetFrame(core.WindowFrame{
		X:      x,
		Y:      y,
		Move:   true,
		Width:  w,
		Height: h,
	})
}

func (c *mobilePetOverlayController) recordPositionOnEngine(x, y float32) {
	c.mu.Lock()
	c.prefs.HasPosition = true
	c.prefs.X = x
	c.prefs.Y = y
	c.savePrefsLocked()
	c.mu.Unlock()
}

func (c *mobilePetOverlayController) Status() host.PetStatus {
	if c == nil {
		return host.PetStatus{Supported: false, Mode: "overlay", Reason: "当前平台不支持悬浮窗形象"}
	}
	c.mu.RLock()
	prefs := c.prefs
	visible := c.visibleMirror
	perm := c.permCache
	permKnown := c.permKnown
	lastReason := c.lastEndReason
	c.mu.RUnlock()

	supported := c.cx != nil && !c.cx.Disposed() && c.isAndroidOS
	permStr := "unknown"
	if permKnown {
		permStr = mapOverlayPermissionString(perm)
		if perm == core.OverlayUnavailable {
			supported = false
		}
	}
	reason := lastReason
	if !supported && reason == "" {
		reason = "当前平台不支持 Android 系统悬浮窗"
	} else if supported && permKnown && perm == core.OverlayDenied && reason == "" {
		reason = mobileOverlayEndMessage(core.OverlayEndDenied)
	}

	return host.PetStatus{
		Supported:          supported,
		Visible:            visible,
		Enabled:            prefs.Enabled && visible,
		AlwaysOnTop:        true,
		AllWorkspaces:      true,
		ClickThroughLocked: prefs.Passive,
		Passive:            prefs.Passive,
		Mode:               "overlay",
		Style:              normalizeMobileOverlayStyle(prefs.Style),
		Muted:              prefs.Muted,
		Permission:         permStr,
		Skin:               prefs.Skin,
		Scale:              1.0,
		Reason:             reason,
	}
}

func (c *mobilePetOverlayController) CapabilitySnapshot() *host.PetCap {
	st := c.Status()
	return &host.PetCap{
		Supported:          st.Supported,
		Visible:            st.Visible,
		AlwaysOnTop:        st.AlwaysOnTop,
		AllWorkspaces:      st.AllWorkspaces,
		ClickThroughLocked: st.ClickThroughLocked,
		Mode:               st.Mode,
		Style:              st.Style,
		Muted:              st.Muted,
		Permission:         st.Permission,
		Reason:             st.Reason,
	}
}

func (c *mobilePetOverlayController) SetLookHandlers(onLookOnce func(), onStopProjection func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onLookOnce = onLookOnce
	c.onStopProjection = onStopProjection
	c.mu.Unlock()
}

func (c *mobilePetOverlayController) IsVisible() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	vis := c.visibleMirror
	c.mu.RUnlock()
	return vis
}

func (c *mobilePetOverlayController) IsMuted() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	muted := c.prefs.Muted
	c.mu.RUnlock()
	return muted
}

func (c *mobilePetOverlayController) SetLookBusy(busy bool) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if !c.cx.Disposed() {
			c.lookBusySig.Set(busy)
		}
	})
}

func (c *mobilePetOverlayController) SetProjectionActive(active bool) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if !c.cx.Disposed() {
			c.projectionActiveSig.Set(active)
		}
	})
}

// ShowAlertBubble displays an L0/L1 bubble with optional emotion, clip, and tap route.
// Missing clips silently fall back to the static layered expression.
func (c *mobilePetOverlayController) ShowAlertBubble(text, emotion, clipID string, d time.Duration, force bool, tapRoute string) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		if !force {
			c.mu.RLock()
			open := c.win != nil && !c.win.Closed() && c.win.Visible()
			muted := c.prefs.Muted
			c.mu.RUnlock()
			if !open || muted {
				return
			}
		}
		route := strings.TrimSpace(tapRoute)
		if route == "" {
			route = "/chat"
		}
		c.bubbleTapRouteSig.Set(route)
		c.showLocalBubbleOnEngine(text, emotion, d, force)
		if clipID = strings.TrimSpace(clipID); clipID != "" && c.hub != nil && c.sprites != nil {
			snap := c.hub.Snapshot()
			if !snap.Speaking && !snap.Recording && !snap.InCall {
				skin := c.activeSkinOnEngine()
				if skin == "default" && !c.sprites.ClipFrame(skin, clipID, 0).Done {
					c.hub.ApplyPatch(host.StageStatePayload{Clip: clipID})
				}
			}
		}
	})
}

func (c *mobilePetOverlayController) showLocalBubbleOnEngine(text, emotion string, d time.Duration, force bool) {
	if c == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if !force && c.mutedSig.GetUntracked() {
		return
	}
	if d <= 0 {
		d = mobileOverlayBubbleExpiry
	}
	now := c.nowFn()
	c.localBubbleSig.Set(text)
	c.localBubbleForcedSig.Set(force)
	c.localEmotionSig.Set(strings.TrimSpace(emotion))
	c.localBubbleAt.Set(now)
	c.bubbleExpireSig.Set(now.Add(d))
}

func (c *mobilePetOverlayController) ShowBubbleWithSlot(slot petBubbleSlot, text, emotion string, d time.Duration) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		c.mu.RLock()
		open := c.win != nil && !c.win.Closed() && c.win.Visible()
		muted := c.prefs.Muted
		c.mu.RUnlock()
		if !open || muted {
			return
		}
		c.showLocalBubbleOnEngine(text, emotion, d, false)
		if c.hub != nil && c.sprites != nil {
			snap := c.hub.Snapshot()
			if !snap.IsBusyForProactive() && !snap.Focus && snap.Clip == "" {
				skin := c.activeSkinOnEngine()
				if skin == "default" {
					if clipID := petBubbleClipForSlot(slot); clipID != "" && !c.sprites.ClipFrame(skin, clipID, 0).Done {
						c.hub.ApplyPatch(host.StageStatePayload{Clip: clipID})
					}
				}
			}
		}
	})
}

func (c *mobilePetOverlayController) activeSkinOnEngine() string {
	skin := strings.TrimSpace(c.skinOverrideSig.GetUntracked())
	if skin == "" && c.hub != nil {
		skin = strings.TrimSpace(c.hub.Snapshot().Skin)
	}
	if skin != "christmas" {
		return "default"
	}
	return skin
}

func (c *mobilePetOverlayController) SetStyleOnEngine(style string) {
	norm := normalizeMobileOverlayStyle(style)
	c.mu.Lock()
	changed := c.prefs.Style != norm
	c.prefs.Style = norm
	c.savePrefsLocked()
	win := c.win
	c.mu.Unlock()
	c.styleSig.Set(norm)
	if changed && win != nil && !win.Closed() {
		c.applyOverlaySizeOnEngine(win, c.menuOpenSig.GetUntracked())
	}
}

func (c *mobilePetOverlayController) SetMutedOnEngine(muted bool) {
	c.mu.Lock()
	c.prefs.Muted = muted
	c.savePrefsLocked()
	c.mu.Unlock()
	c.mutedSig.Set(muted)
	if muted {
		c.localBubbleSig.Set("")
		c.localBubbleForcedSig.Set(false)
		c.localEmotionSig.Set("")
		c.bubbleExpireSig.Set(time.Time{})
	}
}

func (c *mobilePetOverlayController) SetPassiveOnEngine(passive bool) {
	c.mu.Lock()
	changed := c.prefs.Passive != passive
	c.prefs.Passive = passive
	c.savePrefsLocked()
	wasOpen := c.win != nil && !c.win.Closed()
	c.mu.Unlock()
	c.passiveSig.Set(passive)
	c.menuOpenSig.Set(false)
	if changed && wasOpen {
		// Passive controls Android FLAG_NOT_TOUCHABLE & max obscuring opacity at window creation.
		// Pass notifyInactive=false so reopening to apply Passive does NOT emit overlay.state(false)
		// and kill an active L1 ScreenProjectionService session (C12).
		c.closeOverlayOnEngine(false, false)
		c.openOverlayOnEngine()
	}
}

func (c *mobilePetOverlayController) SetSkinOnEngine(skin string) {
	if strings.TrimSpace(skin) != "christmas" {
		skin = "default"
	}
	c.mu.Lock()
	c.prefs.Skin = skin
	c.savePrefsLocked()
	c.mu.Unlock()
	if c.hub != nil {
		// Keep skinOverrideSig empty so future main-stage skin changes continue syncing.
		c.skinOverrideSig.Set("")
		c.hub.SetSkin(skin)
	} else {
		c.skinOverrideSig.Set(skin)
	}
	if c.emitEvent != nil {
		c.emitEvent("pet.quickAction", map[string]any{"action": "setSkin", "skin": skin})
	}
}

// Control handles the "pet.control" bridge op on Android mobile overlay.
func (c *mobilePetOverlayController) Control(req host.PetControlRequest) (host.PetStatus, error) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return host.PetStatus{Supported: false, Mode: "overlay", Reason: "悬浮窗控制器未就绪"}, nil
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = host.PetControlActionStatus
	}

	if action == host.PetControlActionBubble {
		if req.Text == nil || strings.TrimSpace(*req.Text) == "" {
			return host.PetStatus{}, errors.New("bubble text is required")
		}
		emotion := ""
		if req.Emotion != nil {
			emotion = strings.TrimSpace(*req.Emotion)
		}
		dur := resolvePetBubbleDuration(req.DurationMs, req.Duration)
		done := make(chan host.PetStatus, 1)
		c.cx.Post(func() {
			if !c.cx.Disposed() {
				c.showLocalBubbleOnEngine(*req.Text, emotion, dur, false)
			}
			done <- c.Status()
		})
		select {
		case st := <-done:
			return st, nil
		case <-time.After(uiCallTimeout):
			return c.Status(), errors.New("overlay bubble timed out")
		}
	}

	type reply struct {
		st  host.PetStatus
		err error
	}
	ch := make(chan reply, 1)
	c.cx.Post(func() {
		if c.cx.Disposed() {
			ch <- reply{st: c.Status(), err: errors.New("app scope disposed")}
			return
		}
		if !c.isAndroidSupportedOnEngine() {
			ch <- reply{st: c.Status()}
			return
		}

		applyPrefs := func() {
			if req.Style != nil {
				c.SetStyleOnEngine(*req.Style)
			}
			if req.Muted != nil {
				c.SetMutedOnEngine(*req.Muted)
			}
			if req.Passive != nil {
				c.SetPassiveOnEngine(*req.Passive)
			} else if req.ClickThroughLocked != nil {
				c.SetPassiveOnEngine(*req.ClickThroughLocked)
			}
			if req.Skin != nil {
				c.SetSkinOnEngine(*req.Skin)
			}
		}

		switch action {
		case host.PetControlActionStatus:
			mobile.OverlayPermission(c.cx, func(p core.OverlayPermission) {
				c.mu.Lock()
				c.permCache = p
				c.permKnown = true
				c.mu.Unlock()
				ch <- reply{st: c.Status()}
			})
			return

		case host.PetControlActionHide:
			applyPrefs()
			c.closeOverlayOnEngine(true, true)
			if c.onCapsChanged != nil {
				c.onCapsChanged()
			}
			ch <- reply{st: c.Status()}
			return

		case host.PetControlActionUpdate:
			applyPrefs()
			if c.onCapsChanged != nil {
				c.onCapsChanged()
			}
			ch <- reply{st: c.Status()}
			return

		case host.PetControlActionToggle:
			c.mu.RLock()
			visible := c.win != nil && !c.win.Closed() && c.win.Visible()
			c.mu.RUnlock()
			if visible {
				applyPrefs()
				c.closeOverlayOnEngine(true, true)
				if c.onCapsChanged != nil {
					c.onCapsChanged()
				}
				ch <- reply{st: c.Status()}
				return
			}
			fallthrough

		case host.PetControlActionShow:
			applyPrefs()
			mobile.OverlayPermission(c.cx, func(p core.OverlayPermission) {
				c.mu.Lock()
				c.permCache = p
				c.permKnown = true
				if p != core.OverlayGranted {
					c.prefs.Enabled = false
					c.savePrefsLocked()
					if p == core.OverlayUnavailable {
						c.lastEndReason = mobileOverlayEndMessage(core.OverlayEndUnavailable)
					} else {
						c.lastEndReason = mobileOverlayEndMessage(core.OverlayEndDenied)
					}
					c.mu.Unlock()
					if c.onCapsChanged != nil {
						c.onCapsChanged()
					}
					ch <- reply{st: c.Status()}
					return
				}
				c.prefs.Enabled = true
				c.lastEndReason = ""
				c.savePrefsLocked()
				c.mu.Unlock()

				c.openOverlayOnEngine()
				if c.onCapsChanged != nil {
					c.onCapsChanged()
				}
				ch <- reply{st: c.Status()}
			})
			return

		default:
			ch <- reply{st: c.Status()}
		}
	})

	select {
	case r := <-ch:
		return r.st, r.err
	case <-time.After(uiCallTimeout):
		return c.Status(), errors.New("overlay control timed out")
	}
}

func (c *mobilePetOverlayController) openMainRouteOnEngine(path string) {
	c.menuOpenSig.Set(false)
	c.mu.RLock()
	win := c.win
	c.mu.RUnlock()
	if win != nil && !win.Closed() {
		c.applyOverlaySizeOnEngine(win, false)
	}
	target := strings.TrimSpace(path)
	if target == "" {
		target = "/chat"
	}
	if c.showMain != nil {
		c.showMain()
	}
	if c.navigateTo != nil {
		c.navigateTo(target)
	}
}

func (c *mobilePetOverlayController) openMainChatOnEngine() {
	c.openMainRouteOnEngine("/chat")
}

func (c *mobilePetOverlayController) triggerLookOnceOnEngine() {
	c.menuOpenSig.Set(false)
	c.mu.RLock()
	win := c.win
	fn := c.onLookOnce
	c.mu.RUnlock()
	if win != nil && !win.Closed() {
		c.applyOverlaySizeOnEngine(win, false)
	}
	if fn != nil {
		fn()
		return
	}
	c.showLocalBubbleOnEngine("当前环境暂未启用「看看这条」看屏功能。", "shy", 4*time.Second, true)
}

func (c *mobilePetOverlayController) triggerStopProjectionOnEngine() {
	c.menuOpenSig.Set(false)
	c.mu.RLock()
	win := c.win
	fn := c.onStopProjection
	c.mu.RUnlock()
	if win != nil && !win.Closed() {
		c.applyOverlaySizeOnEngine(win, false)
	}
	if fn != nil {
		fn()
	}
}

func (c *mobilePetOverlayController) triggerTapReactionOnEngine() {
	if c.mutedSig.GetUntracked() {
		return
	}
	c.mu.Lock()
	idx := c.lastTapIdx % len(mobileOverlayTapQuips)
	c.lastTapIdx++
	c.mu.Unlock()
	quip := mobileOverlayTapQuips[idx]
	c.showLocalBubbleOnEngine(quip, "happy", 4*time.Second, false)

	if c.hub != nil && c.sprites != nil {
		snap := c.hub.Snapshot()
		if !snap.Speaking && !snap.Recording && !snap.Focus && snap.Clip == "" {
			skin := c.activeSkinOnEngine()
			if skin == "default" && !c.sprites.ClipFrame(skin, petGesturePetClip, 0).Done {
				c.hub.ApplyPatch(host.StageStatePayload{Clip: petGesturePetClip})
			}
		}
	}
}

func (c *mobilePetOverlayController) toggleMenuOnEngine() {
	next := !c.menuOpenSig.GetUntracked()
	c.menuOpenSig.Set(next)
	c.mu.RLock()
	win := c.win
	c.mu.RUnlock()
	if win != nil && !win.Closed() {
		c.applyOverlaySizeOnEngine(win, next)
	}
}
