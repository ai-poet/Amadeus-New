package screens

import (
	"context"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// AlarmEditScreen implements /alarms/new and /alarms/:id (AlarmEditView.vue).
func AlarmEditScreen(cx *core.Scope, d *Deps, alarmID string) core.Node {
	hourStr := core.NewSignal(cx, "08")
	minStr := core.NewSignal(cx, "00")
	repeatDays := core.NewSignal(cx, "1,2,3,4,5")
	message := core.NewSignal(cx, "")
	enabled := core.NewSignal(cx, true)
	saving := core.NewSignal(cx, false)

	if alarmID != "" && d.Ctrl.Auth.IsLoggedIn() {
		go func() {
			if page, err := d.Ctrl.API.AlarmList(context.Background(), 1, 100); err == nil && page != nil {
				for _, a := range page.List {
					if a.ID.String() == alarmID {
						al := a
						cx.Post(func() {
							hourStr.Set(strconv.Itoa(al.Hour))
							minStr.Set(strconv.Itoa(al.Minute))
							repeatDays.Set(al.RepeatDays)
							if al.Message != cloudapi.AlarmImprovMessage {
								message.Set(al.Message)
							}
							enabled.Set(al.IsEnabled())
						})
						break
					}
				}
			}
		}()
	}

	save := func() {
		if saving.GetUntracked() {
			return
		}
		if !d.Ctrl.Auth.IsLoggedIn() {
			d.Push("login")
			return
		}
		h, _ := strconv.Atoi(strings.TrimSpace(hourStr.GetUntracked()))
		m, _ := strconv.Atoi(strings.TrimSpace(minStr.GetUntracked()))
		payload := cloudapi.BuildAlarmPayload(
			d.Ctrl.Device.VirtualMAC(),
			d.Ctrl.Device.ActiveAgentID(),
			h, m,
			message.GetUntracked(),
			strings.TrimSpace(repeatDays.GetUntracked()),
			enabled.GetUntracked(),
		)
		saving.Set(true)
		go func() {
			var err error
			if alarmID == "" {
				_, err = d.Ctrl.API.CreateAlarm(context.Background(), payload)
			} else {
				err = d.Ctrl.API.UpdateAlarm(context.Background(), alarmID, payload)
			}
			if err == nil {
				_ = d.Ctrl.API.SyncAlarms(context.Background(), d.Ctrl.Device.VirtualMAC())
				d.Ctrl.SyncNativeAlarms(context.Background())
			}
			cx.Post(func() {
				saving.Set(false)
				if err != nil {
					d.Ctrl.Toast("保存闹钟失败: "+err.Error(), "error")
					return
				}
				d.Ctrl.Toast("闹钟已保存并同步", "success")
				d.Pop()
			})
		}()
	}

	remove := func() {
		if alarmID == "" {
			return
		}
		go func() {
			err := d.Ctrl.API.DeleteAlarm(context.Background(), alarmID)
			if err == nil {
				d.Ctrl.SyncNativeAlarms(context.Background())
			}
			cx.Post(func() {
				if err != nil {
					d.Ctrl.Toast("删除失败: "+err.Error(), "error")
					return
				}
				d.Ctrl.Toast("闹钟已删除", "info")
				d.Pop()
			})
		}()
	}

	title := "新建闹钟"
	if alarmID != "" {
		title = "编辑闹钟"
	}

	return components.PageShell(title, d.Pop, nil,
		components.AmEmphasisCard(
			components.AmSectionTitle("时间（24 小时制）"),
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter},
				Children: []core.Node{
					core.Input{Placeholder: "时 (0-23)", Value: func() string { return hourStr.Get() }, OnChange: func(v string) { hourStr.Set(v) }, Style: core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.LineGold, CornerRadius: 4, Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 20, Padding: core.Symmetric(10, 12)}},
					core.Text{Content: ":", Style: core.Style{Color: theme.Gold, FontSize: 22}},
					core.Input{Placeholder: "分 (0-59)", Value: func() string { return minStr.Get() }, OnChange: func(v string) { minStr.Set(v) }, Style: core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.LineGold, CornerRadius: 4, Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 20, Padding: core.Symmetric(10, 12)}},
				},
			},
			components.AmSectionTitle("重复星期（1-7 逗号分隔，留空表示每天）"),
			core.Input{Placeholder: "例如 1,2,3,4,5", Value: func() string { return repeatDays.Get() }, OnChange: func(v string) { repeatDays.Set(v) }, Style: theme.InputStyle()},
			components.AmSectionTitle("到点时她要说的话（留空则由她临场发挥）"),
			core.Input{Placeholder: "留空由红莉栖自由发挥…", Multiline: true, Value: func() string { return message.Get() }, OnChange: func(v string) { message.Set(v) }, Style: theme.InputStyle()},
			components.AmSwitchRow("启用该闹钟", "", func() bool { return enabled.Get() }, func(on bool) { enabled.Set(on) }),
			components.AmButton("保存闹钟", components.ButtonPrimary, save, "am-alarm-save"),
			core.Show{
				When: func() bool { return alarmID != "" },
				Then: func(cx *core.Scope) core.Node {
					return components.AmButton("删除闹钟", components.ButtonDanger, remove, "am-alarm-delete")
				},
			},
		),
	)
}
