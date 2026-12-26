package components

import (
	"math"
	"testing"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

func TestMain(m *testing.M) {
	nsgotest.Main(m)
}

func findToastStack(t *testing.T, root core.Node) core.View {
	t.Helper()
	container, ok := root.(core.View)
	if !ok {
		t.Fatalf("AmGlobalOverlays returned %T, want core.View", root)
	}
	for _, ch := range container.Children {
		if v, ok := ch.(core.View); ok && v.TestID == "am-toast-stack" {
			return v
		}
	}
	t.Fatal("missing am-toast-stack in AmGlobalOverlays")
	return core.View{}
}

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
	// 默认无 opts 时保持 96pt 底部偏移且不设置 Top。
	root := AmGlobalOverlays(
		func() appstate.AppSnapshot { return appstate.AppSnapshot{} },
		nil,
		nil,
		nil,
	)
	toastStack := findToastStack(t, root)
	if toastStack.Style.Bottom != core.Pt(96) {
		t.Fatalf("toastStack.Style.Bottom = %v, want 96pt", toastStack.Style.Bottom)
	}
	if toastStack.Style.Top != (core.Length{}) {
		t.Fatalf("toastStack.Style.Top should be unset so header is never obscured, got %v", toastStack.Style.Top)
	}
	if toastStack.StyleFunc == nil {
		t.Fatal("toastStack.StyleFunc should be non-nil for reactive bottom inset")
	}
	if st := toastStack.StyleFunc(); st.Bottom != core.Pt(96) || st.Top != (core.Length{}) {
		t.Fatalf("default StyleFunc() = (Bottom=%v, Top=%v), want (96pt, unset)", st.Bottom, st.Top)
	}

	// 传入 dock 高度 120pt（不含安全区）时，StyleFunc 计算为 130pt（120+10）且 Top 仍未设。
	withInset := AmGlobalOverlays(
		func() appstate.AppSnapshot { return appstate.AppSnapshot{} },
		nil,
		nil,
		nil,
		WithToastBottomInset(func() core.Points { return 120 }),
	)
	insetStack := findToastStack(t, withInset)
	if insetStack.StyleFunc == nil {
		t.Fatal("toastStack.StyleFunc should be non-nil when WithToastBottomInset is set")
	}
	st := insetStack.StyleFunc()
	if st.Bottom != core.Pt(130) {
		t.Fatalf("toastStack.StyleFunc().Bottom = %v, want 130pt", st.Bottom)
	}
	if st.Top != (core.Length{}) {
		t.Fatalf("toastStack.StyleFunc().Top should be unset, got %v", st.Top)
	}
	if st.PointerEvents != core.PointerEventsBoxNone {
		t.Fatalf("toastStack PointerEvents = %v, want BoxNone", st.PointerEvents)
	}
	if st.PaddingEnv.Bottom != core.EnvSafeArea {
		t.Fatalf("toastStack PaddingEnv.Bottom = %v, want EnvSafeArea", st.PaddingEnv.Bottom)
	}
}

func TestAmGlobalOverlaysToastBottomInset(t *testing.T) {
	// 1. 纯函数边界：nil / 0 / 负值回退 96pt；含安全区的上报值（>34）先减去安全区上限再 +10pt。
	if got := toastBottomOffset(nil); got != 96 {
		t.Fatalf("toastBottomOffset(nil) = %v, want 96", got)
	}
	if got := toastBottomOffset(func() core.Points { return 0 }); got != 96 {
		t.Fatalf("toastBottomOffset(0) = %v, want 96", got)
	}
	if got := toastBottomOffset(func() core.Points { return -10 }); got != 96 {
		t.Fatalf("toastBottomOffset(-10) = %v, want 96", got)
	}
	// 上报值不含安全区：inset + 10pt。
	if got := toastBottomOffset(func() core.Points { return 20 }); got != 30 {
		t.Fatalf("toastBottomOffset(20) = %v, want 30", got)
	}
	if got := toastBottomOffset(func() core.Points { return 120 }); got != 130 {
		t.Fatalf("toastBottomOffset(120) = %v, want 130", got)
	}
	if got := toastBottomOffset(func() core.Points { return 150 }); got != 160 {
		t.Fatalf("toastBottomOffset(150) = %v, want 160", got)
	}

	// 2. 动态变化：无 opts 默认 96pt，传 WithToastBottomInset 后随信号实时更新布局几何。
	var insetSig *core.Signal[core.Points]
	var dismissedID uint64
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		insetSig = core.NewSignal(cx, core.Points(120))
		snap := appstate.AppSnapshot{
			Toasts: []appstate.ToastMessage{
				{ID: 7, Text: "已保存配置", Kind: "info"},
			},
		}
		return core.View{
			Style: core.Style{
				Position: core.Relative,
				Width:    core.Pct(100),
				Height:   core.Pct(100),
			},
			Children: []core.Node{
				AmGlobalOverlays(
					func() appstate.AppSnapshot { return snap },
					nil,
					nil,
					func(id uint64) { dismissedID = id },
					WithToastBottomInset(func() core.Points { return insetSig.Get() }),
				),
			},
		}
	}, nsgotest.Size(430, 800))

	checkBottomEdge := func(wantBottomOffset float64) {
		t.Helper()
		stack := app.Find("id:am-toast-stack")
		if stack == nil {
			t.Fatal("missing rendered id:am-toast-stack")
		}
		b := stack.Bounds()
		gotBottomEdge := float64(b.Origin.Y + b.Size.Height)
		wantBottomEdge := 800.0 - wantBottomOffset
		if math.Abs(gotBottomEdge-wantBottomEdge) > 1.5 {
			t.Fatalf("am-toast-stack bottom edge = %.1f (bounds=%+v), want %.1f (bottom offset=%.1f)",
				gotBottomEdge, b, wantBottomEdge, wantBottomOffset)
		}
		if b.Origin.Y <= 0 {
			t.Fatalf("am-toast-stack top should remain below header, got Y=%v", b.Origin.Y)
		}
	}

	// 初始 dock=120pt → Bottom=130pt，底边落在 800-130=670（位于 120pt dock 顶边 680 上方 10pt）。
	checkBottomEdge(130)

	// 更新 dock 高度为 150pt → Bottom=160pt，底边上移至 640。
	app.Post(func() { insetSig.Set(150) })
	app.Settle()
	checkBottomEdge(160)

	// 切换至无 dock 页面（inset=0）→ 回退默认 96pt，底边在 704。
	app.Post(func() { insetSig.Set(0) })
	app.Settle()
	checkBottomEdge(96)

	// 验证单条 toast 点击仍可触发 onDismissToast 关闭。
	app.Press("id:am-toast")
	if dismissedID != 7 {
		t.Fatalf("dismissed toast id = %d, want 7", dismissedID)
	}
}

func TestAmToggleChipFuncLabelUpdates(t *testing.T) {
	label := "上行音频: PCM"
	active := false
	pressed := 0

	node := AmToggleChipFunc(
		func() string { return label },
		func() bool { return active },
		func() { pressed++ },
		"am-test-chip",
	)
	v, ok := node.(core.View)
	if !ok {
		t.Fatalf("AmToggleChipFunc returned %T, want core.View", node)
	}
	if v.TestID != "am-test-chip" {
		t.Fatalf("chip TestID = %q, want am-test-chip", v.TestID)
	}
	if len(v.Children) != 1 {
		t.Fatalf("chip Children len = %d, want 1", len(v.Children))
	}
	txt, ok := v.Children[0].(core.Text)
	if !ok {
		t.Fatalf("chip child = %T, want core.Text", v.Children[0])
	}
	if txt.ContentFunc == nil {
		t.Fatal("AmToggleChipFunc child Text.ContentFunc should be non-nil")
	}

	// 初始文案与未选中样式
	if got := txt.ContentFunc(); got != "上行音频: PCM" {
		t.Fatalf("initial label = %q, want 上行音频: PCM", got)
	}
	if got := v.StyleFunc().BorderColor; got != theme.Line {
		t.Fatalf("inactive BorderColor = %v, want theme.Line", got)
	}
	if got := txt.StyleFunc().Color; got != theme.Text2 {
		t.Fatalf("inactive text Color = %v, want theme.Text2", got)
	}

	// 动态切换文案与激活态
	label = "上行音频: OPUS"
	active = true
	if got := txt.ContentFunc(); got != "上行音频: OPUS" {
		t.Fatalf("updated label = %q, want 上行音频: OPUS", got)
	}
	if got := v.StyleFunc().BorderColor; got != theme.Gold {
		t.Fatalf("active BorderColor = %v, want theme.Gold", got)
	}
	if got := txt.StyleFunc().Color; got != theme.Gold {
		t.Fatalf("active text Color = %v, want theme.Gold", got)
	}

	// 验证点击回调与静态包装 AmToggleChip
	v.OnPress(core.PressEvent{})
	if pressed != 1 {
		t.Fatalf("onPress count = %d, want 1", pressed)
	}
	staticNode := AmToggleChip("白天", func() bool { return true }, nil, "am-static-chip")
	sv, ok := staticNode.(core.View)
	if !ok || len(sv.Children) != 1 {
		t.Fatalf("AmToggleChip returned unexpected node %#v", staticNode)
	}
	stxt, ok := sv.Children[0].(core.Text)
	if !ok || stxt.ContentFunc == nil || stxt.ContentFunc() != "白天" {
		t.Fatalf("AmToggleChip child text mismatch: %#v", sv.Children[0])
	}
}
