package theme

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// Exact Amadeus design tokens measured from amadeus-system/src/app/styles/tokens.css.
var (
	Bg          = core.RGB(0x000000)
	BgBar       = core.RGB(0x0A0A0A)
	BgWarm      = core.RGB(0x151310)
	Surface     = core.RGB(0x121212)
	SurfaceCard = core.RGB(0x1A1A1A)
	Line        = core.RGB(0x2A2A2A)
	LineGold    = core.RGB(0x3A3524)

	Gold    = core.RGB(0xFFD700)
	GoldHi  = core.RGB(0xFFE455)
	GoldLo  = core.RGB(0xC9A227)
	GoldDim = core.RGB(0xD4AF37)
	Amber   = core.RGB(0xFFC412)

	Teal    = core.RGB(0x03D5B7)
	Crimson = core.RGB(0xDC143C)

	Text   = core.RGB(0xEBEBEB)
	TextHi = core.RGB(0xFFFFFF)
	Text2  = core.RGB(0x8A8578)
	Text3  = core.RGB(0x565244)

	OverlayBackdrop = core.RGBA(0x000000, 0.78)
	HUDGlass        = core.RGBA(0x0A0A0A, 0.82)
	GoldSoft        = core.RGBA(0xFFD700, 0.14)
	TealSoft        = core.RGBA(0x03D5B7, 0.14)
	CrimsonSoft     = core.RGBA(0xDC143C, 0.16)
)

const (
	FontMono = "JetBrains Mono, SF Mono, Menlo, Consolas, monospace"
	FontSans = "Noto Sans SC, PingFang SC, HarmonyOS Sans SC, system-ui, sans-serif"

	RadiusBadge  = core.Points(2)
	RadiusCard   = core.Points(4)
	RadiusChip   = core.Points(14)
	RadiusSwitch = core.Points(11)
	RadiusPill   = core.Points(22)

	HeightInput = core.Points(44)
	HeightBtn   = core.Points(46)
)

// Apply configures the fixed dark-gold Amadeus theme and cross-platform ui.SetAdapt.
func Apply(cx *core.Scope) {
	if cx == nil {
		return
	}
	ui.SetAdapt(cx, ui.Adapt{
		Touch:   ui.TouchAuto,
		Compact: ui.CompactAuto,
		System:  ui.SystemAuto,
	})
}

func CardStyle() core.Style {
	return core.Style{
		Background:   SurfaceCard,
		BorderWidth:  1,
		BorderColor:  Line,
		CornerRadius: RadiusCard,
		Padding:      core.All(14),
	}
}

func EmphasisCardStyle() core.Style {
	return core.Style{
		Background:   BgWarm,
		BorderWidth:  1,
		BorderColor:  LineGold,
		CornerRadius: RadiusCard,
		Padding:      core.All(16),
	}
}

func InputStyle() core.Style {
	return core.Style{
		Background:       Surface,
		BorderWidth:      1,
		BorderColor:      Line,
		CornerRadius:     RadiusCard,
		Color:            TextHi,
		PlaceholderColor: Text3,
		FontFamily:       FontSans,
		FontSize:         14,
		Padding:          core.Symmetric(10, 12),
		MinHeight:        core.Pt(HeightInput),
	}
}
