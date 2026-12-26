package screens

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// ProfileScreen implements /me (ProfileView.vue): user header, 3-column numeric dashboard
// (credits / subscription status / days left), secondary feature navigation, and billing/settings links.
func ProfileScreen(cx *core.Scope, d *Deps) core.Node {
	credits := core.NewSignal(cx, 0.0)
	subLabel := core.NewSignal(cx, "未订阅")
	subEnd := core.NewSignal(cx, "—")

	refresh := func() {
		if !d.Ctrl.Auth.IsLoggedIn() {
			return
		}
		go func() {
			_, _ = d.Ctrl.Auth.FetchUserInfo(context.Background())
			if ci, err := d.Ctrl.API.CreditInfo(context.Background()); err == nil && ci != nil {
				cx.Post(func() { credits.Set(ci.AvailableCredits) })
			}
			if sub, err := d.Ctrl.API.SubscriptionInfo(context.Background()); err == nil {
				cx.Post(func() {
					if sub != nil && sub.Active {
						name := sub.PlanName
						if name == "" {
							name = "会员有效"
						}
						subLabel.Set(name)
						if sub.CurrentPeriodEnd != "" {
							subEnd.Set(sub.CurrentPeriodEnd)
						}
					} else {
						subLabel.Set("未订阅")
						subEnd.Set("—")
					}
				})
			}
		}()
	}
	refresh()

	metricBox := func(label string, valFn func() string, onTap func()) core.Node {
		return core.View{
			Role:    core.RoleButton,
			Style:   core.Style{FlexGrow: 1, Background: theme.SurfaceCard, BorderWidth: 1, BorderColor: theme.LineGold, CornerRadius: 4, Padding: core.Symmetric(12, 8), Direction: core.Column, AlignItems: core.AlignCenter, Gap: 4},
			OnPress: func(core.PressEvent) {
				if onTap != nil {
					onTap()
				}
			},
			Children: []core.Node{
				core.Text{ContentFunc: valFn, Style: core.Style{Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 16, FontWeight: core.FontWeightBold}},
				core.Text{Content: label, Style: core.Style{Color: theme.Text2, FontSize: 11}},
			},
		}
	}

	_ = cloudapi.CreditInfo{}
	return components.PageShell("我的", d.Pop,
		components.AmButtonSmall("菜单", components.ButtonGhost, d.OpenDrawer),
		components.AmEmphasisCard(
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 12},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Column, Gap: 4, FlexGrow: 1},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string {
									if !d.Snap.Get().LoggedIn {
										return "未登录（访客模式）"
									}
									if u := d.Ctrl.Auth.User(); u != nil {
										if u.Nickname != "" {
											return u.Nickname
										}
										return u.Username
									}
									return "已登录用户"
								},
								Style: core.Style{Color: theme.TextHi, FontSize: 18, FontWeight: core.FontWeightBold},
							},
							core.Text{
								ContentFunc: func() string {
									if u := d.Ctrl.Auth.User(); u != nil {
										return fmt.Sprintf("UID %s · %s", u.ID, u.Email)
									}
									return "登录后同步积分、闹钟、歌单与云端历史"
								},
								Style: core.Style{Color: theme.Text2, FontFamily: theme.FontMono, FontSize: 11},
							},
						},
					},
					core.Show{
						When: func() bool { return d.Snap.Get().LoggedIn },
						Then: func(cx *core.Scope) core.Node {
							return components.AmButtonSmall("编辑资料", components.ButtonOutline, func() { d.Push("profile-edit") }, "am-me-edit")
						},
						Else: func(cx *core.Scope) core.Node {
							return components.AmButtonSmall("去登录", components.ButtonPrimary, func() { d.Push("login") }, "am-me-login")
						},
					},
				},
			},
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 8},
				Children: []core.Node{
					metricBox("可用积分", func() string { return fmt.Sprintf("%.1f", credits.Get()) }, func() { d.Push("credits") }),
					metricBox("当前会员", func() string { return subLabel.Get() }, func() { d.Push("subscription") }),
					metricBox("到期时间", func() string { return subEnd.Get() }, func() { d.Push("subscription") }),
				},
			},
		),
		components.AmSectionTitle("陪伴与功能"),
		components.AmCard(
			components.AmListRow("对话记录 (RINE)", "实时文字对话与历史会话档案", "", func() { d.Push("history") }),
			components.AmListRow("她的记忆", "管理本机用户档案与她的笔记", "", func() { d.Push("memory") }),
			components.AmListRow("闹钟", "设置定时闹钟与主动来电提醒", "", func() { d.Push("alarms") }),
			components.AmListRow("她在哪里（设备）", "虚拟设备 MAC 与 ESP32 硬件管理", "", func() { d.Push("devices") }),
			components.AmListRow("舞台设置", "背景场景、表情预览与呼吸/眨眼开关", "", func() { d.Push("stage-settings") }),
			components.AmListRow("她的歌单", "上传、试听与管理角色音乐库", "", func() { d.Push("music") }),
			components.AmListRow("她能做的事（MCP 工具）", "查看全部 24 项客户端能力与授权状态", "", func() { d.Push("tools") }),
		),
		components.AmSectionTitle("账务与系统"),
		components.AmCard(
			components.AmListRow("积分充值与兑换", "外部浏览器充值、订单追踪与兑换码", "", func() { d.Push("credits") }, "am-me-credits"),
			components.AmListRow("会员订阅", "套餐状态、续费与取消订阅", "", func() { d.Push("subscription") }, "am-me-sub"),
			components.AmListRow("我的订单", "充值与订阅订单及物流详情", "", func() { d.Push("orders") }),
			components.AmListRow("积分流水", "查看消耗、充值与赠送明细", "", func() { d.Push("usage") }),
			components.AmListRow("模型计价表", "LLM / TTS / ASR / VLLM 计费标准", "", func() { d.Push("model-pricing") }),
			components.AmListRow("本地提醒（桌面）", "本机定时提醒与系统通知调度", "", func() { d.Push("reminders") }),
			components.AmListRow("桌面系统能力", "内置 MCP、提醒与桌面扩展开关", "", func() { d.Push("system") }),
			components.AmListRow("设置", "对话偏好、铃声试听、密码、双后端切换与退出", "", func() { d.Push("settings") }, "am-me-settings"),
		),
	)
}
