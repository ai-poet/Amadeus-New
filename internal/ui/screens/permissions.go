package screens

import (
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// PermissionsScreen implements /permissions (PermissionsView.vue):
// OS runtime permissions + am-permissions sensitive MCP switches + Android alarm/OEM guidance.
func PermissionsScreen(cx *core.Scope, d *Deps) core.Node {
	micStatus := core.NewSignal(cx, "检测中")
	camStatus := core.NewSignal(cx, "检测中")
	locStatus := core.NewSignal(cx, "检测中")
	notifStatus := core.NewSignal(cx, "检测中")
	alarmCaps := core.NewSignal(cx, platform.AlarmCapabilities{})
	oemProf := core.NewSignal(cx, platform.OemProfile{Vendor: "other"})
	permTick := core.NewSignal(cx, 0)

	fmtPerm := func(st core.PermissionStatus) string {
		switch st {
		case core.PermissionGranted, core.PermissionNotGated:
			return "已授权"
		case core.PermissionDenied:
			return "已拒绝"
		default:
			return "未申请"
		}
	}

	probe := func() {
		cx.PermissionStatus(core.PermissionMicrophone, func(s core.PermissionStatus) { micStatus.Set(fmtPerm(s)) })
		cx.PermissionStatus(core.PermissionCamera, func(s core.PermissionStatus) { camStatus.Set(fmtPerm(s)) })
		cx.PermissionStatus(core.PermissionLocation, func(s core.PermissionStatus) { locStatus.Set(fmtPerm(s)) })
		cx.NotificationPermission(func(n core.NotificationPermission) {
			if n == core.NotificationsGranted {
				notifStatus.Set("已授权")
			} else {
				notifStatus.Set("未开启")
			}
		})
		if d.Ctrl.Bridge != nil {
			d.Ctrl.Bridge.AlarmCapabilities(func(c platform.AlarmCapabilities) {
				cx.Post(func() { alarmCaps.Set(c) })
			})
			d.Ctrl.Bridge.GetOemProfile(func(p platform.OemProfile) {
				cx.Post(func() { oemProf.Set(p) })
			})
		}
	}
	probe()

	sensitiveItems := []struct {
		key   string
		title string
		sub   string
	}{
		{"location", "位置信息 (self.phone.location)", "敏感工具：每次调用仍会弹窗确认"},
		{"clipboard", "剪贴板读写 (self.phone.*_clipboard)", "读剪贴板每次调用会弹窗确认"},
		{"phone", "系统拨号盘 (self.phone.dial)", "已屏蔽 USSD/MMI 指令，每次弹窗确认"},
		{"alarm", "闹钟管理 (self.alarm.*)", "删除与清空闹钟每次弹窗确认"},
		{"camera", "视觉识别 (self.camera.take_photo)", "允许她调用视觉接口看画面"},
		{"stage", "舞台动作与场景 (self.stage.*)", "允许她主动摆姿势与切换昼夜"},
		{"memory", "本机长期记忆 (self.memory.*)", "允许她整理与查询本机记忆档案"},
		{"email", "邮件与提醒 (self.email.*)", "允许她安排邮件提醒任务"},
	}

	permRows := make([]core.Node, 0, len(sensitiveItems))
	for _, it := range sensitiveItems {
		item := it
		permRows = append(permRows, components.AmSwitchRow(
			item.title,
			item.sub,
			func() bool {
				_ = permTick.Get()
				return d.Ctrl.Prefs.PermissionAllowed(item.key)
			},
			func(on bool) {
				d.Ctrl.Prefs.SetPermission(item.key, on)
				permTick.Set(permTick.GetUntracked() + 1)
			},
			"am-perm-"+item.key,
		))
	}

	return components.PageShell("权限与授权", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, probe),
		components.AmSectionTitle("系统权限"),
		components.AmCard(
			components.AmListRow("麦克风", "实时语音对话与通话所需", micStatus.Get(), func() {
				cx.RequestPermission(core.PermissionMicrophone, func(s core.PermissionStatus) { micStatus.Set(fmtPerm(s)) })
			}),
			components.AmListRow("摄像头", "视频通话与视觉识图所需", camStatus.Get(), func() {
				cx.RequestPermission(core.PermissionCamera, func(s core.PermissionStatus) { camStatus.Set(fmtPerm(s)) })
			}),
			components.AmListRow("系统通知", "闹钟、来电与桌面定时提醒", notifStatus.Get(), func() {
				cx.RequestNotificationPermission(func(n core.NotificationPermission) {
					if n == core.NotificationsGranted {
						notifStatus.Set("已授权")
					}
				})
			}),
			components.AmListRow("大致定位", "用于为红莉栖提供当地天气上下文", locStatus.Get(), func() {
				cx.RequestPermission(core.PermissionLocation, func(s core.PermissionStatus) { locStatus.Set(fmtPerm(s)) })
			}),
		),
		components.AmSectionTitle("MCP 工具能力授权"),
		components.AmCard(permRows...),
		components.AmSectionTitle("移动端保活与全屏来电（Android 宿主增强）"),
		components.AmCard(
			core.Text{
				ContentFunc: func() string {
					c := alarmCaps.Get()
					o := oemProf.Get()
					return fmt.Sprintf("精确闹钟：%v · 锁屏全屏来电：%v · 设备厂商：%s", c.ExactAlarm, c.FullScreenIntent, o.Vendor)
				},
				Style: core.Style{Color: theme.Text2, FontFamily: theme.FontMono, FontSize: 12},
			},
			core.View{
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
				Children: []core.Node{
					components.AmButtonSmall("精确闹钟设置", components.ButtonOutline, func() {
						if d.Ctrl.Bridge != nil {
							d.Ctrl.Bridge.OpenExactAlarmSettings()
						}
					}),
					components.AmButtonSmall("全屏来电权限", components.ButtonOutline, func() {
						if d.Ctrl.Bridge != nil {
							d.Ctrl.Bridge.OpenFullScreenIntentSettings()
						}
					}),
					components.AmButtonSmall("忽略电池优化", components.ButtonOutline, func() {
						if d.Ctrl.Bridge != nil {
							d.Ctrl.Bridge.RequestBatteryOptimizationExemption()
						}
					}),
					components.AmButtonSmall("厂商自启设置", components.ButtonGhost, func() {
						if d.Ctrl.Bridge != nil {
							d.Ctrl.Bridge.OpenManufacturerBatterySettings()
						}
					}),
				},
			},
		),
	)
}
