package main

import (
	"math"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

func (c *mobilePetOverlayController) renderOverlayContent(overlayScope *core.Scope) core.Node {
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

	// Re-clamp the live overlay whenever its display metrics change (e.g. rotation
	// while the main Activity is backgrounded).
	var overlayDisplayWatchReady bool
	core.Watch(overlayScope, func() core.Size {
		d := overlayScope.Env().Display()
		if d.VisibleFrame.Size.Width > 0 && d.VisibleFrame.Size.Height > 0 {
			return d.VisibleFrame.Size
		}
		return d.Frame.Size
	}, func(sz core.Size) {
		if !overlayDisplayWatchReady {
			overlayDisplayWatchReady = true
			return
		}
		if sz.Width > 0 && sz.Height > 0 {
			c.clampLiveOverlayToScreenOnEngine(sz.Width, sz.Height)
		}
	})

	// Android back button / gesture handling:
	// - When the interactive panel is open, Back collapses the panel (restoring Focusable=false) and consumes the event.
	// - When the quick menu is open, Back closes the menu and consumes the event.
	// - When collapsed, Takes returns false (and Focusable=false on Android) so Back is never hijacked from the app below.
	overlayScope.OnBackPressWith(func() bool {
		if c.panelOpenSig.GetUntracked() {
			c.closePanelOnEngine()
			return true
		}
		if c.menuOpenSig.GetUntracked() {
			c.toggleMenuOnEngine()
			return true
		}
		return false
	}, core.BackOptions{
		Takes: func() bool {
			return c.panelOpenSig.Get() || c.menuOpenSig.Get()
		},
	})
	overlayScope.OnKey("Escape", func() {
		if c.panelOpenSig.GetUntracked() {
			c.closePanelOnEngine()
		} else if c.menuOpenSig.GetUntracked() {
			c.toggleMenuOnEngine()
		}
	})

	anim := newPetAnimState(overlayScope, petAnimConfig{
		sprites:      c.sprites,
		hub:          c.hub,
		skinOverride: c.skinOverrideSig,
		normalizeSkin: func(s string) string {
			if s != "christmas" {
				return "default"
			}
			return s
		},
		tickInterval:   mobileOverlayAnimTick,
		phaseStep:      0.165,
		breathAmp:      1.8,
		focusBreathAmp: 1.0,
		blinkJitterMs:  3200,
		nowFn:          c.nowFn,
	})

	// ~15fps animation loop: clip frames + breathing + blinking + bubble expiry + fallback lip-sync.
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
				now := anim.step()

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
						mouthFallbackSig.Set(float32(0.18 + 0.25*math.Abs(math.Sin(anim.phase*2.2))))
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
		c.draggingOnEngine = false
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
					lvl = float32(0.18 + 0.25*math.Abs(math.Sin(anim.phase*2.2)))
				}
			}
		}
		return c.sprites.ResolveFrame(skin, expr, anim.blinking.Get(), lvl)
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

	// Shared drag/tap conflict guard:
	// - Pan only activates movement/suppression once displacement reaches mobileOverlayDragSlop.
	// - After a real drag ends, stray press/long-press/context-menu callbacks from the same
	//   release are suppressed for mobileOverlayDragCooldown unless a fresh OnPressDown starts
	//   a new intentional tap.
	var (
		dragging           bool
		dragMoved          bool
		dragWidth          core.Points
		dragHeight         core.Points
		dragStartX         core.Points
		dragStartY         core.Points
		panelDragging      bool
		panelDragMoved     bool
		panelDragW         core.Points
		panelDragH         core.Points
		panelDragStartX    core.Points
		panelDragStartY    core.Points
		suppressNextPress  bool
		suppressPressUntil time.Time
		hasPressDown       bool
		pressDownPage      core.Point
		lastAvatarTapAt    time.Time
	)

	panActivation := core.PanActivation{
		ActiveOffsetX: mobileOverlayDragSlop,
		ActiveOffsetY: mobileOverlayDragSlop,
	}

	exceedsDragSlop := func(tr core.Point) bool {
		return math.Hypot(float64(tr.X), float64(tr.Y)) >= float64(mobileOverlayDragSlop)
	}

	onPressDownGuard := func(ev core.PressEvent) {
		if !dragging && !panelDragging {
			suppressNextPress = false
			suppressPressUntil = time.Time{}
		}
		if !ev.Keyboard {
			hasPressDown = true
			pressDownPage = ev.PagePosition
		} else {
			hasPressDown = false
		}
	}

	isDragActiveOrSuppressed := func() bool {
		if (dragging && dragMoved) || (panelDragging && panelDragMoved) {
			return true
		}
		if suppressNextPress {
			if !suppressPressUntil.IsZero() && c.nowFn().After(suppressPressUntil) {
				suppressNextPress = false
				suppressPressUntil = time.Time{}
			} else {
				return true
			}
		}
		return false
	}

	consumePressSuppressed := func(ev core.PressEvent) bool {
		downValid := hasPressDown
		downPage := pressDownPage
		hasPressDown = false
		if isDragActiveOrSuppressed() {
			return true
		}
		if !ev.Keyboard && downValid {
			dx := float64(ev.PagePosition.X - downPage.X)
			dy := float64(ev.PagePosition.Y - downPage.Y)
			if math.Hypot(dx, dy) >= float64(mobileOverlayDragSlop) {
				return true
			}
		}
		return false
	}

	avatarTapAllowed := func() bool {
		now := c.nowFn()
		if !lastAvatarTapAt.IsZero() && now.Sub(lastAvatarTapAt) < mobileOverlayTapCooldown {
			return false
		}
		lastAvatarTapAt = now
		return true
	}

	// Free drag-to-move with real-time safe-bounds clamping and restrained edge snap
	// on release (collapsed sprite & quick menu).
	// Android's Gestures reports PanEvent.Translation in window-local coordinates
	// (e.getX() - downX). Reading the current window frame cur on each step gives
	// cur.X + Translation.X = startWinX + (screenX - startScreenX), avoiding
	// feedback oscillation while the WindowManager window moves under the finger.
	onPan := func(ev core.PanEvent) {
		if c.panelOpenSig.GetUntracked() {
			return
		}
		cur := overlayScope.Env().WindowFrame()
		w, h := cur.Width, cur.Height
		if w <= 0 || h <= 0 {
			w, h = c.currentExpectedSizeOnEngine()
		}
		resolveBase := func(startX, startY core.Points) (core.Points, core.Points) {
			if cur.Move {
				return cur.X, cur.Y
			}
			return startX, startY
		}
		switch ev.Phase {
		case core.GestureBegan:
			dragging = true
			dragMoved = false
			dragWidth, dragHeight = w, h
			if cur.Move {
				dragStartX, dragStartY = cur.X, cur.Y
			} else {
				dragStartX, dragStartY = c.fallbackDragOriginOnEngine(w, h)
			}
			if exceedsDragSlop(ev.Translation) {
				dragMoved = true
				c.draggingOnEngine = true
				suppressNextPress = true
				hasPressDown = false
				sw, sh := c.screenBoundsOnEngine()
				bx, by := resolveBase(dragStartX, dragStartY)
				nx := clampMobileOverlayX(bx+ev.Translation.X, dragWidth, sw, mobileOverlayEdgeMargin)
				ny := clampMobileOverlayY(by+ev.Translation.Y, dragHeight, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
				overlayScope.SetWindowFrame(core.WindowFrame{
					X:      nx,
					Y:      ny,
					Move:   true,
					Width:  dragWidth,
					Height: dragHeight,
				})
			}
		case core.GestureChanged:
			if !dragging {
				return
			}
			if !dragMoved {
				if !exceedsDragSlop(ev.Translation) {
					return
				}
				dragMoved = true
				c.draggingOnEngine = true
				suppressNextPress = true
				hasPressDown = false
			}
			sw, sh := c.screenBoundsOnEngine()
			bx, by := resolveBase(dragStartX, dragStartY)
			nx := clampMobileOverlayX(bx+ev.Translation.X, dragWidth, sw, mobileOverlayEdgeMargin)
			ny := clampMobileOverlayY(by+ev.Translation.Y, dragHeight, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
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
			if !dragMoved && exceedsDragSlop(ev.Translation) {
				dragMoved = true
			}
			wasMoved := dragMoved
			dragging = false
			dragMoved = false
			c.draggingOnEngine = false
			if !wasMoved {
				return
			}
			suppressNextPress = true
			suppressPressUntil = c.nowFn().Add(mobileOverlayDragCooldown)
			hasPressDown = false
			sw, sh := c.screenBoundsOnEngine()
			bx, by := resolveBase(dragStartX, dragStartY)
			nx := snapMobileOverlayX(bx+ev.Translation.X, dragWidth, sw, mobileOverlayEdgeMargin)
			ny := clampMobileOverlayY(by+ev.Translation.Y, dragHeight, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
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

	// Free drag-to-move for expanded panel header: real-time clamped to screen safe area,
	// restrained edge snap on release, and persisted to prefs so collapsing/restarting
	// preserves the user's dragged position.
	onPanelHeaderPan := func(ev core.PanEvent) {
		if !c.panelOpenSig.GetUntracked() {
			return
		}
		cur := overlayScope.Env().WindowFrame()
		w, h := cur.Width, cur.Height
		if w <= 0 || h <= 0 {
			pf := c.panelFrameOnEngine()
			w, h = pf.Width, pf.Height
		}
		resolveBase := func(startX, startY core.Points) (core.Points, core.Points) {
			if cur.Move {
				return cur.X, cur.Y
			}
			return startX, startY
		}
		switch ev.Phase {
		case core.GestureBegan:
			panelDragging = true
			panelDragMoved = false
			panelDragW, panelDragH = w, h
			if cur.Move {
				panelDragStartX, panelDragStartY = cur.X, cur.Y
			} else {
				panelDragStartX, panelDragStartY = c.fallbackDragOriginOnEngine(w, h)
			}
			if exceedsDragSlop(ev.Translation) {
				panelDragMoved = true
				c.draggingOnEngine = true
				suppressNextPress = true
				hasPressDown = false
				sw, sh := c.screenBoundsOnEngine()
				bx, by := resolveBase(panelDragStartX, panelDragStartY)
				nx := clampMobileOverlayX(bx+ev.Translation.X, panelDragW, sw, mobileOverlayEdgeMargin)
				ny := clampMobileOverlayY(by+ev.Translation.Y, panelDragH, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
				overlayScope.SetWindowFrame(core.WindowFrame{
					X:      nx,
					Y:      ny,
					Move:   true,
					Width:  panelDragW,
					Height: panelDragH,
				})
			}
		case core.GestureChanged:
			if !panelDragging {
				return
			}
			if !panelDragMoved {
				if !exceedsDragSlop(ev.Translation) {
					return
				}
				panelDragMoved = true
				c.draggingOnEngine = true
				suppressNextPress = true
				hasPressDown = false
			}
			sw, sh := c.screenBoundsOnEngine()
			bx, by := resolveBase(panelDragStartX, panelDragStartY)
			nx := clampMobileOverlayX(bx+ev.Translation.X, panelDragW, sw, mobileOverlayEdgeMargin)
			ny := clampMobileOverlayY(by+ev.Translation.Y, panelDragH, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
			overlayScope.SetWindowFrame(core.WindowFrame{
				X:      nx,
				Y:      ny,
				Move:   true,
				Width:  panelDragW,
				Height: panelDragH,
			})
		case core.GestureEnded, core.GestureCancelled:
			if !panelDragging {
				return
			}
			if !panelDragMoved && exceedsDragSlop(ev.Translation) {
				panelDragMoved = true
			}
			wasMoved := panelDragMoved
			panelDragging = false
			panelDragMoved = false
			c.draggingOnEngine = false
			if !wasMoved {
				return
			}
			suppressNextPress = true
			suppressPressUntil = c.nowFn().Add(mobileOverlayDragCooldown)
			hasPressDown = false
			sw, sh := c.screenBoundsOnEngine()
			bx, by := resolveBase(panelDragStartX, panelDragStartY)
			nx := snapMobileOverlayX(bx+ev.Translation.X, panelDragW, sw, mobileOverlayEdgeMargin)
			ny := clampMobileOverlayY(by+ev.Translation.Y, panelDragH, sh, mobileOverlayTopMargin, mobileOverlayBottomMargin)
			overlayScope.SetWindowFrame(core.WindowFrame{
				X:      nx,
				Y:      ny,
				Move:   true,
				Width:  panelDragW,
				Height: panelDragH,
			})
			c.updatePanelAnchorOnEngine(nx, ny, panelDragW)
			c.recordPositionOnEngine(float32(nx), float32(ny))
		}
	}

	panelStatusText := core.NewMemo(overlayScope, func() string {
		if c.lookBusySig.Get() {
			return "正在看画面…"
		}
		if c.sendingSig.Get() {
			return "正在回应…"
		}
		if strings.TrimSpace(c.panelErrorSig.Get()) != "" {
			return "需要注意"
		}
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		switch {
		case snap.InCall:
			return "通话中"
		case snap.Speaking:
			return "回应中"
		case snap.Recording:
			return "聆听中"
		case snap.Focus:
			return "专注中"
		case snap.Connection == "connecting" || snap.Connection == "reconnecting":
			return "连接中…"
		case c.mutedSig.Get():
			return "已静音"
		default:
			return "在线就绪"
		}
	})

	panelReplyText := core.NewMemo(overlayScope, func() string {
		errMsg := strings.TrimSpace(c.panelErrorSig.Get())
		if c.lookBusySig.Get() {
			if b := strings.TrimSpace(bubbleText.Get()); b != "" && b != errMsg {
				return b
			}
			return "正在查看当前画面…"
		}
		if c.sendingSig.Get() {
			return "正在回应…"
		}
		if b := strings.TrimSpace(bubbleText.Get()); b != "" && b != errMsg {
			return b
		}
		if last := strings.TrimSpace(c.lastReplySig.Get()); last != "" {
			return last
		}
		if c.hub != nil && c.hub.Signal() != nil {
			if sub := strings.TrimSpace(c.hub.Signal().Get().Subtitle); sub != "" {
				return sub
			}
		}
		return "有什么想跟红莉栖说的？直接打字、实时通话或截屏给我看看吧。"
	})

	activeContent := func() petSpriteContent {
		if c.sprites == nil {
			return petSpriteContent{}.normalized()
		}
		return c.sprites.ContentForSkin(c.activeSkinOnEngine())
	}

	spriteCanvasSide := func(boxW, boxH core.Points) core.Points {
		ct := activeContent()
		sw := float64(boxW) / ct.WidthRatio
		sh := float64(boxH) / ct.HeightRatio
		return core.Points(math.Min(sw, sh))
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

	// renderSpriteBox fits the visible character content (manifest.content
	// bounding box) into a boxW x boxH viewport: centered horizontally on
	// content.centerXRatio and bottom-aligned on content.bottomYRatio. The
	// square artwork canvas extends symmetrically outside the viewport only in
	// its transparent margins, so the character itself is never clipped.
	renderSpriteBox := func(boxW, boxH core.Points) core.Node {
		return core.View{
			TestID: "mobile-pet-sprite",
			StyleFunc: func() core.Style {
				return core.Style{
					Position: core.Relative,
					Width:    core.Pt(boxW),
					Height:   core.Pt(boxH),
					Overflow: core.Hidden,
					Transform: core.Transform{
						TranslateY: anim.breathY.Get(),
					},
				}
			},
			Children: []core.Node{
				core.View{
					TestID: "mobile-pet-sprite-canvas",
					StyleFunc: func() core.Style {
						ct := activeContent()
						side := spriteCanvasSide(boxW, boxH)
						left := float64(boxW)/2 - float64(side)*ct.CenterXRatio
						top := float64(boxH) - float64(side)*ct.BottomYRatio
						return core.Style{
							Position: core.Absolute,
							Left:     core.Pt(core.Points(math.Round(left))),
							Top:      core.Pt(core.Points(math.Round(top))),
							Width:    core.Pt(side),
							Height:   core.Pt(side),
						}
					},
					Children: []core.Node{
						core.Show{
							When: func() bool { return !anim.clipActiveSig.Get() },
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
												s := float32(spriteCanvasSide(boxW, boxH))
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
							When: anim.clipActiveSig.Get,
							Then: func(*core.Scope) core.Node {
								return core.Image{
									TestID: "mobile-pet-clip",
									SourceFunc: func() core.ImageSource {
										_ = anim.clipRevSig.Get()
										return anim.clipImage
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
				},
			},
		}
	}

	bubbleNode := core.Show{
		When: func() bool { return bubbleText.Get() != "" && !c.menuOpenSig.Get() },
		Then: func(*core.Scope) core.Node {
			return core.View{
				TestID:      "mobile-pet-bubble",
				OnPressDown: onPressDownGuard,
				OnPress: func(ev core.PressEvent) {
					if consumePressSuppressed(ev) {
						return
					}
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
			TestID:    id,
			Role:      core.RoleButton,
			LabelFunc: labelFn,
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
		When: func() bool { return !c.panelOpenSig.Get() && c.menuOpenSig.Get() },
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
		When: func() bool { return !c.panelOpenSig.Get() && c.styleSig.Get() != mobileOverlayStylePhone },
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
					core.View{
						Style: core.Style{
							Position: core.Absolute,
							Left:     core.Pt((mobileOverlayFramelessW - 106) / 2),
							Top:      core.Pt(mobileOverlayFramelessH - 4 - 26 - 2 - 130),
							Width:    core.Pt(106),
							Height:   core.Pt(130),
						},
						Children: []core.Node{renderSpriteBox(106, 130)},
					},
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
								TestID:      "mobile-pet-look-btn",
								Role:        core.RoleButton,
								OnPressDown: onPressDownGuard,
								OnPress: func(ev core.PressEvent) {
									if consumePressSuppressed(ev) {
										return
									}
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
								TestID:      "mobile-pet-open-chat",
								Role:        core.RoleButton,
								OnPressDown: onPressDownGuard,
								OnPress: func(ev core.PressEvent) {
									if consumePressSuppressed(ev) {
										return
									}
									c.openPanelOnEngine()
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
								TestID:      "mobile-pet-menu-btn",
								Role:        core.RoleButton,
								OnPressDown: onPressDownGuard,
								OnPress: func(ev core.PressEvent) {
									if consumePressSuppressed(ev) {
										return
									}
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
		When: func() bool { return !c.panelOpenSig.Get() && c.styleSig.Get() == mobileOverlayStylePhone },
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
							core.View{
								Style: core.Style{
									Position: core.Absolute,
									Left:     core.Pt(2),
									Bottom:   core.Pt(4),
									Width:    core.Pt(scrW - 4),
									Height:   core.Pt(scrH - 32),
								},
								Children: []core.Node{renderSpriteBox(scrW-4, scrH-32)},
							},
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

	panelActionBtn := func(id string, labelFn func() string, accent, busyFn func() bool, danger bool, onPress func()) core.Node {
		return core.View{
			TestID:    id,
			Role:      core.RoleButton,
			LabelFunc: labelFn,
			Busy:      busyFn,
			OnPress: func(core.PressEvent) {
				onPress()
			},
			StyleFunc: func() core.Style {
				bg := core.RGBA(0x211B2D, 0.94)
				border := core.RGBA(0xFFD700, 0.30)
				if danger {
					bg = core.RGBA(0x3A1622, 0.94)
					border = core.RGBA(0xFF7B89, 0.50)
				} else if busyFn != nil && busyFn() {
					bg = core.RGBA(0x03D5B7, 0.22)
					border = core.RGBA(0x03D5B7, 0.65)
				} else if accent != nil && accent() {
					bg = core.RGBA(0xFFD700, 0.16)
					border = core.RGBA(0xFFD700, 0.58)
				}
				return core.Style{
					FlexGrow:       1,
					FlexShrink:     core.Shrink(1),
					MinWidth:       core.Pt(0),
					Height:         core.Pt(30),
					Padding:        core.Symmetric(0, 6),
					CornerRadius:   9,
					Background:     bg,
					BorderWidth:    1,
					BorderColor:    border,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
				}
			},
			Children: []core.Node{
				core.Text{
					ContentFunc: labelFn,
					MaxLines:    1,
					StyleFunc: func() core.Style {
						col := core.RGB(0xF6F0E2)
						if danger {
							col = core.RGB(0xFF8C98)
						} else if busyFn != nil && busyFn() {
							col = core.RGB(0x03D5B7)
						} else if accent != nil && accent() {
							col = core.RGB(0xFFD700)
						}
						return core.Style{
							Color:        col,
							FontSize:     10.5,
							FontWeight:   core.FontWeightMedium,
							TextAlign:    core.TextAlignCenter,
							TextOverflow: core.EllipsizeTail,
						}
					},
				},
			},
		}
	}

	panelUtilChip := func(id string, labelFn func() string, danger bool, onPress func()) core.Node {
		textColor := core.RGBA(0xE8E0CF, 0.90)
		borderColor := core.RGBA(0xFFD700, 0.22)
		if danger {
			textColor = core.RGB(0xFF7B89)
			borderColor = core.RGBA(0xFF7B89, 0.36)
		}
		return core.View{
			TestID:    id,
			Role:      core.RoleButton,
			LabelFunc: labelFn,
			OnPress: func(core.PressEvent) {
				onPress()
			},
			Style: core.Style{
				FlexGrow:       1,
				FlexShrink:     core.Shrink(1),
				MinWidth:       core.Pt(0),
				Height:         core.Pt(24),
				Padding:        core.Symmetric(0, 4),
				CornerRadius:   7,
				Background:     core.RGBA(0x1B1626, 0.92),
				BorderWidth:    1,
				BorderColor:    borderColor,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
			},
			Children: []core.Node{
				core.Text{
					ContentFunc: labelFn,
					MaxLines:    1,
					Style: core.Style{
						Color:        textColor,
						FontSize:     9.5,
						TextAlign:    core.TextAlignCenter,
						TextOverflow: core.EllipsizeTail,
					},
				},
			},
		}
	}

	panelNode := core.Show{
		When: c.panelOpenSig.Get,
		Then: func(panelScope *core.Scope) core.Node {
			composing := core.NewSignal(panelScope, false)
			pendingSubmit := core.NewSignal(panelScope, false)
			inputRef := &core.Ref{}

			triggerSubmit := func() {
				if composing.GetUntracked() {
					pendingSubmit.Set(true)
					return
				}
				c.submitPanelTextOnEngine(c.draftSig.GetUntracked())
			}

			return core.View{
				TestID: "mobile-pet-panel",
				Style: core.Style{
					Position:     core.Relative,
					Width:        core.Pct(100),
					Height:       core.Pct(100),
					Direction:    core.Column,
					Gap:          7,
					Padding:      core.All(8),
					Background:   core.RGBA(0x110E18, 0.97),
					BorderWidth:  1,
					BorderColor:  core.RGBA(0xFFD700, 0.58),
					CornerRadius: 16,
					Overflow:     core.Hidden,
				},
				Children: []core.Node{
					// Header: subtle drag handle bar + mini animated sprite + title/status + collapse button.
					core.View{
						TestID:        "mobile-pet-panel-header",
						OnPan:         onPanelHeaderPan,
						PanActivation: panActivation,
						Style: core.Style{
							Width:      core.Pct(100),
							Direction:  core.Column,
							AlignItems: core.AlignCenter,
							Gap:        4,
							Padding:    core.Edges{Bottom: 4},
						},
						Children: []core.Node{
							core.View{
								TestID: "mobile-pet-panel-drag-bar",
								Style: core.Style{
									Width:         core.Pt(28),
									Height:        core.Pt(3),
									CornerRadius:  1.5,
									Background:    core.RGBA(0xFFD700, 0.34),
									PointerEvents: core.PointerEventsNone,
								},
							},
							core.View{
								Style: core.Style{
									Width:          core.Pct(100),
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifySpaceBetween,
									Gap:            6,
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											FlexGrow:   1,
											FlexShrink: core.Shrink(1),
											MinWidth:   core.Pt(0),
											Direction:  core.Row,
											AlignItems: core.AlignCenter,
											Gap:        6,
										},
										Children: []core.Node{
											core.View{
												TestID:      "mobile-pet-panel-avatar",
												OnPressDown: onPressDownGuard,
												OnPress: func(ev core.PressEvent) {
													if consumePressSuppressed(ev) {
														return
													}
													if !avatarTapAllowed() {
														return
													}
													c.triggerTapReactionOnEngine()
												},
												Style: core.Style{
													Width:          core.Pt(34),
													Height:         core.Pt(34),
													FlexShrink:     core.Shrink(0),
													CornerRadius:   17,
													Background:     core.RGBA(0x1E182B, 0.95),
													BorderWidth:    1,
													BorderColor:    core.RGBA(0xFFD700, 0.45),
													Overflow:       core.Hidden,
													AlignItems:     core.AlignCenter,
													JustifyContent: core.JustifyCenter,
												},
												Children: []core.Node{
													renderSpriteBox(32, 32),
												},
											},
											core.View{
												Style: core.Style{
													FlexGrow:   1,
													FlexShrink: core.Shrink(1),
													MinWidth:   core.Pt(0),
													Direction:  core.Column,
													Gap:        2,
												},
												Children: []core.Node{
													core.Text{
														Content:  "牧濑红莉栖",
														MaxLines: 1,
														Style: core.Style{
															Color:        core.RGB(0xF6F0E2),
															FontSize:     11.5,
															FontWeight:   core.FontWeightSemibold,
															TextOverflow: core.EllipsizeTail,
														},
													},
													core.View{
														Style: core.Style{
															Direction:  core.Row,
															AlignItems: core.AlignCenter,
															Gap:        4,
														},
														Children: []core.Node{
															core.View{
																StyleFunc: func() core.Style {
																	dot := core.RGB(0xFFD700)
																	if strings.TrimSpace(c.panelErrorSig.Get()) != "" {
																		dot = core.RGB(0xFF7B89)
																	} else if c.lookBusySig.Get() || c.sendingSig.Get() {
																		dot = core.RGB(0x03D5B7)
																	} else if c.mutedSig.Get() {
																		dot = core.RGBA(0xA09AA8, 0.7)
																	} else if c.hub != nil && c.hub.Signal() != nil {
																		snap := c.hub.Signal().Get()
																		if snap.Speaking || snap.InCall || snap.Recording {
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
																TestID:      "mobile-pet-panel-status",
																ContentFunc: panelStatusText.Get,
																MaxLines:    1,
																Style: core.Style{
																	Color:        core.RGBA(0xD5CCB8, 0.88),
																	FontSize:     9.5,
																	TextOverflow: core.EllipsizeTail,
																},
															},
														},
													},
												},
											},
										},
									},
									core.View{
										TestID:      "mobile-pet-panel-collapse",
										Role:        core.RoleButton,
										Label:       "收起",
										OnPressDown: onPressDownGuard,
										OnPress: func(ev core.PressEvent) {
											if consumePressSuppressed(ev) {
												return
											}
											c.closePanelOnEngine()
										},
										Style: core.Style{
											FlexShrink:     core.Shrink(0),
											Height:         core.Pt(26),
											Padding:        core.Symmetric(0, 9),
											CornerRadius:   13,
											Background:     core.RGBA(0xFFD700, 0.14),
											BorderWidth:    1,
											BorderColor:    core.RGBA(0xFFD700, 0.45),
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
										},
										Children: []core.Node{
											core.Text{
												Content: "收起",
												Style: core.Style{
													Color:      core.RGB(0xFFD700),
													FontSize:   10,
													FontWeight: core.FontWeightMedium,
												},
											},
										},
									},
								},
							},
						},
					},

					// Conversation & status area (scrollable so long replies never clip controls).
					core.Scroll{
						TestID:        "mobile-pet-panel-messages",
						HideIndicator: true,
						Style: core.Style{
							FlexGrow:     1,
							FlexShrink:   core.Shrink(1),
							MinHeight:    core.Pt(70),
							Width:        core.Pct(100),
							Padding:      core.All(7),
							Gap:          6,
							Background:   core.RGBA(0x181324, 0.90),
							BorderWidth:  1,
							BorderColor:  core.RGBA(0xFFD700, 0.22),
							CornerRadius: 11,
						},
						Children: []core.Node{
							core.Show{
								When: func() bool { return strings.TrimSpace(c.lastUserTextSig.Get()) != "" },
								Then: func(*core.Scope) core.Node {
									return core.View{
										TestID: "mobile-pet-panel-last-user",
										Style: core.Style{
											Width:        core.Pct(100),
											Padding:      core.Symmetric(4, 7),
											CornerRadius: 8,
											Background:   core.RGBA(0xFFD700, 0.12),
											BorderWidth:  1,
											BorderColor:  core.RGBA(0xFFD700, 0.26),
										},
										Children: []core.Node{
											core.Text{
												ContentFunc: func() string {
													return "你：" + strings.TrimSpace(c.lastUserTextSig.Get())
												},
												MaxLines: 2,
												Style: core.Style{
													Color:        core.RGB(0xF5E7B8),
													FontSize:     10,
													LineHeight:   14,
													TextOverflow: core.EllipsizeTail,
												},
											},
										},
									}
								},
							},
							core.Show{
								When: func() bool { return strings.TrimSpace(c.panelErrorSig.Get()) != "" },
								Then: func(*core.Scope) core.Node {
									return core.View{
										TestID: "mobile-pet-panel-error",
										Style: core.Style{
											Width:        core.Pct(100),
											Padding:      core.Symmetric(5, 7),
											CornerRadius: 8,
											Background:   core.RGBA(0x4A1624, 0.92),
											BorderWidth:  1,
											BorderColor:  core.RGBA(0xFF7B89, 0.60),
										},
										Children: []core.Node{
											core.Text{
												ContentFunc: c.panelErrorSig.Get,
												MaxLines:    3,
												Style: core.Style{
													Color:        core.RGB(0xFFB3BC),
													FontSize:     10,
													LineHeight:   14,
													TextOverflow: core.EllipsizeTail,
												},
											},
										},
									}
								},
							},
							core.View{
								TestID: "mobile-pet-panel-reply",
								Style: core.Style{
									Width:        core.Pct(100),
									Padding:      core.Symmetric(5, 7),
									CornerRadius: 8,
									Background:   core.RGBA(0x211A30, 0.88),
									BorderWidth:  1,
									BorderColor:  core.RGBA(0xFFD700, 0.20),
								},
								Children: []core.Node{
									core.Text{
										TestID:      "mobile-pet-panel-reply-text",
										ContentFunc: panelReplyText.Get,
										MaxLines:    6,
										Style: core.Style{
											Color:        core.RGB(0xF6F0E2),
											FontSize:     10.5,
											LineHeight:   15,
											TextOverflow: core.EllipsizeTail,
										},
									},
								},
							},
						},
					},

					// Input row: native core.Input (IME-safe) + Send button.
					core.View{
						TestID: "mobile-pet-panel-input-row",
						Style: core.Style{
							Width:        core.Pct(100),
							Height:       core.Pt(36),
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Gap:          5,
							Padding:      core.Symmetric(3, 5),
							Background:   core.RGBA(0x1B1628, 0.96),
							BorderWidth:  1,
							BorderColor:  core.RGBA(0xFFD700, 0.50),
							CornerRadius: 11,
						},
						Children: []core.Node{
							core.Input{
								TestID:         "mobile-pet-panel-input",
								Ref:            inputRef,
								Value:          c.draftSig.Get,
								Placeholder:    "跟红莉栖说一句…",
								AutoFocus:      true,
								SubmitBehavior: core.SubmitBehaviorSubmit,
								ReturnKeyType:  core.ReturnKeySend,
								OnChange: func(v string) {
									c.draftSig.Set(v)
									if c.panelErrorSig.GetUntracked() != "" {
										c.panelErrorSig.Set("")
									}
								},
								OnCompositionChange: func(ev core.Composition) {
									composing.Set(ev.Composing)
									if !ev.Composing && pendingSubmit.GetUntracked() {
										pendingSubmit.Set(false)
										c.submitPanelTextOnEngine(c.draftSig.GetUntracked())
									}
								},
								OnSubmit: func(string) {
									triggerSubmit()
								},
								Style: core.Style{
									FlexGrow:         1,
									FlexShrink:       core.Shrink(1),
									MinWidth:         core.Pt(0),
									Height:           core.Pt(28),
									Color:            core.RGB(0xF6F0E2),
									PlaceholderColor: core.RGBA(0xB8AE9E, 0.72),
									FontSize:         11.5,
									Padding:          core.Symmetric(0, 4),
								},
							},
							core.View{
								TestID: "mobile-pet-panel-send",
								Role:   core.RoleButton,
								Label:  "发送",
								OnPress: func(core.PressEvent) {
									triggerSubmit()
								},
								StyleFunc: func() core.Style {
									hasText := strings.TrimSpace(c.draftSig.Get()) != ""
									bg := core.RGBA(0xFFD700, 0.14)
									border := core.RGBA(0xFFD700, 0.36)
									if hasText {
										bg = core.RGB(0xFFD700)
										border = core.RGB(0xFFD700)
									}
									return core.Style{
										Width:          core.Pt(42),
										Height:         core.Pt(28),
										FlexShrink:     core.Shrink(0),
										CornerRadius:   8,
										Background:     bg,
										BorderWidth:    1,
										BorderColor:    border,
										AlignItems:     core.AlignCenter,
										JustifyContent: core.JustifyCenter,
									}
								},
								Children: []core.Node{
									core.Text{
										Content: "发送",
										StyleFunc: func() core.Style {
											col := core.RGBA(0xFFD700, 0.75)
											if strings.TrimSpace(c.draftSig.Get()) != "" {
												col = core.RGB(0x14111B)
											}
											return core.Style{
												Color:      col,
												FontSize:   10.5,
												FontWeight: core.FontWeightSemibold,
											}
										},
									},
								},
							},
						},
					},

					// Primary actions: 实时通话 + 截屏说话
					core.View{
						Style: core.Style{
							Width:     core.Pct(100),
							Direction: core.Row,
							Gap:       6,
						},
						Children: []core.Node{
							panelActionBtn(
								"mobile-pet-panel-realtime",
								func() string { return "实时通话" },
								func() bool { return true },
								nil,
								false,
								func() { c.startRealtimeFromOverlayOnEngine() },
							),
							panelActionBtn(
								"mobile-pet-panel-look",
								func() string {
									if c.lookBusySig.Get() {
										return "正在看画面…"
									}
									return "截屏说话"
								},
								func() bool { return true },
								c.lookBusySig.Get,
								false,
								func() { c.triggerLookOnceOnEngine() },
							),
						},
					},

					// Conditional stop-projection button when L1 short session is active.
					core.Show{
						When: c.projectionActiveSig.Get,
						Then: func(*core.Scope) core.Node {
							return core.View{
								Style: core.Style{
									Width:     core.Pct(100),
									Direction: core.Row,
								},
								Children: []core.Node{
									panelActionBtn(
										"mobile-pet-panel-stop-proj",
										func() string { return "结束投屏" },
										nil,
										nil,
										true,
										func() { c.triggerStopProjectionOnEngine() },
									),
								},
							}
						},
					},

					// Secondary routes: 权限与功能 + 打开主界面
					core.View{
						Style: core.Style{
							Width:     core.Pct(100),
							Direction: core.Row,
							Gap:       6,
						},
						Children: []core.Node{
							panelActionBtn(
								"mobile-pet-panel-permissions",
								func() string { return "权限与功能" },
								nil,
								nil,
								false,
								func() { c.openMainRouteOnEngine("/permissions") },
							),
							panelActionBtn(
								"mobile-pet-panel-main-chat",
								func() string { return "打开主界面" },
								nil,
								nil,
								false,
								func() { c.openMainChatOnEngine() },
							),
						},
					},

					// Utility bar: 静音 / 样式 / 穿透 / 关闭
					core.View{
						Style: core.Style{
							Width:     core.Pct(100),
							Direction: core.Row,
							Gap:       4,
						},
						Children: []core.Node{
							panelUtilChip("mobile-pet-panel-mute", func() string {
								if c.mutedSig.Get() {
									return "开冒泡"
								}
								return "静音"
							}, false, func() {
								c.SetMutedOnEngine(!c.mutedSig.GetUntracked())
							}),
							panelUtilChip("mobile-pet-panel-style", func() string {
								if c.styleSig.Get() == mobileOverlayStylePhone {
									return "无框"
								}
								return "红框"
							}, false, func() {
								next := mobileOverlayStylePhone
								if c.styleSig.GetUntracked() == mobileOverlayStylePhone {
									next = mobileOverlayStyleFrameless
								}
								c.SetStyleOnEngine(next)
							}),
							panelUtilChip("mobile-pet-panel-passive", func() string {
								return "穿透"
							}, false, func() {
								c.SetPassiveOnEngine(true)
							}),
							panelUtilChip("mobile-pet-panel-hide", func() string {
								return "关闭"
							}, true, func() {
								c.closeOverlayOnEngine(true, true)
								if c.onCapsChanged != nil {
									c.onCapsChanged()
								}
							}),
						},
					},
				},
			}
		},
	}

	return core.View{
		TestID:        "mobile-pet-overlay-root",
		OnPan:         onPan,
		PanActivation: panActivation,
		OnPressDown:   onPressDownGuard,
		OnPress: func(ev core.PressEvent) {
			if consumePressSuppressed(ev) {
				return
			}
			if !avatarTapAllowed() {
				return
			}
			if c.panelOpenSig.GetUntracked() {
				return
			}
			if c.menuOpenSig.GetUntracked() {
				c.toggleMenuOnEngine()
				return
			}
			if ev.Clicks >= 2 {
				c.openMainChatOnEngine()
				return
			}
			c.openPanelOnEngine()
		},
		OnLongPress: func(ev core.PressEvent) {
			if consumePressSuppressed(ev) {
				return
			}
			if c.panelOpenSig.GetUntracked() {
				return
			}
			c.toggleMenuOnEngine()
		},
		OnContextMenu: func(core.ContextMenuEvent) {
			if isDragActiveOrSuppressed() {
				return
			}
			if c.panelOpenSig.GetUntracked() {
				return
			}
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
			panelNode,
		},
	}
}
