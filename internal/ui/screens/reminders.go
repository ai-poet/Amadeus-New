package screens

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

var localReminderTimeLayouts = []string{
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
}

// formatReminderWhen formats a reminder timestamp in loc and appends the timezone
// abbreviation (e.g. "12-26 11:26 CST" or "12-26 03:26 UTC") so users never mistake UTC for local time.
func formatReminderWhen(raw string, loc *time.Location) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if loc == nil {
		loc = time.Local
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts.In(loc).Format("01-02 15:04 MST")
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts.In(loc).Format("01-02 15:04 MST")
	}
	for _, layout := range localReminderTimeLayouts {
		if ts, err := time.ParseInLocation(layout, trimmed, loc); err == nil {
			return ts.In(loc).Format("01-02 15:04 MST")
		}
	}
	return trimmed
}

// reminderFailureReason maps common desktop notification delivery errors into concise Chinese copy.
func reminderFailureReason(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "通知未能送达，请检查系统通知权限或通知服务"
	}
	lower := strings.ToLower(trimmed)
	switch {
	case strings.Contains(lower, "notification was not shown"),
		strings.Contains(lower, "notification service unavailable"),
		strings.Contains(lower, "system refused"):
		return "系统未显示通知（可能未授权通知或通知服务不可用）"
	case strings.Contains(lower, "missed delivery window expired"):
		return "已超过补发窗口，本次提醒未能送达"
	case strings.Contains(lower, "permission"), strings.Contains(lower, "denied"):
		return "系统通知权限未开启，请在系统设置中授权"
	case strings.Contains(lower, "timeout"), strings.Contains(lower, "deadline"):
		return "通知发送超时，请稍后重试"
	}
	runes := []rune(trimmed)
	if len(runes) > 80 {
		return string(runes[:80]) + "…"
	}
	return trimmed
}

// reminderWhen 返回提醒用于展示的时间文案（优先 NextAt，回退到 At）。
func reminderWhen(r system.Reminder) string {
	when := r.NextAt
	if when == "" {
		when = r.At
	}
	return formatReminderWhen(when, time.Local)
}

// reminderStatus 返回提醒当前送达/触发状态文案。
func reminderStatus(r system.Reminder) string {
	if r.DeliveryStatus == "failed" {
		return "送达失败"
	}
	if r.LastFiredAt != "" {
		return "已触发"
	}
	return "待触发"
}

// reminderStatusColor 返回提醒状态对应的主题色。
func reminderStatusColor(r system.Reminder) core.Color {
	if r.DeliveryStatus == "failed" {
		return theme.Crimson
	}
	return theme.Amber
}

// RemindersScreen implements /reminders (RemindersView.vue):
// desktop local scheduled reminders wired directly to core/host/system.ReminderService.
func RemindersScreen(cx *core.Scope, d *Deps) core.Node {
	titleInput := core.NewSignal(cx, "")
	minutesInput := core.NewSignal(cx, "5")
	list := newAnySignal[[]system.Reminder](cx, nil)

	refresh := func() {
		if d.Ctrl.Desktop == nil || d.Ctrl.Desktop.ListReminders == nil {
			list.Set(nil)
			return
		}
		list.Set(d.Ctrl.Desktop.ListReminders())
	}
	refresh()

	create := func() {
		if d.Ctrl.Desktop == nil || d.Ctrl.Desktop.CreateReminder == nil {
			d.Ctrl.Toast("本地提醒仅在桌面端（macOS / Windows / Linux）可用", "info")
			return
		}
		title := strings.TrimSpace(titleInput.GetUntracked())
		if title == "" {
			d.Ctrl.Toast("请输入提醒内容", "error")
			return
		}
		mins, err := strconv.Atoi(strings.TrimSpace(minutesInput.GetUntracked()))
		if err != nil || mins <= 0 {
			mins = 5
		}
		_, err = d.Ctrl.Desktop.CreateReminder(system.Reminder{
			Title:   title,
			Body:    title,
			At:      time.Now().Add(time.Duration(mins) * time.Minute).Format(time.RFC3339),
			Repeat:  "once",
			Enabled: true,
		})
		if err != nil {
			d.Ctrl.Toast("创建失败: "+err.Error(), "error")
			return
		}
		titleInput.Set("")
		d.Ctrl.Toast(fmt.Sprintf("已创建 %d 分钟后的本地提醒", mins), "success")
		refresh()
	}

	remove := func(id string) {
		if d.Ctrl.Desktop == nil || d.Ctrl.Desktop.DeleteReminder == nil {
			return
		}
		if err := d.Ctrl.Desktop.DeleteReminder(id); err != nil {
			d.Ctrl.Toast("删除失败: "+err.Error(), "error")
			return
		}
		refresh()
	}

	retry := func(r system.Reminder) {
		if d.Ctrl.Desktop == nil || d.Ctrl.Desktop.RetryReminder == nil {
			d.Ctrl.Toast("当前环境不支持重试本地提醒", "error")
			return
		}
		desc, err := d.Ctrl.Desktop.RetryReminder(r.ID)
		if err != nil {
			d.Ctrl.Toast("重试失败: "+err.Error(), "error")
			refresh()
			return
		}
		msg := strings.TrimSpace(desc)
		if msg == "" {
			msg = "已重试发送提醒"
		}
		d.Ctrl.Toast(msg, "success")
		refresh()
	}

	return components.PageShell("桌面本地提醒", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, refresh),
		components.AmEmphasisCard(
			components.AmSectionTitle("新建本地定时提醒"),
			core.Input{
				TestID:      "am-reminder-title",
				Placeholder: "例如：喝水 / 看一下构建结果",
				Value:       func() string { return titleInput.Get() },
				OnChange:    func(v string) { titleInput.Set(v) },
				Style:       theme.InputStyle(),
			},
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter},
				Children: []core.Node{
					core.Input{
						TestID:      "am-reminder-mins",
						Placeholder: "几分钟后",
						Value:       func() string { return minutesInput.Get() },
						OnChange:    func(v string) { minutesInput.Set(v) },
						Style:       core.Style{Width: core.Pt(110), Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: 4, Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 14, Padding: core.Symmetric(9, 12)},
					},
					core.Text{Content: "分钟后提醒", Style: core.Style{Color: theme.Text2, FontSize: 13, FlexGrow: 1}},
					components.AmButtonSmall("创建提醒", components.ButtonPrimary, create, "am-reminder-create"),
				},
			},
		),
		core.Show{
			When: func() bool { return len(list.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("暂无本地定时提醒", "桌面端到点将弹出系统通知，点击通知即可直达本页。", "", nil)
			},
		},
		components.AmCardIf(
			func() bool { return len(list.Get()) > 0 },
			"am-reminders-list-card",
			core.Each(
				func() []system.Reminder { return list.Get() },
				func(r system.Reminder) string { return r.ID },
				func(cx *core.Scope, item func() system.Reminder, _ func() int) core.Node {
					// 行 key 为稳定的 ID，仅用于 TestID；所有展示字段与回调必须响应式读取 item()。
					id := item().ID
					return core.View{
						TestID: "am-reminder-row-" + id,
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
							core.View{
								Style: core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
								Children: []core.Node{
									core.Text{
										ContentFunc: func() string { return item().Title },
										Style:       core.Style{Color: theme.TextHi, FontSize: 14},
									},
									core.Text{
										ContentFunc: func() string {
											r := item()
											return fmt.Sprintf("%s · %s", reminderWhen(r), reminderStatus(r))
										},
										StyleFunc: func() core.Style {
											return core.Style{
												Color:      reminderStatusColor(item()),
												FontFamily: theme.FontMono,
												FontSize:   11,
											}
										},
									},
									core.Show{
										When: func() bool { return item().DeliveryStatus == "failed" },
										Then: func(cx *core.Scope) core.Node {
											return core.Text{
												TestID: "am-reminder-error-" + id,
												ContentFunc: func() string {
													return "原因：" + reminderFailureReason(item().DeliveryError)
												},
												Style: core.Style{Color: theme.Crimson, FontSize: 11},
											}
										},
									},
								},
							},
							core.View{
								Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter},
								Children: []core.Node{
									core.Show{
										When: func() bool { return item().DeliveryStatus == "failed" },
										Then: func(cx *core.Scope) core.Node {
											return components.AmButtonSmall("重试", components.ButtonOutline, func() { retry(item()) }, "am-reminder-retry-"+id)
										},
									},
									components.AmButtonSmall("删除", components.ButtonDanger, func() { remove(item().ID) }, "am-reminder-delete-"+id),
								},
							},
						},
					}
				},
			),
		),
	)
}
