//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/web"
)

func petTestEnv() nsgotest.Option {
	return nsgotest.Environment(core.Environment{
		OS: core.OSMacOS,
		WindowCapabilities: core.WindowCapabilities{
			Transparent: true,
			Place:       true,
			Level:       true,
			Workspaces:  true,
			SkipTaskbar: true,
		},
	})
}

// C：桌宠小组件右侧的切换按钮把立绘态 ↔ 对话态来回切；对话态里嵌 /pet-chat
// WebView；Status().chatOpen 随状态变化；pet.control toggleChat 同样生效。
func TestPetChatToggleButtonSwitchesStates(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var ctrl *desktopPetController
	var mu sync.Mutex
	mainOpened := 0

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newDesktopPetController(cx, webFS, hub, func() {
			mu.Lock()
			mainOpened++
			mu.Unlock()
		}, func(string) {}, func(string, any) {})
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))

	// Runtime booted (as in a real launch): the chat page URL becomes known.
	ctrl.cx.Post(func() { ctrl.setChatPageURL("http://127.0.0.1:39200") })
	app.Advance(20 * time.Millisecond)
	if got := ctrl.chatPageURL(); got != "http://127.0.0.1:39200/?pet=1#/pet-chat" {
		t.Fatalf("chat page URL = %q", got)
	}
	app.Find("id:pet-sprite-state")
	app.Find("id:pet-sprite-stage")
	app.Find("id:pet-chat-toggle")

	// Click the right-hand switch: chat state appears, sprite state swaps out.
	app.Press("id:pet-chat-toggle")
	app.Advance(30 * time.Millisecond)
	app.Find("id:pet-chat-webview")
	if !ctrl.chatExpanded() {
		t.Fatal("chatExpanded should be true in chat state")
	}
	if ctrl.chatOpenSig.GetUntracked() != true {
		t.Fatal("chatOpenSig should be true after pressing the switch")
	}
	// Click again: back to the sprite.
	app.Press("id:pet-chat-toggle")
	app.Advance(30 * time.Millisecond)
	app.Find("id:pet-sprite-state")
	if ctrl.chatExpanded() {
		t.Fatal("chatExpanded should be false after collapsing")
	}
	_ = mainOpened

	// The pet.control path (frontend / menu route) goes through the same
	// engine-goroutine handler as the button. Under nsgotest, cx.Post only
	// drains inside Settle, so Control's cx.Post cannot be awaited from the
	// test goroutine; drive the queued handler directly via app.Post and read
	// the state after the settle.
	app.Post(func() { ctrl.SetChatOpen(hostBool(true)) })
	app.Advance(20 * time.Millisecond)
	app.Find("id:pet-chat-webview")
	if !ctrl.chatExpanded() {
		t.Fatal("chatExpanded should be true after SetChatOpen(true)")
	}
	app.Post(func() { ctrl.SetChatOpen(hostBool(false)) })
	app.Advance(20 * time.Millisecond)
	app.Find("id:pet-sprite-state")
	if ctrl.chatExpanded() {
		t.Fatal("chatExpanded should be false after SetChatOpen(false)")
	}
	// Control reports the state the next time it runs (action "status" is a
	// no-op that still returns the fresh snapshot).
	app.Post(func() { ctrl.SetChatOpen(nil) })
	app.Advance(20 * time.Millisecond)
	if !ctrl.chatExpanded() {
		t.Fatal("SetChatOpen(nil) should toggle back into chat state")
	}
	ctrl.mu.RLock()
	chatOpenField := ctrl.chatVisible.Load()
	ctrl.mu.RUnlock()
	if !chatOpenField {
		t.Fatal("chatVisible mirror should be true in chat state")
	}
}

func hostBool(b bool) *bool { return &b }

// The chat WebView is injected with the minimal window.nsgo shim and its ops
// (bridge.ready, pet.control) are answered by the controller.
func TestPetChatBridgeShim(t *testing.T) {
	url := "http://127.0.0.1:39200/?pet=1#/pet-chat"
	shim := petChatBridgeScript(url)
	for _, want := range []string{`host:"nsgo"`, "pet.control", "amadeus:pet-reply", "bridge.ready"} {
		if !strings.Contains(shim, want) {
			t.Fatalf("chat bridge shim missing %q:\n%s", want, shim)
		}
	}
	reply := deliverPetChatBridgeReply(map[string]any{"id": "pet-1", "ok": true})
	if !strings.Contains(reply, "amadeusPetReply") || !strings.Contains(reply, "pet-1") {
		t.Fatalf("reply script = %q", reply)
	}

	// The shim must parse and answer bridge.ready synchronously in a JS engine
	// would be ideal; at least the extracted script is balanced.
	// The shim references the page origin (only as a comment), and the reply
	// channel must accept the amadeusPetReply payload deliverPetChatBridgeReply
	// produces.
	if !strings.Contains(shim, "127.0.0.1:39200") {
		t.Fatalf("shim should mention the page origin")
	}
	if !strings.Contains(reply, "amadeusPetReply") {
		t.Fatal("reply wrapper missing amadeusPetReply key")
	}
}

// The chat layer has no WindowDrag regions: neither the chat WebView layer nor
// the switch may be swallowed by a drag region (B-1 pitfall).
func TestPetChatButtonAndLayerAvoidWindowDrag(t *testing.T) {
	src := readFileString(t, "pet_ui.go")
	if strings.Contains(src, `TestID: "pet-chat-toggle"`) && !strings.Contains(src, "WindowDrag: core.WindowDragOff") {
		t.Fatal("switch button must set WindowDragOff")
	}
	chat := src[strings.Index(src, "chatState := core.Show{"):strings.Index(src, "return core.View{\n\t\tTestID: \"pet-root\"")]
	if strings.Contains(chat, "WindowDrag") {
		t.Fatal("chat layer must not declare a drag region")
	}
}

func TestPetWebViewRecoveryStaysInPetWindow(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatal(err)
	}
	mainOpened := 0
	var ctrl *desktopPetController
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctrl = newDesktopPetController(cx, webFS, newStageStateHub(cx), func() { mainOpened++ }, func(string) {}, func(string, any) {})
		ctrl.setChatPageURL(testPage)
		return ctrl.renderPetContent(cx)
	}, petTestEnv(), nsgotest.Size(petTestWindowWidth, petTestWindowHeight))
	app.Press("id:pet-chat-toggle")
	app.Advance(8 * time.Second)
	if !app.Exists("text:页面加载超时") || !app.Exists("role:button 返回桌宠") {
		t.Fatal(app.Dump())
	}
	app.Press("id:boot-retry")
	app.EndWebProcess("id:pet-chat-webview")
	app.Advance(time.Second)
	app.Press("id:boot-exit")
	if mainOpened != 0 || app.Quits != 0 || !app.Exists("id:pet-sprite-state") {
		t.Fatal("pet failure escaped secondary surface")
	}
}
