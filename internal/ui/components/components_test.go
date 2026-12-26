package components

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
)

func TestAmCardIf(t *testing.T) {
	visible := false
	node := AmCardIf(func() bool { return visible }, "am-test-card", core.Text{Content: "row"})
	show, ok := node.(core.Show)
	if !ok {
		t.Fatalf("AmCardIf returned %T, want core.Show", node)
	}
	if show.When() {
		t.Fatal("expected show.When() == false initially")
	}
	visible = true
	if !show.When() {
		t.Fatal("expected show.When() == true after toggle")
	}
	built := show.Then(nil)
	v, ok := built.(core.View)
	if !ok {
		t.Fatalf("AmCardIf.Then returned %T, want core.View", built)
	}
	if v.TestID != "am-test-card" {
		t.Fatalf("card TestID = %q, want am-test-card", v.TestID)
	}
	if len(v.Children) != 1 {
		t.Fatalf("card Children len = %d, want 1", len(v.Children))
	}
}

func TestAmGlobalOverlaysToastStackAtBottom(t *testing.T) {
	root := AmGlobalOverlays(
		func() appstate.AppSnapshot { return appstate.AppSnapshot{} },
		nil,
		nil,
		nil,
	)
	container, ok := root.(core.View)
	if !ok {
		t.Fatalf("AmGlobalOverlays returned %T, want core.View", root)
	}
	var toastStack *core.View
	for _, ch := range container.Children {
		if v, ok := ch.(core.View); ok && v.TestID == "am-toast-stack" {
			cp := v
			toastStack = &cp
			break
		}
	}
	if toastStack == nil {
		t.Fatal("missing am-toast-stack in AmGlobalOverlays")
	}
	if toastStack.Style.Bottom != core.Pt(96) {
		t.Fatalf("toastStack.Style.Bottom = %v, want 96pt", toastStack.Style.Bottom)
	}
	if toastStack.Style.Top != (core.Length{}) {
		t.Fatalf("toastStack.Style.Top should be unset so header is never obscured, got %v", toastStack.Style.Top)
	}
}
