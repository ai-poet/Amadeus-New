package screens

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// StageScreen implements /chat (StageView.vue): full-screen 4-layer sprite canvas,
// HUD bar, skin switcher, push-to-talk / 600ms long-press loner mode, Markdown subtitle,
// IME-safe input composer, photo attachment, audio level meter, and drawer trigger.
func StageScreen(cx *core.Scope, d *Deps) core.Node {
	draft := core.NewSignal(cx, "")
	composing := core.NewSignal(cx, false)
	pendingSend := core.NewSignal(cx, false)
	inputRef := &core.Ref{}

	skinPicker := d.SkinPicker
	if skinPicker == nil {
		skinPicker = core.NewSignal(cx, SkinPickerState{})
	}
	guestGateOpen := d.GuestGateOpen
	if guestGateOpen == nil {
		guestGateOpen = core.NewSignal(cx, false)
	}
	isGuest := func() bool {
		s := d.Snap.Get()
		return !s.LoggedIn && s.Prefs.BackendMode == backend.ModeCloud
	}
	openGuestGate := func() {
		guestGateOpen.Set(true)
	}
	closeGuestGate := func() {
		guestGateOpen.Set(false)
	}

	openSkinPicker := func() {
		skinPicker.Set(skinPicker.GetUntracked().OpenPanel())
	}

	closeSkinPicker := func() {
		if next, handled := skinPicker.GetUntracked().ClosePanel(); handled {
			skinPicker.Set(next)
		}
	}

	selectSkin := func(target stage.SkinID) {
		cur := d.Snap.Get().Skin
		next, shouldSwitch := skinPicker.GetUntracked().BeginSelect(cur, target)
		skinPicker.Set(next)
		if !shouldSwitch || d.SwitchSkin == nil {
			return
		}
		go func() {
			err := d.SwitchSkin(target)
			if cx.Disposed() {
				return
			}
			cx.Post(func() {
				if cx.Disposed() {
					return
				}
				skinPicker.Set(skinPicker.GetUntracked().FinishSelect(err))
			})
		}()
	}

	// Ensure stage bottomInset = 114 whenever StageScreen is the top route.
	cx.Effect(func() {
		if d.TopRoute != nil && d.TopRoute() != "stage" {
			return
		}
		if eng := d.StageEngine.Get(); eng != nil {
			eng.SetBottomInset(114)
		}
	})

	doSend := func() {
		if isGuest() {
			openGuestGate()
			return
		}
		text := strings.TrimSpace(draft.GetUntracked())
		if text == "" {
			return
		}
		// 发送预检或网络失败时保留输入草稿，仅成功后再清空未变更的草稿。
		go func() {
			if err := d.Ctrl.SendText(text, false); err == nil {
				cx.Post(func() {
					if !cx.Disposed() && strings.TrimSpace(draft.GetUntracked()) == text {
						draft.Set("")
					}
				})
			}
		}()
	}

	submitDraft := func() {
		if isGuest() {
			openGuestGate()
			return
		}
		if composing.GetUntracked() {
			pendingSend.Set(true)
			return
		}
		doSend()
	}

	pickPhoto := func() {
		if isGuest() {
			openGuestGate()
			return
		}
		cx.PickFiles(core.PickFilesOptions{
			Types: []string{"image/*"},
		}, func(files []core.File, err error) {
			if err != nil || len(files) == 0 {
				return
			}
			f := files[0]
			prompt := strings.TrimSpace(draft.GetUntracked())
			go func() {
				var data []byte
				if f.Path != "" {
					data, _ = os.ReadFile(f.Path)
				}
				if len(data) > 0 {
					if sendErr := d.Ctrl.SendImage(data, prompt, false); sendErr == nil {
						cx.Post(func() {
							if !cx.Disposed() && strings.TrimSpace(draft.GetUntracked()) == prompt {
								draft.Set("")
							}
						})
					}
				}
			}()
		})
	}

	bgFunc := func() string {
		eng := d.StageEngine.Get()
		sc := d.Snap.Get().Scene
		if eng == nil {
			return ""
		}
		p, _ := eng.BackgroundPath(sc.Place, sc.Time)
		return p
	}

	// Top HUD overlay
	topHUD := core.View{
		Style: core.Style{
			Position:       core.Absolute,
			Top:            core.Pt(0),
			Left:           core.Pt(0),
			Right:          core.Pt(0),
			PaddingEnv:     core.EnvEdges{Top: core.EnvSafeArea},
			Padding:        core.Symmetric(10, 12),
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Background:     theme.HUDGlass,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					components.AmButtonSmall("☰", components.ButtonGhost, d.OpenDrawer, "am-stage-menu"),
					components.AmStatusDot(func() wsclient.ConnectionState { return d.Snap.Get().Connection }),
					core.Text{
						ContentFunc: func() string {
							s := d.Snap.Get()
							label := stage.EmotionLabel(string(s.Emotion))
							if !s.LoggedIn && s.Prefs.BackendMode == "cloud" {
								return "访客 · " + label
							}
							if s.Loner {
								return "独处 · " + label
							}
							if s.Speaking {
								return "说话中 · " + label
							}
							if s.AwaitingReply {
								return "思考中…"
							}
							if s.Connection == wsclient.StateConnected {
								return "在线 · " + label
							}
							return label
						},
						Style: core.Style{
							Color:           theme.Gold,
							FontFamily:      theme.FontMono,
							FontSize:        12,
							LetterSpacingEm: 0.12,
						},
					},
				},
			},
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
				Children: []core.Node{
					components.AmButtonSmall("RINE", components.ButtonOutline, func() { d.Push("history") }, "am-stage-history"),
					components.AmButtonSmall("通话", components.ButtonPrimary, func() { d.Push("voice") }, "am-stage-voice"),
				},
			},
		},
	}

	// Right floating quick-actions (skin toggle + vision + reconnect)
	rightRail := core.View{
		Style: core.Style{
			Position:  core.Absolute,
			Top:       core.Pt(92),
			Right:     core.Pt(12),
			Direction: core.Column,
			Gap:       8,
		},
		Children: []core.Node{
			components.AmButtonSmall("换装", components.ButtonOutline, openSkinPicker, "am-stage-skin"),
			components.AmButtonSmall("识图", components.ButtonGhost, func() { d.Push("vision") }, "am-stage-vision"),
			core.Show{
				When: func() bool {
					s := d.Snap.Get()
					return s.LoggedIn && (s.Connection == wsclient.StateFailed || s.Connection == wsclient.StateClosed || s.Connection == wsclient.StateIdle)
				},
				Then: func(cx *core.Scope) core.Node {
					return components.AmButtonSmall("重连", components.ButtonOutline, func() {
						go func() { _ = d.Ctrl.EnsureSession(context.Background(), "") }()
					}, "am-stage-reconnect")
				},
			},
		},
	}

	// Subtitle box + voice pill + composer docked at bottom
	subtitleBox := core.Show{
		When: func() bool {
			s := d.Snap.Get()
			if !s.Prefs.ShowSubtitles {
				return false
			}
			for i := len(s.Messages) - 1; i >= 0; i-- {
				if s.Messages[i].Role == "assistant" && strings.TrimSpace(s.Messages[i].Text) != "" {
					return true
				}
			}
			return false
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "am-stage-subtitle",
				Style: core.Style{
					Background:   theme.HUDGlass,
					BorderWidth:  1,
					BorderColor:  theme.LineGold,
					CornerRadius: theme.RadiusCard,
					Padding:      core.Symmetric(10, 14),
					MaxHeight:    core.Pt(140),
				},
				Children: []core.Node{
					core.Scroll{
						Style: core.Style{MaxHeight: core.Pt(120)},
						Children: []core.Node{
							components.AmMarkdown(func() string {
								s := d.Snap.Get()
								for i := len(s.Messages) - 1; i >= 0; i-- {
									if s.Messages[i].Role == "assistant" && strings.TrimSpace(s.Messages[i].Text) != "" {
										return s.Messages[i].Text
									}
								}
								return ""
							}, func(u string) {
								d.Ctrl.OpenLightbox(nil, u)
							}),
						},
					},
				},
			}
		},
	}

	// Audio level meter bar
	levelBar := core.View{
		Style: core.Style{
			Width:        core.Pct(100),
			Height:       core.Pt(3),
			Background:   theme.Line,
			CornerRadius: 2,
			Overflow:     core.Hidden,
		},
		Children: []core.Node{
			core.View{
				StyleFunc: func() core.Style {
					pct := float32(d.Snap.Get().Level * 100)
					if pct > 100 {
						pct = 100
					}
					return core.Style{
						Width:      core.Pct(pct),
						Height:     core.Pct(100),
						Background: theme.Gold,
					}
				},
			},
		},
	}

	// Push-to-talk / 600ms long-press loner mode capsule + guest banner
	voiceRow := core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Gap:            8,
		},
		Children: []core.Node{
			core.View{
				TestID: "am-stage-ptt",
				Role:   core.RoleButton,
				StyleFunc: func() core.Style {
					s := d.Snap.Get()
					bg := theme.SurfaceCard
					bc := theme.LineGold
					if s.Recording {
						bg = theme.CrimsonSoft
						bc = theme.Crimson
					} else if s.Loner {
						bg = theme.GoldSoft
						bc = theme.Gold
					}
					return core.Style{
						Background:   bg,
						BorderWidth:  1,
						BorderColor:  bc,
						CornerRadius: theme.RadiusPill,
						Padding:      core.Symmetric(6, 14),
					}
				},
				OnPress: func(core.PressEvent) {
					s := d.Snap.Get()
					if !s.LoggedIn && s.Prefs.BackendMode == "cloud" {
						d.Ctrl.PlayGuestGreeting()
						return
					}
					if s.Recording {
						d.Ctrl.StopVoiceRecording()
					} else {
						go func() { _ = d.Ctrl.StartVoiceRecording(false) }()
					}
				},
				OnLongPress: func(core.PressEvent) {
					d.Ctrl.ToggleLonerMode()
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							s := d.Snap.Get()
							if !s.LoggedIn && s.Prefs.BackendMode == "cloud" {
								return "▶ 点击和红莉栖打招呼"
							}
							if s.Recording {
								return "● 录音中（点击结束）"
							}
							if s.Loner {
								return "✦ 独处陪伴中（长按退出）"
							}
							return "🎙 点击说话 · 长按独处"
						},
						Style: core.Style{
							Color:      theme.Gold,
							FontFamily: theme.FontMono,
							FontSize:   12,
						},
					},
				},
			},
			core.Show{
				When: func() bool { return !d.Snap.Get().LoggedIn && d.Snap.Get().Prefs.BackendMode == "cloud" },
				Then: func(cx *core.Scope) core.Node {
					return components.AmButtonSmall("登录账号", components.ButtonPrimary, func() { d.Push("login") }, "am-stage-login")
				},
			},
		},
	}

	// Bottom composer row: gated in unauthenticated cloud guest mode (mirrors StageView.vue stage__input-gate).
	composerRow := core.Show{
		When: isGuest,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "am-stage-guest-gate",
				Role:   core.RoleButton,
				Label:  "登录后开始对话",
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        8,
				},
				OnPress: func(core.PressEvent) { openGuestGate() },
				Children: []core.Node{
					core.View{
						Style: core.Style{
							FlexGrow:       1,
							Background:     theme.Surface,
							BorderWidth:    1,
							BorderColor:    theme.LineGold,
							CornerRadius:   theme.RadiusCard,
							Padding:        core.Symmetric(10, 12),
							MinHeight:      core.Pt(42),
							JustifyContent: core.JustifyCenter,
						},
						Children: []core.Node{
							core.Text{
								Content: "登录后开始对话…",
								Style: core.Style{
									Color:      theme.Text3,
									FontFamily: theme.FontSans,
									FontSize:   14,
								},
							},
						},
					},
					core.View{
						Style: core.Style{
							Background:     theme.GoldSoft,
							BorderWidth:    1,
							BorderColor:    theme.LineGold,
							CornerRadius:   theme.RadiusChip,
							Padding:        core.Symmetric(8, 12),
							JustifyContent: core.JustifyCenter,
							AlignItems:     core.AlignCenter,
						},
						Children: []core.Node{
							core.Text{
								Content: "登录",
								Style: core.Style{
									Color:      theme.Gold,
									FontFamily: theme.FontMono,
									FontSize:   12,
									FontWeight: core.FontWeightMedium,
								},
							},
						},
					},
				},
			}
		},
		Else: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        8,
				},
				Children: []core.Node{
					components.AmButtonSmall("图", components.ButtonGhost, pickPhoto, "am-stage-photo"),
					core.Input{
						Ref:         inputRef,
						TestID:      "am-stage-input",
						Placeholder: "说点什么…（试试输入 ぬるぽ）",
						Value:       func() string { return draft.Get() },
						Multiline:   false,
						Style: core.Style{
							FlexGrow:         1,
							Background:       theme.Surface,
							BorderWidth:      1,
							BorderColor:      theme.LineGold,
							CornerRadius:     theme.RadiusCard,
							Color:            theme.TextHi,
							PlaceholderColor: theme.Text3,
							FontFamily:       theme.FontSans,
							FontSize:         14,
							Padding:          core.Symmetric(9, 12),
							MinHeight:        core.Pt(42),
						},
						OnChange: func(v string) { draft.Set(v) },
						OnCompositionChange: func(c core.Composition) {
							composing.Set(c.Composing)
							if !c.Composing && pendingSend.GetUntracked() {
								pendingSend.Set(false)
								doSend()
							}
						},
						OnSubmit: func(string) { submitDraft() },
					},
					core.Show{
						When: func() bool {
							s := d.Snap.Get()
							return s.Speaking || s.AwaitingReply
						},
						Then: func(cx *core.Scope) core.Node {
							return components.AmButtonSmall("打断", components.ButtonDanger, func() {
								d.Ctrl.Abort("user_interrupt")
							}, "am-stage-abort")
						},
						Else: func(cx *core.Scope) core.Node {
							return components.AmButtonSmall("发送", components.ButtonPrimary, submitDraft, "am-stage-send")
						},
					},
				},
			}
		},
	}

	// 底部 dock 高度 = Padding(10/12) + 子项 + 底部安全区；上报告知全局 Toast 避让时减去安全区
	// （toastStack 自身 PaddingEnv.Bottom=SafeArea 会补回），避免安全区被算两次、有无安全区都保持 10pt 间距。
	bottomDock := core.View{
		TestID: "am-stage-dock",
		OnLayout: func(b core.Bounds) {
			if d.SetToastInset != nil && b.Size.Height > 0 {
				inset := core.Points(b.Size.Height) - cx.Env().SafeArea().Bottom
				if inset < 0 {
					inset = 0
				}
				d.SetToastInset(inset)
			}
		},
		Style: core.Style{
			Position:   core.Absolute,
			Left:       core.Pt(0),
			Right:      core.Pt(0),
			Bottom:     core.Pt(0),
			Padding:    core.Symmetric(10, 12),
			PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea},
			Background: theme.HUDGlass,
			Direction:  core.Column,
			Gap:        8,
		},
		Children: []core.Node{subtitleBox, voiceRow, composerRow, levelBar},
	}

	stageNode := stage.CanvasView(cx, stage.CanvasViewProps{
		TestID:       "am-stage-canvas",
		Engine:       func() *stage.Engine { return d.StageEngine.Get() },
		Cache:        d.StageCache,
		Background:   bgFunc,
		SingingLevel: func() float64 { return d.Snap.Get().Level },
		// base.Nav.Stack 保留栈底页面不销毁，非栈顶时暂停主舞台 RAF，避免与 TogetherScreen 双时钟推进同一引擎。
		Active: func() bool {
			return d.TopRoute == nil || d.TopRoute() == "stage"
		},
		OnPress: func(core.PressEvent) {
			if !d.Snap.Get().LoggedIn && d.Snap.Get().Prefs.BackendMode == "cloud" {
				d.Ctrl.PlayGuestGreeting()
			}
		},
	})

	skinOptionNodes := make([]core.Node, 0, len(SkinOptions))
	for _, opt := range SkinOptions {
		o := opt
		skinOptionNodes = append(skinOptionNodes, core.View{
			TestID: "am-skin-opt-" + string(o.ID),
			Role:   core.RoleButton,
			StyleFunc: func() core.Style {
				active := d.Snap.Get().Skin == o.ID
				saving := skinPicker.Get().Saving != ""
				bg := theme.Surface
				border := theme.Line
				if active {
					bg = theme.GoldSoft
					border = theme.Gold
				}
				op := core.Alpha(1)
				if saving {
					op = core.Alpha(0.65)
				}
				return core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Background:     bg,
					BorderWidth:    1,
					BorderColor:    border,
					CornerRadius:   theme.RadiusCard,
					Padding:        core.Symmetric(11, 14),
					Opacity:        op,
				}
			},
			OnPress: func(core.PressEvent) {
				selectSkin(o.ID)
			},
			Children: []core.Node{
				core.Text{
					Content: o.Label,
					StyleFunc: func() core.Style {
						col := theme.TextHi
						if d.Snap.Get().Skin == o.ID {
							col = theme.Gold
						}
						return core.Style{
							Color:      col,
							FontFamily: theme.FontSans,
							FontSize:   14,
							FontWeight: core.FontWeightMedium,
						}
					},
				},
				core.Text{
					ContentFunc: func() string {
						st := skinPicker.Get()
						if st.Saving == o.ID {
							return "切换中…"
						}
						if d.Snap.Get().Skin == o.ID {
							return "✓"
						}
						return ""
					},
					StyleFunc: func() core.Style {
						col := theme.Gold
						if skinPicker.Get().Saving == o.ID {
							col = theme.Amber
						}
						return core.Style{
							Color:      col,
							FontFamily: theme.FontMono,
							FontSize:   12,
							FontWeight: core.FontWeightSemibold,
						}
					},
				},
			},
		})
	}

	skinPickerModal := components.AmModal(
		func() bool { return skinPicker.Get().Open },
		"换装",
		closeSkinPicker,
		func() bool { return skinPicker.Get().Saving != "" },
		"am-skin-picker",
		skinOptionNodes...,
	)

	guestLoginDialog := components.AmModal(
		func() bool { return guestGateOpen.Get() },
		"登录后开始对话",
		closeGuestGate,
		nil,
		"am-guest-login-dialog",
		core.Text{
			Content: "登录账号后即可发送消息、语音交流并保存对话记录。",
			Style: core.Style{
				Color:      theme.Text2,
				FontFamily: theme.FontSans,
				FontSize:   13,
			},
		},
		core.View{
			Style: core.Style{Direction: core.Row, Gap: 10, JustifyContent: core.JustifyEnd, Margin: core.Edges{Top: 6}},
			Children: []core.Node{
				components.AmButtonSmall("取消", components.ButtonGhost, closeGuestGate, "am-guest-login-cancel"),
				components.AmButtonSmall("去登录", components.ButtonPrimary, func() {
					closeGuestGate()
					d.Push("login")
				}, "am-guest-login-confirm"),
			},
		},
	)

	_ = fmt.Sprintf
	return core.View{
		TestID: "am-screen-stage",
		Style: core.Style{
			Position:   core.Relative,
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Background: theme.Bg,
			Overflow:   core.Hidden,
		},
		Children: []core.Node{
			stageNode,
			topHUD,
			rightRail,
			bottomDock,
			skinPickerModal,
			guestLoginDialog,
		},
	}
}
