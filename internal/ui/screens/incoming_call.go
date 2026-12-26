package screens

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// IncomingCallScreen implements /call (IncomingCallView.vue): golden radial call glow,
// breathing Amadeus wordmark, alarm/call source message card, connect/cancel buttons,
// and 60-second automatic hang-up fuse.
func IncomingCallScreen(cx *core.Scope, d *Deps) core.Node {
	stopTimeout := cx.AfterFunc(60*time.Second, func() {
		d.Ctrl.DismissIncomingCall()
		d.Pop()
	})
	cx.Cleanup(func() {
		if stopTimeout != nil {
			stopTimeout()
		}
	})

	answer := func() {
		d.Ctrl.DismissIncomingCall()
		d.Replace("voice")
	}
	decline := func() {
		d.Ctrl.DismissIncomingCall()
		d.Pop()
	}

	return core.View{
		TestID: "am-screen-call",
		Style: core.Style{
			Position:       core.Relative,
			Width:          core.Pct(100),
			Height:         core.Pct(100),
			Background:     theme.Bg,
			JustifyContent: core.JustifySpaceBetween,
			AlignItems:     core.AlignCenter,
			Padding:        core.Symmetric(48, 24),
			PaddingEnv:     core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea},
		},
		Children: []core.Node{
			core.Image{
				Source:     core.Src("asset:ui/call-glow.webp"),
				ResizeMode: core.Cover,
				Style: core.Style{
					Position: core.Absolute,
					Top:      core.Pt(0),
					Left:     core.Pt(0),
					Right:    core.Pt(0),
					Bottom:   core.Pt(0),
				},
			},
			core.View{
				Style: core.Style{Direction: core.Column, AlignItems: core.AlignCenter, Gap: 14},
				Children: []core.Node{
					core.Image{
						Source:     core.Src("asset:brand/wordmark.webp"),
						ResizeMode: core.Contain,
						Style:      core.Style{Width: core.Pt(190), Height: core.Pt(130)},
					},
					core.Text{
						Content: "MAKISE KURISU · INCOMING CALL",
						Style: core.Style{
							Color:           theme.Gold,
							FontFamily:      theme.FontMono,
							FontSize:        12,
							LetterSpacingEm: 0.22,
						},
					},
				},
			},
			components.AmEmphasisCard(
				core.Text{
					ContentFunc: func() string {
						if call := d.Snap.Get().IncomingCall; call != nil && call.Source != "" {
							return "来源：" + call.Source
						}
						return "Amadeus 主动来电"
					},
					Style: core.Style{Color: theme.GoldDim, FontFamily: theme.FontMono, FontSize: 12},
				},
				core.Text{
					ContentFunc: func() string {
						if call := d.Snap.Get().IncomingCall; call != nil && call.Message != "" {
							return call.Message
						}
						return "喂？在吗？接一下电话。"
					},
					Style: core.Style{Color: theme.TextHi, FontFamily: theme.FontSans, FontSize: 16},
				},
			),
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					JustifyContent: core.JustifySpaceAround,
					Width:          core.Pct(100),
					Gap:            16,
				},
				Children: []core.Node{
					components.AmButton("挂断 CANCEL", components.ButtonDanger, decline, "am-call-cancel"),
					components.AmButton("接听 CONNECT", components.ButtonPrimary, answer, "am-call-connect"),
				},
			},
		},
	}
}
