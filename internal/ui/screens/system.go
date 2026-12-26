package screens

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// SystemScreen implements /system (SystemView.vue):
// desktop host capabilities (MCP, Reminders, P3-P1 ScreenCapture, P3-P2 InputControl)
// plus fail-safe invalid-config warning preserving all P3-P0 safety invariants.
func SystemScreen(cx *core.Scope, d *Deps) core.Node {
	capsSig := core.NewSignal(cx, config.DefaultSystemCapabilities())
	invalidSig := core.NewSignal(cx, false)
	problemSig := core.NewSignal(cx, "")
	hasDesktop := d.Ctrl.Desktop != nil && d.Ctrl.Desktop.GetCapabilities != nil

	reload := func() {
		if !hasDesktop {
			return
		}
		caps, inv, prob := d.Ctrl.Desktop.GetCapabilities()
		capsSig.Set(caps)
		invalidSig.Set(inv)
		problemSig.Set(prob)
	}
	reload()

	updateCaps := func(fn func(*config.SystemCapabilities)) {
		if !hasDesktop || d.Ctrl.Desktop.SetCapabilities == nil {
			return
		}
		next := capsSig.GetUntracked()
		fn(&next)
		if err := d.Ctrl.Desktop.SetCapabilities(next); err != nil {
			d.Ctrl.Toast("保存系统能力配置失败: "+err.Error(), "error")
			return
		}
		reload()
		d.Ctrl.Toast("系统能力配置已更新", "success")
	}

	plat := "mobile"
	if d.Ctrl.Desktop != nil && d.Ctrl.Desktop.PlatformName != "" {
		plat = d.Ctrl.Desktop.PlatformName
	}

	return components.PageShell("桌面系统能力", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, reload),
		components.AmEmphasisCard(
			core.Text{Content: "运行宿主平台：" + plat, Style: core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 13}},
			core.Show{
				When: func() bool { return invalidSig.Get() },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: func() string {
							return "⚠ 本地配置文件损坏（fail-safe 保护已触发，所有开关已安全关闭，请修复 ~/.amadeus/config.json 后重启）：" + problemSig.Get()
						},
						Style: core.Style{Color: theme.Crimson, FontSize: 12},
					}
				},
			},
			core.Show{
				When: func() bool { return !hasDesktop },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						Content: "移动端无本地桌面托盘与系统扩展宿主，系统权限请在「权限与授权」页管理。",
						Style:   core.Style{Color: theme.Text2, FontSize: 12},
					}
				},
			},
		),
		core.Show{
			When: func() bool { return hasDesktop },
			Then: func(cx *core.Scope) core.Node {
				return components.AmCard(
					components.AmSwitchRow("内置 MCP 服务", "在本地直连模式下向模型暴露本机工具", func() bool { return capsSig.Get().MCP.Enabled }, func(on bool) {
						updateCaps(func(c *config.SystemCapabilities) { c.MCP.Enabled = on })
					}),
					components.AmSwitchRow("本地定时提醒 (Reminders)", "启用本机提醒调度与漏推补发", func() bool { return capsSig.Get().Reminders.Enabled }, func(on bool) {
						updateCaps(func(c *config.SystemCapabilities) { c.Reminders.Enabled = on })
					}),
					components.AmSwitchRow("屏幕查看能力 (P3-P1)", "允许模型在授权下读取桌面画面", func() bool { return capsSig.Get().ScreenCapture.Enabled }, func(on bool) {
						updateCaps(func(c *config.SystemCapabilities) { c.ScreenCapture.Enabled = on })
					}),
					components.AmSwitchRow("输入控制能力 (P3-P2)", "允许模型在授权下模拟桌面键鼠输入", func() bool { return capsSig.Get().InputControl.Enabled }, func(on bool) {
						updateCaps(func(c *config.SystemCapabilities) { c.InputControl.Enabled = on })
					}),
					components.AmListRow("打开本地提醒管理", "查看或新建桌面端定时提醒", "", func() { d.Push("reminders") }),
				)
			},
		},
	)
}
