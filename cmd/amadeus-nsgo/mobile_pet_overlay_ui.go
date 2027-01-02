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

	epoch := c.epoch
	overlayScope.Effect(func() { c.reportWindow(epoch, overlayScope.Env()) })
	type layoutState struct {
		display core.DisplayInfo
		ime     core.Points
		stops   bool
	}
	core.Watch(overlayScope, func() layoutState {
		env := overlayScope.Env()
		return layoutState{env.Display(), env.KeyboardHeight(), c.recording() || c.projectionActiveSig.Get()}
	}, func(_ layoutState) {
		if epoch == c.epoch && c.win != nil {
			if c.draggingOnEngine && c.cancelGesture != nil {
				c.cancelGesture()
			}
			c.restoreLayout()
		}
	})

	back := func() bool {
		if epoch != c.epoch {
			return false
		}
		if c.panelOpenSig.GetUntracked() {
			if overlayScope.Env().KeyboardHeight() > 0 {
				overlayScope.DismissKeyboard()
				if c.input != nil {
					c.input.Blur()
				}
				return true
			}
			c.closePanelOnEngine()
			return true
		}
		if c.menuOpenSig.GetUntracked() {
			c.toggleMenuOnEngine()
			return true
		}
		return false
	}
	overlayScope.OnBackPressWith(back, core.BackOptions{Takes: func() bool { return c.panelOpenSig.Get() || c.menuOpenSig.Get() }})
	overlayScope.OnKey("Escape", func() { back() })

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
		phaseStep:      0.095,
		breathAmp:      1.1,
		focusBreathAmp: 0.6,
		blinkJitterMs:  3200,
		nowFn:          c.nowFn,
		dragging:       func() bool { return c.draggingOnEngine },
	})

	// Only reportWindow publishes visibility. The requested Visible bit alone
	// can already be true before the platform commits content.
	overlayScope.Effect(func() {
		if epoch == c.epoch && c.win != nil && !c.win.Closed() {
			anim.setVisible(c.win.Visible() && overlayScope.Env().Lifecycle() != core.LifecycleBackground)
		}
	})

	// ~15fps animation loop: clip frames + breathing + blinking + bubble expiry + fallback lip-sync.
	var hadActiveReminder bool
	var hadActiveSubtitle bool

	var animStop func() bool
	var scheduleTick func()
	scheduleTick = func() {
		if epoch != c.epoch || overlayScope.Disposed() {
			return
		}
		overlayScope.Run(func() {
			animStop = overlayScope.AfterFunc(mobileOverlayAnimTick, func() {
				if epoch != c.epoch || overlayScope.Disposed() {
					return
				}
				now := anim.step()

				if until := c.bubbleExpireSig.GetUntracked(); !until.IsZero() && !now.Before(until) {
					c.localBubbleSig.Set("")
					c.localBubbleForcedSig.Set(false)
					c.localEmotionSig.Set("")
					c.bubbleExpireSig.Set(time.Time{})
				}
				if c.dragReceiptExpireSig != nil {
					if until := c.dragReceiptExpireSig.GetUntracked(); !until.IsZero() && !now.Before(until) {
						c.setDragReceiptOnEngine(petDragReceipt{}, 0)
					}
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
		if epoch == c.epoch {
			c.draggingOnEngine = false
			c.cancelGesture = nil
			c.setDragReceiptOnEngine(petDragReceipt{}, 0)
		}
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
		if localEmo := strings.TrimSpace(c.localEmotionSig.Get()); localEmo != "" && !snap.Speaking && !snap.InCall && !snap.Recording {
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
		return anim.staticFrame(skin, expr, lvl)
	}, nil)

	bubbleText := core.NewMemo(overlayScope, func() string {
		_ = bubbleTickSig.Get()
		now := c.nowFn()
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		if !c.mutedSig.Get() && strings.TrimSpace(snap.ReminderText) != "" && now.Sub(snap.ReminderAt) < 12*time.Second {
			return "⏰ " + strings.TrimSpace(snap.ReminderText)
		}
		local := strings.TrimSpace(c.localBubbleSig.Get())
		localForced := c.localBubbleForcedSig.Get()
		localAt := c.localBubbleAt.Get()
		if until := c.bubbleExpireSig.Get(); !until.IsZero() && !now.Before(until) {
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

	// Android locks the pointer and reports cumulative raw-screen displacement.
	// Keep the original frame even if a late position report arrives mid-pan.
	var origin core.WindowFrame
	var pending, dragging, consumed, cancelled bool
	var owner string
	var firstID int
	var downAt core.Point
	var tracking bool
	var lastAvatarTapAt, avatarDownAt time.Time
	var avatarGesture string
	avatarZone := func(ev core.PressEvent) string {
		if ev.Keyboard || ev.Position.Y < 132*0.34 {
			return petGesturePet
		}
		return petGesturePoke
	}
	var dragReceipt dragReceiptTracker
	var wasDocked bool
	panActivation := core.PanActivation{ActiveOffsetX: mobileOverlayDragSlop, ActiveOffsetY: mobileOverlayDragSlop}
	startFrame := func() core.WindowFrame {
		f := overlayScope.Env().WindowFrame()
		if !f.Move || f.Width <= 0 || f.Height <= 0 {
			f = c.requestedFrame(c.area(), overlayScope.Env().KeyboardHeight())
		}
		return f
	}
	cancel := func() {
		if epoch != c.epoch {
			return
		}
		wasDragging := dragging
		pending, dragging, consumed, cancelled = false, false, true, true
		c.draggingOnEngine = false
		if c.liftedSig != nil {
			c.liftedSig.Set(false)
		}
		if c.dragDeltaXSig != nil {
			c.dragDeltaXSig.Set(0)
		}
		c.resetTapBurstOnEngine()
		if wasDragging {
			c.dockPeekSig.Set(wasDocked)
			if msg, rollback, hasRollback := dragReceipt.Cancel(); msg != "" {
				if hasRollback {
					overlayScope.SetWindowFrame(rollback)
				}
				c.setDragReceiptOnEngine(petDragReceipt{
					Text:     msg,
					Corner:   dragReceipt.Corner(),
					ShowIcon: false,
					Active:   true,
				}, dragReceiptEndDuration)
			}
		}
	}
	c.cancelGesture = cancel
	core.Watch(overlayScope, overlayScope.Env().Lifecycle, func(state core.Lifecycle) {
		if state != core.LifecycleActive && (pending || dragging || tracking) {
			cancel()
		}
	})
	if c.hub != nil && c.hub.Signal() != nil {
		inCall := c.hub.Snapshot().InCall
		core.Watch(overlayScope, func() bool { return c.hub.Signal().Get().InCall }, func(now bool) {
			if now && !inCall {
				cancel()
			}
			inCall = now
		})
	}
	// Observe without claiming the responder. Native selection and scrolling
	// remain with their controls. Only OnPan uses raw-screen displacement.
	touch := func(ev core.TouchEvent) {
		if epoch != c.epoch {
			return
		}
		if ev.Phase == core.TouchCancel || len(ev.Touches) != 1 {
			cancel()
			return
		}
		finger := ev.Touches[0]
		if ev.Phase == core.TouchStart {
			if dragging {
				cancel()
			}
			firstID, downAt, tracking = finger.ID, finger.PagePosition, true
			owner, pending, dragging, consumed, cancelled = "", false, false, false, false
			c.draggingOnEngine = false
			// A delivered TouchStart proves this event passed the native fence.
			if row := c.trace.current(epoch); row != nil {
				row.permits++
				row.down = max(row.down, row.permits)
				row.event = max(row.event, row.permits)
			}
			return
		}
		if !tracking || finger.ID != firstID {
			cancel()
			return
		}
		if ev.Phase == core.TouchEnd {
			tracking = false
			if consumed && owner != "phone" && owner != "header" {
				pending = false
			}
		}
		if math.Hypot(float64(finger.PagePosition.X-downAt.X), float64(finger.PagePosition.Y-downAt.Y)) >= float64(mobileOverlayDragSlop) {
			consumed = true
			c.resetTapBurstOnEngine()
		}
	}
	pressDown := func(target string) func(core.PressEvent) {
		return func(core.PressEvent) {
			if epoch != c.epoch || cancelled || c.passiveSig.GetUntracked() || (c.win != nil && !c.IsVisible()) {
				return
			}
			if pending || consumed {
				cancel()
				return
			}
			owner, pending, dragging, consumed = target, true, false, false
			origin = startFrame()
			c.draggingOnEngine = false
			if row := c.trace.current(epoch); row != nil {
				row.dispatch++
			}
		}
	}
	suppressed := func(ev core.PressEvent, target string) bool {
		if epoch != c.epoch || c.passiveSig.GetUntracked() {
			return true
		}
		if ev.Keyboard {
			return false
		}
		if cancelled || consumed || !pending || owner != target {
			return true
		}
		pending, consumed = false, true
		return false
	}
	press := func(target string, action func()) func(core.PressEvent) {
		return func(ev core.PressEvent) {
			if !suppressed(ev, target) {
				action()
			}
		}
	}
	onPan := func(ev core.PanEvent) {
		if epoch != c.epoch || c.passiveSig.GetUntracked() || cancelled {
			return
		}
		target := "phone"
		if c.panelOpenSig.GetUntracked() {
			target = "header"
		}
		if ev.Phase == core.GestureBegan && !pending && c.win == nil && !tracking {
			// Preview surfaces can dispatch a pan directly, without press events.
			origin, owner, pending, dragging = startFrame(), target, true, false
		}
		if !pending || owner != target {
			return
		}
		if ev.Phase == core.GestureCancelled {
			cancel()
			return
		}
		end := ev.Phase == core.GestureEnded
		// Android filters at the raw-screen source. Direct test/preview
		// surfaces can deliver a pan candidate before activation.
		if !dragging && math.Hypot(float64(ev.Translation.X), float64(ev.Translation.Y)) < float64(mobileOverlayDragSlop) {
			if end {
				pending = false
			}
			return
		}
		wasDragging := dragging
		dragging, consumed, c.draggingOnEngine = true, true, true
		c.resetTapBurstOnEngine()
		// A5-4b 拖动红手机时进入「拎起」视觉态，并退出贴边探头；
		// HANDOFF R05：越过拖动阈值只发一次「移动中」，移动采样绝不刷回执；
		// 112pt 窄窗空间有限，只留反侧窗角文字，避让落点。
		if !wasDragging {
			wasDocked = c.dockPeekSig.GetUntracked()
			if c.win != nil && !overlayScope.Env().CanPlaceWindows() {
				cancel()
				c.setDragReceiptOnEngine(petDragReceipt{Text: dragReceiptFixed, Active: true, Corner: oppositeCornerForPointer(downAt.X, downAt.Y, origin.Width, origin.Height)}, dragReceiptEndDuration)
				return
			}
			boxW, boxH := mobileOverlayPhoneW, mobileOverlayPhoneH
			if target == "header" {
				boxW, boxH = mobileOverlayPanelW, mobileOverlayPanelH
			}
			if msg, changed := dragReceipt.Begin(true, origin, downAt.X, downAt.Y, boxW, boxH, tracking, ev.Translation.X, ev.Translation.Y); changed {
				c.setDragReceiptOnEngine(petDragReceipt{
					Text:     msg,
					Corner:   dragReceipt.Corner(),
					ShowIcon: dragReceiptShowIconForWidth(boxW, !c.dragMoveIcon.Empty()),
					Active:   true,
				}, 0)
			}
		} else {
			dragReceipt.UpdateSample(ev.Translation.X, ev.Translation.Y)
		}
		if target == "phone" {
			if !wasDragging {
				c.undockPeekOnEngine()
				if c.liftedSig != nil {
					c.liftedSig.Set(true)
				}
				if !c.mutedSig.GetUntracked() && (c.hub == nil || !c.hub.Snapshot().IsBusyForProactive()) {
					line := pickPetLiftQuote(c.lastLiftQuote, nil)
					c.lastLiftQuote = line
					if line != "" {
						c.showLocalBubbleOnEngine(line, "surprised", 2500*time.Millisecond, false)
					}
				}
			}
			if c.dragDeltaXSig != nil {
				c.dragDeltaXSig.Set(ev.Translation.X)
			}
		}
		f := origin
		f.X += ev.Translation.X
		f.Y += ev.Translation.Y
		a := c.area()
		ime := overlayScope.Env().KeyboardHeight()
		if c.panelOpenSig.GetUntracked() {
			a.height -= ime
		}
		f = a.place(f, end)
		overlayScope.SetWindowFrame(f)
		if !end {
			return
		}
		pending, dragging, c.draggingOnEngine = false, false, false
		if c.liftedSig != nil {
			c.liftedSig.Set(false)
		}
		if c.dragDeltaXSig != nil {
			c.dragDeltaXSig.Set(0)
		}
		if msg, changed := dragReceipt.Commit(); changed {
			if origin.X == f.X && origin.Y == f.Y {
				msg = dragReceiptFixed
			}
			c.setDragReceiptOnEngine(petDragReceipt{
				Text:     msg,
				Corner:   dragReceipt.Corner(),
				ShowIcon: false,
				Active:   true,
			}, dragReceiptEndDuration)
		}
		if c.panelOpenSig.GetUntracked() {
			if ime > 0 {
				return
			}
			c.updatePanelAnchorOnEngine(f.X, f.Y, f.Width)
		} else {
			// 松手贴靠左/右安全边缘时进入半身探头视觉态；拖离边缘则自动恢复。
			dock := edgeDockState(f.X, f.Width, a.left, a.width, mobileOverlayEdgeMargin, true)
			if c.dockSideSig != nil {
				c.dockSideSig.Set(dock.Side)
			}
			if c.dockPeekSig != nil {
				c.dockPeekSig.Set(dock.Peeking)
			}
		}
		c.recordPositionOnEngine(float32(f.X), float32(f.Y))
	}

	avatarTapAllowed := func() bool {
		now := c.nowFn()
		if !lastAvatarTapAt.IsZero() && !now.Before(lastAvatarTapAt) && now.Sub(lastAvatarTapAt) < mobileOverlayTapCooldown {
			return false
		}
		lastAvatarTapAt = now
		return true
	}

	panelStatusText := core.NewMemo(overlayScope, func() string {
		if c.recording() {
			if c.projectionActiveSig.Get() {
				return "正在录音和投屏"
			}
			return "正在录音"
		}
		if c.projectionActiveSig.Get() {
			return "正在投屏"
		}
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
		case snap.CompanionStep != "":
			return snap.CompanionStep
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
				tf := core.Transform{
					TranslateY: anim.breathY.Get(),
				}
				var opacity core.Opacity
				if c.liftedSig != nil && c.liftedSig.Get() && !overlayScope.Env().ReduceMotion() && !anim.reduced {
					dx := core.Points(0)
					if c.dragDeltaXSig != nil {
						dx = c.dragDeltaXSig.Get()
					}
					tilt := dragTilt(dragTiltState{
						Dragging: true,
						DeltaX:   dx,
						Phase:    anim.dragPhase.Get(),
					})
					tf.Rotate = tilt.RotateDeg
					tf.TranslateY += tilt.OffsetY
				} else if c.dockPeekSig != nil && c.dockPeekSig.Get() && !c.panelOpenSig.Get() {
					side := edgeDockNone
					if c.dockSideSig != nil {
						side = c.dockSideSig.Get()
					}
					if side == edgeDockLeft {
						tf.TranslateX = -core.Points(float32(boxW) * edgeDockPeekRatio)
						opacity = core.Alpha(edgeDockPeekOpacity)
					} else if side == edgeDockRight {
						tf.TranslateX = core.Points(float32(boxW) * edgeDockPeekRatio)
						opacity = core.Alpha(edgeDockPeekOpacity)
					}
				}
				return core.Style{
					Position:  core.Relative,
					Width:     core.Pt(boxW),
					Height:    core.Pt(boxH),
					Overflow:  core.Hidden,
					Opacity:   opacity,
					Transform: tf,
				}
			},
			Children: []core.Node{
				core.View{
					TestID: "mobile-pet-sprite-canvas",
					StyleFunc: func() core.Style {
						ct := activeContent()
						side := spriteCanvasSide(boxW, boxH)
						anim.pixels = float64(side) * float64(overlayScope.Env().PixelRatio())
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
				TestID: "mobile-pet-bubble",
				Style: core.Style{PointerEvents: core.PointerEventsNone,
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
			TestID:      id,
			Role:        core.RoleButton,
			LabelFunc:   labelFn,
			OnPressDown: pressDown(id),
			OnPress:     press(id, onPress),
			Style: core.Style{
				Width:          core.Pct(100),
				MinHeight:      core.Pt(48),
				JustifyContent: core.JustifyCenter,
				Padding:        core.Symmetric(4, 8),
				CornerRadius:   8,
				Background:     core.RGBA(0x211B2D, 0.92),
				BorderWidth:    1,
				BorderColor:    core.RGBA(0xFFD700, 0.25),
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
			return core.Scroll{
				TestID: "mobile-pet-menu",
				Style: core.Style{
					Position:       core.Absolute,
					Top:            core.Pt(4),
					Left:           core.Pt(4),
					Right:          core.Pt(4),
					Bottom:         core.Pt(4),
					ZIndex:         10,
					Direction:      core.Column,
					JustifyContent: core.JustifyStart,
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
					menuBtn("mobile-pet-menu-passive", func() string { return "穿透 30 秒" }, false, func() {
						c.SetPassiveOnEngine(true)
					}),
					menuBtn("mobile-pet-menu-left", func() string { return "移到左侧" }, false, func() { c.dockPhone(false) }),
					menuBtn("mobile-pet-menu-right", func() string { return "移到右侧" }, false, func() { c.dockPhone(true) }),
					menuBtn("mobile-pet-menu-close", func() string { return "收起菜单" }, false, c.toggleMenuOnEngine),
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

	// One button owns the bezel, blank area and portrait. More is a sibling
	// above it, outside the portrait, so their gesture recognizers never compete.
	phoneView := core.Show{
		When: func() bool { return !c.panelOpenSig.Get() && !c.menuOpenSig.Get() },
		Then: func(*core.Scope) core.Node {
			// Proportional geometry of 300x520 Steins;Gate phone frame scaled to 112x194dp.
			scaleX := float64(mobileOverlayPhoneW) / float64(petPhoneWidth)
			scaleY := float64(mobileOverlayPhoneH) / float64(petPhoneHeight)
			scrX := core.Points(math.Round(float64(petPhoneScreenX) * scaleX))
			scrY := core.Points(math.Round(float64(petPhoneScreenY) * scaleY))
			scrW := core.Points(math.Round(float64(petPhoneScreenW) * scaleX))
			scrH := core.Points(math.Round(float64(petPhoneScreenH) * scaleY))
			scrR := core.Points(float64(petPhoneScreenRadius) * scaleX)
			const moreHeight = core.Points(48)
			spriteH := scrH - moreHeight - 12

			openPanel := func(ev core.PressEvent) {
				if suppressed(ev, "phone") {
					return
				}
				c.undockPeekOnEngine()
				if c.panelOpenSig.GetUntracked() {
					return
				}
				c.openPanelOnEngine()
			}

			return core.View{
				Style: core.Style{Position: core.Relative, Width: core.Pt(mobileOverlayPhoneW), Height: core.Pt(mobileOverlayPhoneH)},
				Children: []core.Node{core.View{
					TestID:        "mobile-pet-phone",
					Role:          core.RoleButton,
					Label:         "打开对话，长按显示快捷菜单",
					Expanded:      c.panelOpenSig.Get,
					OnPan:         onPan,
					PanActivation: panActivation,
					OnLongPress: func(ev core.PressEvent) {
						if !suppressed(ev, "phone") {
							c.resetTapBurstOnEngine()
							c.toggleMenuOnEngine()
						}
					},
					OnPressDown: pressDown("phone"),
					OnPress:     openPanel,
					Style: core.Style{
						PointerEvents: core.PointerEventsBoxOnly,
						Position:      core.Relative,
						Width:         core.Pt(mobileOverlayPhoneW),
						Height:        core.Pt(mobileOverlayPhoneH),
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
										anim.staticRev.Get()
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
										return c.sprites.SameSkinBackground(skin, snap.ScenePlace, snap.SceneTime)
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
									TestID: "mobile-pet-phone-sprite",
									Style: core.Style{PointerEvents: core.PointerEventsNone,
										Position: core.Absolute,
										Left:     core.Pt(2),
										Top:      core.Pt(4),
										Width:    core.Pt(scrW - 4),
										Height:   core.Pt(spriteH),
									},
									Children: []core.Node{renderSpriteBox(scrW-4, spriteH)},
								},
								// Alpha8 P0-A R05 拖动回执（112pt 窄窗仅留反侧窗角文字、不拦截事件、避让落点）
								core.Show{
									When: func() bool {
										if c.dragReceiptSig == nil {
											return false
										}
										r := c.dragReceiptSig.Get()
										return r.Active && r.Text != ""
									},
									Then: func(*core.Scope) core.Node {
										return core.View{
											TestID: "mobile-pet-drag-receipt",
											StyleFunc: func() core.Style {
												r := c.dragReceiptSig.Get()
												return dragReceiptCornerStyle(r.Corner, 3, 6, true)
											},
											Children: []core.Node{
												core.Text{
													TestID: "mobile-pet-drag-receipt-text",
													ContentFunc: func() string {
														return c.dragReceiptSig.Get().Text
													},
													MaxLines: 1,
													Style: core.Style{
														Color:    core.RGB(0xF6F0E2),
														FontSize: 9,
													},
												},
											},
										}
									},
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
				}, core.View{
					TestID:      "mobile-pet-menu-btn",
					Role:        core.RoleButton,
					Label:       "更多",
					OnPressDown: pressDown("more"),
					OnPress:     press("more", c.toggleMenuOnEngine),
					Style: core.Style{
						Position:       core.Absolute,
						Left:           core.Pt(scrX + 2),
						Top:            core.Pt(scrY + scrH - moreHeight - 3),
						Width:          core.Pt(scrW - 4),
						Height:         core.Pt(moreHeight),
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Background:     core.RGBA(0x14111B, .94),
						CornerRadius:   10,
					},
					Children: []core.Node{core.Text{ContentFunc: func() string {
						if c.recording() && c.projectionActiveSig.Get() {
							return "录音和投屏中"
						}
						if c.recording() {
							return "录音中 · 更多"
						}
						if c.projectionActiveSig.Get() {
							return "投屏中 · 更多"
						}
						if c.passiveSig.Get() {
							return "穿透中"
						}
						return "更多"
					}, Style: core.Style{Color: core.RGB(0xFFD700), FontSize: 12}}},
				}},
			}
		},
	}

	panelActionBtn := func(id string, labelFn func() string, accent, busyFn func() bool, danger bool, onPress func()) core.Node {
		return core.View{
			TestID:      id,
			Role:        core.RoleButton,
			LabelFunc:   labelFn,
			Busy:        busyFn,
			OnPressDown: pressDown(id),
			OnPress:     press(id, onPress),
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
					Height:         core.Pt(48),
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
			TestID:      id,
			Role:        core.RoleButton,
			LabelFunc:   labelFn,
			OnPressDown: pressDown(id),
			OnPress:     press(id, onPress),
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
			c.input = inputRef
			panelScope.Cleanup(func() {
				if c.input == inputRef {
					c.input = nil
				}
			})
			focused := false
			panelScope.Effect(func() {
				env := panelScope.Env()
				if focused || !env.CanPlaceWindows() || !env.WindowFrame().Move || env.Lifecycle() != core.LifecycleActive {
					return
				}
				panelScope.Post(func() {
					if !focused && epoch == c.epoch && c.input == inputRef && !panelScope.Disposed() && env.CanPlaceWindows() && env.WindowFrame().Move && env.Lifecycle() == core.LifecycleActive {
						focused = true
						inputRef.Focus()
					}
				})
			})

			currentInput := func() bool { return epoch == c.epoch && c.input == inputRef && !panelScope.Disposed() }
			triggerSubmit := func() {
				if !currentInput() {
					return
				}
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
					Gap:          4,
					Padding:      core.All(6),
					Background:   core.RGBA(0x110E18, 0.97),
					BorderWidth:  1,
					BorderColor:  core.RGBA(0xFFD700, 0.58),
					CornerRadius: 16,
					Overflow:     core.Hidden,
				},
				Children: []core.Node{
					// Header: drag handle bar + title/status + collapse button.
					core.View{
						Style: core.Style{
							Width:      core.Pct(100),
							Direction:  core.Column,
							AlignItems: core.AlignCenter,
							Gap:        4,
							Padding:    core.Edges{Bottom: 2},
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
										TestID: "mobile-pet-panel-header", OnPan: onPan, OnPressDown: pressDown("header"), PanActivation: panActivation,
										Style: core.Style{PointerEvents: core.PointerEventsBoxOnly, MinHeight: core.Pt(40), FlexGrow: 1,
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
									core.View{
										TestID:      "mobile-pet-panel-collapse",
										Role:        core.RoleButton,
										Label:       "收起",
										OnPressDown: pressDown("collapse"),
										OnPress: func(ev core.PressEvent) {
											if suppressed(ev, "collapse") {
												return
											}
											c.closePanelOnEngine()
										},
										Style: core.Style{
											FlexShrink:     core.Shrink(0),
											MinWidth:       core.Pt(48),
											Height:         core.Pt(48),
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

					// Large portrait above the conversation, matching the home stage
					// layout: content bounding box centered horizontally and bottom
					// aligned, never clipped. Tapping counts as portrait interaction
					// (multi-tap on mobile).
					core.Show{When: func() bool { return panelScope.Env().Window().Height >= 360 }, Then: func(*core.Scope) core.Node {
						return core.View{
							TestID: "mobile-pet-panel-sprite",
							Role:   core.RoleButton,
							Label:  "红莉栖立绘",
							OnPressDown: func(ev core.PressEvent) {
								avatarDownAt = c.nowFn()
								avatarGesture = avatarZone(ev)
								pressDown("avatar")(ev)
							},
							OnPress: func(ev core.PressEvent) {
								if suppressed(ev, "avatar") {
									return
								}
								gesture := avatarZone(ev)
								elapsed := c.nowFn().Sub(avatarDownAt)
								if !ev.Keyboard && (gesture != avatarGesture || elapsed < 0 || elapsed >= 600*time.Millisecond || gesture == petGesturePoke && elapsed >= 250*time.Millisecond) {
									c.resetTapBurstOnEngine()
									return
								}
								if c.tapGesture != gesture {
									c.resetTapBurstOnEngine()
									c.tapGesture = gesture
								}
								if !avatarTapAllowed() {
									return
								}
								c.triggerTapReactionOnEngine()
							},
							Style: core.Style{
								Width:  core.Pct(100),
								Height: core.Pt(132), FlexShrink: core.Shrink(1), MinHeight: core.Pt(0),
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifyEnd,
								Padding:        core.Symmetric(4, 4),
								Background:     core.RGBA(0x181324, 0.88),
								BorderWidth:    1,
								BorderColor:    core.RGBA(0xFFD700, 0.22),
								CornerRadius:   12,
								Overflow:       core.Hidden,
							},
							Children: []core.Node{renderSpriteBox(236, 140)},
						}
					}},
					// Conversation & status area (scrollable so long replies never clip controls).
					core.Scroll{
						TestID:        "mobile-pet-panel-messages",
						HideIndicator: true,
						Style: core.Style{
							FlexGrow:     1,
							FlexShrink:   core.Shrink(1),
							MinHeight:    core.Pt(46),
							Width:        core.Pct(100),
							Padding:      core.All(7),
							Gap:          6,
							Background:   core.RGBA(0x181324, 0.90),
							BorderWidth:  1,
							BorderColor:  core.RGBA(0xFFD700, 0.22),
							CornerRadius: 11,
						},
						Children: []core.Node{
							core.Show{When: func() bool {
								return c.bubbleTapRouteSig.Get() != "/chat" && c.localBubbleSig.Get() != "" && panelReplyText.Get() == c.localBubbleSig.Get()
							}, Then: func(*core.Scope) core.Node {
								return menuBtn("mobile-pet-bubble-route", func() string { return "查看提示详情" }, false, func() {
									if c.nowFn().Before(c.bubbleExpireSig.GetUntracked()) {
										c.openMainRouteOnEngine(c.bubbleTapRouteSig.GetUntracked())
									}
								})
							}},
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
							Height:       core.Pt(56),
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
								TestID:      "mobile-pet-panel-input",
								Ref:         inputRef,
								Value:       c.draftSig.Get,
								Placeholder: "跟红莉栖说一句…",

								SubmitBehavior: core.SubmitBehaviorSubmit,
								ReturnKeyType:  core.ReturnKeySend,
								OnChange: func(v string) {
									if !currentInput() {
										return
									}
									c.draftSig.Set(v)
									if c.panelErrorSig.GetUntracked() != "" {
										c.panelErrorSig.Set("")
									}
								},
								OnCompositionChange: func(ev core.Composition) {
									if !currentInput() {
										return
									}
									composing.Set(ev.Composing)
									if !ev.Composing && pendingSubmit.GetUntracked() {
										pendingSubmit.Set(false)
										triggerSubmit()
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
								TestID:      "mobile-pet-panel-send",
								Role:        core.RoleButton,
								Label:       "发送",
								OnPressDown: pressDown("send"),
								OnPress:     press("send", triggerSubmit),
								StyleFunc: func() core.Style {
									hasText := strings.TrimSpace(c.draftSig.Get()) != ""
									bg := core.RGBA(0xFFD700, 0.14)
									border := core.RGBA(0xFFD700, 0.36)
									if hasText {
										bg = core.RGB(0xFFD700)
										border = core.RGB(0xFFD700)
									}
									return core.Style{
										Width:          core.Pt(48),
										Height:         core.Pt(48),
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

					// Keep the primary actions outside the message scroll.
					core.View{
						Style: core.Style{
							Width:     core.Pct(100),
							Direction: core.Row,
							Gap:       6,
						},
						Children: []core.Node{
							panelActionBtn(
								"mobile-pet-panel-realtime",
								func() string { return "通话" },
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
							panelActionBtn("mobile-pet-panel-more", func() string { return "更多" }, nil, nil, false, func() {
								c.panelOpenSig.Set(false)
								c.toggleMenuOnEngine()
							}),
						},
					},

					// Stop actions share one row even when both sessions are active.
					core.Show{
						When: func() bool { return c.projectionActiveSig.Get() || c.recording() },
						Then: func(*core.Scope) core.Node {
							return core.View{
								Style: core.Style{Width: core.Pct(100), Direction: core.Row, Gap: 6},
								Children: []core.Node{
									core.Show{When: c.projectionActiveSig.Get, Then: func(*core.Scope) core.Node {
										return panelActionBtn("mobile-pet-panel-stop-proj", func() string { return "结束投屏" }, nil, nil, true, c.triggerStopProjectionOnEngine)
									}},
									core.Show{When: c.recording, Then: func(*core.Scope) core.Node {
										return panelActionBtn("mobile-pet-stop-recording", func() string {
											if c.recordingSig.Get() {
												return "停止录音"
											}
											return "前往停止录音"
										}, nil, nil, true, c.stopRecording)
									}},
								},
							}
						},
					},
					core.Show{When: func() bool { return panelScope.Env().Window().Height >= 400 }, Then: func(*core.Scope) core.Node {
						return core.View{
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
						}
					}},
					core.Show{When: func() bool { return panelScope.Env().Window().Height >= 400 }, Then: func(*core.Scope) core.Node {
						return core.View{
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
								panelUtilChip("mobile-pet-panel-passive", func() string {
									return "穿透 30 秒"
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
						}
					}},
				},
			}
		},
	}

	return core.View{
		TestID: "mobile-pet-overlay-root", OnTouchCapture: touch,
		Style: core.Style{
			Position:       core.Relative,
			Width:          core.Pct(100),
			Height:         core.Pct(100),
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
		},
		Children: []core.Node{
			phoneView,
			menuNode,
			panelNode,
			// 展开态和紧凑态互斥。拖动标题时把回执放到底角，不覆盖返回键。
			core.Show{When: func() bool { return c.panelOpenSig.Get() && c.dragReceiptSig.Get().Active }, Then: func(*core.Scope) core.Node {
				return core.View{TestID: "mobile-panel-receipt", StyleFunc: func() core.Style {
					return dragReceiptCornerStyle(c.dragReceiptSig.Get().Corner, 10, 8, false)
				}, Children: []core.Node{
					core.Show{When: func() bool { return !c.dragReceiptSig.Get().icon(c.dragMoveIcon).Empty() }, Then: func(*core.Scope) core.Node {
						return core.Image{SourceFunc: func() core.ImageSource { return c.dragReceiptSig.Get().icon(c.dragMoveIcon) }, Style: core.Style{Width: core.Pt(24), Height: core.Pt(24), PointerEvents: core.PointerEventsNone}}
					}},
					core.Text{ContentFunc: func() string { return c.dragReceiptSig.Get().Text }, Style: core.Style{Color: core.RGB(0xF6F0E2), FontSize: 12}},
				}}
			}},
		},
	}
}
