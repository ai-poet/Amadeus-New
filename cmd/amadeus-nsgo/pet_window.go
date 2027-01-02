//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

const (
	petPrefsStorageKey = "desktop.pet.prefs.v1"
	// petHandCooldown is Go-side debounce for camera hand-to-pet events so
	// rapid bridge bursts cannot spam TriggerGesture.
	petHandCooldown    = 1600 * time.Millisecond
	petHandDotDuration = 650 * time.Millisecond
)

type petHandDot struct {
	Visible bool
	X       float32
	Y       float32
	Gesture string
}

type petPrefs struct {
	Enabled            bool    `json:"enabled"`
	HasPosition        bool    `json:"hasPosition,omitempty"`
	X                  float32 `json:"x,omitempty"`
	Y                  float32 `json:"y,omitempty"`
	Scale              float32 `json:"scale,omitempty"`
	AlwaysOnTop        bool    `json:"alwaysOnTop"`
	AllWorkspaces      bool    `json:"allWorkspaces"`
	ClickThroughLocked bool    `json:"clickThroughLocked"`
	Skin               string  `json:"skin,omitempty"`
}

func defaultPetPrefs() petPrefs {
	return petPrefs{
		Enabled:       false, // 按需开启，开启后记忆状态下次自动恢复
		Scale:         1.0,
		AlwaysOnTop:   true,
		AllWorkspaces: true,
		Skin:          "default",
	}
}

type desktopPetController struct {
	cx         *core.Scope
	sprites    *petSpriteLibrary
	hub        *StageStateHub
	showMain   func()
	navigateTo func(string)
	emitEvent  func(string, any)
	// funCaps returns the current FunConfig (nil keeps the defaults: gestures
	// on). Right-click「摸摸她」/「戳一下」only exist while
	// fun.petGestures.enabled is true.
	funCaps func() config.FunConfig
	// gestureLastText remembers the last line shown per gesture so the next
	// same gesture does not repeat it (engine goroutine only).
	gestureLastText map[string]string
	// pokeStreak / lastPokeAt / gestureNow track 20s consecutive pokes on the
	// engine goroutine (1 -> poke_react, 2 -> arms_crossed, >=3 -> angry_react).
	pokeStreak    int
	lastPokeAt    time.Time
	backgroundFor func(string, string, string) core.ImageSource
	gestureNow    func() time.Time
	gestureClips  map[string]time.Time
	gesturePose   *core.Signal[string]
	gestureAgg    *petGestureAggregator
	// A5-4b 桌面桌宠拎起晃动与贴边探头视觉态（真机/各桌面 WM 窗口吸附边界需实机核对）
	liftedSig            *core.Signal[bool]
	dragDeltaXSig        *core.Signal[core.Points]
	dockSideSig          *core.Signal[edgeDockSide]
	dockPeekSig          *core.Signal[bool]
	lastLiftQuote        string
	dragReceiptSig       *core.Signal[petDragReceipt]
	dragReceiptExpireSig *core.Signal[time.Time]
	dragMoveIcon         core.ImageSource
	// handCooldown / handNow / lastHandAt gate E2 camera hand-to-pet gestures
	// on the engine goroutine so rapid bridge events cannot bypass cooldown.
	handCooldown      time.Duration
	handNow           func() time.Time
	lastHandAt        time.Time
	handDotSig        *core.Signal[petHandDot]
	handDotExpireSig  *core.Signal[time.Time]
	handGaze          *petHandGazeTracker
	handGazeSig       *core.Signal[string]
	handGazeExpireSig *core.Signal[time.Time]

	quickInputSig   *core.Signal[bool]
	skinOverrideSig *core.Signal[string]
	scaleSig        *core.Signal[float32]
	// chatOpenSig toggles the widget between the sprite state (立绘态) and the
	// expanded RINE chat state (对话态, a WebView on /pet-chat inside the same
	// transparent window). Driven by the right-hand switch button and the
	// context menu's 「打开对话」.
	chatOpenSig *core.Signal[bool]
	// chatVisibleSig mirrors "chatOpenSig && the /pet-chat URL is known": the
	// chat Web is actually on screen. The switch button reacts to it.
	chatVisibleSig *core.Signal[bool]
	// chatVisible is the goroutine-safe mirror of chatVisibleSig.
	chatVisible atomic.Bool
	// chatURL is the full URL of the /pet-chat page the chat state loads in
	// the widget's WebView. Empty before the embedded runtime booted (tests,
	// standalone render): the chat state then shows a native explanation
	// instead and the switch button opens the main window.
	chatURL atomic.Pointer[string]
	// chatBridgeJS is the window.nsgo shim injected into the chat WebView so
	// its Go calls (bridge.ready, pet.control) reach this controller; nil until
	// the runtime URL is known.
	chatBridgeJS    atomic.Pointer[string]
	localBubbleSig  *core.Signal[string]
	localEmotionSig *core.Signal[string]
	localBubbleAt   *core.Signal[time.Time]
	bubbleExpireSig *core.Signal[time.Time]

	mu        sync.RWMutex
	prefs     petPrefs
	win       *desktop.Window
	winOpen   atomic.Bool
	capsCache petCapCheck
}

func newDesktopPetController(
	cx *core.Scope,
	webFS fs.FS,
	hub *StageStateHub,
	showMain func(),
	navigateTo func(string),
	emitEvent func(string, any),
) *desktopPetController {
	if cx == nil {
		return nil
	}
	prefs := loadPetPrefs(cx)
	c := &desktopPetController{
		cx:                   cx,
		sprites:              newPetSpriteLibrary(webFS),
		hub:                  hub,
		showMain:             showMain,
		navigateTo:           navigateTo,
		emitEvent:            emitEvent,
		prefs:                prefs,
		quickInputSig:        core.NewSignal(cx, false),
		skinOverrideSig:      core.NewSignal(cx, prefs.Skin),
		scaleSig:             core.NewSignal(cx, normalizePetScale(prefs.Scale)),
		chatOpenSig:          core.NewSignal(cx, false),
		chatVisibleSig:       core.NewSignal(cx, false),
		localBubbleSig:       core.NewSignal(cx, ""),
		localEmotionSig:      core.NewSignal(cx, ""),
		localBubbleAt:        core.NewSignal(cx, time.Time{}),
		bubbleExpireSig:      core.NewSignal(cx, time.Time{}),
		gestureLastText:      make(map[string]string),
		gestureClips:         make(map[string]time.Time),
		gesturePose:          core.NewSignal(cx, ""),
		gestureAgg:           newPetGestureAggregator(),
		liftedSig:            core.NewSignal(cx, false),
		dragDeltaXSig:        core.NewSignal(cx, core.Points(0)),
		dockSideSig:          core.NewSignal(cx, edgeDockNone),
		dockPeekSig:          core.NewSignal(cx, false),
		dragReceiptSig:       core.NewSignal(cx, petDragReceipt{}),
		dragReceiptExpireSig: core.NewSignal(cx, time.Time{}),
		dragMoveIcon:         dragReceiptIconForFS(webFS),
		handCooldown:         petHandCooldown,
		handDotSig:           core.NewSignal(cx, petHandDot{}),
		handDotExpireSig:     core.NewSignal(cx, time.Time{}),
		handGaze:             newPetHandGazeTracker(),
		handGazeSig:          core.NewSignal(cx, ""),
		handGazeExpireSig:    core.NewSignal(cx, time.Time{}),
	}
	// The main stage publishes the effective outfit. Keep the phone frame,
	// its gesture lookup and the next desktop toggle on that same skin.
	if hub != nil && hub.Signal() != nil {
		if prefs.Skin == "christmas" {
			hub.SetSkin(prefs.Skin)
		}
		cx.Effect(func() {
			skin := hub.Signal().Get().Skin
			c.mu.Lock()
			changed := skin != c.prefs.Skin
			if changed {
				c.prefs.Skin = skin
			}
			c.mu.Unlock()
			if changed {
				c.skinOverrideSig.Set(skin)
			}
		})
	}
	check := c.capabilitiesCheck()
	c.mu.Lock()
	c.capsCache = check
	c.mu.Unlock()
	// Restore pet automatically if the user had it enabled on last run.
	if prefs.Enabled && check.supported {
		c.openWindowOnEngine()
	}
	return c
}

func loadPetPrefs(cx *core.Scope) petPrefs {
	def := defaultPetPrefs()
	if cx == nil {
		return def
	}
	raw, ok := cx.Storage().GetItem(petPrefsStorageKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return def
	}
	var saved petPrefs
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return def
	}
	saved.Scale = normalizePetScale(saved.Scale)
	if saved.Skin != "christmas" {
		saved.Skin = "default"
	}
	return saved
}

func normalizePetScale(scale float32) float32 {
	if scale <= 0 {
		return 1.0
	}
	if scale < 0.5 {
		return 0.5
	}
	if scale > 2.0 {
		return 2.0
	}
	return scale
}

// petScaledWindowSize computes the sprite-state window dimensions for scale:
// the 300×520 phone body scales proportionally while the right-hand 34pt
// switch column stays constant, matching petBaseWidth×petBaseHeight exactly
// at scale=1.0.
func petScaledWindowSize(scale float32) (core.Points, core.Points) {
	s := normalizePetScale(scale)
	bodyW := float32(petBaseWidth - petSwitchWidth)
	w := core.Points(math.Round(float64(bodyW*s))) + petSwitchWidth
	h := core.Points(math.Round(float64(float32(petBaseHeight) * s)))
	// 0.5 is the smallest normalized scale (300*0.5+34 = 184, 520*0.5 = 260);
	// keep the clamps aligned with it so the phone frame never gets cropped.
	if w < 184 {
		w = 184
	}
	if h < 260 {
		h = 260
	}
	return w, h
}

func (c *desktopPetController) savePrefsLocked() {
	if c.cx == nil || c.cx.Disposed() {
		return
	}
	if raw, err := json.Marshal(c.prefs); err == nil {
		_ = c.cx.Storage().SetItem(petPrefsStorageKey, string(raw))
	}
}

type petCapCheck struct {
	supported bool
	reason    string
	caps      desktop.WindowCapabilities
}

func (c *desktopPetController) capabilitiesCheck() petCapCheck {
	if c == nil || c.cx == nil {
		return petCapCheck{supported: false, reason: "桌面环境不可用"}
	}
	caps := desktop.Capabilities(c.cx)
	if !caps.Transparent {
		res := petCapCheck{
			supported: false,
			reason:    "当前桌面会话不支持透明窗口（如无合成器 X11），已跳过桌宠以免出现白底方框",
			caps:      caps,
		}
		c.mu.Lock()
		c.capsCache = res
		c.mu.Unlock()
		return res
	}
	reason := ""
	if !caps.Place && !caps.Level {
		reason = "当前会话（如 Wayland）限制窗口自行定位与置顶，透明桌宠仅支持基础悬浮显示"
	}
	res := petCapCheck{supported: true, reason: reason, caps: caps}
	c.mu.Lock()
	c.capsCache = res
	c.mu.Unlock()
	return res
}

func (c *desktopPetController) defaultPetFrame(w, h core.Points) desktop.WindowFrame {
	displays := desktop.Monitors(c.cx)
	var area core.Bounds
	for _, d := range displays {
		candidate := d.VisibleFrame
		if candidate.Size.Width <= 0 || candidate.Size.Height <= 0 {
			candidate = d.Frame
		}
		if candidate.Size.Width <= 0 || candidate.Size.Height <= 0 {
			continue
		}
		if d.Main || area.Size.Width <= 0 {
			area = candidate
			if d.Main {
				break
			}
		}
	}
	if area.Size.Width > 0 && area.Size.Height > 0 {
		// Place near the bottom-right corner of the primary display work area.
		x := area.Origin.X + area.Size.Width - w - 36
		y := area.Origin.Y + area.Size.Height - h - 48
		if x < area.Origin.X {
			x = area.Origin.X
		}
		if y < area.Origin.Y {
			y = area.Origin.Y
		}
		return desktop.WindowFrame{
			X:      x,
			Y:      y,
			Move:   true,
			Width:  w,
			Height: h,
		}
	}
	return desktop.WindowFrame{Width: w, Height: h}
}

// chatExpanded reports whether the widget is actually in the chat state
// (对话态 with the chat page known). Safe from any goroutine.
func (c *desktopPetController) chatExpanded() bool {
	if c == nil {
		return false
	}
	if c.chatVisibleSig != nil {
		return c.chatVisibleSig.GetUntracked()
	}
	return c.chatOpenSig.GetUntracked() && c.chatPageURL() != ""
}

// chatPageURL returns the /pet-chat URL for the WebView, or "" when the
// runtime hasn't booted yet.
func (c *desktopPetController) chatPageURL() string {
	if p := c.chatURL.Load(); p != nil {
		return strings.TrimSpace(*p)
	}
	return ""
}

// setChatPageURL is called once by the app after the embedded runtime boots.
// It also builds the bridge shim that gives the chat page a minimal
// window.nsgo (bridge.ready + pet.control).
func (c *desktopPetController) setChatPageURL(base string) {
	if c == nil {
		return
	}
	u := strings.TrimRight(strings.TrimSpace(base), "/") + "/?pet=1#/pet-chat"
	c.chatURL.Store(&u)
	shim := petChatBridgeScript(u)
	c.chatBridgeJS.Store(&shim)
	// The chat state may have been requested before the runtime booted (the
	// switch then fell back to the main window); re-sync the visible mirror.
	c.syncChatVisible()
}

// refreshChatVisibleOnEngine recomputes the visible flag (engine goroutine).
func (c *desktopPetController) refreshChatVisibleOnEngine() {
	open := c.chatOpenSig.GetUntracked() && c.chatPageURL() != ""
	c.chatVisible.Store(open)
	if c.chatVisibleSig.GetUntracked() != open {
		c.chatVisibleSig.Set(open)
	}
}

// syncChatVisible recomputes the visible flag from any goroutine.
func (c *desktopPetController) syncChatVisible() {
	if c == nil || c.cx == nil {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		c.refreshChatVisibleOnEngine()
	})
}

// applyShapeOnEngine resizes the pet window to match the current chat state and scale.
func (c *desktopPetController) applyShapeOnEngine(win *desktop.Window) {
	if win == nil || win.Closed() {
		return
	}
	c.mu.RLock()
	scale := c.prefs.Scale
	c.mu.RUnlock()
	w, h := petScaledWindowSize(scale)
	if c.chatVisible.Load() {
		w, h = petChatWidth, petChatHeight
	}
	cur := win.Frame()
	if cur.Width == w && cur.Height == h {
		return
	}
	win.SetFrame(c.petFrameForSize(cur, w, h))
}

// petFrameForSize keeps the widget's bottom-right corner anchored when w/h
// differ from the current frame (the chat state grows up and to the left).
func (c *desktopPetController) petFrameForSize(cur desktop.WindowFrame, w, h core.Points) desktop.WindowFrame {
	if cur.Width <= 0 || cur.Height <= 0 {
		frame := c.defaultPetFrame(w, h)
		frame.Width, frame.Height = w, h
		return frame
	}
	right := cur.X + cur.Width
	bottom := cur.Y + cur.Height
	x, y := right-w, bottom-h
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	f := desktop.WindowFrame{X: x, Y: y, Width: w, Height: h}
	if cur.Move {
		f.Move = true
	}
	return f
}

// SetChatOpen flips (or pins, when open != nil) the chat state on the engine
// goroutine. The switch button and 「打开对话」 both call this; keeping the
// state change on the engine goroutine lets the window resize and the layer
// swap land in the same commit.
func (c *desktopPetController) SetChatOpen(open *bool) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		next := !c.chatOpenSig.GetUntracked()
		if open != nil {
			next = *open
		}
		if next && c.chatPageURL() == "" {
			// No /pet-chat page known yet (runtime not booted): remember the
			// intent — the shape and the chat state follow once the URL
			// arrives — and when even that is unavailable (standalone render)
			// the switch falls back to the main window at press time.
			if c.showMain != nil && c.cx != nil && c.win == nil {
				c.showMain()
			}
		}
		if next {
			// 对话态收起快捷输入胶囊，避免两层输入。
			c.quickInputSig.Set(false)
		}
		c.chatOpenSig.Set(next)
		c.refreshChatVisibleOnEngine()
		c.mu.RLock()
		win := c.win
		c.mu.RUnlock()
		if win != nil && !win.Closed() {
			c.applyShapeOnEngine(win)
			if next {
				win.Focus()
			}
		}
	})
}

// ToggleChat flips the widget between sprite and chat states (menu item).
func (c *desktopPetController) ToggleChat() { c.SetChatOpen(nil) }

func (c *desktopPetController) openWindowOnEngine() {
	if c.cx == nil || c.cx.Disposed() {
		return
	}
	check := c.capabilitiesCheck()
	if !check.supported {
		diag.Warn("overlay", "unavailable")
		return
	}

	c.mu.Lock()
	existing := c.win
	prefs := c.prefs
	c.mu.Unlock()

	if existing != nil && !existing.Closed() {
		existing.Show()
		c.applyWindowFlagsOnEngine(existing)
		c.applyShapeOnEngine(existing)
		return
	}

	baseW, baseH := petScaledWindowSize(prefs.Scale)
	frame := c.defaultPetFrame(baseW, baseH)
	if prefs.HasPosition && check.caps.Place {
		frame = desktop.WindowFrame{
			X:      core.Points(prefs.X),
			Y:      core.Points(prefs.Y),
			Move:   true,
			Width:  baseW,
			Height: baseH,
		}
	}
	if c.chatExpanded() {
		frame = c.petFrameForSize(frame, petChatWidth, petChatHeight)
	}

	ws := desktop.WindowWorkspacesCurrent
	if prefs.AllWorkspaces && check.caps.Workspaces {
		ws = desktop.WindowWorkspacesAll
	}
	ptrMode := desktop.WindowPointerPainted
	if prefs.ClickThroughLocked {
		ptrMode = desktop.WindowPointerNone
	}

	winW, winH := baseW, baseH
	if c.chatExpanded() {
		winW, winH = petChatWidth, petChatHeight
	}
	minW, minH := petScaledWindowSize(0.5)
	win := desktop.OpenWindow(c.cx, desktop.WindowOptions{
		Key:           "amadeus-desktop-pet",
		Title:         "Amadeus Pet",
		Width:         winW,
		Height:        winH,
		Frame:         frame,
		Transparent:   true,
		NoShadow:      true,
		SkipTaskbar:   check.caps.SkipTaskbar,
		Workspaces:    ws,
		PointerEvents: ptrMode,
		Constraints: core.WindowConstraints{
			MinWidth:   minW,
			MinHeight:  minH,
			NoMaximize: true,
		},
	}, c.renderPetContent)

	if win == nil {
		return
	}

	c.mu.Lock()
	c.win = win
	c.mu.Unlock()
	c.winOpen.Store(!win.Closed())

	win.OnClose(c.cx, func() {
		c.mu.Lock()
		if c.win == win {
			c.winOpen.Store(false)
			c.win = nil
		}
		c.mu.Unlock()
	})

	c.applyWindowFlagsOnEngine(win)
}

func (c *desktopPetController) applyWindowFlagsOnEngine(win *desktop.Window) {
	if win == nil || win.Closed() {
		return
	}
	petScope := win.Scope()
	if petScope == nil || petScope.Disposed() {
		return
	}
	check := c.capabilitiesCheck()

	c.mu.RLock()
	prefs := c.prefs
	c.mu.RUnlock()

	if check.caps.Level {
		level := desktop.WindowLevelNormal
		if prefs.AlwaysOnTop {
			level = desktop.WindowLevelFloating
		}
		desktop.SetWindowLevel(petScope, level)
	}
	if check.caps.Workspaces {
		ws := desktop.WindowWorkspacesCurrent
		if prefs.AllWorkspaces {
			ws = desktop.WindowWorkspacesAll
		}
		desktop.SetWindowWorkspaces(petScope, ws)
	}
	ptrMode := desktop.WindowPointerPainted
	if prefs.ClickThroughLocked {
		ptrMode = desktop.WindowPointerNone
	}
	desktop.SetWindowPointerEvents(petScope, ptrMode)
}

func (c *desktopPetController) recordFramePosition(x, y float32) {
	c.mu.Lock()
	c.prefs.HasPosition = true
	c.prefs.X = x
	c.prefs.Y = y
	c.savePrefsLocked()
	c.mu.Unlock()
}

func (c *desktopPetController) showLocalBubble(text string, d time.Duration) {
	c.showLocalBubbleWithEmotion(text, "", d)
}

func (c *desktopPetController) setDragReceiptOnEngine(r petDragReceipt, ttl time.Duration) {
	if c == nil || c.dragReceiptSig == nil {
		return
	}
	c.dragReceiptSig.Set(r)
	if c.dragReceiptExpireSig != nil {
		if ttl > 0 && r.Active && r.Text != "" {
			c.dragReceiptExpireSig.Set(time.Now().Add(ttl))
		} else {
			c.dragReceiptExpireSig.Set(time.Time{})
		}
	}
}

func (c *desktopPetController) showLocalBubbleWithEmotionOnEngine(text, emotion string, d time.Duration) {
	if c == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if d <= 0 {
		d = petControlBubbleDefaultDuration
	}
	now := time.Now()
	c.localBubbleSig.Set(text)
	if c.gesturePose != nil {
		c.gesturePose.Set("")
	}
	c.localEmotionSig.Set(strings.TrimSpace(emotion))
	c.localBubbleAt.Set(now)
	c.bubbleExpireSig.Set(now.Add(d))
}

func (c *desktopPetController) showLocalBubbleWithEmotion(text, emotion string, d time.Duration) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		c.showLocalBubbleWithEmotionOnEngine(text, emotion, d)
	})
}

func (c *desktopPetController) showLocalBubbleWithSlotOnEngine(slot petBubbleSlot, text, emotion string, d time.Duration) {
	if c == nil {
		return
	}
	c.showLocalBubbleWithEmotionOnEngine(text, emotion, d)
	if c.hub == nil || c.sprites == nil {
		return
	}
	snap := c.hub.Snapshot()
	if snap.IsBusyForProactive() || snap.Focus || snap.Clip != "" {
		return
	}
	skin := c.activeSkinOnEngine()
	if skin != "default" {
		return
	}
	if clipID := petBubbleClipForSlot(slot); clipID != "" {
		if !c.sprites.ClipFrame(skin, clipID, 0).Done {
			c.hub.ApplyPatch(host.StageStatePayload{Clip: clipID})
		}
	}
}

func (c *desktopPetController) showLocalBubbleWithSlot(slot petBubbleSlot, text, emotion string, d time.Duration, receipt bubbleReceipt) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		if receipt.Err() != nil || c.hub != nil && c.hub.Snapshot().IsBusyForProactive() {
			receipt.settle("skipped")
			return
		}
		c.showLocalBubbleWithSlotOnEngine(slot, text, emotion, d)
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
	})
}

func (c *desktopPetController) Show() error {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return errors.New("desktop pet unavailable")
	}
	done := make(chan error, 1)
	c.cx.Post(func() {
		if c.cx.Disposed() {
			done <- errors.New("app scope disposed")
			return
		}
		check := c.capabilitiesCheck()
		if !check.supported {
			done <- errors.New(check.reason)
			return
		}
		c.mu.Lock()
		c.prefs.Enabled = true
		c.savePrefsLocked()
		c.mu.Unlock()
		c.openWindowOnEngine()
		done <- nil
	})
	return <-done
}

func (c *desktopPetController) Hide() error {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return nil
	}
	done := make(chan struct{}, 1)
	c.cx.Post(func() {
		c.mu.Lock()
		c.prefs.Enabled = false
		c.savePrefsLocked()
		win := c.win
		c.win = nil
		c.mu.Unlock()
		c.winOpen.Store(false)
		c.quickInputSig.Set(false)
		c.chatOpenSig.Set(false)
		c.refreshChatVisibleOnEngine()
		if win != nil && !win.Closed() {
			win.Close()
		}
		done <- struct{}{}
	})
	<-done
	return nil
}

func (c *desktopPetController) Toggle() error {
	if c.Status().Visible {
		return c.Hide()
	}
	return c.Show()
}

func (c *desktopPetController) ToggleQuickInputOrShowMain(showMain func()) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		if showMain != nil {
			showMain()
		}
		return
	}
	c.cx.Post(func() {
		c.mu.RLock()
		win := c.win
		locked := c.prefs.ClickThroughLocked
		c.mu.RUnlock()
		if win != nil && !win.Closed() && win.Visible() && !locked {
			next := !c.quickInputSig.GetUntracked()
			c.quickInputSig.Set(next)
			if next {
				win.Focus()
			}
			return
		}
		if showMain != nil {
			showMain()
		}
	})
}

func (c *desktopPetController) ToggleSkin() {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		c.mu.Lock()
		next := "christmas"
		if c.prefs.Skin == "christmas" {
			next = "default"
		}
		c.prefs.Skin = next
		c.savePrefsLocked()
		c.mu.Unlock()
		c.skinOverrideSig.Set(next)
		if c.hub != nil {
			c.hub.SetSkin(next)
		}
		if c.emitEvent != nil {
			c.emitEvent("pet.quickAction", map[string]any{"action": "setSkin", "skin": next})
		}
	})
}

// petGesturesEnabled reports whether the right-click gesture items (2-3) are
// available (fun.petGestures.enabled, default on). A nil hook keeps the default.
func (c *desktopPetController) petGesturesEnabled() bool {
	if c == nil || c.funCaps == nil {
		return true
	}
	return c.funCaps().PetGestures.Enabled
}

// TriggerGesture runs one desk-pet gesture (「摸摸她」/「戳一下」): picks a
// non-repeating line, shows it with the gesture's sprite emotion through the
// local bubble chain (localBubbleSig + localEmotionSig -> ResolveFrame) and
// tells the main window to play a motion if the stage is mounted. Safe to call
// from any goroutine.
func (c *desktopPetController) TriggerGesture(gesture string) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		// Legacy explicit playback command. Input handlers use the cooldown-aware path.
		c.performGestureOnEngine(gesture, true)
	})
}

func (c *desktopPetController) activeSkinOnEngine() string {
	if c == nil {
		return "default"
	}
	skin := ""
	if c.skinOverrideSig != nil {
		skin = strings.TrimSpace(c.skinOverrideSig.GetUntracked())
	}
	if skin == "" && c.hub != nil {
		skin = strings.TrimSpace(c.hub.Snapshot().Skin)
	}
	if skin != "christmas" {
		return "default"
	}
	return skin
}

func (c *desktopPetController) gestureTimeNow() time.Time {
	if c != nil && c.gestureNow != nil {
		return c.gestureNow()
	}
	if c != nil && c.handNow != nil {
		return c.handNow()
	}
	return time.Now()
}

// triggerGestureOnEngine is TriggerGesture on the engine goroutine; returns
// the picked line ("" for an unknown gesture).
func (c *desktopPetController) triggerGestureOnEngine(gesture string) string {
	return c.performGestureOnEngine(gesture, false)
}

func (c *desktopPetController) performGestureOnEngine(gesture string, explicit bool) string {
	if c == nil || c.liftedSig != nil && c.liftedSig.GetUntracked() {
		return ""
	}
	expr := petGestureExpression(gesture)
	if expr == "" {
		return ""
	}
	r := gestureReceipt(gesture)
	if r.Active {
		c.setDragReceiptOnEngine(r, 2400*time.Millisecond)
	}
	if c.hub != nil && c.hub.Snapshot().IsBusyForProactive() {
		return r.Text
	}
	now := c.gestureTimeNow()
	if !explicit && (gesture == petGestureWave || gesture == petGestureHeart) && c.activeSkinOnEngine() == "default" && c.gestureCooling(petGestureClip(gesture), now) {
		return r.Text
	}
	text := pickPetGestureQuote(gesture, c.gestureLastText[gesture], nil)
	if text == "" {
		return ""
	}
	if c.gestureLastText == nil {
		c.gestureLastText = make(map[string]string)
	}
	c.gestureLastText[gesture] = text
	streak := 1
	if gesture == petGesturePoke {
		if !c.lastPokeAt.IsZero() && now.Sub(c.lastPokeAt) < petPokeStreakWindow {
			c.pokeStreak++
		} else {
			c.pokeStreak = 1
		}
		c.lastPokeAt = now
		streak = c.pokeStreak
	}
	if c.gesturePose != nil {
		pose := ""
		if gesture == petGestureWave {
			pose = "happy/pose-wave"
		}
		if gesture == petGestureHeart {
			pose = "blush/pose-shy-clasp"
		}
		c.gesturePose.Set(pose)
	}
	c.localBubbleSig.Set(text)
	c.localEmotionSig.Set(expr)
	c.localBubbleAt.Set(now)
	c.bubbleExpireSig.Set(now.Add(petGestureBubbleDuration))
	if c.hub != nil {
		startedClip := false
		skin := c.activeSkinOnEngine()
		for _, clipID := range petGestureClipCandidates(gesture, streak) {
			if c.gestureClipReady(skin, clipID, now, explicit) {
				c.hub.ApplyPatch(host.StageStatePayload{Clip: clipID})
				startedClip = true
				break
			}
		}
		if !startedClip && c.hub.Snapshot().Clip != "" && c.hub.Snapshot().Clip != petGestureClipForStreak(gesture, streak) {
			// Clip unavailable for this gesture/skin: immediately restore layered
			// sprite so the static reaction expression is visible right away.
			c.hub.ClearClip()
		}
	}
	if c.emitEvent != nil {
		c.emitEvent("pet.quickAction", map[string]any{
			"action":  "gesture",
			"gesture": gesture,
		})
	}
	return text
}

func (c *desktopPetController) gestureCooling(id string, now time.Time) bool {
	last, ok := c.gestureClips[id]
	if !ok || c.sprites == nil || now.Before(last) {
		return false
	}
	c.sprites.mu.RLock()
	defer c.sprites.mu.RUnlock()
	pack := c.sprites.packs["default"]
	return pack != nil && now.Sub(last) < time.Duration(pack.clips[id].CooldownMs)*time.Millisecond
}

func (c *desktopPetController) gestureClipReady(skin, id string, now time.Time, explicit bool) bool {
	if skin != "default" || c.sprites == nil || c.hub == nil || c.hub.Snapshot().LowPower {
		return false
	}
	if c.cx != nil && (c.cx.Env().ReduceMotion() || c.cx.Env().LowPowerMode() == core.LowPowerOn) {
		return false
	}
	if !explicit && c.gestureCooling(id, now) {
		return false
	}
	if c.sprites.ClipFrame(skin, id, 0).Done {
		return false
	}
	if c.gestureClips == nil {
		c.gestureClips = make(map[string]time.Time)
	}
	c.gestureClips[id] = now
	return true
}

// triggerAggregatedGestureOnEngine 在 20s 分区冷却内聚合连点，首下立刻响应，
// 连续触发由动画循环定期调用 flushGestureAggregationOnEngine 补发唯一一次汇总。
func (c *desktopPetController) triggerAggregatedGestureOnEngine(gesture string) string {
	if c == nil || !c.petGesturesEnabled() || c.liftedSig != nil && c.liftedSig.GetUntracked() {
		return ""
	}
	if c.hub != nil && c.hub.Snapshot().IsBusyForProactive() {
		c.setDragReceiptOnEngine(gestureReceipt(gesture), 2400*time.Millisecond)
		return ""
	}
	if c.gestureAgg == nil {
		c.gestureAgg = newPetGestureAggregator()
	}
	now := c.gestureTimeNow()
	immediate, _ := c.gestureAgg.Record(gesture, now)
	if !immediate {
		c.setDragReceiptOnEngine(gestureReceipt(gesture), 2400*time.Millisecond)
		return ""
	}
	return c.triggerGestureOnEngine(gesture)
}

func (c *desktopPetController) flushGestureAggregationOnEngine(now time.Time) bool {
	if c == nil || c.gestureAgg == nil {
		return false
	}
	summary, ok := c.gestureAgg.FlushDue(now)
	if !ok || !c.petGesturesEnabled() || c.chatExpanded() ||
		(c.hub != nil && c.hub.Snapshot().IsBusyForProactive()) ||
		(c.liftedSig != nil && c.liftedSig.GetUntracked()) {
		return false
	}
	c.gesturePose.Set("")
	c.localBubbleSig.Set(summary.Text)
	c.localEmotionSig.Set(summary.Expression)
	c.localBubbleAt.Set(now)
	c.bubbleExpireSig.Set(now.Add(petGestureBubbleDuration))
	if c.hub != nil {
		skin := c.activeSkinOnEngine()
		for _, clipID := range summary.ClipIDs {
			if c.gestureClipReady(skin, clipID, now, false) {
				c.hub.ApplyPatch(host.StageStatePayload{Clip: clipID})
				break
			}
		}
	}
	return true
}

func (c *desktopPetController) undockPeekOnEngine() {
	if c != nil && c.dockPeekSig != nil && c.dockPeekSig.GetUntracked() {
		c.dockPeekSig.Set(false)
	}
}

func mapHandGesture(gesture string) string {
	switch strings.ToLower(strings.TrimSpace(gesture)) {
	case petGesturePet, "stroke":
		return petGesturePet
	case petGesturePoke:
		return petGesturePoke
	case petGestureWave:
		return petGestureWave
	case petGestureHeart:
		return petGestureHeart
	case petGesturePalmStop:
		return petGesturePalmStop
	default:
		return ""
	}
}

func (c *desktopPetController) handTimeNow() time.Time {
	if c != nil && c.handNow != nil {
		return c.handNow()
	}
	return time.Now()
}

func (c *desktopPetController) handCooldownDuration() time.Duration {
	if c != nil && c.handCooldown > 0 {
		return c.handCooldown
	}
	return petHandCooldown
}

// handleHandOnEngine runs E2 camera hand-to-pet on the engine goroutine:
// checks fun.petTouch.enabled (when funCaps is wired), rejects while in chat
// state, applies Go-side cooldown debounce, and delegates to TriggerGesture.
func (c *desktopPetController) handleHandOnEngine(gesture string) (bool, string) {
	if c == nil {
		return false, "透明桌宠不可用"
	}
	mapped := mapHandGesture(gesture)
	if mapped == "" {
		return false, "未知手势"
	}
	if c.funCaps != nil && !c.funCaps().PetTouch.Enabled {
		return false, "摄像头摸立绘未开启"
	}
	if c.chatExpanded() {
		return false, "桌宠处于对话态"
	}
	now := c.handTimeNow()
	if c.handCooldownDuration() > 0 && !c.lastHandAt.IsZero() && now.Sub(c.lastHandAt) < c.handCooldownDuration() {
		return false, "冷却中"
	}
	if mapped == petGesturePalmStop && c.hub != nil {
		snap := c.hub.Snapshot()
		if !snap.Speaking && !snap.Recording && !snap.InCall && snap.Clip != "" {
			c.hub.ClearClip()
		}
	}
	if c.triggerGestureOnEngine(mapped) == "" {
		return false, "手势未触发"
	}
	c.lastHandAt = now
	return true, ""
}

func (c *desktopPetController) updateHandGazeOnEngine(x, y float64, visible bool) {
	if c == nil || c.handGazeSig == nil || c.handGazeExpireSig == nil {
		return
	}
	if c.handGaze == nil {
		c.handGaze = newPetHandGazeTracker()
	}
	now := c.handTimeNow()
	dir, changed, expireAt := c.handGaze.Update(x, y, visible, true, now)
	if changed || c.handGazeSig.GetUntracked() != dir {
		c.handGazeSig.Set(dir)
	}
	c.handGazeExpireSig.Set(expireAt)
}

func (c *desktopPetController) clearHandGazeOnEngine() {
	if c == nil {
		return
	}
	if c.handGaze != nil {
		c.handGaze.Clear()
	}
	if c.handGazeSig != nil && c.handGazeSig.GetUntracked() != "" {
		c.handGazeSig.Set("")
	}
	if c.handGazeExpireSig != nil && !c.handGazeExpireSig.GetUntracked().IsZero() {
		c.handGazeExpireSig.Set(time.Time{})
	}
}

func (c *desktopPetController) expireHandGazeOnEngine(now time.Time) {
	if c == nil || c.handGaze == nil || c.handGazeSig == nil {
		return
	}
	if c.handGaze.Expire(now) {
		c.handGazeSig.Set("")
		if c.handGazeExpireSig != nil {
			c.handGazeExpireSig.Set(time.Time{})
		}
	}
}

func (c *desktopPetController) updateHandDotOnEngine(x, y float64, inside bool, gesture string) {
	if c == nil || c.handDotSig == nil || c.handDotExpireSig == nil {
		return
	}
	if !inside || math.IsNaN(x) || math.IsNaN(y) || x < 0 || x > 1 || y < 0 || y > 1 {
		if c.handDotSig.GetUntracked().Visible {
			c.handDotSig.Set(petHandDot{})
			c.handDotExpireSig.Set(time.Time{})
		}
		return
	}
	c.handDotSig.Set(petHandDot{
		Visible: true,
		X:       float32(x),
		Y:       float32(y),
		Gesture: strings.ToLower(strings.TrimSpace(gesture)),
	})
	c.handDotExpireSig.Set(c.handTimeNow().Add(petHandDotDuration))
}

// HandleHand triggers a hand-to-pet gesture ("pet" | "poke" | "stroke") on the
// engine goroutine with Go-side cooldown debounce, delegating to TriggerGesture.
// Safe to call from any non-engine goroutine (such as the bridge dispatcher).
func (c *desktopPetController) HandleHand(gesture string) bool {
	res, _ := c.HandleHandRequest(host.PetHandRequest{Gesture: gesture})
	return res.Accepted
}

// HandleHandRequest handles the pet.hand bridge op from any non-engine goroutine.
func (c *desktopPetController) HandleHandRequest(req host.PetHandRequest) (host.PetHandResult, error) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return host.PetHandResult{Accepted: false, Reason: "透明桌宠不可用"}, nil
	}
	ch := make(chan host.PetHandResult, 1)
	deadline := time.Now().Add(2 * time.Second)
	c.cx.Post(func() {
		if !time.Now().Before(deadline) {
			return
		}
		if c.cx.Disposed() {
			ch <- host.PetHandResult{Accepted: false, Reason: "应用已退出"}
			return
		}
		if c.funCaps != nil && !c.funCaps().PetTouch.Enabled {
			c.updateHandDotOnEngine(0, 0, false, "")
			c.clearHandGazeOnEngine()
			ch <- host.PetHandResult{Accepted: false, Reason: "摄像头摸立绘未开启"}
			return
		}
		if c.chatExpanded() {
			c.updateHandDotOnEngine(0, 0, false, "")
			c.clearHandGazeOnEngine()
			ch <- host.PetHandResult{Accepted: false, Reason: "桌宠处于对话态"}
			return
		}
		gesture := strings.TrimSpace(req.Gesture)
		visible := req.Inside || gesture != ""
		if req.Visible != nil {
			visible = *req.Visible
		}
		c.updateHandGazeOnEngine(req.X, req.Y, visible)
		if req.Inside && visible {
			c.updateHandDotOnEngine(req.X, req.Y, true, gesture)
		} else {
			c.updateHandDotOnEngine(0, 0, false, "")
		}
		if !visible && gesture != "" {
			ch <- host.PetHandResult{Reason: "手已离开"}
			return
		}
		if gesture == "" {
			ch <- host.PetHandResult{Accepted: true}
			return
		}
		if strings.EqualFold(gesture, "look_point") {
			// 单帧看屏由主舞台显式门控处理，桌宠不绕开权限静默截屏
			ch <- host.PetHandResult{Accepted: false, Reason: "请在主窗口舞台确认读取一次前台状态"}
			return
		}
		ok, reason := c.handleHandOnEngine(gesture)
		ch <- host.PetHandResult{Accepted: ok, Reason: reason}
	})
	select {
	case result := <-ch:
		return result, nil
	case <-time.After(2 * time.Second):
		return host.PetHandResult{Reason: "桌宠未响应"}, nil
	}
}

func (c *desktopPetController) ToggleAlwaysOnTop() {
	c.updateBoolPref(func(p *petPrefs) { p.AlwaysOnTop = !p.AlwaysOnTop })
}

func (c *desktopPetController) ToggleAllWorkspaces() {
	c.updateBoolPref(func(p *petPrefs) { p.AllWorkspaces = !p.AllWorkspaces })
}

func (c *desktopPetController) ToggleClickThroughLocked() {
	c.updateBoolPref(func(p *petPrefs) { p.ClickThroughLocked = !p.ClickThroughLocked })
}

func (c *desktopPetController) SetClickThroughLocked(locked bool) {
	c.updateBoolPref(func(p *petPrefs) { p.ClickThroughLocked = locked })
}

func (c *desktopPetController) updateBoolPref(mutate func(*petPrefs)) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		c.mu.Lock()
		mutate(&c.prefs)
		c.savePrefsLocked()
		win := c.win
		c.mu.Unlock()
		if win != nil && !win.Closed() {
			c.applyWindowFlagsOnEngine(win)
		}
	})
}

func (c *desktopPetController) Status() host.PetStatus {
	if c == nil {
		return host.PetStatus{Supported: false, Reason: "仅桌面端支持透明桌宠"}
	}
	c.mu.RLock()
	prefs := c.prefs
	cached := c.capsCache
	c.mu.RUnlock()

	visible := c.winOpen.Load()
	return host.PetStatus{
		Supported:          cached.supported,
		Visible:            visible,
		Enabled:            prefs.Enabled,
		AlwaysOnTop:        prefs.AlwaysOnTop,
		AllWorkspaces:      prefs.AllWorkspaces,
		ClickThroughLocked: prefs.ClickThroughLocked,
		Skin:               prefs.Skin,
		Scale:              prefs.Scale,
		ChatOpen:           visible && c.chatVisible.Load(),
		Reason:             cached.reason,
	}
}

func (c *desktopPetController) CapabilitySnapshot() *host.PetCap {
	st := c.Status()
	return &host.PetCap{
		Supported:          st.Supported,
		Visible:            st.Visible,
		AlwaysOnTop:        st.AlwaysOnTop,
		AllWorkspaces:      st.AllWorkspaces,
		ClickThroughLocked: st.ClickThroughLocked,
		Reason:             st.Reason,
	}
}

// Control handles pet.control bridge calls from any goroutine safely via cx.Post.
func (c *desktopPetController) Control(req host.PetControlRequest) (host.PetStatus, error) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return host.PetStatus{Supported: false, Reason: "透明桌宠不可用"}, nil
	}
	ch := make(chan host.PetStatus, 1)
	c.cx.Post(func() {
		if c.cx.Disposed() {
			ch <- host.PetStatus{Supported: false, Reason: "应用已退出"}
			return
		}
		check := c.capabilitiesCheck()

		var (
			skinChanged  bool
			nextSkin     string
			scaleChanged bool
			nextScale    float32
		)
		c.mu.Lock()
		if req.AlwaysOnTop != nil {
			c.prefs.AlwaysOnTop = *req.AlwaysOnTop
		}
		if req.AllWorkspaces != nil {
			c.prefs.AllWorkspaces = *req.AllWorkspaces
		}
		if req.ClickThroughLocked != nil {
			c.prefs.ClickThroughLocked = *req.ClickThroughLocked
		}
		if req.Skin != nil && (*req.Skin == "default" || *req.Skin == "christmas") {
			c.prefs.Skin = *req.Skin
			skinChanged = true
			nextSkin = *req.Skin
		}
		if req.Scale != nil && *req.Scale >= 0.5 && *req.Scale <= 2.0 {
			c.prefs.Scale = *req.Scale
			scaleChanged = true
			nextScale = *req.Scale
		}
		c.savePrefsLocked()
		win := c.win
		c.mu.Unlock()

		if skinChanged && c.skinOverrideSig != nil {
			c.skinOverrideSig.Set(nextSkin)
		}
		if skinChanged && c.hub != nil {
			c.hub.SetSkin(nextSkin)
		}
		if scaleChanged && c.scaleSig != nil {
			c.scaleSig.Set(nextScale)
		}

		switch strings.ToLower(strings.TrimSpace(req.Action)) {
		case "show":
			if check.supported {
				c.mu.Lock()
				c.prefs.Enabled = true
				c.savePrefsLocked()
				c.mu.Unlock()
				c.openWindowOnEngine()
			}
		case "hide":
			c.mu.Lock()
			c.prefs.Enabled = false
			c.savePrefsLocked()
			win = c.win
			c.win = nil
			c.mu.Unlock()
			c.winOpen.Store(false)
			c.quickInputSig.Set(false)
			c.chatOpenSig.Set(false)
			c.refreshChatVisibleOnEngine()
			if win != nil && !win.Closed() {
				win.Close()
			}
		case "toggle":
			if win != nil && !win.Closed() {
				c.mu.Lock()
				c.prefs.Enabled = false
				c.savePrefsLocked()
				c.win = nil
				c.mu.Unlock()
				c.winOpen.Store(false)
				c.quickInputSig.Set(false)
				c.chatOpenSig.Set(false)
				c.refreshChatVisibleOnEngine()
				win.Close()
			} else if check.supported {
				c.mu.Lock()
				c.prefs.Enabled = true
				c.savePrefsLocked()
				c.mu.Unlock()
				c.openWindowOnEngine()
			}
		case "update":
			if win != nil && !win.Closed() {
				c.applyWindowFlagsOnEngine(win)
				c.applyShapeOnEngine(win)
			}
		case "chaturl":
			// Internal hook used by integration tests / harnesses that render
			// the pet window in a pre-wired runtime without a running appserver.
			if req.ChatURL != nil {
				c.setChatPageURL(*req.ChatURL)
			}
		case "togglechat":
			next := !c.chatOpenSig.GetUntracked()
			if req.ChatOpen != nil {
				next = *req.ChatOpen
			}
			if next {
				c.quickInputSig.Set(false)
			}
			c.chatOpenSig.Set(next)
			c.refreshChatVisibleOnEngine()
			c.mu.RLock()
			curWin := c.win
			c.mu.RUnlock()
			if curWin != nil && !curWin.Closed() {
				c.applyShapeOnEngine(curWin)
				if next {
					curWin.Focus()
				}
			}
		case host.PetControlActionBubble:
			if req.Text != nil {
				if text := strings.TrimSpace(*req.Text); text != "" {
					emotion := ""
					if req.Emotion != nil {
						emotion = strings.TrimSpace(*req.Emotion)
					}
					dur := resolvePetBubbleDuration(req.DurationMs, req.Duration)
					c.showLocalBubbleWithEmotionOnEngine(text, emotion, dur)
				}
			}
		}

		c.mu.RLock()
		prefs := c.prefs
		curWin := c.win
		c.mu.RUnlock()

		ch <- host.PetStatus{
			Supported:          check.supported,
			Visible:            curWin != nil && !curWin.Closed(),
			Enabled:            prefs.Enabled,
			AlwaysOnTop:        prefs.AlwaysOnTop,
			AllWorkspaces:      prefs.AllWorkspaces,
			ClickThroughLocked: prefs.ClickThroughLocked,
			Skin:               prefs.Skin,
			Scale:              prefs.Scale,
			ChatOpen:           curWin != nil && !curWin.Closed() && c.chatExpanded(),
			Reason:             check.reason,
		}
	})
	return <-ch, nil
}

// petChatBridgeScript builds the window.nsgo shim injected into the chat
// WebView (#/pet-chat). It is the minimal counterpart of the main window's
// bridge_script.go: window.nsgo.postMessage({id, op, args}) posts an
// "amadeus:pet-op" event; the helper below forwards the op to Go through the
// injected Windows/postMessage channel, and replies come back as
// "amadeus:pet-reply" events dispatched by deliverPetChatBridgeReply.
func petChatBridgeScript(pageURL string) string {
	origin := strings.TrimSuffix(pageURL, "/?pet=1#/pet-chat")
	return `(function(){
try{
if(window.__AMADEUS_NATIVE__&&window.__AMADEUS_NATIVE__.host==="nsgo")return;
if(window!==window.top||location.origin!==` + strconv.Quote(origin) + `)return;
var pageID=String(Date.now());
try{pageID=Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");}catch(_){}
var seq=0;var pending=Object.create(null);
function post(op,args){
  return new Promise(function(resolve,reject){
    var id="pet-"+pageID+"-"+(++seq);
    var timer=setTimeout(function(){if(pending[id]){delete pending[id];reject(new Error("bridge timeout: "+op));}},20000);
    pending[id]={resolve:resolve,reject:reject,timer:timer};
    try{
      if(window.nsgo&&typeof window.nsgo.postMessage==="function"){window.nsgo.postMessage(JSON.stringify({id:id,op:op,args:args||{}}));}
      else{throw new Error("bridge unavailable");}
    }catch(_e){clearTimeout(timer);delete pending[id];reject(_e);}
  });
}
window.addEventListener("amadeus:pet-reply",function(e){
  var d=e&&e.detail;if(!d||!d.id)return;var h=pending[d.id];if(!h)return;delete pending[d.id];clearTimeout(h.timer);
  if(d.ok){h.resolve(d.result);}else{var err=new Error((d.error&&d.error.message)||"bridge error");h.reject(err);}
});
window.addEventListener("amadeus:pet-op",function(e){
  var d=e&&e.detail;if(!d||!d.id)return;
  try{window.nsgo.postMessage(JSON.stringify({id:d.id,op:d.op,args:d.args||{}}));}catch(_e){}
});
window.addEventListener("message",function(e){
  // The bridge reply channel: Go evaluates deliverPetChatBridgeReply in this page.
  var msg=e&&e.data;if(typeof msg!=="string"){return;}
  try{msg=JSON.parse(msg);}catch(_){return;}
  if(msg&&msg.amadeusPetReply){window.dispatchEvent(new CustomEvent("amadeus:pet-reply",{detail:msg.amadeusPetReply}));}
});
window.nsgo={postMessage:function(raw){window.dispatchEvent(new MessageEvent("message",{data:raw}));}};
window.__AMADEUS_NATIVE__={version:1,host:"nsgo",platform:"linux",token:"",info:{platform:"linux",backendMode:"local",petWindow:true},
  call:function(op,args){
    if(op==="bridge.ready")return Promise.resolve({ok:true,replayed:0});
    if(op==="pet.control")return post(op,args);
    return Promise.reject(new Error("bridge op not available in pet window: "+op));
  }};
}catch(_){}
})();`
}

// deliverPetChatBridgeReply wraps a reply for the chat page's
// "message" listener (see petChatBridgeScript) so Ref.Evaluate can dispatch it.
func deliverPetChatBridgeReply(reply map[string]any) string {
	raw, _ := json.Marshal(map[string]any{"amadeusPetReply": reply})
	return "window.dispatchEvent(new MessageEvent('message',{data:" + strconv.Quote(string(raw)) + "}));true"
}
