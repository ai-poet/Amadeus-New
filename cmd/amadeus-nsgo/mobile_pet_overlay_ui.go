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
						TranslateY: anim.breathY.Get(),
					},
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
