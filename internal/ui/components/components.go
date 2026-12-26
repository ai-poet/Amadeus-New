package components

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// ButtonVariant selects Amadeus visual emphasis.
type ButtonVariant int

const (
	ButtonPrimary ButtonVariant = iota
	ButtonOutline
	ButtonGhost
	ButtonDanger
)

// AmButton renders an Amadeus-styled touch/mouse button.
func AmButton(label string, variant ButtonVariant, onPress func(), testID ...string) core.Node {
	return AmButtonFunc(func() string { return label }, variant, onPress, testID...)
}

// AmButtonFunc renders an Amadeus-styled touch/mouse button with a reactive label.
func AmButtonFunc(label func() string, variant ButtonVariant, onPress func(), testID ...string) core.Node {
	bg := theme.Gold
	fg := theme.BgBar
	border := theme.Gold
	var bw core.Points = 1

	switch variant {
	case ButtonOutline:
		bg = theme.Surface
		fg = theme.Gold
		border = theme.LineGold
	case ButtonGhost:
		bg = core.Transparent
		fg = theme.Text
		border = core.Transparent
		bw = 0
	case ButtonDanger:
		bg = theme.CrimsonSoft
		fg = theme.Crimson
		border = theme.Crimson
	}

	tid := ""
	if len(testID) > 0 {
		tid = testID[0]
	}

	return core.View{
		TestID: tid,
		Role:   core.RoleButton,
		Style: core.Style{
			Background:     bg,
			BorderWidth:    bw,
			BorderColor:    border,
			CornerRadius:   theme.RadiusCard,
			MinHeight:      core.Pt(theme.HeightBtn),
			Padding:        core.Symmetric(10, 16),
			JustifyContent: core.JustifyCenter,
			AlignItems:     core.AlignCenter,
		},
		OnPress: func(core.PressEvent) {
			if onPress != nil {
				onPress()
			}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: label,
				Style: core.Style{
					Color:           fg,
					FontFamily:      theme.FontMono,
					FontSize:        13,
					FontWeight:      core.FontWeightSemibold,
					LetterSpacingEm: 0.14,
				},
			},
		},
	}
}

// AmButtonSmall renders a compact chip/action button for toolbars and list rows.
func AmButtonSmall(label string, variant ButtonVariant, onPress func(), testID ...string) core.Node {
	return AmButtonSmallFunc(func() string { return label }, variant, onPress, testID...)
}

// AmButtonSmallFunc renders a compact chip/action button with a reactive label.
func AmButtonSmallFunc(label func() string, variant ButtonVariant, onPress func(), testID ...string) core.Node {
	bg := theme.GoldSoft
	fg := theme.Gold
	border := theme.LineGold
	switch variant {
	case ButtonPrimary:
		bg = theme.Gold
		fg = theme.BgBar
		border = theme.Gold
	case ButtonDanger:
		bg = theme.CrimsonSoft
		fg = theme.Crimson
		border = theme.Crimson
	case ButtonGhost:
		bg = theme.SurfaceCard
		fg = theme.Text
		border = theme.Line
	}
	tid := ""
	if len(testID) > 0 {
		tid = testID[0]
	}
	return core.View{
		TestID: tid,
		Role:   core.RoleButton,
		Style: core.Style{
			Background:     bg,
			BorderWidth:    1,
			BorderColor:    border,
			CornerRadius:   theme.RadiusChip,
			Padding:        core.Symmetric(6, 12),
			JustifyContent: core.JustifyCenter,
			AlignItems:     core.AlignCenter,
		},
		OnPress: func(core.PressEvent) {
			if onPress != nil {
				onPress()
			}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: label,
				Style: core.Style{
					Color:      fg,
					FontFamily: theme.FontMono,
					FontSize:   12,
					FontWeight: core.FontWeightMedium,
				},
			},
		},
	}
}

// AmToggleChip 渲染紧凑型切换标签按钮，选中态金色高亮响应式跟随 active()。
func AmToggleChip(label string, active func() bool, onPress func(), testID ...string) core.Node {
	return AmToggleChipFunc(func() string { return label }, active, onPress, testID...)
}

// AmToggleChipFunc 渲染带响应式文本标签的紧凑型切换按钮，文案与选中态高亮均随信号更新。
func AmToggleChipFunc(label func() string, active func() bool, onPress func(), testID ...string) core.Node {
	tid := ""
	if len(testID) > 0 {
		tid = testID[0]
	}
	return core.View{
		TestID: tid,
		Role:   core.RoleButton,
		StyleFunc: func() core.Style {
			bg := theme.SurfaceCard
			border := theme.Line
			if active != nil && active() {
				bg = theme.GoldSoft
				border = theme.Gold
			}
			return core.Style{
				Background:     bg,
				BorderWidth:    1,
				BorderColor:    border,
				CornerRadius:   theme.RadiusChip,
				Padding:        core.Symmetric(6, 12),
				JustifyContent: core.JustifyCenter,
				AlignItems:     core.AlignCenter,
			}
		},
		OnPress: func(core.PressEvent) {
			if onPress != nil {
				onPress()
			}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: label,
				StyleFunc: func() core.Style {
					fg := theme.Text2
					if active != nil && active() {
						fg = theme.Gold
					}
					return core.Style{
						Color:      fg,
						FontFamily: theme.FontMono,
						FontSize:   12,
						FontWeight: core.FontWeightMedium,
					}
				},
			},
		},
	}
}

// AmModal renders a centered/floating modal overlay with dimmed backdrop and title header.
// Pressing the backdrop invokes onClose; callers can block closing while a save is in progress.
func AmModal(
	open func() bool,
	title string,
	onClose func(),
	closeDisabled func() bool,
	testID string,
	children ...core.Node,
) core.Node {
	return core.Show{
		When: open,
		Then: func(cx *core.Scope) core.Node {
			panelKids := make([]core.Node, 0, len(children)+1)
			panelKids = append(panelKids, core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Padding:        core.Edges{Bottom: 10},
					BorderColor:    theme.Line,
					Borders:        core.Edges{Bottom: 1},
				},
				Children: []core.Node{
					core.Text{
						Content: title,
						Style: core.Style{
							Color:           theme.Gold,
							FontFamily:      theme.FontMono,
							FontSize:        13,
							FontWeight:      core.FontWeightSemibold,
							LetterSpacingEm: 0.16,
						},
					},
					core.View{
						TestID: testID + "-close",
						Role:   core.RoleButton,
						StyleFunc: func() core.Style {
							op := core.Alpha(1)
							if closeDisabled != nil && closeDisabled() {
								op = core.Alpha(0.4)
							}
							return core.Style{
								Background:     theme.SurfaceCard,
								BorderWidth:    1,
								BorderColor:    theme.Line,
								CornerRadius:   theme.RadiusChip,
								Padding:        core.Symmetric(4, 10),
								Opacity:        op,
								JustifyContent: core.JustifyCenter,
								AlignItems:     core.AlignCenter,
							}
						},
						OnPress: func(core.PressEvent) {
							if closeDisabled != nil && closeDisabled() {
								return
							}
							if onClose != nil {
								onClose()
							}
						},
						Children: []core.Node{
							core.Text{
								Content: "✕",
								Style: core.Style{
									Color:      theme.Text2,
									FontFamily: theme.FontMono,
									FontSize:   12,
								},
							},
						},
					},
				},
			})
			panelKids = append(panelKids, children...)

			return core.View{
				TestID: testID,
				Style: core.Style{
					Position:       core.Absolute,
					Top:            core.Pt(0),
					Left:           core.Pt(0),
					Right:          core.Pt(0),
					Bottom:         core.Pt(0),
					ZIndex:         9500,
					JustifyContent: core.JustifyCenter,
					AlignItems:     core.AlignCenter,
					Padding:        core.All(24),
				},
				Children: []core.Node{
					core.View{
						TestID: testID + "-backdrop",
						Style: core.Style{
							Position:   core.Absolute,
							Top:        core.Pt(0),
							Left:       core.Pt(0),
							Right:      core.Pt(0),
							Bottom:     core.Pt(0),
							Background: theme.OverlayBackdrop,
						},
						OnPress: func(core.PressEvent) {
							if closeDisabled != nil && closeDisabled() {
								return
							}
							if onClose != nil {
								onClose()
							}
						},
					},
					core.View{
						TestID: testID + "-panel",
						Style: core.Style{
							Width:        core.Pt(268),
							Background:   theme.BgBar,
							BorderWidth:  1,
							BorderColor:  theme.LineGold,
							CornerRadius: theme.RadiusCard,
							Padding:      core.All(16),
							Direction:    core.Column,
							Gap:          10,
						},
						Children: panelKids,
					},
				},
			}
		},
	}
}

// PageHeader renders the dark-gold navigation bar with safe-area top inset.
func PageHeader(title string, onBack func(), right core.Node) core.Node {
	left := core.Node(core.View{Style: core.Style{Width: core.Pt(56)}})
	if onBack != nil {
		left = AmButtonSmall("← 返回", ButtonGhost, onBack, "am-header-back")
	}
	rightNode := right
	if rightNode == nil {
		rightNode = core.View{Style: core.Style{Width: core.Pt(56)}}
	}
	return core.View{
		Style: core.Style{
			Background:     theme.BgBar,
			BorderColor:    theme.Line,
			Borders:        core.Edges{Bottom: 1},
			PaddingEnv:     core.EnvEdges{Top: core.EnvSafeArea},
			Padding:        core.Symmetric(10, 14),
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			FlexShrink:     core.NoShrink,
		},
		Children: []core.Node{
			left,
			core.Text{
				Content: strings.ToUpper(title),
				Style: core.Style{
					Color:           theme.Gold,
					FontFamily:      theme.FontMono,
					FontSize:        14,
					FontWeight:      core.FontWeightSemibold,
					LetterSpacingEm: 0.16,
				},
			},
			rightNode,
		},
	}
}

// PageShell wraps a scrollable vertical content column in pure black background + safe bottom inset.
func PageShell(title string, onBack func(), right core.Node, children ...core.Node) core.Node {
	return core.View{
		Style: core.Style{
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Background: theme.Bg,
			Direction:  core.Column,
		},
		Children: []core.Node{
			PageHeader(title, onBack, right),
			core.Scroll{
				Style: core.Style{
					FlexGrow: 1,
					Width:    core.Pct(100),
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Padding:    core.All(16),
							PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea},
							Gap:        14,
							Direction:  core.Column,
						},
						Children: children,
					},
				},
			},
		},
	}
}

// AmSectionTitle renders a gold-dim uppercase section header.
func AmSectionTitle(title string) core.Node {
	return core.Text{
		Content: strings.ToUpper(title),
		Style: core.Style{
			Color:           theme.GoldDim,
			FontFamily:      theme.FontMono,
			FontSize:        11,
			FontWeight:      core.FontWeightSemibold,
			LetterSpacingEm: 0.24,
			Margin:          core.Edges{Top: 6, Bottom: 2},
		},
	}
}

// AmCard wraps children in a standard #1a1a1a bordered card.
func AmCard(children ...core.Node) core.Node {
	st := theme.CardStyle()
	st.Direction = core.Column
	st.Gap = 10
	return core.View{Style: st, Children: children}
}

// AmCardIf renders a standard #1a1a1a bordered card only when show() returns true,
// preventing blank gray card bars for empty lists.
func AmCardIf(show func() bool, testID string, children ...core.Node) core.Node {
	return core.Show{
		When: show,
		Then: func(cx *core.Scope) core.Node {
			st := theme.CardStyle()
			st.Direction = core.Column
			st.Gap = 10
			return core.View{TestID: testID, Style: st, Children: children}
		},
	}
}

// AmEmphasisCard wraps children in a gold-bordered warm card.
func AmEmphasisCard(children ...core.Node) core.Node {
	st := theme.EmphasisCardStyle()
	st.Direction = core.Column
	st.Gap = 10
	return core.View{Style: st, Children: children}
}

// AmBadge renders a tiny monospace status tag.
func AmBadge(text string, color core.Color, bg core.Color) core.Node {
	return core.View{
		Style: core.Style{
			Background:   bg,
			BorderWidth:  1,
			BorderColor:  color,
			CornerRadius: theme.RadiusBadge,
			Padding:      core.Symmetric(2, 7),
		},
		Children: []core.Node{
			core.Text{
				Content: text,
				Style: core.Style{
					Color:      color,
					FontFamily: theme.FontMono,
					FontSize:   11,
					FontWeight: core.FontWeightMedium,
				},
			},
		},
	}
}

// AmStatusDot renders a glowing connection status indicator dot.
func AmStatusDot(state func() wsclient.ConnectionState) core.Node {
	return core.View{
		StyleFunc: func() core.Style {
			c := theme.Text3
			switch state() {
			case wsclient.StateConnected:
				c = theme.Teal
			case wsclient.StateConnecting, wsclient.StateHandshaking, wsclient.StateReconnecting:
				c = theme.Gold
			case wsclient.StateFailed:
				c = theme.Crimson
			}
			return core.Style{
				Width:        core.Pt(8),
				Height:       core.Pt(8),
				CornerRadius: 4,
				Background:   c,
			}
		},
	}
}

// AmListRow renders a touch-friendly pressable row with title, subtitle, and trailing value/arrow.
func AmListRow(title, subtitle, trailing string, onPress func(), testID ...string) core.Node {
	tid := ""
	if len(testID) > 0 {
		tid = testID[0]
	}
	leftKids := []core.Node{
		core.Text{
			Content: title,
			Style: core.Style{
				Color:      theme.TextHi,
				FontFamily: theme.FontSans,
				FontSize:   14,
				FontWeight: core.FontWeightMedium,
			},
		},
	}
	if subtitle != "" {
		leftKids = append(leftKids, core.Text{
			Content: subtitle,
			Style: core.Style{
				Color:      theme.Text2,
				FontFamily: theme.FontSans,
				FontSize:   12,
			},
		})
	}
	rightKids := []core.Node{}
	if trailing != "" {
		rightKids = append(rightKids, core.Text{
			Content: trailing,
			Style: core.Style{
				Color:      theme.Amber,
				FontFamily: theme.FontMono,
				FontSize:   12,
			},
		})
	}
	if onPress != nil {
		rightKids = append(rightKids, core.Text{
			Content: "›",
			Style: core.Style{
				Color:    theme.Text3,
				FontSize: 18,
			},
		})
	}
	return core.View{
		TestID: tid,
		Role:   core.RoleButton,
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Padding:        core.Symmetric(10, 4),
			BorderColor:    theme.Line,
			Borders:        core.Edges{Bottom: 1},
			Gap:            10,
		},
		OnPress: func(core.PressEvent) {
			if onPress != nil {
				onPress()
			}
		},
		Children: []core.Node{
			core.View{
				Style:    core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
				Children: leftKids,
			},
			core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: rightKids,
			},
		},
	}
}

// AmListRowFunc renders a touch-friendly pressable row with a reactive trailing value.
func AmListRowFunc(title, subtitle string, trailing func() string, onPress func(), testID ...string) core.Node {
	tid := ""
	if len(testID) > 0 {
		tid = testID[0]
	}
	leftKids := []core.Node{
		core.Text{
			Content: title,
			Style: core.Style{
				Color:      theme.TextHi,
				FontFamily: theme.FontSans,
				FontSize:   14,
				FontWeight: core.FontWeightMedium,
			},
		},
	}
	if subtitle != "" {
		leftKids = append(leftKids, core.Text{
			Content: subtitle,
			Style: core.Style{
				Color:      theme.Text2,
				FontFamily: theme.FontSans,
				FontSize:   12,
			},
		})
	}
	rightKids := []core.Node{}
	if trailing != nil {
		rightKids = append(rightKids, core.Text{
			ContentFunc: trailing,
			Style: core.Style{
				Color:      theme.Amber,
				FontFamily: theme.FontMono,
				FontSize:   12,
			},
		})
	}
	if onPress != nil {
		rightKids = append(rightKids, core.Text{
			Content: "›",
			Style: core.Style{
				Color:    theme.Text3,
				FontSize: 18,
			},
		})
	}
	return core.View{
		TestID: tid,
		Role:   core.RoleButton,
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Padding:        core.Symmetric(10, 4),
			BorderColor:    theme.Line,
			Borders:        core.Edges{Bottom: 1},
			Gap:            10,
		},
		OnPress: func(core.PressEvent) {
			if onPress != nil {
				onPress()
			}
		},
		Children: []core.Node{
			core.View{
				Style:    core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
				Children: leftKids,
			},
			core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: rightKids,
			},
		},
	}
}

// AmSwitchRow renders a setting row with a reactive native ui.Switch.
func AmSwitchRow(title, subtitle string, checked func() bool, onChange func(bool), testID ...string) core.Node {
	tid := ""
	if len(testID) > 0 {
		tid = testID[0]
	}
	leftKids := []core.Node{
		core.Text{
			Content: title,
			Style: core.Style{
				Color:      theme.TextHi,
				FontFamily: theme.FontSans,
				FontSize:   14,
				FontWeight: core.FontWeightMedium,
			},
		},
	}
	if subtitle != "" {
		leftKids = append(leftKids, core.Text{
			Content: subtitle,
			Style: core.Style{
				Color:      theme.Text2,
				FontFamily: theme.FontSans,
				FontSize:   12,
			},
		})
	}
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Padding:        core.Symmetric(8, 2),
			BorderColor:    theme.Line,
			Borders:        core.Edges{Bottom: 1},
			Gap:            12,
		},
		Children: []core.Node{
			core.View{
				Style:    core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
				Children: leftKids,
			},
			ui.Switch{
				TestID:   tid,
				Label:    title,
				Checked:  checked,
				OnChange: onChange,
			},
		},
	}
}

// AmSwitchRowDisabled renders a muted, non-interactive setting row for unshipped/locked capabilities.
func AmSwitchRowDisabled(title, subtitle string, checked func() bool, testID ...string) core.Node {
	tid := ""
	if len(testID) > 0 {
		tid = testID[0]
	}
	leftKids := []core.Node{
		core.Text{
			Content: title,
			Style: core.Style{
				Color:      theme.Text2,
				FontFamily: theme.FontSans,
				FontSize:   14,
				FontWeight: core.FontWeightMedium,
			},
		},
	}
	if subtitle != "" {
		leftKids = append(leftKids, core.Text{
			Content: subtitle,
			Style: core.Style{
				Color:      theme.Text3,
				FontFamily: theme.FontSans,
				FontSize:   12,
			},
		})
	}
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Padding:        core.Symmetric(8, 2),
			BorderColor:    theme.Line,
			Borders:        core.Edges{Bottom: 1},
			Gap:            12,
			Opacity:        core.Alpha(0.7),
		},
		Children: []core.Node{
			core.View{
				Style:    core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
				Children: leftKids,
			},
			ui.Switch{
				TestID:   tid,
				Label:    title,
				Checked:  checked,
				Disabled: func() bool { return true },
			},
		},
	}
}

// AmEmpty renders a consistent Amadeus empty state with optional CTA.
func AmEmpty(title, subtitle, ctaLabel string, onCTA func()) core.Node {
	kids := []core.Node{
		core.Text{
			Content: title,
			Style: core.Style{
				Color:      theme.GoldDim,
				FontFamily: theme.FontMono,
				FontSize:   14,
				FontWeight: core.FontWeightSemibold,
			},
		},
	}
	if subtitle != "" {
		kids = append(kids, core.Text{
			Content: subtitle,
			Style: core.Style{
				Color:      theme.Text2,
				FontFamily: theme.FontSans,
				FontSize:   13,
				TextAlign:  core.TextAlignCenter,
			},
		})
	}
	if ctaLabel != "" && onCTA != nil {
		kids = append(kids, AmButtonSmall(ctaLabel, ButtonOutline, onCTA))
	}
	return core.View{
		Style: core.Style{
			Padding:        core.Symmetric(32, 20),
			Direction:      core.Column,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Gap:            10,
		},
		Children: kids,
	}
}

// AmMarkdown renders streaming or static Markdown text using NSGo base/textview.TextView.
func AmMarkdown(markdown func() string, onImagePress func(url string)) core.Node {
	return textview.TextView{
		MarkdownFunc: markdown,
		OpenLinks:    true,
		Selectable:   true,
		Options:      textview.Options{Streaming: true},
		StyleOf: func(part textview.Part) core.Style {
			switch part {
			case textview.PartLink:
				return core.Style{Color: theme.Gold}
			case textview.PartCode, textview.PartCodeBlock:
				return core.Style{
					Background:   theme.Surface,
					Color:        theme.Amber,
					FontFamily:   theme.FontMono,
					FontSize:     13,
					CornerRadius: 3,
				}
			default:
				return core.Style{
					Color:      theme.TextHi,
					FontFamily: theme.FontSans,
					FontSize:   14,
				}
			}
		},
		OnImagePress: func(img textview.Image) {
			if onImagePress != nil {
				onImagePress(img.Src)
			}
		},
	}
}

// NavDrawerItem describes a single destination in AmNavDrawer.
type NavDrawerItem struct {
	ID      string
	Title   string
	Sub     string
	OnPress func()
}

// AmNavDrawer renders the left slide-out navigation drawer (z=9000).
func AmNavDrawer(open func() bool, onClose func(), items []NavDrawerItem) core.Node {
	return core.Show{
		When: open,
		Then: func(cx *core.Scope) core.Node {
			rows := make([]core.Node, 0, len(items)+2)
			rows = append(rows,
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Padding:        core.Edges{Bottom: 12},
						BorderColor:    theme.LineGold,
						Borders:        core.Edges{Bottom: 1},
					},
					Children: []core.Node{
						core.Text{
							Content: "AMADEUS SYSTEM",
							Style: core.Style{
								Color:           theme.Gold,
								FontFamily:      theme.FontMono,
								FontSize:        14,
								FontWeight:      core.FontWeightBold,
								LetterSpacingEm: 0.2,
							},
						},
						AmButtonSmall("✕", ButtonGhost, onClose, "am-drawer-close"),
					},
				},
			)
			for _, it := range items {
				item := it
				rows = append(rows, AmListRow(item.Title, item.Sub, "", func() {
					onClose()
					if item.OnPress != nil {
						item.OnPress()
					}
				}, "am-nav-"+item.ID))
			}

			return core.View{
				TestID: "am-nav-drawer",
				Style: core.Style{
					Position:   core.Absolute,
					Top:        core.Pt(0),
					Left:       core.Pt(0),
					Right:      core.Pt(0),
					Bottom:     core.Pt(0),
					ZIndex:     9000,
					Direction:  core.Row,
					Background: theme.OverlayBackdrop,
				},
				Children: []core.Node{
					core.Scroll{
						Style: core.Style{
							Width:       core.Pt(276),
							Height:      core.Pct(100),
							Background:  theme.BgBar,
							BorderColor: theme.LineGold,
							Borders:     core.Edges{Right: 1},
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									Padding:    core.All(16),
									PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea},
									Direction:  core.Column,
									Gap:        6,
								},
								Children: rows,
							},
						},
					},
					core.View{
						Style: core.Style{FlexGrow: 1, Height: core.Pct(100)},
						OnPress: func(core.PressEvent) {
							onClose()
						},
					},
				},
			}
		},
	}
}

// AmOverlayOption 配置全局浮层的可选行为（如 Toast 底部避让距离）。
type AmOverlayOption func(*amOverlayConfig)

type amOverlayConfig struct {
	toastBottomInset func() core.Points
}

const (
	// defaultToastBottomOffset 为无底部遮挡页面（或未提供避让高度）时的默认 Toast 底部偏移。
	defaultToastBottomOffset core.Points = 96
	// toastDockGap 为 Toast 底边与页面底部 dock（如舞台 PTT 顶边）之间的留白间距。
	toastDockGap core.Points = 10
)

// WithToastBottomInset 配置当前页面底部 dock 高度（不含系统安全区）的响应式读取函数。
// Toast 容器的 Bottom 偏移按 dockHeight + 10pt 计算；若 fn 为 nil 或返回 <= 0，回退默认 96pt。
func WithToastBottomInset(fn func() core.Points) AmOverlayOption {
	return func(cfg *amOverlayConfig) {
		cfg.toastBottomInset = fn
	}
}

// toastBottomOffset 计算 Toast 容器的 Bottom 偏移（单位 pt）。
// toastStack 绝对定位贴底且 PaddingEnv.Bottom=SafeArea，故 toast 底边离屏幕底 = SafeArea + Bottom；
// 页面底部 dock（如舞台 PTT 所在底栏）贴底，其顶边离屏幕底 = dockHeight + SafeArea，
// 因此 Bottom = dockHeight(不含安全区) + 10pt 时 toast 底边恰好位于 dock 上方 10pt，有无安全区都成立。
// 页面上报的 inset 必须不含底部安全区（由 PaddingEnv.Bottom 负责安全区），否则会算两次。
func toastBottomOffset(inset func() core.Points) core.Points {
	if inset == nil {
		return defaultToastBottomOffset
	}
	// 注意：必须先读信号（调用 inset）再比较，保证 StyleFunc 在无 SafeArea 等场景下也订阅了该信号。
	v := inset()
	if v > 0 {
		return v + toastDockGap
	}
	return defaultToastBottomOffset
}

// AmGlobalOverlays renders ToolConfirmDialog (z=9998), ImageLightbox (z=9998), and ToastStack (z=9999).
func AmGlobalOverlays(
	snap func() appstate.AppSnapshot,
	onConfirm func(allow bool),
	onCloseLightbox func(),
	onDismissToast func(id uint64),
	opts ...AmOverlayOption,
) core.Node {
	var cfg amOverlayConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	confirmDialog := core.Show{
		When: func() bool { return snap().PendingConfirm != nil },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "am-tool-confirm-dialog",
				Style: core.Style{
					Position:       core.Absolute,
					Top:            core.Pt(0),
					Left:           core.Pt(0),
					Right:          core.Pt(0),
					Bottom:         core.Pt(0),
					ZIndex:         9998,
					Background:     theme.OverlayBackdrop,
					JustifyContent: core.JustifyCenter,
					AlignItems:     core.AlignCenter,
					Padding:        core.All(24),
				},
				Children: []core.Node{
					AmEmphasisCard(
						core.Text{
							Content: "敏感操作授权确认",
							Style: core.Style{
								Color:           theme.Gold,
								FontFamily:      theme.FontMono,
								FontSize:        15,
								FontWeight:      core.FontWeightBold,
								LetterSpacingEm: 0.14,
							},
						},
						core.Text{
							ContentFunc: func() string {
								if req := snap().PendingConfirm; req != nil {
									return fmt.Sprintf("工具：%s\n%s\n参数：%s", req.ToolName, req.Description, req.ArgsSummary)
								}
								return ""
							},
							Style: core.Style{
								Color:      theme.Text,
								FontFamily: theme.FontSans,
								FontSize:   13,
							},
						},
						core.View{
							Style: core.Style{Direction: core.Row, Gap: 12, JustifyContent: core.JustifyEnd},
							Children: []core.Node{
								AmButton("拒绝", ButtonDanger, func() { onConfirm(false) }, "am-confirm-deny"),
								AmButton("允许本次", ButtonPrimary, func() { onConfirm(true) }, "am-confirm-allow"),
							},
						},
					),
				},
			}
		},
	}

	lightbox := core.Show{
		When: func() bool {
			s := snap()
			return len(s.LightboxImage) > 0 || s.LightboxURL != ""
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "am-image-lightbox",
				Style: core.Style{
					Position:       core.Absolute,
					Top:            core.Pt(0),
					Left:           core.Pt(0),
					Right:          core.Pt(0),
					Bottom:         core.Pt(0),
					ZIndex:         9998,
					Background:     theme.OverlayBackdrop,
					JustifyContent: core.JustifyCenter,
					AlignItems:     core.AlignCenter,
					Padding:        core.All(16),
				},
				OnPress: func(core.PressEvent) { onCloseLightbox() },
				Children: []core.Node{
					core.Image{
						SourceFunc: func() core.ImageSource {
							s := snap()
							if len(s.LightboxImage) > 0 {
								return core.ImageSource{Data: s.LightboxImage}
							}
							return core.Src(s.LightboxURL)
						},
						ResizeMode: core.Contain,
						Style: core.Style{
							Width:  core.Pct(95),
							Height: core.Pct(85),
						},
					},
				},
			}
		},
	}

	baseToastStyle := core.Style{
		Position:      core.Absolute,
		Bottom:        core.Pt(defaultToastBottomOffset),
		Left:          core.Pt(16),
		Right:         core.Pt(16),
		ZIndex:        9999,
		PaddingEnv:    core.EnvEdges{Bottom: core.EnvSafeArea},
		Direction:     core.Column,
		AlignItems:    core.AlignCenter,
		Gap:           8,
		PointerEvents: core.PointerEventsBoxNone,
	}

	// toastStack 通过 StyleFunc 响应页面底部 dock 高度变化（如舞台 PTT 区域）：
	// 关键几何：toast 底边离屏幕底 = SafeArea + Bottom；dock 绝对定位贴底，其顶边离屏幕底 = dockHeight + SafeArea，
	// 因此底部安全区相消：只要 Bottom = dockHeight(不含安全区) + 10pt，toast 底边就落在 dock(dock 内 PTT 等控件) 上方 10pt，
	// 有/无 SafeArea 都成立。若上报值已包含安全区（如 flex 底部条带 b.Size.Height 含 PaddingEnv），
	// 页面在 OnLayout 中会减去 SafeArea 后上报，安全区统一由 PaddingEnv.Bottom 补齐，避免被算两次。
	// PointerEventsBoxNone 仅让父容器穿透点击，单条 toast 仍保留 OnPress 点击关闭。
	toastStack := core.View{
		TestID: "am-toast-stack",
		Style:  baseToastStyle,
		StyleFunc: func() core.Style {
			st := baseToastStyle
			st.Bottom = core.Pt(toastBottomOffset(cfg.toastBottomInset))
			return st
		},
		Children: []core.Node{
			core.Each(
				func() []appstate.ToastMessage { return snap().Toasts },
				func(t appstate.ToastMessage) uint64 { return t.ID },
				func(cx *core.Scope, item func() appstate.ToastMessage, _ func() int) core.Node {
					t := item()
					border := theme.LineGold
					textCol := theme.Gold
					switch t.Kind {
					case "error":
						border = theme.Crimson
						textCol = theme.Crimson
					case "success":
						border = theme.Teal
						textCol = theme.Teal
					}
					return core.View{
						TestID: "am-toast",
						Style: core.Style{
							Width:        core.Pct(100),
							MaxWidth:     core.Pt(398),
							Background:   theme.BgBar,
							BorderWidth:  1,
							BorderColor:  border,
							CornerRadius: theme.RadiusCard,
							Padding:      core.Symmetric(10, 14),
						},
						OnPress: func(core.PressEvent) {
							if onDismissToast != nil {
								onDismissToast(t.ID)
							}
						},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string { return item().Text },
								Style: core.Style{
									Color:      textCol,
									FontFamily: theme.FontSans,
									FontSize:   13,
								},
							},
						},
					}
				},
			),
		},
	}

	return core.View{
		Style: core.Style{
			Position:      core.Absolute,
			Top:           core.Pt(0),
			Left:          core.Pt(0),
			Right:         core.Pt(0),
			Bottom:        core.Pt(0),
			PointerEvents: core.PointerEventsBoxNone,
		},
		Children: []core.Node{confirmDialog, lightbox, toastStack},
	}
}
