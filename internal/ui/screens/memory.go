package screens

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// MemoryScreen implements /memory (MemoryView.vue):
// user.md (1200 chars) & notes.md (2000 chars) tabs, capacity bars, add/remove entries,
// full-text search, clear confirmation, live-synced with self.memory.* MCP tools.
func MemoryScreen(cx *core.Scope, d *Deps) core.Node {
	activeTab := core.NewSignal(cx, appstate.MemoryTargetUser)
	newEntry := core.NewSignal(cx, "")
	searchQuery := core.NewSignal(cx, "")
	rev := core.NewSignal(cx, 0)
	showClear := core.NewSignal(cx, false)

	unsub := d.Ctrl.Memory.OnChange(func() {
		if !cx.Disposed() {
			cx.Post(func() { rev.Set(rev.GetUntracked() + 1) })
		}
	})
	cx.Cleanup(unsub)

	entriesFn := func() []string {
		_ = rev.Get()
		q := strings.TrimSpace(searchQuery.Get())
		if q != "" {
			return d.Ctrl.Memory.Search(q)
		}
		return d.Ctrl.Memory.Entries(activeTab.Get())
	}

	add := func() {
		txt := strings.TrimSpace(newEntry.GetUntracked())
		if txt == "" {
			return
		}
		if err := d.Ctrl.Memory.AddEntry(activeTab.GetUntracked(), txt); err != nil {
			d.Ctrl.Toast(err.Error(), "error")
			return
		}
		newEntry.Set("")
		d.Ctrl.Toast("已记入"+appstate.MemoryLabel(activeTab.GetUntracked()), "success")
	}

	return components.PageShell("她的记忆", d.Pop,
		components.AmButtonSmall("清空", components.ButtonDanger, func() { showClear.Set(true) }, "am-mem-clear"),
		core.View{
			Style: core.Style{Direction: core.Row, Gap: 8},
			Children: []core.Node{
				components.AmButtonSmall("用户档案 (1200字)", components.ButtonOutline, func() { activeTab.Set(appstate.MemoryTargetUser) }, "am-mem-tab-user"),
				components.AmButtonSmall("她的笔记 (2000字)", components.ButtonOutline, func() { activeTab.Set(appstate.MemoryTargetNotes) }, "am-mem-tab-notes"),
			},
		},
		components.AmEmphasisCard(
			core.Text{
				ContentFunc: func() string {
					_ = rev.Get()
					t := activeTab.Get()
					u := d.Ctrl.Memory.Usage(t)
					return fmt.Sprintf("%s · %d / %d 字 (%d%%)", appstate.MemoryLabel(t), u.Used, u.Limit, u.Percent)
				},
				Style: core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 12},
			},
			core.View{
				Style: core.Style{Width: core.Pct(100), Height: core.Pt(6), Background: theme.Line, CornerRadius: 3, Overflow: core.Hidden},
				Children: []core.Node{
					core.View{
						StyleFunc: func() core.Style {
							_ = rev.Get()
							u := d.Ctrl.Memory.Usage(activeTab.Get())
							col := theme.Gold
							if u.Percent >= 90 {
								col = theme.Crimson
							}
							return core.Style{Width: core.Pct(float32(u.Percent)), Height: core.Pct(100), Background: col}
						},
					},
				},
			},
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 8},
				Children: []core.Node{
					core.Input{
						TestID:      "am-mem-add-input",
						Placeholder: "添加一条记忆…",
						Value:       func() string { return newEntry.Get() },
						OnChange:    func(v string) { newEntry.Set(v) },
						OnSubmit:    func(string) { add() },
						Style:       core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: 4, Color: theme.TextHi, FontSize: 14, Padding: core.Symmetric(9, 12)},
					},
					components.AmButtonSmall("添加", components.ButtonPrimary, add, "am-mem-add-btn"),
				},
			},
		),
		core.Input{
			TestID:      "am-mem-search",
			Placeholder: "全文检索全部记忆条目…",
			Value:       func() string { return searchQuery.Get() },
			OnChange:    func(v string) { searchQuery.Set(v) },
			Style:       theme.InputStyle(),
		},
		core.Show{
			When: func() bool { return showClear.Get() },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmphasisCard(
					core.Text{Content: "确定清空用户档案与她的笔记？此操作不可撤销。", Style: core.Style{Color: theme.Crimson, FontSize: 13}},
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 8},
						Children: []core.Node{
							components.AmButtonSmall("取消", components.ButtonGhost, func() { showClear.Set(false) }),
							components.AmButtonSmall("确认清空", components.ButtonDanger, func() {
								showClear.Set(false)
								if err := d.Ctrl.Memory.Clear(); err != nil {
									d.Ctrl.Toast(err.Error(), "error")
									return
								}
								d.Ctrl.Toast("已清空本机常驻记忆", "info")
							}),
						},
					},
				)
			},
		},
		components.AmCard(
			core.Show{
				When: func() bool { return len(entriesFn()) == 0 },
				Then: func(cx *core.Scope) core.Node {
					return components.AmEmpty("还没有记忆条目", "对话中红莉栖会自动记下重要信息，你也可以在上方手动添加。", "", nil)
				},
			},
			core.Each(
				entriesFn,
				func(line string) string { return line },
				func(cx *core.Scope, item func() string, _ func() int) core.Node {
					line := item()
					return core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Padding:        core.Symmetric(8, 2),
							BorderColor:    theme.Line,
							Borders:        core.Edges{Bottom: 1},
							Gap:            8,
						},
						Children: []core.Node{
							core.Text{Content: line, Style: core.Style{Color: theme.TextHi, FontSize: 13, FlexGrow: 1}},
							core.Show{
								When: func() bool { return strings.TrimSpace(searchQuery.Get()) == "" },
								Then: func(cx *core.Scope) core.Node {
									return components.AmButtonSmall("删除", components.ButtonDanger, func() {
										if err := d.Ctrl.Memory.RemoveEntry(activeTab.GetUntracked(), strings.TrimPrefix(line, "- ")); err != nil {
											d.Ctrl.Toast(err.Error(), "error")
										}
									})
								},
							},
						},
					}
				},
			),
		),
	)
}
