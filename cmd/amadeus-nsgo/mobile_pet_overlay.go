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

	// The red phone frame is the only floating overlay style.
	mobileOverlayStylePhone = "phone"

	mobileOverlayPhoneW = core.Points(112)
	mobileOverlayPhoneH = core.Points(194)

	mobileOverlayMenuW = core.Points(156)
	mobileOverlayMenuH = core.Points(252)

	// Expanded interactive panel dimensions: portrait above, home-style chat
	// thread plus input below, placed near the top/side so Android's soft
	// keyboard does not cover the input row.
	mobileOverlayPanelW = core.Points(272)
	mobileOverlayPanelH = core.Points(452)

	mobileOverlayEdgeMargin        = core.Points(8)
	mobileOverlayTopMargin         = core.Points(48)
	mobileOverlayBottomMargin      = core.Points(64)
	mobileOverlayEdgeSnapThreshold = core.Points(32)
	mobileOverlayDragSlop          = core.Points(14)
	mobileOverlayDragCooldown      = 200 * time.Millisecond

	// ~15fps tick keeps 12fps pre-rendered WebP clips, breathing, blinking, and lip-sync fluid
	// while remaining battery-friendly on mobile.
	mobileOverlayAnimTick     = 66 * time.Millisecond
	mobileOverlayBubbleExpiry = 5 * time.Second
	// Avatar reaction de-bounce: after a tap reaction fires, ignore further
	// taps for a short cooldown so an accidental extra touch does not fire again.
	mobileOverlayTapCooldown = 450 * time.Millisecond
	mobileOverlaySendTimeout = 15 * time.Second

	// On mobile a single tap on the portrait must not trigger a reaction bubble
	// (too easy to fire while scrolling or reaching for the phone). Require a
	// short multi-tap burst instead; desktop keeps the single-click semantics.
	mobileTapMultiClickCount  = 2
	mobileTapMultiClickWindow = 600 * time.Millisecond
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
		Style:   mobileOverlayStylePhone,
		Muted:   false,
		Passive: false,
		Skin:    "default",
	}
}

// normalizeMobileOverlayStyle migrates every stored style (including the
// retired "frameless" and any empty/unknown value) to the red phone frame,
// which is now the only floating overlay style.
func normalizeMobileOverlayStyle(raw string) string {
	return mobileOverlayStylePhone
}

func mobileOverlayBaseSize(style string) (core.Points, core.Points) {
	return mobileOverlayPhoneW, mobileOverlayPhoneH
}

func clampMobileOverlayX(x, width, screenWidth, margin core.Points) core.Points {
	if x < margin {
		return margin
	}
	if screenWidth > 0 {
		maxX := screenWidth - width - margin
		if maxX < margin {
			maxX = margin
		}
		if x > maxX {
			return maxX
		}
	}
	return x
}

// snapMobileOverlayX clamps x into the horizontal safe area and applies a
// restrained edge snap: only positions within mobileOverlayEdgeSnapThreshold
// of the left or right safe edge snap to that edge; all other positions stay
// at the user's free horizontal coordinate.
func snapMobileOverlayX(x, width, screenWidth, margin core.Points) core.Points {
	clamped := clampMobileOverlayX(x, width, screenWidth, margin)
	if screenWidth <= 0 {
		return clamped
	}
	maxX := screenWidth - width - margin
	if maxX <= margin {
		return margin
	}
	distLeft := clamped - margin
	distRight := maxX - clamped
	if distLeft <= mobileOverlayEdgeSnapThreshold && distRight <= mobileOverlayEdgeSnapThreshold {
		if distLeft <= distRight {
			return margin
		}
		return maxX
	}
	if distLeft <= mobileOverlayEdgeSnapThreshold {
		return margin
	}
	if distRight <= mobileOverlayEdgeSnapThreshold {
		return maxX
	}
	return clamped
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

// placeMobileOverlayPanel computes a keyboard-safe frame for the expanded
// interactive panel: anchored to the side where the overlay currently sits and
// clamped near the upper area of the screen so the Android soft keyboard does
// not obscure the text input row.
func placeMobileOverlayPanel(
	anchorX, anchorW, anchorY core.Points,
	panelW, panelH core.Points,
	screenW, screenH core.Points,
	edgeMargin, topMargin, bottomMargin core.Points,
) core.WindowFrame {
	w, h := panelW, panelH
	if screenW > 0 {
		availW := screenW - 2*edgeMargin
		if availW > 0 && w > availW {
			w = availW
		}
	}
	if screenH > 0 {
		availH := screenH - topMargin - bottomMargin
		if availH > 0 && h > availH {
			h = availH
		}
	}

	x := clampMobileOverlayX(anchorX, w, screenW, edgeMargin)

	imeReserve := bottomMargin
	if screenH > 0 {
		if kb := screenH * 0.40; kb > imeReserve {
			imeReserve = kb
		}
	}
	y := clampMobileOverlayY(anchorY, h, screenH, topMargin, imeReserve)
	return core.WindowFrame{
		X:      x,
		Y:      y,
		Move:   true,
		Width:  w,
		Height: h,
	}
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
	panelOpenSig         *core.Signal[bool]
	draftSig             *core.Signal[string]
	lastUserTextSig      *core.Signal[string]
	lastReplySig         *core.Signal[string]
	sendingSig           *core.Signal[bool]
	panelErrorSig        *core.Signal[string]
	lookBusySig          *core.Signal[bool]
	projectionActiveSig  *core.Signal[bool]
	bubbleTapRouteSig    *core.Signal[string]
	localBubbleSig       *core.Signal[string]
	localBubbleForcedSig *core.Signal[bool]
	localEmotionSig      *core.Signal[string]
	localBubbleAt        *core.Signal[time.Time]
	bubbleExpireSig      *core.Signal[time.Time]

	// Engine-goroutine-only state for panel placement, active drag, and send-wait tracking.
	hasPanelAnchor     bool
	panelAnchorX       core.Points
	panelAnchorW       core.Points
	panelAnchorY       core.Points
	draggingOnEngine   bool
	subtitleAtSend     string
	subtitleTimeAtSend time.Time
	sendTimerStop      func() bool
	reopenRetryStop    func() bool

	// isAndroidOS is captured once on the engine goroutine at construction so
	// Status()/IsVisible() never read cx.Env() off-engine (C4).
	isAndroidOS bool

	mu               sync.RWMutex
	prefs            mobileOverlayPrefs
	win              *mobile.Overlay
	visibleMirror    bool
	panelOpenMirror  bool
	hiddenForCapture bool
	permCache        core.OverlayPermission
	permKnown        bool
	lastEndReason    string
	lastTapIdx       int
	tapBurstCount    int
	tapBurstAt       time.Time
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
		panelOpenSig:         core.NewSignal(cx, false),
		draftSig:             core.NewSignal(cx, ""),
		lastUserTextSig:      core.NewSignal(cx, ""),
		lastReplySig:         core.NewSignal(cx, ""),
		sendingSig:           core.NewSignal(cx, false),
		panelErrorSig:        core.NewSignal(cx, ""),
		lookBusySig:          core.NewSignal(cx, false),
		projectionActiveSig:  core.NewSignal(cx, false),
		bubbleTapRouteSig:    core.NewSignal(cx, "/chat"),
		localBubbleSig:       core.NewSignal(cx, ""),
		localBubbleForcedSig: core.NewSignal(cx, false),
		localEmotionSig:      core.NewSignal(cx, ""),
		localBubbleAt:        core.NewSignal(cx, time.Time{}),
		bubbleExpireSig:      core.NewSignal(cx, time.Time{}),
	}

	if opts.Hub != nil && opts.Hub.Signal() != nil {
		cx.Effect(func() {
			snap := opts.Hub.Signal().Get()
			sub := strings.TrimSpace(snap.Subtitle)
			if sub != "" {
				c.lastReplySig.Set(sub)
				if c.sendingSig.GetUntracked() && (snap.Speaking || sub != c.subtitleAtSend || !snap.SubtitleAt.Equal(c.subtitleTimeAtSend)) {
					c.clearSendWaitOnEngine()
					c.panelErrorSig.Set("")
				}
			} else if snap.Speaking && c.sendingSig.GetUntracked() {
				c.clearSendWaitOnEngine()
				c.panelErrorSig.Set("")
			}
		})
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

	var screenWatchReady bool
	core.Watch(cx, func() core.Size {
		sw, sh := c.screenBoundsOnEngine()
		return core.Size{Width: sw, Height: sh}
	}, func(sz core.Size) {
		if !screenWatchReady {
			screenWatchReady = true
			return
		}
		c.clampLiveOverlayToScreenOnEngine(sz.Width, sz.Height)
	})

	cx.Cleanup(func() {
		c.clearSendWaitOnEngine()
		if c.reopenRetryStop != nil {
			c.reopenRetryStop()
			c.reopenRetryStop = nil
		}
		c.mu.Lock()
		w := c.win
		c.win = nil
		c.visibleMirror = false
		c.panelOpenMirror = false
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
	c.mu.RLock()
	win := c.win
	c.mu.RUnlock()
	if win != nil && !win.Closed() && win.Scope() != nil {
		d := win.Scope().Env().Display()
		if d.VisibleFrame.Size.Width > 0 && d.VisibleFrame.Size.Height > 0 {
			return d.VisibleFrame.Size.Width, d.VisibleFrame.Size.Height
		}
		if d.Frame.Size.Width > 0 && d.Frame.Size.Height > 0 {
			return d.Frame.Size.Width, d.Frame.Size.Height
		}
	}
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

func (c *mobilePetOverlayController) currentExpectedSizeOnEngine() (core.Points, core.Points) {
	if c.panelOpenSig.GetUntracked() {
		f := c.panelFrameOnEngine()
		return f.Width, f.Height
	}
	c.mu.RLock()
	style := c.prefs.Style
	c.mu.RUnlock()
	w, h := mobileOverlayBaseSize(style)
	if c.menuOpenSig.GetUntracked() {
		if mobileOverlayMenuW > w {
			w = mobileOverlayMenuW
		}
		if mobileOverlayMenuH > h {
			h = mobileOverlayMenuH
		}
	}
	return w, h
}

func (c *mobilePetOverlayController) fallbackDragOriginOnEngine(w, h core.Points) (core.Points, core.Points) {
	c.mu.RLock()
	win := c.win
	prefs := c.prefs
	c.mu.RUnlock()
	if win != nil && !win.Closed() {
		cur := win.Frame()
		if cur.Move {
			return cur.X, cur.Y
		}
	}
	if c.panelOpenSig.GetUntracked() {
		f := c.panelFrameOnEngine()
		return f.X, f.Y
	}
	sw, sh := c.screenBoundsOnEngine()
	if prefs.HasPosition {
		return clampMobileOverlayX(core.Points(prefs.X), w, sw, mobileOverlayEdgeMargin),
			clampMobileOverlayY(core.Points(prefs.Y), h, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
	}
	f := c.defaultFrameOnEngine(w, h)
	return f.X, f.Y
}

func (c *mobilePetOverlayController) updatePanelAnchorOnEngine(x, y, w core.Points) {
	c.hasPanelAnchor = true
	c.panelAnchorX = x
	c.panelAnchorY = y
	c.panelAnchorW = w
}

func (c *mobilePetOverlayController) clampLiveOverlayToScreenOnEngine(sw, sh core.Points) {
	if c.draggingOnEngine || sw <= 0 || sh <= 0 {
		return
	}
	c.mu.RLock()
	win := c.win
	c.mu.RUnlock()
	if win == nil || win.Closed() {
		return
	}
	cur := win.Frame()
	if !cur.Move {
		return
	}
	w, h := cur.Width, cur.Height
	if w <= 0 || h <= 0 {
		w, h = c.currentExpectedSizeOnEngine()
	}
	if c.panelOpenSig.GetUntracked() {
		if availW := sw - 2*mobileOverlayEdgeMargin; availW > 0 && w > availW {
			w = availW
		}
		if availH := sh - mobileOverlayTopMargin - mobileOverlayBottomMargin; availH > 0 && h > availH {
			h = availH
		}
	}
	nx := clampMobileOverlayX(cur.X, w, sw, mobileOverlayEdgeMargin)
	ny := clampMobileOverlayY(cur.Y, h, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
	if nx != cur.X || ny != cur.Y || w != cur.Width || h != cur.Height {
		win.SetFrame(core.WindowFrame{
			X:      nx,
			Y:      ny,
			Move:   true,
			Width:  w,
			Height: h,
		})
		if c.panelOpenSig.GetUntracked() {
			c.updatePanelAnchorOnEngine(nx, ny, w)
		}
	}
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

func (c *mobilePetOverlayController) panelFrameOnEngine() core.WindowFrame {
	sw, sh := c.screenBoundsOnEngine()
	c.mu.RLock()
	prefs := c.prefs
	c.mu.RUnlock()

	baseW, baseH := mobileOverlayBaseSize(prefs.Style)
	anchorX, anchorW, anchorY := sw-baseW-mobileOverlayEdgeMargin, baseW, mobileOverlayTopMargin
	if c.hasPanelAnchor {
		anchorX, anchorW, anchorY = c.panelAnchorX, c.panelAnchorW, c.panelAnchorY
	} else if prefs.HasPosition {
		anchorX = core.Points(prefs.X)
		anchorY = core.Points(prefs.Y)
	} else {
		f := c.defaultFrameOnEngine(baseW, baseH)
		anchorX, anchorY = f.X, f.Y
	}
	return placeMobileOverlayPanel(
		anchorX, anchorW, anchorY,
		mobileOverlayPanelW, mobileOverlayPanelH,
		sw, sh,
		mobileOverlayEdgeMargin, mobileOverlayTopMargin, mobileOverlayBottomMargin,
	)
}

func (c *mobilePetOverlayController) capturePanelAnchorOnEngine() {
	c.mu.RLock()
	win := c.win
	prefs := c.prefs
	c.mu.RUnlock()
	if win != nil && !win.Closed() {
		cur := win.Frame()
		if cur.Move && cur.Width > 0 && cur.Height > 0 {
			c.hasPanelAnchor = true
			c.panelAnchorX = cur.X
			c.panelAnchorW = cur.Width
			c.panelAnchorY = cur.Y
			return
		}
	}
	if prefs.HasPosition {
		baseW, _ := mobileOverlayBaseSize(prefs.Style)
		c.hasPanelAnchor = true
		c.panelAnchorX = core.Points(prefs.X)
		c.panelAnchorW = baseW
		c.panelAnchorY = core.Points(prefs.Y)
		return
	}
	c.hasPanelAnchor = false
}

func (c *mobilePetOverlayController) clearSendWaitOnEngine() {
	if c.sendTimerStop != nil {
		c.sendTimerStop()
		c.sendTimerStop = nil
	}
	c.sendingSig.Set(false)
	if strings.TrimSpace(c.localBubbleSig.GetUntracked()) == "正在回应…" {
		c.localBubbleSig.Set("")
		c.localBubbleForcedSig.Set(false)
		c.bubbleExpireSig.Set(time.Time{})
	}
}

func (c *mobilePetOverlayController) resetInteractiveStateOnEngine() {
	c.clearSendWaitOnEngine()
	c.panelOpenSig.Set(false)
	c.menuOpenSig.Set(false)
	c.draftSig.Set("")
	c.panelErrorSig.Set("")
	c.hasPanelAnchor = false
	c.mu.Lock()
	c.panelOpenMirror = false
	c.mu.Unlock()
}

func (c *mobilePetOverlayController) openOverlayOnEngine() bool {
	if !c.isAndroidSupportedOnEngine() {
		return false
	}

	c.mu.Lock()
	existing := c.win
	prefs := c.prefs
	c.mu.Unlock()

	wantPanel := c.panelOpenSig.GetUntracked() && !prefs.Passive
	if prefs.Passive && c.panelOpenSig.GetUntracked() {
		c.panelOpenSig.Set(false)
		c.mu.Lock()
		c.panelOpenMirror = false
		c.mu.Unlock()
	}
	wantFocusable := wantPanel && !prefs.Passive

	if existing != nil && !existing.Closed() {
		existing.Show()
		c.mu.Lock()
		c.visibleMirror = existing.Visible()
		c.hiddenForCapture = false
		c.mu.Unlock()
		if !wantPanel {
			c.applyOverlaySizeOnEngine(existing, c.menuOpenSig.GetUntracked())
		}
		return true
	}

	var frame core.WindowFrame
	if wantPanel {
		frame = c.panelFrameOnEngine()
	} else {
		w, h := mobileOverlayBaseSize(prefs.Style)
		if c.menuOpenSig.GetUntracked() {
			if mobileOverlayMenuW > w {
				w = mobileOverlayMenuW
			}
			if mobileOverlayMenuH > h {
				h = mobileOverlayMenuH
			}
		}
		frame = c.defaultFrameOnEngine(w, h)
		if prefs.HasPosition {
			sw, sh := c.screenBoundsOnEngine()
			frame = core.WindowFrame{
				X:      clampMobileOverlayX(core.Points(prefs.X), w, sw, mobileOverlayEdgeMargin),
				Y:      clampMobileOverlayY(core.Points(prefs.Y), h, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin),
				Move:   true,
				Width:  w,
				Height: h,
			}
		}
	}

	var opened *mobile.Overlay
	opened = mobile.OpenOverlay(c.cx, mobile.OverlayOptions{
		Width:      frame.Width,
		Height:     frame.Height,
		Frame:      frame,
		Focusable:  wantFocusable,
		Passive:    prefs.Passive,
		Accessible: true,
		OnEnd: func(reason core.OverlayEnd) {
			c.handleOverlayEndedOnEngine(opened, reason)
		},
	}, c.renderOverlayContent)

	if opened == nil {
		c.panelOpenSig.Set(false)
		c.menuOpenSig.Set(false)
		c.mu.Lock()
		c.visibleMirror = false
		c.panelOpenMirror = false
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
		c.panelOpenMirror = wantPanel
		c.hiddenForCapture = false
		c.lastEndReason = ""
		c.permCache = core.OverlayGranted
		c.permKnown = true
	} else {
		c.visibleMirror = false
		c.panelOpenMirror = false
	}
	c.mu.Unlock()

	if !isOpen {
		c.panelOpenSig.Set(false)
		c.menuOpenSig.Set(false)
		return false
	}
	if wantFocusable {
		opened.Focus()
	}
	if c.onActiveChange != nil {
		c.onActiveChange(true)
	}
	return true
}

func (c *mobilePetOverlayController) closeOverlayOnEngine(clearEnabled bool, notifyInactive bool) {
	c.closeOverlayInternalOnEngine(clearEnabled, notifyInactive, false)
}

func (c *mobilePetOverlayController) closeOverlayInternalOnEngine(clearEnabled bool, notifyInactive bool, preservePanel bool) {
	c.mu.Lock()
	if clearEnabled {
		c.prefs.Enabled = false
		c.savePrefsLocked()
	}
	w := c.win
	c.win = nil
	c.visibleMirror = false
	c.hiddenForCapture = false
	if !preservePanel {
		c.panelOpenMirror = false
	}
	c.mu.Unlock()

	if !preservePanel {
		c.resetInteractiveStateOnEngine()
	} else {
		c.menuOpenSig.Set(false)
	}
	if w != nil && !w.Closed() {
		w.Close()
	}
	if notifyInactive && c.onActiveChange != nil {
		c.onActiveChange(false)
	}
}

// reopenOverlayOnEngine closes and recreates the live overlay window to apply
// creation-time flags (Focusable / Passive) without emitting active=false so
// an ongoing L1 MediaProjection session stays alive.
func (c *mobilePetOverlayController) reopenOverlayOnEngine() bool {
	c.mu.RLock()
	hasWin := c.win != nil && !c.win.Closed()
	hidden := c.hiddenForCapture
	c.mu.RUnlock()
	if !hasWin || hidden {
		return false
	}
	c.closeOverlayInternalOnEngine(false, false, true)
	if c.openOverlayOnEngine() {
		return true
	}
	// Android may still be tearing down the previous overlay window when the
	// replacement is requested; OpenOverlay then returns nil for a moment.
	// Retry on the next ticks instead of dropping the panel / interaction, and
	// only fall back to the collapsed overlay if every retry fails.
	c.scheduleOverlayReopenRetryOnEngine(6)
	return c.panelOpenSig.GetUntracked()
}

// scheduleOverlayReopenRetryOnEngine retries opening the overlay after a
// reopen race (the platform still retiring the previous window). It keeps the
// requested panel/menu state while retrying, and falls back to the collapsed
// red phone overlay when all retries are exhausted.
func (c *mobilePetOverlayController) scheduleOverlayReopenRetryOnEngine(attempts int) {
	if attempts <= 0 || c.cx == nil || c.cx.Disposed() {
		return
	}
	if c.reopenRetryStop != nil {
		c.reopenRetryStop()
		c.reopenRetryStop = nil
	}
	c.cx.Run(func() {
		if c.cx.Disposed() {
			return
		}
		c.reopenRetryStop = c.cx.AfterFunc(70*time.Millisecond, func() {
			if c.cx.Disposed() {
				return
			}
			c.mu.RLock()
			live := c.win != nil && !c.win.Closed()
			c.mu.RUnlock()
			if live {
				return
			}
			if c.openOverlayOnEngine() {
				return
			}
			if attempts > 1 {
				c.scheduleOverlayReopenRetryOnEngine(attempts - 1)
				return
			}
			// Last resort: collapse interactive state and show the plain phone.
			if c.panelOpenSig.GetUntracked() || c.menuOpenSig.GetUntracked() {
				c.panelOpenSig.Set(false)
				c.menuOpenSig.Set(false)
				c.mu.Lock()
				c.panelOpenMirror = false
				c.mu.Unlock()
				if c.openOverlayOnEngine() {
					return
				}
			}
			if c.onActiveChange != nil {
				c.onActiveChange(false)
			}
		})
	})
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
	c.mu.Lock()
	// Ignore late OnEnd notifications from an older overlay instance that was
	// intentionally closed and replaced during a Focusable/Passive reopen.
	if source != nil && c.win != nil && c.win != source {
		c.mu.Unlock()
		return
	}
	msg := mobileOverlayEndMessage(reason)
	log.Printf("amadeus-nsgo: mobile overlay ended (%s): %s", reason.String(), msg)

	if source == nil || c.win == source {
		c.win = nil
		c.visibleMirror = false
		c.panelOpenMirror = false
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

	c.resetInteractiveStateOnEngine()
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
	prefs := c.prefs
	c.mu.RUnlock()

	w, h := mobileOverlayBaseSize(prefs.Style)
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
		if prefs.HasPosition {
			x = clampMobileOverlayX(core.Points(prefs.X), w, sw, mobileOverlayEdgeMargin)
			y = clampMobileOverlayY(core.Points(prefs.Y), h, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
		} else {
			f := c.defaultFrameOnEngine(w, h)
			x, y = f.X, f.Y
		}
	} else {
		x = clampMobileOverlayX(x, w, sw, mobileOverlayEdgeMargin)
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
		c.panelErrorSig.Set("")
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
	if text != "正在回应…" && !strings.EqualFold(strings.TrimSpace(emotion), "error") {
		c.lastReplySig.Set(text)
	}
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
	// The red phone frame is the only supported floating overlay style; any
	// requested style (including legacy "frameless") migrates to "phone".
	norm := normalizeMobileOverlayStyle(style)
	c.mu.Lock()
	c.prefs.Style = norm
	c.savePrefsLocked()
	c.mu.Unlock()
	c.styleSig.Set(norm)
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

	wasPanelOpen := c.panelOpenSig.GetUntracked()
	c.passiveSig.Set(passive)
	c.menuOpenSig.Set(false)
	if passive && wasPanelOpen {
		c.panelOpenSig.Set(false)
		c.mu.Lock()
		c.panelOpenMirror = false
		c.mu.Unlock()
	}
	if (changed || (passive && wasPanelOpen)) && wasOpen {
		// Passive controls Android FLAG_NOT_TOUCHABLE & max obscuring opacity at window creation,
		// and requires Focusable=false. Use reopenOverlayOnEngine so active=false is NOT emitted
		// and an active L1 ScreenProjectionService session stays alive (C12).
		c.reopenOverlayOnEngine()
	}
}

func (c *mobilePetOverlayController) openPanelOnEngine() bool {
	if c.passiveSig.GetUntracked() {
		c.showLocalBubbleOnEngine("已开启触摸穿透，请先关闭穿透后再展开对话面板。", "shy", 4*time.Second, true)
		return false
	}
	if c.panelOpenSig.GetUntracked() {
		return true
	}
	c.capturePanelAnchorOnEngine()
	c.menuOpenSig.Set(false)
	c.panelErrorSig.Set("")
	c.panelOpenSig.Set(true)
	c.mu.Lock()
	c.panelOpenMirror = true
	hasWin := c.win != nil && !c.win.Closed()
	c.mu.Unlock()

	if hasWin {
		return c.reopenOverlayOnEngine()
	}
	return true
}

func (c *mobilePetOverlayController) closePanelOnEngine() {
	if !c.panelOpenSig.GetUntracked() {
		return
	}
	c.hasPanelAnchor = false
	c.panelOpenSig.Set(false)
	c.menuOpenSig.Set(false)
	c.mu.Lock()
	c.panelOpenMirror = false
	hasWin := c.win != nil && !c.win.Closed()
	c.mu.Unlock()

	if hasWin {
		c.reopenOverlayOnEngine()
	}
}

func (c *mobilePetOverlayController) submitPanelTextOnEngine(raw string) bool {
	text := strings.TrimSpace(raw)
	if text == "" {
		return false
	}
	c.clearSendWaitOnEngine()
	c.draftSig.Set("")
	c.panelErrorSig.Set("")
	c.lastUserTextSig.Set(text)
	c.sendingSig.Set(true)
	if c.hub != nil {
		snap := c.hub.Snapshot()
		c.subtitleAtSend = strings.TrimSpace(snap.Subtitle)
		c.subtitleTimeAtSend = snap.SubtitleAt
	} else {
		c.subtitleAtSend = ""
		c.subtitleTimeAtSend = time.Time{}
	}
	c.showLocalBubbleOnEngine("正在回应…", "", mobileOverlaySendTimeout, true)
	if c.cx != nil && !c.cx.Disposed() {
		c.cx.Run(func() {
			c.sendTimerStop = c.cx.AfterFunc(mobileOverlaySendTimeout, func() {
				if c.cx.Disposed() || !c.sendingSig.GetUntracked() {
					return
				}
				c.sendingSig.Set(false)
				c.sendTimerStop = nil
				c.panelErrorSig.Set("暂未收到回复，可点击「打开主界面」检查连接状态")
			})
		})
	}
	if c.emitEvent != nil {
		c.emitEvent("pet.quickAction", map[string]any{
			"action": "sendText",
			"text":   text,
			"source": "overlay",
		})
	}
	return true
}

func (c *mobilePetOverlayController) startRealtimeFromOverlayOnEngine() {
	if c.panelOpenSig.GetUntracked() {
		c.closePanelOnEngine()
	} else {
		c.menuOpenSig.Set(false)
		c.mu.RLock()
		win := c.win
		c.mu.RUnlock()
		if win != nil && !win.Closed() {
			c.applyOverlaySizeOnEngine(win, false)
		}
	}
	if c.showMain != nil {
		c.showMain()
	}
	if c.navigateTo != nil {
		c.navigateTo("/voice")
	}
	if c.emitEvent != nil {
		c.emitEvent("pet.quickAction", map[string]any{
			"action": "startRealtime",
			"source": "overlay",
		})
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
				text := strings.TrimSpace(*req.Text)
				isError := strings.EqualFold(emotion, "error")
				spriteEmo := emotion
				if isError {
					spriteEmo = "sad"
				}
				c.clearSendWaitOnEngine()
				if isError {
					c.panelErrorSig.Set(text)
				} else {
					c.panelErrorSig.Set("")
				}
				force := isError || c.panelOpenSig.GetUntracked()
				prevReply := c.lastReplySig.GetUntracked()
				c.showLocalBubbleOnEngine(text, spriteEmo, dur, force)
				if isError {
					c.lastReplySig.Set(prevReply)
				}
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
	if c.panelOpenSig.GetUntracked() {
		c.closePanelOnEngine()
	} else {
		c.menuOpenSig.Set(false)
		c.mu.RLock()
		win := c.win
		c.mu.RUnlock()
		if win != nil && !win.Closed() {
			c.applyOverlaySizeOnEngine(win, false)
		}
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
	if c.lookBusySig.GetUntracked() {
		return
	}
	c.menuOpenSig.Set(false)
	c.panelErrorSig.Set("")
	c.mu.RLock()
	win := c.win
	fn := c.onLookOnce
	c.mu.RUnlock()
	if !c.panelOpenSig.GetUntracked() && win != nil && !win.Closed() {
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
	if !c.panelOpenSig.GetUntracked() && win != nil && !win.Closed() {
		c.applyOverlaySizeOnEngine(win, false)
	}
	if fn != nil {
		fn()
	}
}

// triggerTapReactionOnEngine is the entry point for portrait taps. On mobile
// (Android overlay) a single tap only counts toward a short multi-tap burst and
// triggers nothing until the burst threshold is reached; desktop keeps the
// original single-tap reaction.
func (c *mobilePetOverlayController) triggerTapReactionOnEngine() {
	if c.isAndroidOS {
		now := c.nowFn()
		if c.tapBurstCount == 0 || c.tapBurstAt.IsZero() || now.Sub(c.tapBurstAt) > mobileTapMultiClickWindow {
			c.tapBurstCount = 0
			c.tapBurstAt = now
		}
		c.tapBurstCount++
		if c.tapBurstCount < mobileTapMultiClickCount {
			return
		}
		c.tapBurstCount = 0
		c.tapBurstAt = time.Time{}
	}
	c.fireTapReactionOnEngine()
}

// resetTapBurstOnEngine clears an in-progress multi-tap burst, e.g. after a
// drag or long press so that stray pointer events cannot accumulate taps.
func (c *mobilePetOverlayController) resetTapBurstOnEngine() {
	c.tapBurstCount = 0
	c.tapBurstAt = time.Time{}
}

func (c *mobilePetOverlayController) fireTapReactionOnEngine() {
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
