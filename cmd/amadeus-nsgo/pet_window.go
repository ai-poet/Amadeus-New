//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const petPrefsStorageKey = "desktop.pet.prefs.v1"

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

	quickInputSig   *core.Signal[bool]
	skinOverrideSig *core.Signal[string]
	localBubbleSig  *core.Signal[string]
	localEmotionSig *core.Signal[string]
	localBubbleAt   *core.Signal[time.Time]
	bubbleExpireSig *core.Signal[time.Time]

	mu        sync.RWMutex
	prefs     petPrefs
	win       *desktop.Window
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
		cx:              cx,
		sprites:         newPetSpriteLibrary(webFS),
		hub:             hub,
		showMain:        showMain,
		navigateTo:      navigateTo,
		emitEvent:       emitEvent,
		prefs:           prefs,
		quickInputSig:   core.NewSignal(cx, false),
		skinOverrideSig: core.NewSignal(cx, prefs.Skin),
		localBubbleSig:  core.NewSignal(cx, ""),
		localEmotionSig: core.NewSignal(cx, ""),
		localBubbleAt:   core.NewSignal(cx, time.Time{}),
		bubbleExpireSig: core.NewSignal(cx, time.Time{}),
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
	if saved.Scale <= 0 {
		saved.Scale = 1.0
	}
	if saved.Skin != "christmas" {
		saved.Skin = "default"
	}
	return saved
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

func (c *desktopPetController) openWindowOnEngine() {
	if c.cx == nil || c.cx.Disposed() {
		return
	}
	check := c.capabilitiesCheck()
	if !check.supported {
		log.Printf("amadeus-nsgo: desktop pet unavailable: %s", check.reason)
		return
	}

	c.mu.Lock()
	existing := c.win
	prefs := c.prefs
	c.mu.Unlock()

	if existing != nil && !existing.Closed() {
		existing.Show()
		c.applyWindowFlagsOnEngine(existing)
		return
	}

	frame := c.defaultPetFrame(petBaseWidth, petBaseHeight)
	if prefs.HasPosition && check.caps.Place {
		frame = desktop.WindowFrame{
			X:      core.Points(prefs.X),
			Y:      core.Points(prefs.Y),
			Move:   true,
			Width:  petBaseWidth,
			Height: petBaseHeight,
		}
	}

	ws := desktop.WindowWorkspacesCurrent
	if prefs.AllWorkspaces && check.caps.Workspaces {
		ws = desktop.WindowWorkspacesAll
	}
	ptrMode := desktop.WindowPointerPainted
	if prefs.ClickThroughLocked {
		ptrMode = desktop.WindowPointerNone
	}

	win := desktop.OpenWindow(c.cx, desktop.WindowOptions{
		Key:           "amadeus-desktop-pet",
		Title:         "Amadeus Pet",
		Width:         petBaseWidth,
		Height:        petBaseHeight,
		Frame:         frame,
		Transparent:   true,
		NoShadow:      true,
		SkipTaskbar:   check.caps.SkipTaskbar,
		Workspaces:    ws,
		PointerEvents: ptrMode,
		Constraints: core.WindowConstraints{
			MinWidth:   200,
			MinHeight:  260,
			NoMaximize: true,
		},
	}, c.renderPetContent)

	if win == nil {
		return
	}

	c.mu.Lock()
	c.win = win
	c.mu.Unlock()

	win.OnClose(c.cx, func() {
		c.mu.Lock()
		if c.win == win {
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

func (c *desktopPetController) showLocalBubbleWithEmotion(text, emotion string, d time.Duration) {
	if c == nil || c.cx == nil || c.cx.Disposed() {
		return
	}
	c.cx.Post(func() {
		if c.cx.Disposed() {
			return
		}
		now := time.Now()
		c.localBubbleSig.Set(text)
		c.localEmotionSig.Set(strings.TrimSpace(emotion))
		c.localBubbleAt.Set(now)
		c.bubbleExpireSig.Set(now.Add(d))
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
		c.quickInputSig.Set(false)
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
	win := c.win
	cached := c.capsCache
	c.mu.RUnlock()

	visible := win != nil && !win.Closed()
	return host.PetStatus{
		Supported:          cached.supported,
		Visible:            visible,
		Enabled:            prefs.Enabled,
		AlwaysOnTop:        prefs.AlwaysOnTop,
		AllWorkspaces:      prefs.AllWorkspaces,
		ClickThroughLocked: prefs.ClickThroughLocked,
		Skin:               prefs.Skin,
		Scale:              prefs.Scale,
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
			c.skinOverrideSig.Set(*req.Skin)
		}
		if req.Scale != nil && *req.Scale >= 0.5 && *req.Scale <= 2.0 {
			c.prefs.Scale = *req.Scale
		}
		c.savePrefsLocked()
		win := c.win
		c.mu.Unlock()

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
			c.quickInputSig.Set(false)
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
				c.quickInputSig.Set(false)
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
			Reason:             check.reason,
		}
	})
	return <-ch, nil
}
