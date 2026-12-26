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
		if d.Ctrl.Desktop == nil || d.Ctrl.Desktop.CreateReminder == nil {
			d.Ctrl.Toast("当前环境不支持重试本地提醒", "error")
			return
		}
		repeat := r.Repeat
		if repeat == "" {
			repeat = "once"
		}
		body := r.Body
		if body == "" {
			body = r.Title
		}
		_, err := d.Ctrl.Desktop.CreateReminder(system.Reminder{
			Title:   r.Title,
			Body:    body,
			At:      time.Now().Add(time.Minute).Format(time.RFC3339),
			Repeat:  repeat,
			Weekday: r.Weekday,
			Enabled: true,
		})
		if err != nil {
			d.Ctrl.Toast("重试失败: "+err.Error(), "error")
			return
		}
		if d.Ctrl.Desktop.DeleteReminder != nil && r.ID != "" {
			_ = d.Ctrl.Desktop.DeleteReminder(r.ID)
		}
		d.Ctrl.Toast("已重新安排该提醒（1 分钟后重试）", "success")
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
					r := item()
					failed := r.DeliveryStatus == "failed"
					status := "待触发"
					statusColor := theme.Amber
					if failed {
						status = "送达失败"
						statusColor = theme.Crimson
					} else if r.LastFiredAt != "" {
						status = "已触发"
					}
					when := r.NextAt
					if when == "" {
						when = r.At
					}
					when = formatReminderWhen(when, time.Local)

					infoKids := []core.Node{
						core.Text{Content: r.Title, Style: core.Style{Color: theme.TextHi, FontSize: 14}},
						core.Text{Content: fmt.Sprintf("%s · %s", when, status), Style: core.Style{Color: statusColor, FontFamily: theme.FontMono, FontSize: 11}},
					}
					if failed {
						infoKids = append(infoKids, core.Text{
							TestID:  "am-reminder-error-" + r.ID,
							Content: "原因：" + reminderFailureReason(r.DeliveryError),
							Style:   core.Style{Color: theme.Crimson, FontSize: 11},
						})
					}

					actionKids := []core.Node{}
					if failed {
						actionKids = append(actionKids, components.AmButtonSmall("重试", components.ButtonOutline, func() { retry(r) }, "am-reminder-retry-"+r.ID))
					}
					actionKids = append(actionKids, components.AmButtonSmall("删除", components.ButtonDanger, func() { remove(r.ID) }, "am-reminder-delete-"+r.ID))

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
							core.View{
								Style:    core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
								Children: infoKids,
							},
							core.View{
								Style:    core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter},
								Children: actionKids,
							},
						},
					}
				},
			),
		),
	)
}
