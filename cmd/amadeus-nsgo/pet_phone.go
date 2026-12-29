//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	_ "embed"
	"math"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

// 命运石之门红色手机外框素材（美工交付，2x PNG：600×1040 / 760×1040）。
// 屏幕开窗区域完全透明（alpha=0），立绘 / 气泡 / 快捷输入与对话 WebView 从窗口透出，
// 手机机身的圆角遮住屏幕内容溢出。
//
//go:embed assets/phone_frame.png
var petPhoneFramePNG []byte

//go:embed assets/phone_frame_chat.png
var petChatPhoneFramePNG []byte

const (
	// 立绘态手机逻辑尺寸（手机本体，不含右侧 34pt 的切换列）。
	petPhoneWidth  = core.Points(300)
	petPhoneHeight = core.Points(520)
	// 立绘态屏幕开窗（逻辑坐标，对应 assets/phone_frame.png 的 2x 素材）。
	petPhoneScreenX      = core.Points(16)
	petPhoneScreenY      = core.Points(48)
	petPhoneScreenW      = core.Points(268)
	petPhoneScreenH      = core.Points(420)
	petPhoneScreenRadius = core.Points(14)

	// 对话态加宽手机（chat 屏幕开窗的 x/y/h/radius 与立绘态一致）。
	petChatPhoneWidth   = core.Points(380)
	petChatPhoneHeight  = core.Points(520)
	petChatPhoneScreenW = core.Points(348)
)

var (
	petPhoneFrameOnce     sync.Once
	petPhoneFrameSrc      core.ImageSource
	petChatPhoneFrameOnce sync.Once
	petChatPhoneFrameSrc  core.ImageSource
)

// phoneFrameSource returns the cached 2x 立绘态 phone frame image source.
func phoneFrameSource() core.ImageSource {
	petPhoneFrameOnce.Do(func() {
		petPhoneFrameSrc = core.ImageSource{Data: petPhoneFramePNG}
	})
	return petPhoneFrameSrc
}

// chatPhoneFrameSource returns the cached 2x 对话态 wide phone frame image source.
func chatPhoneFrameSource() core.ImageSource {
	petChatPhoneFrameOnce.Do(func() {
		petChatPhoneFrameSrc = core.ImageSource{Data: petChatPhoneFramePNG}
	})
	return petChatPhoneFrameSrc
}

// petScreenScale returns the normalized pet scale used by the phone screen
// layout (1.0 when the controller or its scale signal is unavailable).
func (c *desktopPetController) petScreenScale() core.Points {
	if c == nil || c.scaleSig == nil {
		return core.Points(1)
	}
	return core.Points(normalizePetScale(c.scaleSig.Get()))
}

// petSpriteRenderSize is the logical side of the square sprite stage at scale:
// it fills the phone screen's inner width (screen width minus 4pt side paddings).
// Sprite mouth offsets are normalized to the sprite box, so they multiply by
// this rendered size rather than the old 236pt constant.
func petSpriteRenderSize(scale core.Points) core.Points {
	s := core.Points(normalizePetScale(float32(scale)))
	return core.Points(math.Round(float64(petPhoneScreenW-8) * float64(s)))
}

// phoneFrameNodes builds the topmost phone bezel layer for a phone box of
// frameWidth×frameHeight whose transparent screen window sits at
// (screenX, screenY) and is screenW×screenH.
//
// The bezel image is drawn above the screen content so its rounded screen
// cutout hides any overflow, but it is pointer-transparent: a full-window
// overlay that takes the pointer would swallow clicks meant for the sprite,
// the quick capsule, the context menu or the chat WebView beneath its
// transparent window. When draggable is true, four transparent WindowDragOn
// strips over the phone body (top / bottom / left / right of the screen
// window) let the user drag the phone by its body; the screen area keeps its
// own buttons with WindowDragOff and the sprite stage keeps its drag/press
// behaviour.
func phoneFrameNodes(
	testID string,
	source func() core.ImageSource,
	frameWidth, frameHeight, screenX, screenY, screenW, screenH core.Points,
	scale func() core.Points,
	draggable bool,
	contextMenu func(core.ContextMenuEvent),
) []core.Node {
	frame := core.Image{
		TestID:       testID,
		SourceFunc:   source,
		ResizeMode:   core.Contain,
		HitTestAlpha: 0.05,
		Style: core.Style{
			Position:      core.Absolute,
			Top:           core.Pt(0),
			Left:          core.Pt(0),
			Width:         core.Pct(100),
			Height:        core.Pct(100),
			PointerEvents: core.PointerEventsNone,
		},
	}
	nodes := []core.Node{frame}
	if !draggable {
		return nodes
	}
	dragStrip := func(id string, style func(s core.Points) core.Style) core.Node {
		return core.View{
			TestID: id,
			Desktop: core.DesktopViewProps{
				WindowDrag: core.WindowDragOn,
			},
			OnContextMenu: contextMenu,
			StyleFunc: func() core.Style {
				s := core.Points(1)
				if scale != nil {
					s = scale()
				}
				if s <= 0 {
					s = 1
				}
				st := style(s)
				st.Position = core.Absolute
				return st
			},
		}
	}
	rightW := frameWidth - screenX - screenW
	bottomH := frameHeight - screenY - screenH
	nodes = append(nodes,
		dragStrip(testID+"-drag-top", func(s core.Points) core.Style {
			return core.Style{Top: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), Height: core.Pt(screenY * s)}
		}),
		dragStrip(testID+"-drag-bottom", func(s core.Points) core.Style {
			return core.Style{Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), Height: core.Pt(bottomH * s)}
		}),
		dragStrip(testID+"-drag-left", func(s core.Points) core.Style {
			return core.Style{Top: core.Pt(screenY * s), Left: core.Pt(0), Width: core.Pt(screenX * s), Height: core.Pt(screenH * s)}
		}),
		dragStrip(testID+"-drag-right", func(s core.Points) core.Style {
			return core.Style{Top: core.Pt(screenY * s), Right: core.Pt(0), Width: core.Pt(rightW * s), Height: core.Pt(screenH * s)}
		}),
	)
	return nodes
}
