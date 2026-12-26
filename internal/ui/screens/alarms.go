package screens

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// AlarmsScreen implements /alarms (AlarmsView.vue): alarm list, 12h/24h formatting,
// enable toggle, new/edit navigation, and sync to Phase 6 Android AlarmReceiver.
func AlarmsScreen(cx *core.Scope, d *Deps) core.Node {
	alarms := newAnySignal[[]cloudapi.Alarm](cx, nil)
	loading := core.NewSignal(cx, true)

	load := func() {
		loading.Set(true)
		go func() {
			var list []cloudapi.Alarm
			if d.Ctrl.Auth.IsLoggedIn() {
				if page, err := d.Ctrl.API.AlarmList(context.Background(), 1, 50); err == nil && page != nil {
					list = page.List
				}
			}
			cx.Post(func() {
				alarms.Set(list)
				loading.Set(false)
			})
		}()
	}
	load()

	toggleAlarm := func(a cloudapi.Alarm, enabled bool) {
		go func() {
			p := cloudapi.BuildAlarmPayload(a.DeviceID, a.AgentID.String(), a.Hour, a.Minute, a.Message, a.RepeatDays, enabled)
			if err := d.Ctrl.API.UpdateAlarm(context.Background(), a.ID.String(), p); err != nil {
				d.Ctrl.Toast("更新闹钟失败: "+err.Error(), "error")
				return
			}
			d.Ctrl.SyncNativeAlarms(context.Background())
			load()
		}()
	}

	return components.PageShell("闹钟", d.Pop,
		components.AmButtonSmall("+ 新建", components.ButtonPrimary, func() { d.Push("alarm-edit") }, "am-alarm-new"),
		core.Show{
			When: func() bool { return !loading.Get() && len(alarms.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("还没有设置闹钟", "到点后红莉栖会伴随 Steins;Gate 铃声叫醒你。", "创建第一个闹钟", func() { d.Push("alarm-edit") })
			},
		},
		components.AmCardIf(
			func() bool { return len(alarms.Get()) > 0 },
			"am-alarms-list-card",
			core.Each(
				func() []cloudapi.Alarm { return alarms.Get() },
				func(a cloudapi.Alarm) string { return a.ID.String() },
				func(cx *core.Scope, item func() cloudapi.Alarm, _ func() int) core.Node {
					a := item()
					clock := appstate.FormatClock(a.Hour, a.Minute, d.Snap.Get().Prefs.Hour12)
					rep := a.RepeatDays
					if rep == "" {
						rep = "每天"
					}
					return core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Padding:        core.Symmetric(8, 2),
							BorderColor:    theme.Line,
							Borders:        core.Edges{Bottom: 1},
							Gap:            10,
						},
						OnPress: func(core.PressEvent) { d.Push("alarm-edit", a.ID.String()) },
						Children: []core.Node{
							core.View{
								Style: core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
								Children: []core.Node{
									core.Text{Content: clock, Style: core.Style{Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 18, FontWeight: core.FontWeightBold}},
									core.Text{Content: rep + " · " + a.Message, Style: core.Style{Color: theme.Text2, FontSize: 12}},
								},
							},
							components.AmButtonSmall(func() string {
								if a.IsEnabled() {
									return "已开"
								}
								return "已关"
							}(), components.ButtonOutline, func() { toggleAlarm(a, !a.IsEnabled()) }),
						},
					}
				},
			),
		),
	)
}
