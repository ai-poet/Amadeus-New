//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"bytes"
	"math"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/web"
)

// 测试用整窗尺寸（untyped constants so nsgotest.Size accepts them）：
// 立绘态 300+34 × 520，对话态 380+34 × 520。
const (
	petTestWindowWidth     = 334
	petTestWindowHeight    = 520
	petTestChatWindowWidth = 414
)

func petTestPhoneNear(t *testing.T, label string, got, want float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > 1 {
		t.Fatalf("%s = %v, want %v (±1)", label, got, want)
	}
}

func TestPetPhoneFrameAndScreenLayout(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	// 整窗 = 手机 300 + 切换列 34；内容层 pet-layer 恰好 300×520。
	layer := app.Find("id:pet-layer")
	petTestPhoneNear(t, "pet-layer width", float32(layer.Bounds().Size.Width), 300)
	petTestPhoneNear(t, "pet-layer height", float32(layer.Bounds().Size.Height), 520)
	app.Find("id:pet-sprite-state")
	app.Find("id:pet-phone")
	screen := app.Find("id:pet-phone-screen")
	petTestPhoneNear(t, "screen x", float32(screen.Bounds().Origin.X), 16)
	petTestPhoneNear(t, "screen y", float32(screen.Bounds().Origin.Y), 48)
	petTestPhoneNear(t, "screen width", float32(screen.Bounds().Size.Width), 268)
	petTestPhoneNear(t, "screen height", float32(screen.Bounds().Size.Height), 420)

	// 手机外框节点存在，使用内嵌 phone_frame.png，并铺满手机逻辑尺寸。
	frame := app.Find("id:pet-phone-frame")
	if len(frame.Image.Source.Data) == 0 {
		t.Fatal("pet-phone-frame image source is empty")
	}
	if len(frame.Image.Source.Data) != len(petPhoneFramePNG) {
		t.Fatalf("pet-phone-frame source bytes = %d, want embedded phone_frame.png (%d)", len(frame.Image.Source.Data), len(petPhoneFramePNG))
	}
	if frame.Image.ResizeMode != core.Contain {
		t.Fatalf("pet-phone-frame ResizeMode = %v, want Contain", frame.Image.ResizeMode)
	}
	petTestPhoneNear(t, "frame x", float32(frame.Bounds().Origin.X), 0)
	petTestPhoneNear(t, "frame y", float32(frame.Bounds().Origin.Y), 0)
	petTestPhoneNear(t, "frame width", float32(frame.Bounds().Size.Width), 300)
	petTestPhoneNear(t, "frame height", float32(frame.Bounds().Size.Height), 520)

	// 机身拖拽区：四条透明 WindowDragOn 条带围绕屏幕开窗。
	for _, id := range []string{
		"pet-phone-frame-drag-top",
		"pet-phone-frame-drag-bottom",
		"pet-phone-frame-drag-left",
		"pet-phone-frame-drag-right",
	} {
		strip := app.Find("id:" + id)
		if strip.Props.WindowDrag != core.WindowDragOn {
			t.Fatalf("%s WindowDrag = %v, want WindowDragOn", id, strip.Props.WindowDrag)
		}
	}

	// 立绘铺满屏幕内宽（268-8=260 方形）并贴在屏幕底部。
	sprite := app.Find("id:pet-sprite-stage")
	petTestPhoneNear(t, "sprite width", float32(sprite.Bounds().Size.Width), 260)
	petTestPhoneNear(t, "sprite height", float32(sprite.Bounds().Size.Height), 260)
	if bottom := float32(sprite.Bounds().Origin.Y + sprite.Bounds().Size.Height); math.Abs(float64(bottom-(48+420-8))) > 2 {
		t.Fatalf("sprite bottom = %v, want near screen bottom padding (460)", bottom)
	}
	if sprite.Bounds().Origin.X < screen.Bounds().Origin.X || sprite.Bounds().Origin.X+sprite.Bounds().Size.Width > screen.Bounds().Origin.X+screen.Bounds().Size.Width+1 {
		t.Fatalf("sprite bounds %+v escape screen bounds %+v", sprite.Bounds(), screen.Bounds())
	}

	// hover 提示居中贴在屏幕底部（不超出屏幕）。
	app.Hover("id:pet-sprite-stage")
	app.Advance(20 * time.Millisecond)
	hint := app.Find("id:pet-hover-hint")
	hintCenter := hint.Bounds().Origin.X + hint.Bounds().Size.Width/2
	screenCenter := screen.Bounds().Origin.X + screen.Bounds().Size.Width/2
	if math.Abs(float64(hintCenter-screenCenter)) > 2 {
		t.Fatalf("hover hint center = %v, want screen center %v (hint %+v, screen %+v)", hintCenter, screenCenter, hint.Bounds(), screen.Bounds())
	}
	if hint.Bounds().Origin.X < screen.Bounds().Origin.X-1 ||
		hint.Bounds().Origin.X+hint.Bounds().Size.Width > screen.Bounds().Origin.X+screen.Bounds().Size.Width+1 {
		t.Fatalf("hover hint bounds %+v escape screen bounds %+v", hint.Bounds(), screen.Bounds())
	}

	// 快捷输入胶囊仍在屏内（不挤爆）：点立绘弹出，左右不越过屏幕。
	app.Press("id:pet-sprite-stage")
	app.Advance(20 * time.Millisecond)
	capsule := app.Find("id:pet-quick-capsule")
	if capsule.Bounds().Origin.X < screen.Bounds().Origin.X-1 ||
		capsule.Bounds().Origin.X+capsule.Bounds().Size.Width > screen.Bounds().Origin.X+screen.Bounds().Size.Width+1 {
		t.Fatalf("quick capsule bounds %+v escape screen bounds %+v", capsule.Bounds(), screen.Bounds())
	}
	app.Find("id:pet-quick-input")
	app.Find("id:pet-send-btn")
	app.Find("id:pet-open-main-btn")

	// 气泡显示在屏幕内，宽度不超过屏幕。
	app.Post(func() { ctrl.showLocalBubble("El Psy Kongroo!", 4*time.Second) })
	app.Advance(20 * time.Millisecond)
	bubble := app.Find("id:pet-bubble")
	if bubble.Bounds().Origin.X < screen.Bounds().Origin.X-1 ||
		bubble.Bounds().Origin.X+bubble.Bounds().Size.Width > screen.Bounds().Origin.X+screen.Bounds().Size.Width+1 {
		t.Fatalf("bubble bounds %+v escape screen bounds %+v", bubble.Bounds(), screen.Bounds())
	}
	app.Find("text:El Psy Kongroo!")
}

func TestPetPhoneScreenScalesWithPetScale(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	// scale 1.25：窗口 300*1.25+34 = 409，高 520*1.25 = 650；
	// 屏幕 Left 16*1.25 = 20，Top 48*1.25 = 60，Width 268*1.25 = 335，Height 420*1.25 = 525。
	if w, h := petScaledWindowSize(1.25); w != 409 || h != 650 {
		t.Fatalf("petScaledWindowSize(1.25) = (%v, %v), want (409, 650)", w, h)
	}
	app.Post(func() { ctrl.scaleSig.Set(1.25) })
	app.Resize(409, 650)
	app.Advance(20 * time.Millisecond)

	screen := app.Find("id:pet-phone-screen")
	petTestPhoneNear(t, "scaled screen x", float32(screen.Bounds().Origin.X), 20)
	petTestPhoneNear(t, "scaled screen y", float32(screen.Bounds().Origin.Y), 60)
	petTestPhoneNear(t, "scaled screen width", float32(screen.Bounds().Size.Width), 335)
	petTestPhoneNear(t, "scaled screen height", float32(screen.Bounds().Size.Height), 525)

	frame := app.Find("id:pet-phone-frame")
	petTestPhoneNear(t, "scaled frame width", float32(frame.Bounds().Size.Width), 375)
	petTestPhoneNear(t, "scaled frame height", float32(frame.Bounds().Size.Height), 650)

	sprite := app.Find("id:pet-sprite-stage")
	petTestPhoneNear(t, "scaled sprite width", float32(sprite.Bounds().Size.Width), 325)
	petTestPhoneNear(t, "scaled sprite height", float32(sprite.Bounds().Size.Height), 325)

	// 机身拖拽条带也随 scale 缩放：顶部 48*1.25=60，左/右 16*1.25=20，底部 52*1.25=65。
	top := app.Find("id:pet-phone-frame-drag-top")
	petTestPhoneNear(t, "scaled drag-top height", float32(top.Bounds().Size.Height), 60)
	left := app.Find("id:pet-phone-frame-drag-left")
	petTestPhoneNear(t, "scaled drag-left width", float32(left.Bounds().Size.Width), 20)
	petTestPhoneNear(t, "scaled drag-left height", float32(left.Bounds().Size.Height), 525)
	bottom := app.Find("id:pet-phone-frame-drag-bottom")
	petTestPhoneNear(t, "scaled drag-bottom height", float32(bottom.Bounds().Size.Height), 65)
	right := app.Find("id:pet-phone-frame-drag-right")
	petTestPhoneNear(t, "scaled drag-right width", float32(right.Bounds().Size.Width), 20)
}

func TestPetChatPhoneFrameAndLayout(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	ctrl.cx.Post(func() { ctrl.setChatPageURL("http://127.0.0.1:39200") })
	app.Advance(20 * time.Millisecond)
	app.Press("id:pet-chat-toggle")
	// 对话态整窗扩宽到 380+34=414（高 520）。
	app.Resize(petTestChatWindowWidth, petTestWindowHeight)
	app.Advance(30 * time.Millisecond)

	phone := app.Find("id:pet-chat-phone")
	petTestPhoneNear(t, "chat phone width", float32(phone.Bounds().Size.Width), 380)
	petTestPhoneNear(t, "chat phone height", float32(phone.Bounds().Size.Height), 520)
	screen := app.Find("id:pet-chat-screen")
	petTestPhoneNear(t, "chat screen x", float32(screen.Bounds().Origin.X), 16)
	petTestPhoneNear(t, "chat screen y", float32(screen.Bounds().Origin.Y), 48)
	petTestPhoneNear(t, "chat screen width", float32(screen.Bounds().Size.Width), 348)
	petTestPhoneNear(t, "chat screen height", float32(screen.Bounds().Size.Height), 420)

	frame := app.Find("id:pet-chat-phone-frame")
	if !bytes.Equal(frame.Image.Source.Data, petChatPhoneFramePNG) {
		t.Fatalf("pet-chat-phone-frame source bytes = %d, want embedded phone_frame_chat.png (%d)", len(frame.Image.Source.Data), len(petChatPhoneFramePNG))
	}
	if bytes.Equal(frame.Image.Source.Data, petPhoneFramePNG) {
		t.Fatal("chat phone frame must use phone_frame_chat.png, not the sprite-state frame")
	}
	petTestPhoneNear(t, "chat frame width", float32(frame.Bounds().Size.Width), 380)
	petTestPhoneNear(t, "chat frame height", float32(frame.Bounds().Size.Height), 520)

	webview := app.Find("id:pet-chat-webview")
	petTestPhoneNear(t, "webview width", float32(webview.Bounds().Size.Width), 348)
	petTestPhoneNear(t, "webview height", float32(webview.Bounds().Size.Height), 420)
	if webview.Bounds().Origin.X < screen.Bounds().Origin.X-1 || webview.Bounds().Origin.Y < screen.Bounds().Origin.Y-1 {
		t.Fatalf("webview bounds %+v escape chat screen %+v", webview.Bounds(), screen.Bounds())
	}
	// 对话态外框无 WindowDrag 区域（B-1：不能吞掉 WebView 的点击）。
	if frame.Props.WindowDrag == core.WindowDragOn {
		t.Fatal("chat phone frame must not be a window drag region")
	}

	// 切回立绘态：窗口缩回 334×520，手机框回到 300×520。
	app.Press("id:pet-chat-toggle")
	app.Resize(petTestWindowWidth, petTestWindowHeight)
	app.Advance(30 * time.Millisecond)
	app.Find("id:pet-phone")
	if app.Exists("id:pet-chat-phone") {
		t.Fatal("pet-chat-phone should unmount in sprite state")
	}
}

func TestPetPhoneDimensionsMatchWindowConstants(t *testing.T) {
	if petBaseWidth != 334 {
		t.Fatalf("petBaseWidth = %v, want 334 (手机 300 + 切换列 34)", petBaseWidth)
	}
	if petBaseHeight != 520 {
		t.Fatalf("petBaseHeight = %v, want 520", petBaseHeight)
	}
	if petChatWidth != 414 {
		t.Fatalf("petChatWidth = %v, want 414 (对话手机 380 + 切换列 34)", petChatWidth)
	}
	if petChatHeight != 520 {
		t.Fatalf("petChatHeight = %v, want 520", petChatHeight)
	}
	if w, h := petScaledWindowSize(1); w != 334 || h != 520 {
		t.Fatalf("petScaledWindowSize(1) = (%v, %v), want (334, 520)", w, h)
	}
	if w, h := petScaledWindowSize(0.5); w != 184 || h != 260 {
		t.Fatalf("petScaledWindowSize(0.5) = (%v, %v), want (184, 260)", w, h)
	}
	if got := petSpriteRenderSize(1); got != 260 {
		t.Fatalf("petSpriteRenderSize(1) = %v, want 260", got)
	}
	if got := petSpriteRenderSize(1.25); got != 325 {
		t.Fatalf("petSpriteRenderSize(1.25) = %v, want 325", got)
	}
}

func TestPetPhoneHeadlessRenderDoesNotPanic(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl := newDesktopPetController(cx, webFS, hub, func() {}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))
	app.Find("id:pet-phone")
	app.Find("id:pet-phone-screen")
	app.Find("id:pet-phone-frame")
	app.Press("id:pet-sprite-stage")
	app.Advance(20 * time.Millisecond)
	app.Find("id:pet-quick-capsule")
}
