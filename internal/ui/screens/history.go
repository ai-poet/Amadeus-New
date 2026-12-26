package screens

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// HistoryScreen implements /history (RINE chat HistoryView.vue): RINE top bar,
// date dividers, RineBubble Markdown + Lightbox + native regenerate on last reply,
// session switcher modal, clear confirmation modal, photo attachment, and IME-safe composer.
func HistoryScreen(cx *core.Scope, d *Deps) core.Node {
	draft := core.NewSignal(cx, "")
	composing := core.NewSignal(cx, false)
	pendingSend := core.NewSignal(cx, false)
	showSessions := core.NewSignal(cx, false)
	showClearConfirm := core.NewSignal(cx, false)
	localSessions := newAnySignal[[]appstate.LocalSessionSummary](cx, nil)
	inputRef := &core.Ref{}

	loadSessions := func() {
		go func() {
			list := d.Ctrl.SessionLog.ListSessions(40)
			cx.Post(func() { localSessions.Set(list) })
		}()
	}

	doSend := func() {
		text := strings.TrimSpace(draft.GetUntracked())
		if text == "" {
			return
		}
		// History screen defaults to text-only (suppressTTS=true), matching HistoryView.vue.
		// 预检或发送失败时保留输入草稿，仅成功后再清空未变更的草稿。
		go func() {
			if err := d.Ctrl.SendText(text, true); err == nil {
				cx.Post(func() {
					if !cx.Disposed() && strings.TrimSpace(draft.GetUntracked()) == text {
						draft.Set("")
					}
				})
			}
		}()
	}

	submitDraft := func() {
		if composing.GetUntracked() {
			pendingSend.Set(true)
			return
		}
		doSend()
	}

	pickPhoto := func() {
		cx.PickFiles(core.PickFilesOptions{Types: []string{"image/*"}}, func(files []core.File, err error) {
			if err != nil || len(files) == 0 {
				return
			}
			f := files[0]
			prompt := strings.TrimSpace(draft.GetUntracked())
			go func() {
				if f.Path != "" {
					if data, rErr := os.ReadFile(f.Path); rErr == nil {
						if sendErr := d.Ctrl.SendImage(data, prompt, true); sendErr == nil {
							cx.Post(func() {
								if !cx.Disposed() && strings.TrimSpace(draft.GetUntracked()) == prompt {
									draft.Set("")
								}
							})
						}
					}
				}
			}()
		})
	}

	header := core.View{
		Style: core.Style{
			Background:     theme.BgBar,
			BorderColor:    theme.Line,
			Borders:        core.Edges{Bottom: 1},
			PaddingEnv:     core.EnvEdges{Top: core.EnvSafeArea},
			Padding:        core.Symmetric(10, 12),
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			FlexShrink:     core.NoShrink,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					components.AmButtonSmall("←", components.ButtonGhost, d.Pop, "am-history-back"),
					components.AmStatusDot(func() wsclient.ConnectionState { return d.Snap.Get().Connection }),
					core.Text{
						ContentFunc: func() string {
							s := d.Snap.Get()
							if s.AwaitingReply && !s.Speaking {
								return "RINE · 思考中…"
							}
							if s.Speaking {
								return "RINE · 回复中…"
							}
							return "RINE · 牧瀬红莉栖"
						},
						Style: core.Style{
							Color:           theme.Gold,
							FontFamily:      theme.FontMono,
							FontSize:        13,
							FontWeight:      core.FontWeightSemibold,
							LetterSpacingEm: 0.1,
						},
					},
				},
			},
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
				Children: []core.Node{
					components.AmButtonSmall("会话", components.ButtonOutline, func() {
						loadSessions()
						showSessions.Set(true)
					}, "am-history-sessions-btn"),
					components.AmButtonSmall("档案", components.ButtonGhost, func() { d.Push("history-sessions") }, "am-history-archive"),
					components.AmButtonSmall("清空", components.ButtonDanger, func() { showClearConfirm.Set(true) }, "am-history-clear-btn"),
				},
			},
		},
	}

	// Message timeline
	timeline := core.Scroll{
		Style: core.Style{FlexGrow: 1, Width: core.Pct(100)},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Padding:   core.All(14),
					Direction: core.Column,
					Gap:       12,
				},
				Children: []core.Node{
					core.Show{
						When: func() bool { return len(d.Snap.Get().Messages) == 0 },
						Then: func(cx *core.Scope) core.Node {
							return components.AmEmpty("暂无对话记录", "在下方输入消息即可通过 RINE 与她文字交流（纯文字模式不播报语音）", "", nil)
						},
					},
					core.Each(
						func() []appstate.ChatMessage { return d.Snap.Get().Messages },
						func(m appstate.ChatMessage) string { return m.ID },
						func(cx *core.Scope, item func() appstate.ChatMessage, index func() int) core.Node {
							m := item()
							isUser := m.Role == "user"
							align := core.AlignStart
							bg := theme.BgWarm
							border := theme.LineGold
							if isUser {
								align = core.AlignEnd
								bg = theme.SurfaceCard
								border = theme.Line
							}
							ts := time.UnixMilli(m.At).Format("15:04")

							bubbleKids := []core.Node{}
							if len(m.ImageData) > 0 {
								imgBytes := m.ImageData
								bubbleKids = append(bubbleKids, core.Image{
									Source:     core.ImageSource{Data: imgBytes},
									ResizeMode: core.Cover,
									Style:      core.Style{Width: core.Pt(180), Height: core.Pt(140), CornerRadius: 4},
									OnPress:    func(core.PressEvent) { d.Ctrl.OpenLightbox(imgBytes, "") },
								})
							}
							if isUser {
								bubbleKids = append(bubbleKids, core.Text{
									ContentFunc: func() string { return item().Text },
									Style:       core.Style{Color: theme.TextHi, FontFamily: theme.FontSans, FontSize: 14},
								})
							} else {
								bubbleKids = append(bubbleKids, components.AmMarkdown(
									func() string { return item().Text },
									func(u string) { d.Ctrl.OpenLightbox(nil, u) },
								))
							}

							footerKids := []core.Node{
								core.Text{
									Content: ts,
									Style:   core.Style{Color: theme.Text3, FontFamily: theme.FontMono, FontSize: 10},
								},
							}
							if !isUser {
								footerKids = append(footerKids, core.Show{
									When: func() bool { return item().Failed },
									Then: func(cx *core.Scope) core.Node {
										return core.Text{
											Content: "回复中断",
											Style:   core.Style{Color: theme.Crimson, FontFamily: theme.FontMono, FontSize: 10},
										}
									},
								})
								footerKids = append(footerKids, core.Show{
									When: func() bool {
										msgs := d.Snap.Get().Messages
										return index() == len(msgs)-1 && !item().Pending
									},
									Then: func(cx *core.Scope) core.Node {
										return components.AmButtonSmall("重新生成", components.ButtonGhost, func() {
											go func() {
												_ = d.Ctrl.RegenerateLast(true)
											}()
										}, "am-history-regenerate")
									},
								})
							}
							bubbleKids = append(bubbleKids, core.View{
								Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
								Children: footerKids,
							})

							return core.View{
								Style: core.Style{
									Width:      core.Pct(100),
									Direction:  core.Column,
									AlignItems: align,
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											MaxWidth:     core.Pct(84),
											Background:   bg,
											BorderWidth:  1,
											BorderColor:  border,
											CornerRadius: 8,
											Padding:      core.Symmetric(10, 12),
											Direction:    core.Column,
											Gap:          6,
										},
										Children: bubbleKids,
									},
								},
							}
						},
					),
					core.Show{
						When: func() bool {
							s := d.Snap.Get()
							return s.AwaitingReply && !s.Speaking
						},
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								TestID: "am-history-thinking",
								Style: core.Style{
									Width:      core.Pct(100),
									Direction:  core.Column,
									AlignItems: core.AlignStart,
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Background:   theme.BgWarm,
											BorderWidth:  1,
											BorderColor:  theme.LineGold,
											CornerRadius: 8,
											Padding:      core.Symmetric(8, 12),
										},
										Children: []core.Node{
											core.Text{
												Content: "思考中…",
												Style: core.Style{
													Color:      theme.Gold,
													FontFamily: theme.FontMono,
													FontSize:   12,
												},
											},
										},
									},
								},
							}
						},
					},
					core.Show{
						When: func() bool { return strings.TrimSpace(d.Snap.Get().LastSendError) != "" },
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								TestID: "am-history-error",
								Style: core.Style{
									Width:        core.Pct(100),
									Background:   theme.CrimsonSoft,
									BorderWidth:  1,
									BorderColor:  theme.Crimson,
									CornerRadius: theme.RadiusCard,
									Padding:      core.Symmetric(8, 12),
								},
								Children: []core.Node{
									core.Text{
										ContentFunc: func() string { return "⚠ " + d.Snap.Get().LastSendError },
										Style: core.Style{
											Color:      theme.Crimson,
											FontFamily: theme.FontSans,
											FontSize:   12,
										},
									},
								},
							}
						},
					},
				},
			},
		},
	}

	// Bottom composer
	composer := core.View{
		TestID: "am-history-composer",
		OnLayout: func(b core.Bounds) {
			if d.SetToastInset != nil && b.Size.Height > 0 {
				d.SetToastInset(core.Points(b.Size.Height))
			}
		},
		Style: core.Style{
			Background:  theme.BgBar,
			BorderColor: theme.Line,
			Borders:     core.Edges{Top: 1},
			Padding:     core.Symmetric(10, 12),
			PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
			Direction:   core.Row,
			AlignItems:  core.AlignCenter,
			Gap:         8,
			FlexShrink:  core.NoShrink,
		},
		Children: []core.Node{
			components.AmButtonSmall("图", components.ButtonGhost, pickPhoto),
			core.Input{
				Ref:         inputRef,
				TestID:      "am-history-input",
				Placeholder: "发送 RINE 消息…",
				Value:       func() string { return draft.Get() },
				Style: core.Style{
					FlexGrow:         1,
					Background:       theme.Surface,
					BorderWidth:      1,
					BorderColor:      theme.Line,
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
				When: func() bool { return d.Snap.Get().AwaitingReply || d.Snap.Get().Speaking },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID: "am-history-stop",
						Role:   core.RoleButton,
						Style: core.Style{
							Background:     theme.CrimsonSoft,
							BorderWidth:    1,
							BorderColor:    theme.Crimson,
							CornerRadius:   theme.RadiusChip,
							Padding:        core.Symmetric(6, 12),
							JustifyContent: core.JustifyCenter,
							AlignItems:     core.AlignCenter,
						},
						OnPress: func(core.PressEvent) { d.Ctrl.Abort("user_stop") },
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string {
									s := d.Snap.Get()
									if s.AwaitingReply && !s.Speaking {
										return "思考中…"
									}
									return "停止"
								},
								Style: core.Style{
									Color:      theme.Crimson,
									FontFamily: theme.FontMono,
									FontSize:   12,
									FontWeight: core.FontWeightMedium,
								},
							},
						},
					}
				},
				Else: func(cx *core.Scope) core.Node {
					return components.AmButtonSmall("发送", components.ButtonPrimary, submitDraft, "am-history-send")
				},
			},
		},
	}

	// Session switcher sheet modal
	sessionsModal := core.Show{
		When: func() bool { return showSessions.Get() },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{
					Position:       core.Absolute,
					Top:            core.Pt(0),
					Left:           core.Pt(0),
					Right:          core.Pt(0),
					Bottom:         core.Pt(0),
					ZIndex:         9500,
					Background:     theme.OverlayBackdrop,
					JustifyContent: core.JustifyEnd,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Background:  theme.BgBar,
							BorderColor: theme.LineGold,
							Borders:     core.Edges{Top: 1},
							MaxHeight:   core.Pct(70),
							Padding:     core.All(16),
							PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
							Direction:   core.Column,
							Gap:         10,
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween, AlignItems: core.AlignCenter},
								Children: []core.Node{
									components.AmSectionTitle("切换会话"),
									core.View{
										Style: core.Style{Direction: core.Row, Gap: 8},
										Children: []core.Node{
											components.AmButtonSmall("+ 新会话", components.ButtonPrimary, func() {
												showSessions.Set(false)
												go func() { _ = d.Ctrl.NewSession(context.Background()) }()
											}),
											components.AmButtonSmall("关闭", components.ButtonGhost, func() { showSessions.Set(false) }),
										},
									},
								},
							},
							core.Scroll{
								Style: core.Style{FlexGrow: 1},
								Children: []core.Node{
									core.Each(
										func() []appstate.LocalSessionSummary { return localSessions.Get() },
										func(s appstate.LocalSessionSummary) string { return fmt.Sprintf("%s-%d", s.SessionID, s.At) },
										func(cx *core.Scope, item func() appstate.LocalSessionSummary, _ func() int) core.Node {
											s := item()
											title := s.Title
											if title == "" {
												title = "未命名会话"
											}
											return components.AmListRow(title, s.Preview, fmt.Sprintf("%d条", s.Count), func() {
												showSessions.Set(false)
												sid := s.SessionID
												go func() {
													entries := d.Ctrl.SessionLog.ReadRecent(200, 0, sid)
													msgs := make([]appstate.ChatMessage, 0, len(entries))
													for i, e := range entries {
														msgs = append(msgs, appstate.ChatMessage{
															ID:        fmt.Sprintf("sess-%d-%d", e.At, i),
															Role:      e.Role,
															Text:      e.Text,
															At:        e.At,
															SessionID: e.SessionID,
														})
													}
													_ = d.Ctrl.OpenSession(context.Background(), sid, msgs)
												}()
											})
										},
									),
								},
							},
						},
					},
				},
			}
		},
	}

	// Clear confirmation modal
	clearModal := core.Show{
		When: func() bool { return showClearConfirm.Get() },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{
					Position:       core.Absolute,
					Top:            core.Pt(0),
					Left:           core.Pt(0),
					Right:          core.Pt(0),
					Bottom:         core.Pt(0),
					ZIndex:         9500,
					Background:     theme.OverlayBackdrop,
					JustifyContent: core.JustifyCenter,
					AlignItems:     core.AlignCenter,
					Padding:        core.All(24),
				},
				Children: []core.Node{
					components.AmEmphasisCard(
						core.Text{Content: "清空本机对话记录？", Style: core.Style{Color: theme.Gold, FontSize: 15, FontWeight: core.FontWeightBold}},
						core.Text{Content: "将清空当前屏幕与本机归档日志，不影响「记忆」页中的常驻档案。", Style: core.Style{Color: theme.Text2, FontSize: 13}},
						core.View{
							Style: core.Style{Direction: core.Row, Gap: 10, JustifyContent: core.JustifyEnd},
							Children: []core.Node{
								components.AmButton("取消", components.ButtonGhost, func() { showClearConfirm.Set(false) }),
								components.AmButton("确认清空", components.ButtonDanger, func() {
									showClearConfirm.Set(false)
									d.Ctrl.ClearChat()
									d.Ctrl.Toast("已清空本机对话记录", "info")
								}, "am-history-clear-confirm"),
							},
						},
					),
				},
			}
		},
	}

	return core.View{
		TestID: "am-screen-history",
		Style: core.Style{
			Position:   core.Relative,
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Background: theme.Bg,
			Direction:  core.Column,
		},
		Children: []core.Node{header, timeline, composer, sessionsModal, clearModal},
	}
}
