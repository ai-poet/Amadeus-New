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
			d.Ctrl.Toast("本地提醒仅在桌面端（macOS / Windows）可用", "info")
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
		components.AmCard(
			core.Show{
				When: func() bool { return len(list.Get()) == 0 },
				Then: func(cx *core.Scope) core.Node {
					return components.AmEmpty("暂无本地定时提醒", "桌面端到点将弹出系统通知，点击通知即可直达本页。", "", nil)
				},
			},
			core.Each(
				func() []system.Reminder { return list.Get() },
				func(r system.Reminder) string { return r.ID },
				func(cx *core.Scope, item func() system.Reminder, _ func() int) core.Node {
					r := item()
					status := "待触发"
					if r.DeliveryStatus == "failed" {
						status = "送达失败"
					} else if r.LastFiredAt != "" {
						status = "已触发"
					}
					when := r.NextAt
					if when == "" {
						when = r.At
					}
					if ts, err := time.Parse(time.RFC3339, when); err == nil {
						when = ts.Local().Format("01-02 15:04")
					}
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
								Style: core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
								Children: []core.Node{
									core.Text{Content: r.Title, Style: core.Style{Color: theme.TextHi, FontSize: 14}},
									core.Text{Content: fmt.Sprintf("%s · %s", when, status), Style: core.Style{Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 11}},
								},
							},
							components.AmButtonSmall("删除", components.ButtonDanger, func() { remove(r.ID) }),
						},
					}
				},
			),
		),
	)
}
