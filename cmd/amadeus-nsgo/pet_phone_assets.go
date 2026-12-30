package main

import (
	_ "embed"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

// 命运石之门红色手机外框素材（美工交付，2x PNG：600×1040，约 76KB）。
// 屏幕开窗区域完全透明（alpha=0），供桌面透明桌宠、Android 悬浮窗可选红手机框
// 以及桌面小组件共享，无需在移动端重复打包对话宽框。
//
//go:embed assets/phone_frame.png
var petPhoneFramePNG []byte

const (
	// 立绘态手机逻辑尺寸（手机本体，不含桌面端右侧 34pt 的切换列）。
	petPhoneWidth  = core.Points(300)
	petPhoneHeight = core.Points(520)
	// 立绘态屏幕开窗（逻辑坐标，对应 assets/phone_frame.png 的 2x 素材）。
	petPhoneScreenX      = core.Points(16)
	petPhoneScreenY      = core.Points(48)
	petPhoneScreenW      = core.Points(268)
	petPhoneScreenH      = core.Points(420)
	petPhoneScreenRadius = core.Points(14)
)

var (
	petPhoneFrameOnce sync.Once
	petPhoneFrameSrc  core.ImageSource
)

// phoneFrameSource returns the cached 2x 立绘态 phone frame image source.
func phoneFrameSource() core.ImageSource {
	petPhoneFrameOnce.Do(func() {
		petPhoneFrameSrc = core.ImageSource{Data: petPhoneFramePNG}
	})
	return petPhoneFrameSrc
}
