//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

var petIdleQuips = []string{
	"别光盯着桌面发呆啊，有什么事直接说。",
	"实验进度怎么样了？需要我提醒你什么吗？",
	"哼，叫我出来的话，至少说点有意思的话题吧。",
	"点我可以直接输入，右键可以给我换衣服哦。",
}

const (
	petBaseWidth      = core.Points(260)
	petBaseHeight     = core.Points(356)
	petSpriteWidth    = core.Points(236)
	petSpriteHeight   = core.Points(236)
	petBubbleDuration = 6 * time.Second
)

// petSwitchWidth is the width of the right-hand 立绘态↔对话态 switch column.
const petSwitchWidth = core.Points(34)

func (c *desktopPetController) renderPetContent(petScope *core.Scope) core.Node {
	// Persist dragged window position automatically whenever desktop.Frame changes.
	var saveStop func() bool
	petScope.Effect(func() {
		f := desktop.Frame(petScope)
		if f.Width < 120 || f.Height < 120 || !f.Move {
			return
		}
		x, y := float32(f.X), float32(f.Y)
		if saveStop != nil {
			saveStop()
		}
		saveStop = petScope.AfterFunc(250*time.Millisecond, func() {
			c.recordFramePosition(x, y)
		})
	})

	// Reactive animation signals (only active while petScope is alive).
	breathY := core.NewSignal[core.Points](petScope, 0)
	blinking := core.NewSignal(petScope, false)
	hovered := core.NewSignal(petScope, false)
	draft := core.NewSignal(petScope, "")
	composing := core.NewSignal(petScope, false)
	pendingSubmit := core.NewSignal(petScope, false)
	inputRef := &core.Ref{}

	// Lightweight ~24fps breathing loop + periodic natural blinking + bubble expiry.
	var phase float64
	nextBlinkAt := time.Now().Add(time.Duration(2600+rand.IntN(3600)) * time.Millisecond)
	var blinkEndAt time.Time

	var animStop func() bool
	var scheduleTick func()
	scheduleTick = func() {
		if petScope.Disposed() {
			return
		}
		petScope.Run(func() {
			animStop = petScope.AfterFunc(42*time.Millisecond, func() {
				if petScope.Disposed() {
					return
				}
				if !desktop.Minimized(petScope) {
					phase += 0.105
					if phase > math.Pi*2 {
						phase -= math.Pi * 2
					}
					offset := core.Points(math.Sin(phase) * 2.5)
					if hovered.GetUntracked() {
						offset -= 2.0
					}
					breathY.Set(offset)

					now := time.Now()
					if blinking.GetUntracked() {
						if now.After(blinkEndAt) {
							blinking.Set(false)
							nextBlinkAt = now.Add(time.Duration(2600+rand.IntN(3600)) * time.Millisecond)
						}
					} else if now.After(nextBlinkAt) {
						blinking.Set(true)
						blinkEndAt = now.Add(110 * time.Millisecond)
					}

					// Expire transient local bubble text and emotion after duration.
					if until := c.bubbleExpireSig.GetUntracked(); !until.IsZero() && now.After(until) {
						c.localBubbleSig.Set("")
						c.localEmotionSig.Set("")
						c.bubbleExpireSig.Set(time.Time{})
					}
				}
				scheduleTick()
			})
		})
	}
	scheduleTick()
	petScope.Cleanup(func() {
		if animStop != nil {
			animStop()
		}
		if saveStop != nil {
			saveStop()
		}
	})

	// Escape collapses the quick input capsule (对话态由右侧按钮或右键菜单收起).
	petScope.OnKey("Escape", func() {
		if c.quickInputSig.GetUntracked() {
			c.quickInputSig.Set(false)
		}
	})

	activeFrame := core.NewMemoFunc(petScope, func() petSpriteFrame {
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		skin := c.skinOverrideSig.Get()
		if skin == "" {
			skin = snap.Skin
		}
		if skin == "" {
			skin = "default"
		}
		expr := snap.Expression
		if localEmo := strings.TrimSpace(c.localEmotionSig.Get()); localEmo != "" && !snap.Speaking {
			if until := c.bubbleExpireSig.Get(); until.IsZero() || !time.Now().After(until) {
				expr = localEmo
			}
		}
		if hovered.Get() && !snap.Speaking && (expr == "" || expr == "neutral" || expr == "normal") {
			expr = "happy"
		}
		lvl := float32(0)
		if snap.Speaking {
			lvl = snap.MouthLevel
			if lvl < 0.16 {
				// Subtle lip motion fallback if speaking=true while level ticks between frames.
				lvl = float32(0.18 + 0.25*math.Abs(math.Sin(phase*2.5)))
			}
		}
		return c.sprites.ResolveFrame(skin, expr, blinking.Get(), lvl)
	}, nil)

	bubbleText := core.NewMemo(petScope, func() string {
		now := time.Now()
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		// 1. Timed reminders always take top priority so they are never hidden by idle/sending tips.
		if strings.TrimSpace(snap.ReminderText) != "" && now.Sub(snap.ReminderAt) < 12*time.Second {
			return "⏰ " + strings.TrimSpace(snap.ReminderText)
		}
		local := strings.TrimSpace(c.localBubbleSig.Get())
		localAt := c.localBubbleAt.Get()
		if until := c.bubbleExpireSig.Get(); !until.IsZero() && now.After(until) {
			local = ""
		}
		sub := strings.TrimSpace(snap.Subtitle)
		subActive := sub != "" && (snap.Speaking || now.Sub(snap.SubtitleAt) < petBubbleDuration)

		// 2. If both a live subtitle and a local bubble exist, prefer whichever arrived more recently
		// (so the assistant's reply immediately replaces "正在回应…").
		if subActive && (local == "" || snap.SubtitleAt.After(localAt)) {
			return sub
		}
		if local != "" {
			return local
		}
		return ""
	})

	isRecording := func() bool {
		if c.hub != nil && c.hub.Signal() != nil {
			return c.hub.Signal().Get().Recording
		}
		return false
	}

	submitText := func(raw string) {
		text := strings.TrimSpace(raw)
		if text == "" {
			return
		}
		draft.Set("")
		c.quickInputSig.Set(false)
		c.showLocalBubble("正在回应…", 3*time.Second)
		if c.emitEvent != nil {
			c.emitEvent("pet.quickAction", map[string]any{
				"action": "sendText",
				"text":   text,
			})
		}
	}

	triggerSubmit := func() {
		if composing.GetUntracked() {
			pendingSubmit.Set(true)
			return
		}
		submitText(draft.GetUntracked())
	}

	openContextMenu := func(ev core.ContextMenuEvent) {
		st := c.Status()
		nextSkinLabel := "换装：圣诞服装"
		if st.Skin == "christmas" {
			nextSkinLabel = "换装：默认服装"
		}
		items := []desktop.MenuItem{
			{
				Label:    chatMenuLabel(st.ChatOpen),
				OnSelect: c.ToggleChat,
			},
		}
		// 2-3 桌宠互动手势：开关关闭时这两项不出现在右键菜单里（没有其它入口）。
		if c.petGesturesEnabled() {
			items = append(items,
				desktop.MenuItem{
					Label:    petGestureMenuLabelPet,
					OnSelect: func() { c.triggerGestureOnEngine(petGesturePet) },
				},
				desktop.MenuItem{
					Label:    petGestureMenuLabelPoke,
					OnSelect: func() { c.triggerGestureOnEngine(petGesturePoke) },
				},
			)
		}
		items = append(items,
			desktop.MenuItem{
				Label: "打开主窗口",
				OnSelect: func() {
					if c.showMain != nil {
						c.showMain()
					}
				},
			},
			desktop.MenuItem{
				Label: "切换快捷输入栏",
				OnSelect: func() {
					c.quickInputSig.Set(!c.quickInputSig.GetUntracked())
				},
			},
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label:    nextSkinLabel,
				OnSelect: c.ToggleSkin,
			},
			desktop.MenuItem{
				Label:     "始终置顶",
				Checkable: true,
				Checked:   st.AlwaysOnTop,
				OnSelect:  c.ToggleAlwaysOnTop,
			},
			desktop.MenuItem{
				Label:     "全桌面跟随",
				Checkable: true,
				Checked:   st.AllWorkspaces,
				OnSelect:  c.ToggleAllWorkspaces,
			},
			desktop.MenuItem{
				Label:     "锁定鼠标穿透（防误触）",
				Checkable: true,
				Checked:   st.ClickThroughLocked,
				OnSelect:  c.ToggleClickThroughLocked,
			},
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label: "隐藏桌宠",
				OnSelect: func() {
					_ = c.Hide()
				},
			},
		)
		desktop.PopupMenu(petScope, items, ev.PagePosition, nil)
	}

	spriteLayer := func(getSrc func() core.ImageSource, offsetFn func() core.Transform) core.Node {
		return core.Image{
			SourceFunc:   getSrc,
			ResizeMode:   core.Contain,
			HitTestAlpha: 0.08,
			StyleFunc: func() core.Style {
				st := core.Style{
					Position: core.Absolute,
					Top:      core.Pt(0),
					Left:     core.Pt(0),
					Width:    core.Pct(100),
					Height:   core.Pct(100),
				}
				if offsetFn != nil {
					st.Transform = offsetFn()
				}
				return st
			},
		}
	}

	spriteState := core.Show{
		When: func() bool { return !c.chatOpenSig.Get() },
		Then: func(*core.Scope) core.Node {
			return core.View{
				TestID: "pet-sprite-state",
				Style: core.Style{
					Position:       core.Relative,
					Width:          core.Pct(100),
					Height:         core.Pct(100),
					Direction:      core.Column,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyEnd,
					// pet-layer 已在右侧独立排布 chatSwitchNode，不再重复预留 petSwitchWidth，
					// 避免立绘和底部快捷输入栏被挤偏或裁剪。
					Padding: core.Edges{Top: 8, Right: 4, Bottom: 8, Left: 6},
					Gap:     6,
				},
				Children: []core.Node{
					// Top dark-gold subtitle / reminder bubble (auto-fades after 6s).
					core.Show{
						When: func() bool { return bubbleText.Get() != "" },
						Then: func(*core.Scope) core.Node {
							return core.View{
								TestID: "pet-bubble",
								Desktop: core.DesktopViewProps{
									WindowDrag: core.WindowDragOff,
								},
								OnPress: func(core.PressEvent) {
									if c.showMain != nil {
										c.showMain()
									}
								},
								StyleFunc: func() core.Style {
									scale := float32(1.0)
									if c.scaleSig != nil {
										scale = normalizePetScale(c.scaleSig.Get())
									}
									maxW := core.Points(math.Round(float64(float32(petSpriteWidth) * scale)))
									if maxW < 148 {
										maxW = 148
									}
									return core.Style{
										MaxWidth:     core.Pt(maxW),
										Direction:    core.Row,
										AlignItems:   core.AlignStart,
										Gap:          7,
										Padding:      core.Symmetric(8, 12),
										Background:   core.RGBA(0x14111B, 0.94),
										BorderWidth:  1,
										BorderColor:  core.RGBA(0xFFD700, 0.50),
										CornerRadius: 12,
										ShadowColor:  core.RGBA(0x000000, 0.58),
										ShadowRadius: 12,
									}
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Width:        core.Pt(3),
											Height:       core.Pt(14),
											Margin:       core.Edges{Top: 2},
											CornerRadius: 2,
											Background:   core.RGB(0xFFD700),
										},
									},
									core.Text{
										TestID:      "pet-bubble-text",
										ContentFunc: bubbleText.Get,
										MaxLines:    3,
										Style: core.Style{
											FlexShrink:   core.Shrink(1),
											Color:        core.RGB(0xF6F0E2),
											FontSize:     12,
											LineHeight:   17,
											TextOverflow: core.EllipsizeTail,
										},
									},
								},
							}
						},
					},

					// Layered WebP character silhouette with pixel alpha hit-testing,
					// borderless WindowDrag, hover reaction, tap-to-toggle capsule, and native right-click menu.
					core.View{
						TestID: "pet-sprite-stage",
						Desktop: core.DesktopViewProps{
							WindowDrag: core.WindowDragOn,
						},
						OnMouseEnter:  func(core.MouseEvent) { hovered.Set(true) },
						OnMouseLeave:  func(core.MouseEvent) { hovered.Set(false) },
						OnContextMenu: openContextMenu,
						OnPress: func(ev core.PressEvent) {
							if ev.Clicks >= 2 {
								if c.showMain != nil {
									c.showMain()
								}
								return
							}
							next := !c.quickInputSig.GetUntracked()
							c.quickInputSig.Set(next)
							if !next && bubbleText.GetUntracked() == "" {
								c.showLocalBubble(petIdleQuips[rand.IntN(len(petIdleQuips))], 4*time.Second)
							}
						},
						StyleFunc: func() core.Style {
							scale := float32(1.0)
							if c.scaleSig != nil {
								scale = normalizePetScale(c.scaleSig.Get())
							}
							sw := core.Points(math.Round(float64(float32(petSpriteWidth) * scale)))
							sh := core.Points(math.Round(float64(float32(petSpriteHeight) * scale)))
							return core.Style{
								Position: core.Relative,
								Width:    core.Pt(sw),
								Height:   core.Pt(sh),
								Transform: core.Transform{
									TranslateY: breathY.Get(),
								},
							}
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
									scale := float32(1.0)
									if c.scaleSig != nil {
										scale = normalizePetScale(c.scaleSig.Get())
									}
									return core.Transform{
										TranslateX: core.Points(fr.MouthOffsetX * float32(petSpriteWidth) * scale),
										TranslateY: core.Points(fr.MouthOffsetY * float32(petSpriteHeight) * scale),
									}
								},
							),
						},
					},

					// Subtle hover discovery hint pinned cleanly at bottom when capsule is closed.
					core.Show{
						When: func() bool { return hovered.Get() && !c.quickInputSig.Get() },
						Then: func(*core.Scope) core.Node {
							return core.View{
								TestID: "pet-hover-hint",
								Desktop: core.DesktopViewProps{
									WindowDrag: core.WindowDragOff,
								},
								OnPress: func(core.PressEvent) {
									c.quickInputSig.Set(true)
								},
								Style: core.Style{
									Position:     core.Absolute,
									Bottom:       core.Pt(6),
									Padding:      core.Symmetric(4, 11),
									Background:   core.RGBA(0x13101A, 0.88),
									BorderWidth:  1,
									BorderColor:  core.RGBA(0xFFD700, 0.38),
									CornerRadius: 11,
									ShadowColor:  core.RGBA(0x000000, 0.55),
									ShadowRadius: 8,
								},
								Children: []core.Node{
									core.Text{
										Content: "点我快捷输入 · 右键更多",
										Style: core.Style{
											Color:    core.RGBA(0xEAE2CF, 0.92),
											FontSize: 10,
										},
									},
								},
							}
						},
					},

					// Bottom mini quick-voice / quick-text input capsule:
					// anchored absolutely at the bottom edge so toggling never jumps Kurisu vertically
					// and the bar always spans the clean available width without clipping.
					core.Show{
						When: c.quickInputSig.Get,
						Then: func(*core.Scope) core.Node {
							return core.View{
								TestID: "pet-quick-capsule",
								Desktop: core.DesktopViewProps{
									WindowDrag: core.WindowDragOff,
								},
								Style: core.Style{
									Position:     core.Absolute,
									Left:         core.Pt(4),
									Right:        core.Pt(4),
									Bottom:       core.Pt(4),
									Height:       core.Pt(40),
									Direction:    core.Row,
									AlignItems:   core.AlignCenter,
									Gap:          5,
									Padding:      core.Symmetric(4, 6),
									Background:   core.RGBA(0x13101A, 0.96),
									BorderWidth:  1,
									BorderColor:  core.RGBA(0xFFD700, 0.62),
									CornerRadius: 20,
									ShadowColor:  core.RGBA(0x000000, 0.68),
									ShadowRadius: 14,
								},
								Children: []core.Node{
									// Left: one-tap voice listen toggle
									core.View{
										TestID: "pet-voice-btn",
										Desktop: core.DesktopViewProps{
											WindowDrag: core.WindowDragOff,
										},
										OnPress: func(core.PressEvent) {
											if c.emitEvent != nil {
												c.emitEvent("pet.quickAction", map[string]any{"action": "toggleListen"})
											}
										},
										StyleFunc: func() core.Style {
											rec := isRecording()
											bg := core.RGBA(0xFFD700, 0.14)
											border := core.RGBA(0xFFD700, 0.50)
											if rec {
												bg = core.RGB(0xDC143C)
												border = core.RGB(0xFF6B81)
											}
											return core.Style{
												Width:          core.Pt(28),
												Height:         core.Pt(28),
												FlexShrink:     core.Shrink(0),
												CornerRadius:   14,
												Background:     bg,
												BorderWidth:    1,
												BorderColor:    border,
												AlignItems:     core.AlignCenter,
												JustifyContent: core.JustifyCenter,
											}
										},
										Children: []core.Node{
											core.Text{
												ContentFunc: func() string {
													if isRecording() {
														return "■"
													}
													return "麦"
												},
												StyleFunc: func() core.Style {
													col := core.RGB(0xFFD700)
													if isRecording() {
														col = core.RGB(0xFFFFFF)
													}
													return core.Style{
														Color:      col,
														FontSize:   11,
														FontWeight: core.FontWeightSemibold,
													}
												},
											},
										},
									},
									// Middle: native quick-text core.Input with IME safety
									core.Input{
										TestID:         "pet-quick-input",
										Ref:            inputRef,
										Value:          draft.Get,
										Placeholder:    "跟红莉栖说一句…",
										AutoFocus:      true,
										SubmitBehavior: core.SubmitBehaviorSubmit,
										ReturnKeyType:  core.ReturnKeySend,
										OnChange: func(v string) {
											draft.Set(v)
										},
										OnCompositionChange: func(ev core.Composition) {
											composing.Set(ev.Composing)
											if !ev.Composing && pendingSubmit.GetUntracked() {
												pendingSubmit.Set(false)
												submitText(draft.GetUntracked())
											}
										},
										OnSubmit: func(string) {
											triggerSubmit()
										},
										Style: core.Style{
											FlexGrow:         1,
											Height:           core.Pt(30),
											Color:            core.RGB(0xF6F0E2),
											PlaceholderColor: core.RGBA(0xB8AE9E, 0.72),
											FontSize:         12,
											Padding:          core.Symmetric(0, 4),
										},
									},
									// Send button: crisp solid-gold pill when text is present
									core.View{
										TestID: "pet-send-btn",
										Desktop: core.DesktopViewProps{
											WindowDrag: core.WindowDragOff,
										},
										OnPress: func(core.PressEvent) {
											triggerSubmit()
										},
										StyleFunc: func() core.Style {
											hasText := strings.TrimSpace(draft.Get()) != ""
											bg := core.RGBA(0xFFD700, 0.14)
											border := core.RGBA(0xFFD700, 0.36)
											if hasText {
												bg = core.RGB(0xFFD700)
												border = core.RGB(0xFFD700)
											}
											return core.Style{
												Width:          core.Pt(32),
												Height:         core.Pt(28),
												FlexShrink:     core.Shrink(0),
												CornerRadius:   14,
												Background:     bg,
												BorderWidth:    1,
												BorderColor:    border,
												AlignItems:     core.AlignCenter,
												JustifyContent: core.JustifyCenter,
											}
										},
										Children: []core.Node{
											core.Text{
												Content: "发",
												StyleFunc: func() core.Style {
													col := core.RGBA(0xFFD700, 0.72)
													if strings.TrimSpace(draft.Get()) != "" {
														col = core.RGB(0x0B090E)
													}
													return core.Style{
														Color:      col,
														FontSize:   11,
														FontWeight: core.FontWeightBold,
													}
												},
											},
										},
									},
									// Right: expand main workbench window
									core.View{
										TestID: "pet-open-main-btn",
										Desktop: core.DesktopViewProps{
											WindowDrag: core.WindowDragOff,
										},
										OnPress: func(core.PressEvent) {
											c.quickInputSig.Set(false)
											if c.showMain != nil {
												c.showMain()
											}
										},
										Style: core.Style{
											Width:          core.Pt(26),
											Height:         core.Pt(26),
											FlexShrink:     core.Shrink(0),
											CornerRadius:   13,
											Background:     core.RGBA(0xFFFFFF, 0.06),
											BorderWidth:    1,
											BorderColor:    core.RGBA(0xFFD700, 0.32),
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
										},
										Children: []core.Node{
											core.Text{
												Content: "↗",
												Style: core.Style{
													Color:    core.RGB(0xFFD700),
													FontSize: 12,
												},
											},
										},
									},
								},
							}
						},
					},
				},
			}
		},
	}

	chatState := core.Show{
		When: func() bool { return c.chatOpenSig.Get() },
		Then: func(chatScope *core.Scope) core.Node {
			url := c.chatPageURL()
			if url == "" {
				return core.View{
					TestID: "pet-chat-unavailable",
					Style: core.Style{
						Width:          core.Pct(100),
						Height:         core.Pct(100),
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Padding:        core.All(core.Points(16)),
						Background:     core.RGBA(0x0A0A0A, 0.94),
					},
					Children: []core.Node{
						core.Text{
							Content: "聊天页还没准备好，先打开主窗口吧。",
							Style:   core.Style{Color: core.RGB(0xF5EFE0), FontSize: 12},
						},
					},
				}
			}
			origin := strings.TrimSuffix(strings.TrimSuffix(url, "/#/pet-chat"), "/?pet=1")
			shim := ""
			if p := c.chatBridgeJS.Load(); p != nil {
				shim = *p
			}
			chatRef := &core.Ref{}
			return core.WebView{
				TestID:                          "pet-chat-webview",
				Source:                          core.WebSrc(url),
				InjectedJavaScriptBeforeContent: shim,
				MessageOrigins:                  []string{origin},
				Ref:                             chatRef,
				OnMessageFrom: func(msg core.WebMessage) {
					c.handleChatBridgeMessage(chatScope, chatRef, msg.Data)
				},
				Style: core.Style{
					FlexGrow: 1,
					Width:    core.Pct(100),
					Height:   core.Pct(100),
				},
			}
		},
	}

	return core.View{
		TestID: "pet-root",
		Style: core.Style{
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Direction:  core.Row,
			AlignItems: core.AlignStretch,
		},
		Children: []core.Node{
			// 内容层：立绘态 / 对话态 二选一
			core.View{
				TestID: "pet-layer",
				Style: core.Style{
					// 显式宽高：父行里 flex-grow 子项在 headless/WebKitGTK 下不会 cross-axis
					// 拉伸（见 nsgo internal/layout/style.go alignItems），不写宽高会被压成
					// 0；立绘态与对话态的子层都铺满这一层。
					Width:      core.Pct(100),
					Height:     core.Pct(100),
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
				},
				Children: []core.Node{spriteState, chatState},
			},
			c.chatSwitchNode(func() bool { return c.chatVisibleSig.Get() }),
		},
	}
}

const (
	petGestureMenuLabelPet  = "摸摸她"
	petGestureMenuLabelPoke = "戳一下"
)

// chatMenuLabel is the context-menu wording for toggling the chat state.
func chatMenuLabel(open bool) string {
	if open {
		return "收起对话"
	}
	return "打开对话"
}

// chatSwitchNode is the right-hand switch drawn by native NSGo views on top of
// the widget's window: 立绘态 ↔ 对话态. It sits beside the content layer
// (not inside the sprite's WindowDrag stage), and carries WindowDragOff, so a
// mouse click always reaches it — the B-1 drag-region pitfall is avoided by
// construction. The transparent gap around it paints nothing: on Linux/X11 the
// window is only clickable where views draw (WindowPointerPainted) unless the
// switch is drawn, so the whole 44pt column is painted with a subtle track.
func (c *desktopPetController) chatSwitchNode(isChatVisible func() bool) core.Node {
	return core.View{
		TestID: "pet-chat-toggle",
		Role:   core.RoleButton,
		LabelFunc: func() string {
			if isChatVisible() {
				return "收起对话，回到立绘"
			}
			return "展开 RINE 聊天"
		},
		Desktop: core.DesktopViewProps{
			WindowDrag: core.WindowDragOff,
		},
		OnPress: func(core.PressEvent) {
			if c.chatPageURL() == "" {
				// No /pet-chat page known (runtime not booted or standalone
				// render): open the main window's RINE page instead of an
				// empty state.
				if c.showMain != nil {
					c.showMain()
				}
				return
			}
			c.ToggleChat()
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Width:          core.Pt(petSwitchWidth),
				Height:         core.Pct(100),
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Background:     core.RGBA(0x000000, 0.001),
			}
		},
		Children: []core.Node{
			core.View{
				TestID: "pet-chat-toggle-pill",
				Role:   core.RoleButton,
				StyleFunc: func() core.Style {
					bg := core.RGBA(0x14111B, 0.94)
					border := core.RGBA(0xFFD700, 0.50)
					if isChatVisible() {
						bg = core.RGBA(0xFFD700, 0.95)
						border = core.RGB(0xFFD700)
					}
					return core.Style{
						Width:          core.Pt(26),
						Height:         core.Pt(56),
						Margin:         core.Edges{Left: 4},
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Background:     bg,
						BorderWidth:    1,
						BorderColor:    border,
						CornerRadius:   13,
						ShadowColor:    core.RGBA(0x000000, 0.55),
						ShadowRadius:   8,
					}
				},
				Children: []core.Node{
					core.Text{
						TestID: "pet-chat-toggle-icon",
						ContentFunc: func() string {
							if isChatVisible() {
								return "‹"
							}
							return "对\n话"
						},
						StyleFunc: func() core.Style {
							if isChatVisible() {
								return core.Style{
									Color:      core.RGB(0x0B090E),
									FontSize:   17,
									FontWeight: core.FontWeightBold,
								}
							}
							return core.Style{
								Color:      core.RGB(0xFFD700),
								FontSize:   10,
								LineHeight: 13,
								FontWeight: core.FontWeightSemibold,
							}
						},
					},
				},
			},
		},
	}
}

// handleChatBridgeMessage answers the chat page's window.nsgo calls
// (bridge.ready, pet.control) by evaluating deliverPetChatBridgeReply in the
// page. Runs on the engine goroutine (WebView OnMessage).
func (c *desktopPetController) handleChatBridgeMessage(chatScope *core.Scope, ref *core.Ref, data string) {
	var req struct {
		ID   string          `json:"id"`
		Op   string          `json:"op"`
		Args json.RawMessage `json:"args"`
	}
	if json.Unmarshal([]byte(data), &req) != nil || req.ID == "" {
		return
	}
	reply := map[string]any{"id": req.ID}
	switch req.Op {
	case "bridge.ready":
		reply["ok"] = true
		reply["result"] = map[string]any{"ok": true, "replayed": 0}
	case "pet.control":
		var r host.PetControlRequest
		_ = json.Unmarshal(req.Args, &r)
		go func() {
			st, err := c.Control(r)
			if err != nil {
				reply["ok"] = false
				reply["error"] = map[string]any{"message": err.Error()}
			} else {
				reply["ok"] = true
				reply["result"] = st
			}
			if chatScope == nil || chatScope.Disposed() {
				return
			}
			chatScope.Post(func() {
				ref.Evaluate(deliverPetChatBridgeReply(reply), func(string, error) {})
			})
		}()
	default:
		reply["ok"] = false
		reply["error"] = map[string]any{"message": "bridge op not available in pet window: " + req.Op}
		if chatScope != nil && !chatScope.Disposed() {
			ref.Evaluate(deliverPetChatBridgeReply(reply), func(string, error) {})
		}
		return
	}
	if req.Op == "bridge.ready" {
		ref.Evaluate(deliverPetChatBridgeReply(reply), func(string, error) {})
	}
}
