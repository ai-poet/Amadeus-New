package main

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

type overlayAnchor struct {
	X    float32 `json:"xRatio"`
	Y    float32 `json:"yRatio"`
	Dock string  `json:"dock"`
}

type overlayArea struct {
	display                  string
	left, top, width, height core.Points
}

func (a overlayArea) orientation() string {
	if a.width > a.height {
		return "/landscape"
	}
	return "/portrait"
}

func (a overlayArea) key() string { return a.display + a.orientation() }

func (a overlayArea) bounds(w, h core.Points) (l, t, r, b core.Points) {
	l, t = a.left+mobileOverlayEdgeMargin, a.top+mobileOverlayTopMargin
	return l, t, max(l, a.left+a.width-w-mobileOverlayEdgeMargin), max(t, a.top+a.height-h-mobileOverlayBottomMargin)
}

func (a overlayArea) place(f core.WindowFrame, snap bool) core.WindowFrame {
	f.Move = true
	f.Width = min(f.Width, max(1, a.width-2*mobileOverlayEdgeMargin))
	f.Height = min(f.Height, max(1, a.height-mobileOverlayTopMargin-mobileOverlayBottomMargin))
	l, t, r, b := a.bounds(f.Width, f.Height)
	f.X = min(r, max(l, f.X))
	f.Y = min(b, max(t, f.Y))
	if snap {
		f.X = a.left + snapMobileOverlayX(f.X-a.left, f.Width, a.width, mobileOverlayEdgeMargin)
	}
	return f
}

func (a overlayArea) anchor(f core.WindowFrame) overlayAnchor {
	f = a.place(f, false)
	l, t, r, b := a.bounds(f.Width, f.Height)
	pos := overlayAnchor{X: float32((f.X - l) / max(1, r-l)), Y: float32((f.Y - t) / max(1, b-t)), Dock: "free"}
	if f.X == l {
		pos.Dock = "left"
	} else if f.X == r {
		pos.Dock = "right"
	}
	return pos
}

func (a overlayArea) restore(p overlayAnchor, w, h core.Points) core.WindowFrame {
	l, t, r, b := a.bounds(w, h)
	x := l + core.Points(p.X)*(r-l)
	if p.Dock == "left" {
		x = l
	} else if p.Dock == "right" {
		x = r
	}
	return a.place(core.WindowFrame{X: x, Y: t + core.Points(p.Y)*(b-t), Width: w, Height: h}, false)
}

func (c *mobilePetOverlayController) area() overlayArea {
	// The fork supplies WindowMetrics minus bars, cutout and gesture insets in
	// VisibleFrame. Older hosts only expose display size and clamp in WindowManager.
	w, h := c.screenBoundsOnEngine()
	d := c.cx.Env().Display()
	if c.win != nil && !c.win.Closed() {
		wd := c.win.Scope().Env().Display()
		if wd.VisibleFrame.Size.Width > 0 {
			d = wd
		}
	}
	return overlayArea{d.ID, d.VisibleFrame.Origin.X, d.VisibleFrame.Origin.Y, w, h}
}

func (c *mobilePetOverlayController) phoneFrame(a overlayArea) core.WindowFrame {
	c.mu.RLock()
	p := c.prefs
	pos, ok := p.Positions[a.key()]
	if !ok {
		// Prefer the other orientation of the same display over an unrelated screen.
		other := a
		other.width, other.height = a.height, a.width
		pos, ok = p.Positions[other.key()]
	}
	// Across displays import only ratios and dock. Prefer a matching
	// orientation from the last display, then its last known anchor.
	if !ok && p.LastDisplay != "" {
		if i := strings.LastIndexByte(p.LastDisplay, '/'); i >= 0 {
			pos, ok = p.Positions[p.LastDisplay[:i]+a.orientation()]
		}
		if !ok {
			pos, ok = p.Positions[p.LastDisplay]
		}
	}
	c.mu.RUnlock()
	if ok {
		return a.restore(pos, mobileOverlayPhoneW, mobileOverlayPhoneH)
	}
	f := core.WindowFrame{Width: mobileOverlayPhoneW, Height: mobileOverlayPhoneH, X: a.left + a.width - mobileOverlayPhoneW - mobileOverlayEdgeMargin, Y: a.top + a.height*.56 - mobileOverlayPhoneH/2}
	if p.HasPosition && p.LastDisplay == "" && len(p.Positions) == 0 {
		f.X = core.Points(p.X)
		f.Y = core.Points(p.Y)
	}
	return a.place(f, false)
}

func (c *mobilePetOverlayController) requestedFrame(a overlayArea, ime core.Points) core.WindowFrame {
	f := c.phoneFrame(a)
	switch c.mode() {
	case "menu":
		f.Width, f.Height = mobileOverlayMenuW, mobileOverlayMenuH
	case "panel":
		// The live panel anchor belongs only to its own screen/orientation.
		if c.hasPanelAnchor && (a.display == "" || c.panelArea.key() == a.key()) {
			f.X, f.Y = c.panelAnchorX, c.panelAnchorY
			if from := c.panelArea; from != a {
				w, h := c.panelAnchorW, mobileOverlayPhoneH
				if w != mobileOverlayPhoneW {
					h = mobileOverlayPanelH
				}
				anchor := from.anchor(core.WindowFrame{X: f.X, Y: f.Y, Width: w, Height: h})
				f = a.restore(anchor, w, h)
			}
		}
		f.Width, f.Height = mobileOverlayPanelW, mobileOverlayPanelH
		a.height -= ime
	}
	return a.place(f, false)
}

func (c *mobilePetOverlayController) restoreLayout() {
	if c.win == nil || c.win.Closed() || c.draggingOnEngine || c.actual == "" {
		return
	}
	a := c.area()
	ime := c.win.Scope().Env().KeyboardHeight()
	f := c.requestedFrame(a, ime)
	minHeight := core.Points(240)
	if c.recording() || c.projectionActiveSig.Get() {
		minHeight += 55
	}
	if c.actual == "panel" && (f.Height < minHeight || f.Width < 218) {
		epoch := c.epoch
		c.cx.Post(func() {
			if epoch == c.epoch && c.actual == "panel" {
				c.openMainChatOnEngine()
			}
		})
		return
	}
	if cur := c.win.Frame(); cur != f {
		c.win.SetFrame(f)
	}
	phone := c.phoneFrame(a)
	c.mu.Lock()
	if c.prefs.Migrating || c.prefs.HasPosition && len(c.prefs.Positions) == 0 {
		c.prefs.Migrating = false
		if c.prefs.HasPosition {
			c.saveAnchorLocked(a, phone)
		}
		c.savePrefsLocked()
	}
	c.mu.Unlock()
}

func (c *mobilePetOverlayController) saveAnchorLocked(a overlayArea, f core.WindowFrame) {
	if c.prefs.Positions == nil {
		c.prefs.Positions = map[string]overlayAnchor{}
	}
	c.prefs.Positions[a.key()] = a.anchor(f)
	c.prefs.LastDisplay = a.key()
	c.prefs.HasPosition = true
	c.prefs.X, c.prefs.Y = float32(f.X), float32(f.Y)
}

func (c *mobilePetOverlayController) recordPositionOnEngine(x, y float32) {
	a := c.area()
	f := a.place(core.WindowFrame{X: core.Points(x), Y: core.Points(y), Width: mobileOverlayPhoneW, Height: mobileOverlayPhoneH}, false)
	c.mu.Lock()
	c.saveAnchorLocked(a, f)
	c.savePrefsLocked()
	c.mu.Unlock()
}

// A keyboard or accessibility user can dock the phone without dragging it.
func (c *mobilePetOverlayController) dockPhone(right bool) {
	area := c.area()
	f := c.phoneFrame(area)
	left, _, far, _ := area.bounds(f.Width, f.Height)
	f.X = left
	if right {
		f.X = far
	}
	c.recordPositionOnEngine(float32(f.X), float32(f.Y))
	dock := edgeDockState(f.X, f.Width, area.left, area.width, mobileOverlayEdgeMargin, true)
	c.dockSideSig.Set(dock.Side)
	c.dockPeekSig.Set(dock.Peeking)
	c.toggleMenuOnEngine()
}
