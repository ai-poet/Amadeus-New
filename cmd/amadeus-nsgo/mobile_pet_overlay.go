package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"

	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

const (
	mobileOverlayLegacyKey       = "mobile.pet.overlay.prefs.v1"
	mobileOverlayPrefsStorageKey = "mobile.pet.overlay.prefs.v2"

	// The red phone frame is the only floating overlay style.
	mobileOverlayStylePhone = "phone"

	mobileOverlayPhoneW = core.Points(112)
	mobileOverlayPhoneH = core.Points(194)

	mobileOverlayMenuW = core.Points(156)
	mobileOverlayMenuH = core.Points(438)

	// Expanded interactive panel dimensions: portrait above, home-style chat
	// thread plus input below, placed near the top/side so Android's soft
	// keyboard does not cover the input row.
	mobileOverlayPanelW = core.Points(272)
	mobileOverlayPanelH = core.Points(452)

	mobileOverlayEdgeMargin        = core.Points(8)
	mobileOverlayTopMargin         = core.Points(8)
	mobileOverlayBottomMargin      = core.Points(8)
	mobileOverlayEdgeSnapThreshold = core.Points(32)
	mobileOverlayDragSlop          = core.Points(12)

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
	"长按红框可以静音、移动或开启穿透哦。",
}

type mobileOverlayPrefs struct {
	legacyLocked bool
	Positions    map[string]overlayAnchor `json:"positions,omitempty"`
	LastDisplay  string                   `json:"lastDisplay,omitempty"`
	Migrating    bool                     `json:"-"`
	Enabled      bool                     `json:"enabled"`
	Style        string                   `json:"style"`
	Muted        bool                     `json:"muted"`
	Passive      bool                     `json:"passive"`
	Skin         string                   `json:"skin"`
	HasPosition  bool                     `json:"hasPosition,omitempty"`
	X            float32                  `json:"x,omitempty"`
	Y            float32                  `json:"y,omitempty"`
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
		return "系统已停止悬浮窗，可在应用内重试"
	default:
		return "系统未能显示悬浮窗，可在应用内重试"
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
	// A5-4b 拎起晃动与贴边探头视觉态（仅驱动立绘容器 transform，不改安全区或命中区）
	liftedSig            *core.Signal[bool]
	dragDeltaXSig        *core.Signal[core.Points]
	dockSideSig          *core.Signal[edgeDockSide]
	dockPeekSig          *core.Signal[bool]
	lastLiftQuote        string
	dragReceiptSig       *core.Signal[petDragReceipt]
	dragReceiptExpireSig *core.Signal[time.Time]
	dragMoveIcon         core.ImageSource

	// Engine-goroutine-only state for panel placement, active drag, and send-wait tracking.
	hasPanelAnchor             bool
	panelAnchorX               core.Points
	panelArea                  overlayArea
	panelAnchorW               core.Points
	panelAnchorY               core.Points
	draggingOnEngine           bool
	subtitleAtSend             string
	subtitleTimeAtSend         time.Time
	sendTimerStop              func() bool
	sendSeq                    uint64
	voiceStop, passiveDeadline func() bool
	cancelGesture              func()
	trace                      overlayTrace
	retryEpoch                 uint64
	boundControls              bool
	reopenRetryStop            func() bool
	visibleStop, passiveStop   func() bool
	epoch, permissionSeq       uint64
	permissionPending          bool
	controlIDs                 [16]string
	controlIndex               int
	desired, actual            string
	active                     bool
	shown                      func()
	lookWhenVisible            func()
	opener                     func(*core.Scope, mobile.OverlayOptions, func(*core.Scope) core.Node) *mobile.Overlay
	hiddenAck                  chan bool
	input                      *core.Ref
	callHost                   androidHostCaller
	voiceID                    string
	requests                   uint64
	recordingSig               *core.Signal[bool]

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
	tapGesture       string
	lastTapClip      map[string]time.Time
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
		opener:               mobile.OpenOverlay,
		recordingSig:         core.NewSignal(cx, false),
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
		liftedSig:            core.NewSignal(cx, false),
		dragDeltaXSig:        core.NewSignal(cx, core.Points(0)),
		dockSideSig:          core.NewSignal(cx, edgeDockNone),
		dockPeekSig:          core.NewSignal(cx, false),
		dragReceiptSig:       core.NewSignal(cx, petDragReceipt{}),
		dragReceiptExpireSig: core.NewSignal(cx, time.Time{}),
		dragMoveIcon:         dragReceiptIconForFS(opts.WebFS),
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
		c.restoreLayout()
	})

	cx.Cleanup(func() {
		c.clearSendWaitOnEngine()
		c.trace.end(c.epoch, 0)
		c.epoch++
		c.permissionSeq++
		c.cancelTimers()
		c.retireWindow()
		c.resolveShow()
		c.mu.Lock()
		unsub := c.unsubHub
		c.unsubHub = nil
		c.mu.Unlock()
		if unsub != nil {
			unsub()
		}
		c.setActive(false)
	})

	// Probe overlay permission on startup and restore the overlay automatically
	// when the user previously enabled it and permission is still granted.
	mobile.OverlayPermission(cx, func(p core.OverlayPermission) {
		if cx.Disposed() || c.permissionSeq != 0 || c.epoch != 0 {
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
		if wantRestore {
			if p == core.OverlayGranted {
				c.openOverlayOnEngine()
			} else {
				c.showPermissionFailure(p)
			}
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
	legacy := !ok
	if legacy {
		raw, ok = cx.Storage().GetItem(mobileOverlayLegacyKey)
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return def
	}
	var saved mobileOverlayPrefs
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return def
	}
	// Click-through is a transient action. Never resume it on process start.
	saved.Passive = false
	saved.Migrating = legacy
	if legacy {
		var old struct {
			Passive            *bool
			ClickThroughLocked bool
		}
		_ = json.Unmarshal([]byte(raw), &old)
		// A disabled v1 record can still be explicitly migrated by its owner.
		// Control(show/toggle) always clears it before checking permission.
		if !saved.Enabled && old.Passive == nil {
			saved.Passive = old.ClickThroughLocked
			saved.legacyLocked = old.ClickThroughLocked
		}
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
	if c.prefs.Migrating {
		// Preserve explicit changes (especially cancel) in v1 until there
		// is a confirmed display on which to migrate the absolute anchor.
		if raw, err := json.Marshal(c.prefs); err == nil {
			_ = c.cx.Storage().SetItem(mobileOverlayLegacyKey, string(raw))
		}
		return
	}
	saved := c.prefs
	// Preserve only the one-time v1 migration receipt. A live click-through
	// request is never serialized with an enabled overlay.
	saved.Passive = saved.legacyLocked && saved.Passive && !saved.Enabled
	c.prefs.legacyLocked = false
	if raw, err := json.Marshal(saved); err == nil {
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

func (c *mobilePetOverlayController) updatePanelAnchorOnEngine(x, y, w core.Points) {
	c.hasPanelAnchor = true
	c.panelAnchorX = x
	c.panelAnchorY = y
	c.panelAnchorW = w
	c.panelArea = c.area()
}

func (c *mobilePetOverlayController) isAndroidSupportedOnEngine() bool {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return false
	}
	return c.isAndroidOS
}

func (c *mobilePetOverlayController) capturePanelAnchorOnEngine() {
	f := c.phoneFrame(c.area())
	if c.win != nil && !c.win.Closed() {
		if cur := c.win.Frame(); cur.Move && cur.Width > 0 && cur.Height > 0 {
			f = cur
		}
	}
	c.updatePanelAnchorOnEngine(f.X, f.Y, f.Width)
}

func (c *mobilePetOverlayController) clearSendWaitOnEngine() {
	c.sendSeq++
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

func (c *mobilePetOverlayController) mode() string {
	switch {
	case c.passiveSig.GetUntracked():
		return "passive"
	case c.panelOpenSig.GetUntracked():
		return "panel"
	case c.menuOpenSig.GetUntracked():
		return "menu"
	}
	return "phone"
}

func (c *mobilePetOverlayController) setActive(v bool) {
	if v == c.active {
		return
	}
	c.active = v
	if c.onActiveChange != nil {
		c.onActiveChange(v)
	}
}

func (c *mobilePetOverlayController) resolveShow() {
	if done := c.shown; done != nil {
		c.shown = nil
		done()
	}
}

func (c *mobilePetOverlayController) cancelTimers() {
	c.cancelGesture = nil
	c.resetTapBurstOnEngine()
	for _, stop := range []func() bool{c.reopenRetryStop, c.visibleStop, c.passiveStop, c.passiveDeadline, c.voiceStop} {
		if stop != nil {
			stop()
		}
	}
	c.reopenRetryStop, c.visibleStop, c.passiveStop = nil, nil, nil
	c.passiveDeadline, c.voiceStop = nil, nil
	if c.hiddenAck != nil {
		c.hiddenAck <- false
		c.hiddenAck = nil
	}
	c.draggingOnEngine = false
	c.lookWhenVisible = nil
	c.voiceID = ""
}

func (c *mobilePetOverlayController) openOverlayOnEngine() bool {
	if !c.isAndroidSupportedOnEngine() {
		c.resolveShow()
		return false
	}
	if c.desired == c.mode() && c.win != nil && !c.win.Closed() {
		if c.actual != "" {
			c.resolveShow()
		}
		return true
	}
	return c.replaceWindow()
}

func (c *mobilePetOverlayController) replaceWindow() bool {
	c.trace.end(c.epoch, 0)
	c.epoch++
	c.trace.begin(c.epoch)
	c.retryEpoch = 0
	c.cancelTimers()
	c.retireWindow()
	c.desired = c.mode()
	c.notifyOverlayHost("overlay.opening", "")
	return c.tryOpen(c.epoch, 6)
}

func (c *mobilePetOverlayController) tryOpen(epoch uint64, remaining int) bool {
	if c.cx.Disposed() || epoch != c.epoch || c.desired == "" || c.win != nil {
		return false
	}
	if c.cx.CheckAccess(core.AccessRequest{Permission: core.AccessOverlay}) != nil {
		c.handleOverlayEndedOnEngine(nil, core.OverlayEndUnavailable)
		return false
	}
	frame := c.requestedFrame(c.area(), 0)
	var opened *mobile.Overlay
	opened = c.opener(c.cx, mobile.OverlayOptions{
		Frame: frame, Width: frame.Width, Height: frame.Height,
		Focusable:  c.desired == "panel" || c.desired == "menu",
		Passive:    c.desired == "passive",
		Accessible: true,
		OnEnd: func(reason core.OverlayEnd) {
			if epoch == c.epoch && opened != nil && c.win == opened {
				c.handleOverlayEndedOnEngine(opened, reason)
			}
		},
	}, c.renderOverlayContent)
	if opened == nil {
		// OS, owner lifetime and Access are already checked. Only an occupied core slot remains.
		if remaining == 0 {
			c.handleOverlayEndedOnEngine(nil, core.OverlayEndFailed)
			return false
		}
		c.cx.Run(func() {
			c.reopenRetryStop = c.cx.AfterFunc(70*time.Millisecond, func() { c.tryOpen(epoch, remaining-1) })
		})
		return true
	}
	if opened.Closed() {
		c.handleOverlayEndedOnEngine(nil, core.OverlayEndFailed)
		return false
	}
	if row := c.trace.current(epoch); row != nil {
		row.surfaceID = overlaySurfaceID(opened)
	}
	c.mu.Lock()
	c.win = opened
	c.lastEndReason = ""
	c.mu.Unlock()
	c.cx.Run(func() {
		c.visibleStop = c.cx.AfterFunc(time.Second, func() {
			if c.epoch == epoch && c.win == opened && c.actual == "" {
				diag.Warn("overlay", "timeout")
				c.handleOverlayEndedOnEngine(opened, core.OverlayEndFailed)
			}
		})
	})
	return true
}

func (c *mobilePetOverlayController) reportWindow(epoch uint64, env *core.Env) {
	f, life, hidden := env.WindowFrame(), env.Lifecycle(), env.OverlayHidden()
	placed := env.CanPlaceWindows()
	if epoch != c.epoch || c.win == nil || c.win.Closed() || c.desired == "" {
		return
	}
	if hidden && c.hiddenAck != nil {
		c.hiddenAck <- true
		c.hiddenAck = nil
	}
	visible := placed && f.Move && f.Width > 0 && f.Height > 0 && life != core.LifecycleBackground && !hidden && c.win.Visible()
	// The paired fork keeps LifecycleBackground until the content frame commits.
	first := visible && c.actual == ""
	if row := c.trace.current(epoch); row != nil && placed && f.Move {
		row.state++
		if first {
			row.presented++
		}
	}
	c.mu.Lock()
	c.visibleMirror = visible
	if visible {
		c.actual = c.desired
		c.panelOpenMirror = c.actual == "panel"
		c.permKnown = true
		c.permCache = core.OverlayGranted
	}
	c.mu.Unlock()
	if !first {
		return
	}
	if c.visibleStop != nil {
		c.visibleStop()
		c.visibleStop = nil
	}
	c.setActive(true)
	c.restoreLayout()
	c.resolveShow()
	if c.onCapsChanged != nil {
		c.onCapsChanged()
	}
	c.reportMode(epoch)
	if fn := c.lookWhenVisible; fn != nil {
		c.lookWhenVisible = nil
		fn()
	}
}

func (c *mobilePetOverlayController) retireWindow() {
	w := c.win
	if w != nil && !w.Closed() {
		if c.input != nil {
			w.Scope().DismissKeyboard()
			c.input.Blur()
		}
		w.Close()
	}
	c.input = nil
	c.mu.Lock()
	c.win = nil
	c.actual = ""
	c.visibleMirror = false
	c.hiddenForCapture = false
	c.panelOpenMirror = false
	c.mu.Unlock()
}

func (c *mobilePetOverlayController) closeOverlayOnEngine(clearEnabled, notifyInactive bool) {
	if c.epoch != 0 && c.desired == "" && c.retryEpoch == 0 && !c.permissionPending && c.shown == nil && !c.active && !c.prefs.Enabled && !c.prefs.Passive {
		return
	}
	c.trace.end(c.epoch, 0)
	c.epoch++
	c.retryEpoch = 0
	c.permissionSeq++
	c.permissionPending = false
	c.cancelTimers()
	c.desired = ""
	c.retireWindow()
	c.passiveSig.Set(false)
	c.mu.Lock()
	c.prefs.Passive = false
	c.lastEndReason = ""
	if clearEnabled {
		c.prefs.Enabled = false
		c.savePrefsLocked()
	}
	c.mu.Unlock()
	c.notifyOverlayHost("overlay.closed", "")
	c.resetInteractiveStateOnEngine()
	if notifyInactive {
		c.setActive(false)
	}
	c.resolveShow()
}

func (c *mobilePetOverlayController) reopenOverlayOnEngine() bool {
	if c.desired == "" || c.hiddenForCapture {
		return false
	}
	return c.replaceWindow()
}

var captureHideWaitTimeout = time.Second

// Called off the engine. Only the matching transparent-frame acknowledgement permits capture.
func (c *mobilePetOverlayController) hideForCapture(ctx context.Context) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, captureHideWaitTimeout)
	defer cancel()
	ack := make(chan bool, 1)
	var source *mobile.Overlay
	var epoch uint64
	c.cx.Post(func() {
		if ctx.Err() != nil || c.hiddenForCapture {
			ack <- false
			return
		}
		if c.desired == "" {
			ack <- true
			return
		}
		if c.win == nil || c.win.Closed() || !c.visibleMirror {
			ack <- false
			return
		}
		source, epoch = c.win, c.epoch
		c.hiddenAck = ack
		c.mu.Lock()
		c.hiddenForCapture = true
		c.visibleMirror = false
		c.mu.Unlock()
		source.Hide()
	})
	restore := sync.OnceFunc(func() {
		c.cx.Post(func() {
			if source == nil || c.win != source || epoch != c.epoch || source.Closed() {
				return
			}
			c.hiddenAck = nil
			c.mu.Lock()
			c.hiddenForCapture = false
			c.mu.Unlock()
			source.Show()
			if c.mode() != c.desired {
				c.reopenOverlayOnEngine()
			}
		})
	})
	select {
	case ok := <-ack:
		if ok && ctx.Err() == nil {
			return restore, nil
		}
	case <-ctx.Done():
	}
	restore()
	return restore, errors.New("悬浮窗未确认隐藏，已取消截屏")
}

func (c *mobilePetOverlayController) handleOverlayEndedOnEngine(source *mobile.Overlay, reason core.OverlayEnd) {
	c.failWindow(source, reason, reason.String())
}

func (c *mobilePetOverlayController) failWindow(source *mobile.Overlay, reason core.OverlayEnd, code string) {
	// Ignore late OnEnd notifications from an older overlay instance that was
	// intentionally closed and replaced during a Focusable/Passive reopen.
	if c.win != source || c.desired == "" {
		return
	}
	msg := mobileOverlayEndMessage(reason)
	if code == "notification" {
		msg = "恢复通知不可用，悬浮窗已隐藏。可在应用内重试"
	}
	c.trace.end(c.epoch, reason)
	c.epoch++
	c.retryEpoch = c.epoch
	c.permissionSeq++
	c.permissionPending = false
	c.desired = ""
	c.cancelTimers()
	c.retireWindow()
	c.passiveSig.Set(false)
	diag.Warn("overlay", "ended")

	c.mu.Lock()
	c.prefs.Passive = false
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
	c.setActive(false)
	c.resolveShow()
	c.notifyOverlayHost("overlay.failure", code)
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
		ClickThroughLocked: visible && prefs.Passive,
		Passive:            visible && prefs.Passive,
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
		c.showAlertBubbleOnEngine(text, emotion, clipID, d, force, tapRoute)
	})
}

func (c *mobilePetOverlayController) showAlertBubbleOnEngine(text, emotion, clipID string, d time.Duration, force bool, tapRoute string) {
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
	if strings.TrimSpace(text) == "" {
		return
	}
	c.panelErrorSig.Set("")
	c.showLocalBubbleOnEngine(text, emotion, d, force)
	c.bubbleTapRouteSig.Set(route)
	if clipID = strings.TrimSpace(clipID); !c.mutedSig.GetUntracked() && clipID != "" && c.hub != nil && c.sprites != nil {
		snap := c.hub.Snapshot()
		if !snap.Speaking && !snap.Recording && !snap.InCall {
			skin := c.activeSkinOnEngine()
			if skin == "default" && !c.sprites.ClipFrame(skin, clipID, 0).Done {
				c.hub.ApplyPatch(host.StageStatePayload{Clip: clipID})
			}
		}
	}
}

func (c *mobilePetOverlayController) setDragReceiptOnEngine(r petDragReceipt, ttl time.Duration) {
	if c == nil || c.dragReceiptSig == nil {
		return
	}
	c.dragReceiptSig.Set(r)
	if c.dragReceiptExpireSig != nil {
		if ttl > 0 && r.Active && r.Text != "" {
			c.dragReceiptExpireSig.Set(c.nowFn().Add(ttl))
		} else {
			c.dragReceiptExpireSig.Set(time.Time{})
		}
	}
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
	c.bubbleTapRouteSig.Set("/chat")
	c.localBubbleSig.Set(text)
	c.localBubbleForcedSig.Set(force)
	c.localEmotionSig.Set(strings.TrimSpace(emotion))
	c.localBubbleAt.Set(now)
	c.bubbleExpireSig.Set(now.Add(d))
	if text != "正在回应…" && !strings.EqualFold(strings.TrimSpace(emotion), "error") {
		c.lastReplySig.Set(text)
	}
}

func (c *mobilePetOverlayController) ShowBubbleWithSlot(slot petBubbleSlot, text, emotion string, d time.Duration, receipt bubbleReceipt) {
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
			receipt.settle("skipped")
			return
		}
		if receipt.Err() != nil || c.hub != nil && c.hub.Snapshot().IsBusyForProactive() {
			receipt.settle("skipped")
			return
		}
		c.showLocalBubbleOnEngine(text, emotion, d, false)
		at := c.localBubbleAt.GetUntracked()
		receipt.settle("shown")
		context.AfterFunc(receipt, func() {
			if !c.cx.Disposed() {
				c.cx.Post(func() {
					if !c.cx.Disposed() && c.localBubbleAt.GetUntracked() == at {
						c.localBubbleSig.Set("")
						c.localEmotionSig.Set("")
						c.bubbleExpireSig.Set(time.Time{})
					}
				})
			}
		})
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
	if muted && !c.localBubbleForcedSig.GetUntracked() {
		c.localBubbleSig.Set("")
		c.localBubbleForcedSig.Set(false)
		c.localEmotionSig.Set("")
		c.bubbleExpireSig.Set(time.Time{})
	}
}

func (c *mobilePetOverlayController) SetPassiveOnEngine(passive bool) {
	if passive && (c.hiddenForCapture || c.permissionPending || c.cx.Disposed()) {
		return
	}
	c.mu.Lock()
	changed := c.prefs.Passive != passive
	c.prefs.Passive = passive
	wasOpen := c.desired != ""
	c.mu.Unlock()

	wasPanelOpen := c.panelOpenSig.GetUntracked()
	c.passiveSig.Set(passive)
	if passive {
		c.menuOpenSig.Set(false)
	}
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
	c.panelOpenMirror = false
	hasWin := c.desired != ""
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
	c.setDragReceiptOnEngine(petDragReceipt{}, 0)
	c.resetTapBurstOnEngine()
	c.panelOpenSig.Set(false)
	c.menuOpenSig.Set(false)
	c.mu.Lock()
	c.panelOpenMirror = false
	hasWin := c.desired != ""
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
	if c.emitEvent == nil {
		c.panelErrorSig.Set("暂时无法发送，请稍后重试")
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
			seq := c.sendSeq
			c.sendTimerStop = c.cx.AfterFunc(mobileOverlaySendTimeout, func() { c.sendTimedOut(seq) })
		})
	}
	c.emitEvent("pet.quickAction", map[string]any{
		"action": "sendText", "requestId": c.requestID(),
		"text":   text,
		"source": "overlay",
	})
	return true
}

func (c *mobilePetOverlayController) restoreFailedDraft() {
	if c.sendingSig.GetUntracked() && c.draftSig.GetUntracked() == "" {
		c.draftSig.Set(c.lastUserTextSig.GetUntracked())
	}
}

func (c *mobilePetOverlayController) sendTimedOut(seq uint64) {
	if c.cx.Disposed() || seq != c.sendSeq || !c.sendingSig.GetUntracked() {
		return
	}
	diag.Warn("overlay", "timeout")
	c.restoreFailedDraft()
	c.clearSendWaitOnEngine()
	c.panelErrorSig.Set("暂未收到回复，可点击「打开主界面」检查连接状态")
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
		c.emitEvent("pet.quickAction", map[string]any{"action": "setSkin", "requestId": c.requestID(), "skin": skin})
	}
}

// A permission probe may beat the platform's End event or arrive in the
// occupied gap. Invalidate both the instance and its queued retries.
func (c *mobilePetOverlayController) updatePermission(p core.OverlayPermission) {
	c.mu.Lock()
	c.permCache, c.permKnown = p, true
	c.mu.Unlock()
	if p == core.OverlayGranted || c.desired == "" {
		return
	}
	reason := core.OverlayEndRevoked
	if p == core.OverlayUnavailable {
		reason = core.OverlayEndUnavailable
	}
	c.handleOverlayEndedOnEngine(c.win, reason)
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
					c.restoreFailedDraft()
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
			if action == host.PetControlActionUpdate && c.actual != "" {
				if req.Passive != nil {
					c.SetPassiveOnEngine(*req.Passive)
				} else if req.ClickThroughLocked != nil {
					c.SetPassiveOnEngine(*req.ClickThroughLocked)
				}
			} else if c.desired == "" {
				c.SetPassiveOnEngine(false)
			}
			if req.Skin != nil {
				c.SetSkinOnEngine(*req.Skin)
			}
		}

		switch action {
		case host.PetControlActionStatus:
			seq, epoch := c.permissionSeq, c.epoch
			mobile.OverlayPermission(c.cx, func(p core.OverlayPermission) {
				if seq == c.permissionSeq && epoch == c.epoch && !c.permissionPending {
					c.updatePermission(p)
				}
				ch <- reply{st: c.Status()}
			})
			return

		case host.PetControlActionHide:
			c.closeOverlayOnEngine(true, true)
			if c.onCapsChanged != nil {
				c.onCapsChanged()
			}
			ch <- reply{st: c.Status()}
			return

		case host.PetControlActionUpdate:
			applyPrefs()
			if c.desired != "" && c.actual == "" {
				c.resolveShow()
				c.shown = func() { ch <- reply{st: c.Status()} }
				return
			}
			if c.onCapsChanged != nil {
				c.onCapsChanged()
			}
			ch <- reply{st: c.Status()}
			return

		case host.PetControlActionToggle:
			if c.desired != "" || c.shown != nil || c.permissionPending {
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
			c.permissionSeq++
			c.permissionPending = true
			seq := c.permissionSeq
			mobile.OverlayPermission(c.cx, func(p core.OverlayPermission) {
				if seq != c.permissionSeq {
					ch <- reply{st: c.Status()}
					return
				}
				c.permissionPending = false
				c.updatePermission(p)
				c.mu.Lock()
				if p != core.OverlayGranted {
					c.prefs.Enabled = false
					c.savePrefsLocked()
					if p == core.OverlayUnavailable {
						c.lastEndReason = mobileOverlayEndMessage(core.OverlayEndUnavailable)
					} else {
						c.lastEndReason = mobileOverlayEndMessage(core.OverlayEndDenied)
					}
					c.mu.Unlock()
					if seq == c.permissionSeq {
						c.showPermissionFailure(p)
					}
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

				c.resolveShow()
				c.shown = func() { ch <- reply{st: c.Status()} }
				c.openOverlayOnEngine()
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
	} else if c.menuOpenSig.GetUntracked() {
		c.toggleMenuOnEngine()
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
	c.panelErrorSig.Set("")
	c.mu.RLock()
	fn := c.onLookOnce
	c.mu.RUnlock()
	if fn == nil {
		fn = func() {
			c.showLocalBubbleOnEngine("当前环境暂未启用「看看这条」看屏功能。", "shy", 4*time.Second, true)
		}
	}
	if c.menuOpenSig.GetUntracked() {
		// Closing a focusable menu creates a new phone. Only start the
		// privacy check after that instance can acknowledge a hide.
		hasWindow := c.desired != ""
		c.toggleMenuOnEngine()
		if hasWindow {
			if c.desired == "phone" {
				c.lookWhenVisible = fn
			}
			return
		}
	}
	fn()
}

func (c *mobilePetOverlayController) triggerStopProjectionOnEngine() {
	if c.menuOpenSig.GetUntracked() {
		c.toggleMenuOnEngine()
	}
	c.mu.RLock()
	fn := c.onStopProjection
	c.mu.RUnlock()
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
		if c.tapBurstCount == 0 || now.Before(c.tapBurstAt) || now.Sub(c.tapBurstAt) > mobileTapMultiClickWindow {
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

// undockPeekOnEngine exits the edge-docked peek visual state cleanly.
func (c *mobilePetOverlayController) undockPeekOnEngine() {
	if c == nil {
		return
	}
	if c.dockPeekSig != nil && c.dockPeekSig.GetUntracked() {
		c.dockPeekSig.Set(false)
	}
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
	gesture := c.tapGesture
	if gesture == "" {
		gesture = petGesturePet
	}
	c.setDragReceiptOnEngine(gestureReceipt(gesture), 2400*time.Millisecond)
	now := c.nowFn()
	cooldown := 20 * time.Second
	if gesture == petGesturePoke {
		cooldown = 15 * time.Second
	}
	if last, ok := c.lastTapClip[gesture]; ok && !now.Before(last) && now.Sub(last) < cooldown {
		return
	}
	if c.hub != nil && c.hub.Snapshot().IsBusyForProactive() {
		return
	}
	quip := mobileOverlayTapQuips[idx]
	if gesture == petGesturePoke {
		quip = pickPetGestureQuote(gesture, "", nil)
	}
	c.showLocalBubbleOnEngine(quip, petGestureExpression(gesture), 4*time.Second, false)

	if c.hub != nil && c.sprites != nil {
		snap := c.hub.Snapshot()
		if !snap.Speaking && !snap.Recording && !snap.Focus && snap.Clip == "" {
			skin := c.activeSkinOnEngine()
			clip := petGestureClip(gesture)
			if skin == "default" && !snap.LowPower && !c.sprites.ClipFrame(skin, clip, 0).Done {
				if c.lastTapClip == nil {
					c.lastTapClip = make(map[string]time.Time)
				}
				c.lastTapClip[gesture] = now
				c.hub.ApplyPatch(host.StageStatePayload{Clip: clip})
			}
		}
	}
}

func (c *mobilePetOverlayController) toggleMenuOnEngine() {
	if c.passiveSig.GetUntracked() {
		return
	}
	c.menuOpenSig.Set(!c.menuOpenSig.GetUntracked())
	if c.desired != "" {
		c.reopenOverlayOnEngine()
	}
}
