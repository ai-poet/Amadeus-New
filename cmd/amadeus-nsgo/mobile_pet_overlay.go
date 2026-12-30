package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"math"
	"math/rand/v2"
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

func (c *mobilePetOverlayController) renderOverlayContent(overlayScope *core.Scope) core.Node {
	breathY := core.NewSignal[core.Points](overlayScope, 0)
	blinking := core.NewSignal(overlayScope, false)
	clipActiveSig := core.NewSignal(overlayScope, false)
	clipRevSig := core.NewSignal(overlayScope, uint64(0))
	bubbleTickSig := core.NewSignal(overlayScope, uint64(0))
	mouthFallbackSig := core.NewSignal[float32](overlayScope, 0)

	// Keep visibleMirror in sync with overlay window visibility changes on engine goroutine.
	overlayScope.Effect(func() {
		c.mu.RLock()
		w := c.win
		c.mu.RUnlock()
		if w != nil && !w.Closed() {
			vis := w.Visible()
			c.mu.Lock()
			if c.win == w {
				c.visibleMirror = vis
			}
			c.mu.Unlock()
		}
	})

	var (
		clipPlaying        bool
		clipID             string
		clipSkin           string
		clipImage          core.ImageSource
		clipElapsed        time.Duration
		clipLastFrameIdx   = -1
		clipSuppressBlink  bool
		clipSuppressBreath bool
		lastHubClipSeq     uint64
		clipEffectInited   bool
	)

	stopClipPlayback := func() {
		if clipPlaying {
			clipPlaying = false
			clipID = ""
			clipSkin = ""
			clipElapsed = 0
			clipLastFrameIdx = -1
			clipSuppressBlink = false
			clipSuppressBreath = false
			if c.sprites != nil {
				c.sprites.ClearClipCache()
			}
		}
		if !clipImage.Empty() {
			clipImage = core.ImageSource{}
			clipRevSig.Set(clipRevSig.GetUntracked() + 1)
		}
		if clipActiveSig.GetUntracked() {
			clipActiveSig.Set(false)
		}
	}

	startClipPlayback := func(skin, id string) {
		id = strings.TrimSpace(id)
		if id == "" || c.sprites == nil {
			stopClipPlayback()
			return
		}
		fr := c.sprites.ClipFrame(skin, id, 0)
		if fr.Done || fr.Image.Empty() {
			stopClipPlayback()
			return
		}
		clipPlaying = true
		clipID = id
		clipSkin = skin
		clipImage = fr.Image
		clipElapsed = 0
		clipLastFrameIdx = fr.FrameIndex
		clipSuppressBlink = fr.SuppressBlink
		clipSuppressBreath = fr.SuppressBreath
		if clipSuppressBreath {
			breathY.Set(0)
		}
		if clipSuppressBlink && blinking.GetUntracked() {
			blinking.Set(false)
		}
		clipRevSig.Set(clipRevSig.GetUntracked() + 1)
		clipActiveSig.Set(true)
	}

	if c.hub != nil && c.hub.Signal() != nil {
		overlayScope.Effect(func() {
			snap := c.hub.Signal().Get()
			skin := c.skinOverrideSig.Get()
			if skin == "" {
				skin = snap.Skin
			}
			if skin != "christmas" {
				skin = "default"
			}
			if clipEffectInited && snap.ClipSeq == lastHubClipSeq {
				if clipPlaying && skin != clipSkin {
					stopClipPlayback()
				}
				return
			}
			clipEffectInited = true
			lastHubClipSeq = snap.ClipSeq
			nextClip := strings.TrimSpace(snap.Clip)
			if nextClip == "" {
				stopClipPlayback()
				return
			}
			if clipPlaying && clipID == nextClip && clipSkin == skin && clipElapsed < 500*time.Millisecond {
				return
			}
			startClipPlayback(skin, nextClip)
		})
	}

	// ~15fps animation loop: clip frames + breathing + blinking + bubble expiry + fallback lip-sync.
	var phase float64
	nextBlinkAt := c.nowFn().Add(time.Duration(2600+rand.IntN(3200)) * time.Millisecond)
	var blinkEndAt time.Time
	var hadActiveReminder bool
	var hadActiveSubtitle bool

	var animStop func() bool
	var scheduleTick func()
	scheduleTick = func() {
		if overlayScope.Disposed() {
			return
		}
		overlayScope.Run(func() {
			animStop = overlayScope.AfterFunc(mobileOverlayAnimTick, func() {
				if overlayScope.Disposed() {
					return
				}
				if clipPlaying && c.sprites != nil {
					clipElapsed += mobileOverlayAnimTick
					fr := c.sprites.ClipFrame(clipSkin, clipID, clipElapsed)
					if fr.Done || fr.Image.Empty() {
						finishedID := clipID
						stopClipPlayback()
						if c.hub != nil && finishedID != "" && c.hub.Snapshot().Clip == finishedID {
							c.hub.ClearClip()
						}
					} else if fr.FrameIndex != clipLastFrameIdx {
						clipLastFrameIdx = fr.FrameIndex
						clipImage = fr.Image
						clipRevSig.Set(clipRevSig.GetUntracked() + 1)
					}
				}

				if clipPlaying && clipSuppressBreath {
					breathY.Set(0)
				} else {
					phase += 0.165
					if phase > math.Pi*2 {
						phase -= math.Pi * 2
					}
					amp := 1.8
					if c.hub != nil && c.hub.Snapshot().Focus {
						amp = 1.0
					}
					breathY.Set(core.Points(math.Sin(phase) * amp))
				}

				now := c.nowFn()
				if clipPlaying && clipSuppressBlink {
					if blinking.GetUntracked() {
						blinking.Set(false)
					}
				} else if blinking.GetUntracked() {
					if now.After(blinkEndAt) {
						blinking.Set(false)
						nextBlinkAt = now.Add(time.Duration(2600+rand.IntN(3200)) * time.Millisecond)
					}
				} else if now.After(nextBlinkAt) {
					blinking.Set(true)
					blinkEndAt = now.Add(110 * time.Millisecond)
				}

				if until := c.bubbleExpireSig.GetUntracked(); !until.IsZero() && now.After(until) {
					c.localBubbleSig.Set("")
					c.localBubbleForcedSig.Set(false)
					c.localEmotionSig.Set("")
					c.bubbleExpireSig.Set(time.Time{})
				}

				// Expire stage reminder (12s) and non-speaking subtitle (5s) bubbles reactively,
				// and drive fallback lip-sync signal when speaking without MouthLevel updates.
				if c.hub != nil {
					snap := c.hub.Snapshot()
					remActive := strings.TrimSpace(snap.ReminderText) != "" && now.Sub(snap.ReminderAt) < 12*time.Second
					subActive := strings.TrimSpace(snap.Subtitle) != "" && (snap.Speaking || now.Sub(snap.SubtitleAt) < mobileOverlayBubbleExpiry)
					if (hadActiveReminder && !remActive) || (hadActiveSubtitle && !subActive) {
						bubbleTickSig.Set(bubbleTickSig.GetUntracked() + 1)
					}
					hadActiveReminder = remActive
					hadActiveSubtitle = subActive

					if snap.Speaking && snap.MouthLevel < 0.16 {
						mouthFallbackSig.Set(float32(0.18 + 0.25*math.Abs(math.Sin(phase*2.2))))
					} else if mouthFallbackSig.GetUntracked() != 0 {
						mouthFallbackSig.Set(0)
					}
				}

				scheduleTick()
			})
		})
	}
	scheduleTick()
	overlayScope.Cleanup(func() {
		if animStop != nil {
			animStop()
		}
		if c.sprites != nil {
			c.sprites.ClearClipCache()
		}
	})

	activeFrame := core.NewMemoFunc(overlayScope, func() petSpriteFrame {
		if c.sprites == nil {
			return petSpriteFrame{}
		}
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		skin := c.skinOverrideSig.Get()
		if skin == "" {
			skin = snap.Skin
		}
		if skin != "christmas" {
			skin = "default"
		}
		expr := snap.Expression
		if localEmo := strings.TrimSpace(c.localEmotionSig.Get()); localEmo != "" && !snap.Speaking {
			if until := c.bubbleExpireSig.Get(); until.IsZero() || !c.nowFn().After(until) {
				expr = localEmo
			}
		}
		lvl := float32(0)
		if snap.Speaking {
			lvl = snap.MouthLevel
			if lvl < 0.16 {
				lvl = mouthFallbackSig.Get()
				if lvl < 0.16 {
					lvl = float32(0.18 + 0.25*math.Abs(math.Sin(phase*2.2)))
				}
			}
		}
		return c.sprites.ResolveFrame(skin, expr, blinking.Get(), lvl)
	}, nil)

	bubbleText := core.NewMemo(overlayScope, func() string {
		_ = bubbleTickSig.Get()
		now := c.nowFn()
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		if strings.TrimSpace(snap.ReminderText) != "" && now.Sub(snap.ReminderAt) < 12*time.Second {
			return "⏰ " + strings.TrimSpace(snap.ReminderText)
		}
		local := strings.TrimSpace(c.localBubbleSig.Get())
		localForced := c.localBubbleForcedSig.Get()
		localAt := c.localBubbleAt.Get()
		if until := c.bubbleExpireSig.Get(); !until.IsZero() && now.After(until) {
			local = ""
			localForced = false
		}
		// User-initiated forced bubbles (such as L1「看看这条」commentary/status) must
		// remain visible even when overlay ambient bubbles/voice are muted (C9).
		if local != "" && localForced {
			return local
		}
		if c.mutedSig.Get() {
			return ""
		}
		sub := strings.TrimSpace(snap.Subtitle)
		subActive := sub != "" && (snap.Speaking || now.Sub(snap.SubtitleAt) < mobileOverlayBubbleExpiry)
		if subActive && (local == "" || snap.SubtitleAt.After(localAt)) {
			return sub
		}
		return local
	})

	capsuleLabel := core.NewMemo(overlayScope, func() string {
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		switch {
		case snap.Speaking:
			return "回应中"
		case snap.InCall:
			return "通话中"
		case snap.Focus:
			return "专注中"
		case c.mutedSig.Get():
			return "已静音"
		default:
			return "对话"
		}
	})

	// Drag-to-move with edge snap on release.
	// Android's Gestures reports PanEvent.Translation in window-local coordinates
	// (e.getX() - downX). Reading the current window frame cur on each step gives
	// cur.X + Translation.X = startWinX + (screenX - startScreenX), avoiding
	// feedback oscillation while the WindowManager window moves under the finger.
	var dragging bool
	var dragWidth, dragHeight core.Points
	onPan := func(ev core.PanEvent) {
		cur := overlayScope.Env().WindowFrame()
		w, h := cur.Width, cur.Height
		if w <= 0 || h <= 0 {
			w, h = mobileOverlayBaseSize(c.styleSig.GetUntracked())
		}
		switch ev.Phase {
		case core.GestureBegan:
			dragging = true
			dragWidth, dragHeight = w, h
		case core.GestureChanged:
			if !dragging {
				return
			}
			nx := cur.X + ev.Translation.X
			ny := cur.Y + ev.Translation.Y
			overlayScope.SetWindowFrame(core.WindowFrame{
				X:      nx,
				Y:      ny,
				Move:   true,
				Width:  dragWidth,
				Height: dragHeight,
			})
		case core.GestureEnded, core.GestureCancelled:
			if !dragging {
				return
			}
			dragging = false
			sw, sh := c.screenBoundsOnEngine()
			nx := snapMobileOverlayX(cur.X+ev.Translation.X, dragWidth, sw, mobileOverlayEdgeMargin)
			ny := clampMobileOverlayY(cur.Y+ev.Translation.Y, dragHeight, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
			overlayScope.SetWindowFrame(core.WindowFrame{
				X:      nx,
				Y:      ny,
				Move:   true,
				Width:  dragWidth,
				Height: dragHeight,
			})
			c.recordPositionOnEngine(float32(nx), float32(ny))
		}
	}

	spriteLayer := func(getSrc func() core.ImageSource, offsetFn func() core.Transform) core.Node {
		return core.Image{
			SourceFunc: getSrc,
			ResizeMode: core.Contain,
			StyleFunc: func() core.Style {
				st := core.Style{
					Position:      core.Absolute,
					Top:           core.Pt(0),
					Left:          core.Pt(0),
					Width:         core.Pct(100),
					Height:        core.Pct(100),
					PointerEvents: core.PointerEventsNone,
				}
				if offsetFn != nil {
					st.Transform = offsetFn()
				}
				return st
			},
		}
	}

	renderSpriteBox := func(side core.Points) core.Node {
		return core.View{
			TestID: "mobile-pet-sprite",
			StyleFunc: func() core.Style {
				return core.Style{
					Position: core.Relative,
					Width:    core.Pt(side),
					Height:   core.Pt(side),
					Transform: core.Transform{
						TranslateY: breathY.Get(),
					},
				}
			},
			Children: []core.Node{
				core.Show{
					When: func() bool { return !clipActiveSig.Get() },
					Then: func(*core.Scope) core.Node {
						return core.View{
							TestID: "mobile-pet-layered",
							Style: core.Style{
								Position: core.Absolute,
								Top:      core.Pt(0),
								Left:     core.Pt(0),
								Width:    core.Pct(100),
								Height:   core.Pct(100),
							},
							Children: []core.Node{
								spriteLayer(func() core.ImageSource { return activeFrame.Get().Underlay }, nil),
								spriteLayer(func() core.ImageSource { return activeFrame.Get().Body }, nil),
								spriteLayer(func() core.ImageSource { return activeFrame.Get().Head }, nil),
								spriteLayer(
									func() core.ImageSource { return activeFrame.Get().Mouth },
									func() core.Transform {
										fr := activeFrame.Get()
										if fr.MouthOffsetX == 0 && fr.MouthOffsetY == 0 {
											return core.Transform{}
										}
										s := float32(side)
										return core.Transform{
											TranslateX: core.Points(fr.MouthOffsetX * s),
											TranslateY: core.Points(fr.MouthOffsetY * s),
										}
									},
								),
							},
						}
					},
				},
				core.Show{
					When: clipActiveSig.Get,
					Then: func(*core.Scope) core.Node {
						return core.Image{
							TestID: "mobile-pet-clip",
							SourceFunc: func() core.ImageSource {
								_ = clipRevSig.Get()
								return clipImage
							},
							ResizeMode: core.Contain,
							Style: core.Style{
								Position:      core.Absolute,
								Top:           core.Pt(0),
								Left:          core.Pt(0),
								Width:         core.Pct(100),
								Height:        core.Pct(100),
								PointerEvents: core.PointerEventsNone,
							},
						}
					},
				},
			},
		}
	}

	bubbleNode := core.Show{
		When: func() bool { return bubbleText.Get() != "" && !c.menuOpenSig.Get() },
		Then: func(*core.Scope) core.Node {
			return core.View{
				TestID: "mobile-pet-bubble",
				OnPress: func(core.PressEvent) {
					c.openMainRouteOnEngine(c.bubbleTapRouteSig.GetUntracked())
				},
				Style: core.Style{
					Position:     core.Absolute,
					Top:          core.Pt(2),
					Left:         core.Pt(2),
					Right:        core.Pt(2),
					ZIndex:       4,
					Padding:      core.Symmetric(5, 8),
					Background:   core.RGBA(0x14111B, 0.94),
					BorderWidth:  1,
					BorderColor:  core.RGBA(0xFFD700, 0.52),
					CornerRadius: 10,
				},
				Children: []core.Node{
					core.Text{
						TestID:      "mobile-pet-bubble-text",
						ContentFunc: bubbleText.Get,
						MaxLines:    3,
						Style: core.Style{
							Color:        core.RGB(0xF6F0E2),
							FontSize:     10,
							LineHeight:   14,
							TextOverflow: core.EllipsizeTail,
						},
					},
				},
			}
		},
	}

	menuBtn := func(id string, labelFn func() string, danger bool, onPress func()) core.Node {
		color := core.RGB(0xF6F0E2)
		if danger {
			color = core.RGB(0xFF7B89)
		}
		return core.View{
			TestID: id,
			Role:   core.RoleButton,
			OnPress: func(core.PressEvent) {
				onPress()
			},
			Style: core.Style{
				Width:        core.Pct(100),
				Padding:      core.Symmetric(4, 8),
				CornerRadius: 8,
				Background:   core.RGBA(0x211B2D, 0.92),
				BorderWidth:  1,
				BorderColor:  core.RGBA(0xFFD700, 0.25),
			},
			Children: []core.Node{
				core.Text{
					ContentFunc: labelFn,
					Style: core.Style{
						Color:     color,
						FontSize:  11,
						TextAlign: core.TextAlignCenter,
					},
				},
			},
		}
	}

	menuNode := core.Show{
		When: c.menuOpenSig.Get,
		Then: func(*core.Scope) core.Node {
			return core.View{
				TestID: "mobile-pet-menu",
				Style: core.Style{
					Position:       core.Absolute,
					Top:            core.Pt(4),
					Left:           core.Pt(4),
					Right:          core.Pt(4),
					Bottom:         core.Pt(4),
					ZIndex:         10,
					Direction:      core.Column,
					JustifyContent: core.JustifyCenter,
					AlignItems:     core.AlignCenter,
					Gap:            4,
					Padding:        core.All(6),
					Background:     core.RGBA(0x110E18, 0.96),
					BorderWidth:    1,
					BorderColor:    core.RGBA(0xFFD700, 0.60),
					CornerRadius:   14,
				},
				Children: []core.Node{
					menuBtn("mobile-pet-menu-look", func() string {
						if c.lookBusySig.Get() {
							return "正在看画面…"
						}
						return "看看这条"
					}, false, func() {
						c.triggerLookOnceOnEngine()
					}),
					core.Show{
						When: c.projectionActiveSig.Get,
						Then: func(*core.Scope) core.Node {
							return menuBtn("mobile-pet-menu-stop-proj", func() string { return "结束投屏" }, true, func() {
								c.triggerStopProjectionOnEngine()
							})
						},
					},
					menuBtn("mobile-pet-menu-chat", func() string { return "打开对话" }, false, func() {
						c.openMainChatOnEngine()
					}),
					menuBtn("mobile-pet-menu-mute", func() string {
						if c.mutedSig.Get() {
							return "开启冒泡"
						}
						return "静音冒泡"
					}, false, func() {
						c.SetMutedOnEngine(!c.mutedSig.GetUntracked())
						c.toggleMenuOnEngine()
					}),
					menuBtn("mobile-pet-menu-style", func() string {
						if c.styleSig.Get() == mobileOverlayStylePhone {
							return "切无框立绘"
						}
						return "切红手机框"
					}, false, func() {
						next := mobileOverlayStylePhone
						if c.styleSig.GetUntracked() == mobileOverlayStylePhone {
							next = mobileOverlayStyleFrameless
						}
						c.SetStyleOnEngine(next)
						c.toggleMenuOnEngine()
					}),
					menuBtn("mobile-pet-menu-passive", func() string { return "触摸穿透" }, false, func() {
						c.SetPassiveOnEngine(true)
					}),
					menuBtn("mobile-pet-menu-hide", func() string { return "隐身关闭" }, true, func() {
						c.closeOverlayOnEngine(true, true)
						if c.onCapsChanged != nil {
							c.onCapsChanged()
						}
					}),
				},
			}
		},
	}

	framelessView := core.Show{
		When: func() bool { return c.styleSig.Get() != mobileOverlayStylePhone },
		Then: func(*core.Scope) core.Node {
			return core.View{
				TestID: "mobile-pet-frameless",
				Style: core.Style{
					Position:       core.Relative,
					Width:          core.Pct(100),
					Height:         core.Pct(100),
					Direction:      core.Column,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyEnd,
					Padding:        core.Edges{Top: 28, Bottom: 4, Left: 2, Right: 2},
					Gap:            2,
				},
				Children: []core.Node{
					bubbleNode,
					renderSpriteBox(108),
					// Bottom micro-capsule (dark-gold pill:「看看」L1 look-once,「对话」,「⋯」menu).
					core.View{
						TestID: "mobile-pet-capsule",
						Style: core.Style{
							Width:          core.Pt(108),
							Height:         core.Pt(26),
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Padding:        core.Symmetric(0, 6),
							Background:     core.RGBA(0x14111B, 0.92),
							BorderWidth:    1,
							BorderColor:    core.RGBA(0xFFD700, 0.48),
							CornerRadius:   13,
						},
						Children: []core.Node{
							core.View{
								TestID: "mobile-pet-look-btn",
								Role:   core.RoleButton,
								OnPress: func(core.PressEvent) {
									c.triggerLookOnceOnEngine()
								},
								StyleFunc: func() core.Style {
									bg := core.RGBA(0xFFD700, 0.16)
									if c.lookBusySig.Get() {
										bg = core.RGBA(0x03D5B7, 0.24)
									}
									return core.Style{
										Padding:      core.Symmetric(2, 5),
										CornerRadius: 9,
										Background:   bg,
									}
								},
								Children: []core.Node{
									core.Text{
										ContentFunc: func() string {
											if c.lookBusySig.Get() {
												return "看中"
											}
											return "看看"
										},
										Style: core.Style{
											Color:    core.RGB(0xFFD700),
											FontSize: 9.5,
										},
									},
								},
							},
							core.View{
								TestID: "mobile-pet-open-chat",
								Role:   core.RoleButton,
								OnPress: func(core.PressEvent) {
									c.openMainChatOnEngine()
								},
								Style: core.Style{
									Direction:  core.Row,
									AlignItems: core.AlignCenter,
									Gap:        4,
								},
								Children: []core.Node{
									core.View{
										StyleFunc: func() core.Style {
											dot := core.RGB(0xFFD700)
											if c.mutedSig.Get() {
												dot = core.RGBA(0xA09AA8, 0.7)
											} else if c.hub != nil && c.hub.Signal() != nil {
												snap := c.hub.Signal().Get()
												if snap.Speaking || snap.InCall {
													dot = core.RGB(0x03D5B7)
												}
											}
											return core.Style{
												Width:        core.Pt(5),
												Height:       core.Pt(5),
												CornerRadius: 2.5,
												Background:   dot,
											}
										},
									},
									core.Text{
										ContentFunc: capsuleLabel.Get,
										Style: core.Style{
											Color:    core.RGB(0xF6F0E2),
											FontSize: 9.5,
										},
									},
								},
							},
							core.View{
								TestID: "mobile-pet-menu-btn",
								Role:   core.RoleButton,
								OnPress: func(core.PressEvent) {
									c.toggleMenuOnEngine()
								},
								Style: core.Style{
									Padding: core.Symmetric(2, 3),
								},
								Children: []core.Node{
									core.Text{
										Content: "⋯",
										Style: core.Style{
											Color:    core.RGB(0xFFD700),
											FontSize: 12,
										},
									},
								},
							},
						},
					},
				},
			}
		},
	}

	phoneView := core.Show{
		When: func() bool { return c.styleSig.Get() == mobileOverlayStylePhone },
		Then: func(*core.Scope) core.Node {
			// Proportional geometry of 300x520 Steins;Gate phone frame scaled to 112x194dp.
			scaleX := float64(mobileOverlayPhoneW) / float64(petPhoneWidth)
			scaleY := float64(mobileOverlayPhoneH) / float64(petPhoneHeight)
			scrX := core.Points(math.Round(float64(petPhoneScreenX) * scaleX))
			scrY := core.Points(math.Round(float64(petPhoneScreenY) * scaleY))
			scrW := core.Points(math.Round(float64(petPhoneScreenW) * scaleX))
			scrH := core.Points(math.Round(float64(petPhoneScreenH) * scaleY))
			scrR := core.Points(float64(petPhoneScreenRadius) * scaleX)

			return core.View{
				TestID: "mobile-pet-phone",
				Style: core.Style{
					Position: core.Relative,
					Width:    core.Pt(mobileOverlayPhoneW),
					Height:   core.Pt(mobileOverlayPhoneH),
				},
				Children: []core.Node{
					core.View{
						TestID: "mobile-pet-phone-screen",
						Style: core.Style{
							Position:       core.Absolute,
							Left:           core.Pt(scrX),
							Top:            core.Pt(scrY),
							Width:          core.Pt(scrW),
							Height:         core.Pt(scrH),
							CornerRadius:   scrR,
							Overflow:       core.Hidden,
							Direction:      core.Column,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyEnd,
							Padding:        core.Edges{Top: 4, Bottom: 4, Left: 2, Right: 2},
						},
						Children: []core.Node{
							core.Image{
								TestID: "mobile-pet-phone-bg",
								SourceFunc: func() core.ImageSource {
									if c.sprites == nil {
										return core.ImageSource{}
									}
									var snap StageSnapshot
									if c.hub != nil && c.hub.Signal() != nil {
										snap = c.hub.Signal().Get()
									}
									skin := c.skinOverrideSig.Get()
									if skin == "" {
										skin = snap.Skin
									}
									return c.sprites.BackgroundFor(skin, snap.ScenePlace, snap.SceneTime)
								},
								ResizeMode: core.Cover,
								Style: core.Style{
									Position:      core.Absolute,
									Left:          core.Pt(0),
									Top:           core.Pt(0),
									Width:         core.Pct(100),
									Height:        core.Pct(100),
									PointerEvents: core.PointerEventsNone,
								},
							},
							bubbleNode,
							renderSpriteBox(scrW - 4),
						},
					},
					core.Image{
						TestID:     "mobile-pet-phone-bezel",
						SourceFunc: phoneFrameSource,
						ResizeMode: core.Contain,
						Style: core.Style{
							Position:      core.Absolute,
							Top:           core.Pt(0),
							Left:          core.Pt(0),
							Width:         core.Pct(100),
							Height:        core.Pct(100),
							PointerEvents: core.PointerEventsNone,
						},
					},
				},
			}
		},
	}

	return core.View{
		TestID: "mobile-pet-overlay-root",
		OnPan:  onPan,
		OnPress: func(ev core.PressEvent) {
			if c.menuOpenSig.GetUntracked() {
				c.toggleMenuOnEngine()
				return
			}
			if ev.Clicks >= 2 {
				c.openMainChatOnEngine()
				return
			}
			c.triggerTapReactionOnEngine()
		},
		OnLongPress: func(core.PressEvent) {
			c.toggleMenuOnEngine()
		},
		OnContextMenu: func(core.ContextMenuEvent) {
			c.toggleMenuOnEngine()
		},
		Style: core.Style{
			Position:       core.Relative,
			Width:          core.Pct(100),
			Height:         core.Pct(100),
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
		},
		Children: []core.Node{
			framelessView,
			phoneView,
			menuNode,
		},
	}
}
