package screens

import (
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// ToolsScreen implements /tools (ToolsView.vue):
// displays all registered client MCP tools grouped by capability, MCP live status badge,
// and deep links to capability pages and permission settings.
func ToolsScreen(cx *core.Scope, d *Deps) core.Node {
	defs := d.Ctrl.Tools.AllDefinitions()
	groupOrder := []string{"看她", "闹钟与提醒", "邮件与提醒", "看东西", "记住你", "这台设备", "敏感动作"}
	grouped := map[string][]appstate.ToolDefinition{}
	for _, t := range defs {
		g := t.Group
		if g == "" {
			g = "其他"
		}
		grouped[g] = append(grouped[g], t)
	}

	var sections []core.Node
	sections = append(sections,
		components.AmEmphasisCard(
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween},
				Children: []core.Node{
					core.Text{
						TestID: "am-tools-mcp-status",
						ContentFunc: func() string {
							if d.Snap.Get().MCPInitialized {
								return fmt.Sprintf("MCP 已握手 · 已授权 %d 项能力", len(d.Ctrl.Tools.List()))
							}
							return fmt.Sprintf("MCP 未连接 · 共 %d 项能力", len(defs))
						},
						Style: core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 12},
					},
					components.AmButtonSmall("授权管理", components.ButtonOutline, func() { d.Push("permissions") }),
				},
			},
			core.View{
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
				Children: []core.Node{
					components.AmButtonSmall("舞台设置", components.ButtonGhost, func() { d.Push("stage-settings") }),
					components.AmButtonSmall("闹钟", components.ButtonGhost, func() { d.Push("alarms") }),
					components.AmButtonSmall("视觉识图", components.ButtonGhost, func() { d.Push("vision") }),
					components.AmButtonSmall("记忆档案", components.ButtonGhost, func() { d.Push("memory") }),
					components.AmButtonSmall("本地提醒", components.ButtonGhost, func() { d.Push("reminders") }),
					components.AmButtonSmall("桌面系统", components.ButtonGhost, func() { d.Push("system") }),
				},
			},
		),
	)

	for _, g := range groupOrder {
		list := grouped[g]
		if len(list) == 0 {
			continue
		}
		sections = append(sections, components.AmSectionTitle(g))
		rows := make([]core.Node, 0, len(list))
		for _, tool := range list {
			t := tool
			tag := "已启用"
			if t.Permission != "" && !d.Ctrl.Prefs.PermissionAllowed(t.Permission) {
				tag = "未授权"
			} else if t.Confirm {
				tag = "需确认"
			}
			rows = append(rows, components.AmListRow(t.Name, t.Description, tag, func() {
				d.Push("permissions")
			}))
		}
		sections = append(sections, components.AmCard(rows...))
	}

	return components.PageShell("她能做的事 (MCP)", d.Pop,
		components.AmButtonSmall("权限", components.ButtonOutline, func() { d.Push("permissions") }),
		sections...,
	)
}
