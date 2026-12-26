package screens

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

func isAndroidHost(d *Deps) bool {
	if runtime.GOOS == "android" {
		return true
	}
	return d != nil && d.Ctrl != nil && d.Ctrl.Desktop != nil && strings.EqualFold(d.Ctrl.Desktop.PlatformName, "android")
}

var permissionProbeTimeout = 1500 * time.Millisecond

const (
	permIdxMic = iota
	permIdxCam
	permIdxLoc
	permIdxNotif
	permSlotCount
)

// permGate 为每项系统权限维护独立操作代际：
// 同一轮探测超时（终态）或用户发起手动授权后都会推进该项代际，防止迟到的探测回调覆盖最新状态。
type permGate struct {
	gen [permSlotCount]uint64
}

func (g *permGate) next(idx int) uint64 {
	if idx < 0 || idx >= permSlotCount {
		return 0
	}
	g.gen[idx]++
	return g.gen[idx]
}

func (g *permGate) nextAll() [permSlotCount]uint64 {
	var out [permSlotCount]uint64
	for i := range permSlotCount {
		g.gen[i]++
		out[i] = g.gen[i]
	}
	return out
}

func (g *permGate) accept(idx int, gen uint64) bool {
	if idx < 0 || idx >= permSlotCount {
		return false
	}
	return gen != 0 && g.gen[idx] == gen
}

func (g *permGate) invalidate(idx int) {
	if idx < 0 || idx >= permSlotCount {
		return
	}
	g.gen[idx]++
}

func (g *permGate) invalidateAll() {
	for i := range permSlotCount {
		g.gen[i]++
	}
}

type sysPermState struct {
	probed   bool
	timedOut bool
	status   core.PermissionStatus
}

func (s sysPermState) Label() string {
	if !s.probed {
		if s.timedOut {
			return "无法检测"
		}
		return "检测中"
	}
	return formatSystemPermissionStatus(s.status)
}

type notifPermState struct {
	probed   bool
	timedOut bool
	status   core.NotificationPermission
}

func (s notifPermState) Label() string {
	if !s.probed {
		if s.timedOut {
			return "无法检测"
		}
		return "检测中"
	}
	return formatNotificationPermissionStatus(s.status)
}

func formatSystemPermissionStatus(st core.PermissionStatus) string {
	switch st {
	case core.PermissionGranted, core.PermissionNotGated, core.PermissionLimited:
		return "已授权"
	case core.PermissionDenied:
		return "已拒绝"
	case core.PermissionNotAsked:
		return "未申请"
	case core.PermissionUnavailable:
		return "平台不提供"
	case core.PermissionUnknown:
		return "未知"
	default:
		return "未知"
	}
}

func formatNotificationPermissionStatus(n core.NotificationPermission) string {
	switch n {
	case core.NotificationsGranted:
		return "已授权"
	case core.NotificationsDenied:
		return "已拒绝"
	case core.NotificationsNotAsked:
		return "未申请"
	case core.NotificationsUnavailable:
		return "平台不提供"
	default:
		return "未知"
	}
}

// PermissionsScreen implements /permissions (PermissionsView.vue):
// OS runtime permissions + am-permissions sensitive MCP switches + Android alarm/OEM guidance.
func PermissionsScreen(cx *core.Scope, d *Deps) core.Node {
	micState := core.NewSignal(cx, sysPermState{})
	camState := core.NewSignal(cx, sysPermState{})
	locState := core.NewSignal(cx, sysPermState{})
	notifState := core.NewSignal(cx, notifPermState{})
	alarmCaps := core.NewSignal(cx, platform.AlarmCapabilities{})
	oemProf := core.NewSignal(cx, platform.OemProfile{Vendor: "other"})
	permTick := core.NewSignal(cx, 0)

	var probeSeq uint64
	var gate permGate
	var stopTimeout func() bool

	postSetPerm := func(idx int, gen uint64, sig *core.Signal[sysPermState], st core.PermissionStatus) {
		if cx.Disposed() {
			return
		}
		cx.Post(func() {
			if cx.Disposed() || !gate.accept(idx, gen) {
				return
			}
			sig.Set(sysPermState{probed: true, status: st})
		})
	}

	postSetNotif := func(gen uint64, st core.NotificationPermission) {
		if cx.Disposed() {
			return
		}
		cx.Post(func() {
			if cx.Disposed() || !gate.accept(permIdxNotif, gen) {
				return
			}
			notifState.Set(notifPermState{probed: true, status: st})
		})
	}

	probe := func() {
		probeSeq++
		seq := probeSeq
		gens := gate.nextAll()
		if stopTimeout != nil {
			stopTimeout()
			stopTimeout = nil
		}
		micState.Set(sysPermState{})
		camState.Set(sysPermState{})
		locState.Set(sysPermState{})
		notifState.Set(notifPermState{})

		cx.Run(func() {
			stopTimeout = cx.AfterFunc(permissionProbeTimeout, func() {
				if cx.Disposed() || seq != probeSeq {
					return
				}
				// 超时为本轮探测终态：置 timedOut 并推进该项代际，拒绝同轮迟到的探测回调。
				if gate.accept(permIdxMic, gens[permIdxMic]) && !micState.GetUntracked().probed {
					gate.invalidate(permIdxMic)
					micState.Set(sysPermState{timedOut: true})
				}
				if gate.accept(permIdxCam, gens[permIdxCam]) && !camState.GetUntracked().probed {
					gate.invalidate(permIdxCam)
					camState.Set(sysPermState{timedOut: true})
				}
				if gate.accept(permIdxLoc, gens[permIdxLoc]) && !locState.GetUntracked().probed {
					gate.invalidate(permIdxLoc)
					locState.Set(sysPermState{timedOut: true})
				}
				if gate.accept(permIdxNotif, gens[permIdxNotif]) && !notifState.GetUntracked().probed {
					gate.invalidate(permIdxNotif)
					notifState.Set(notifPermState{timedOut: true})
				}
			})
			cx.PermissionStatus(core.PermissionMicrophone, func(s core.PermissionStatus) {
				postSetPerm(permIdxMic, gens[permIdxMic], micState, s)
			})
			cx.PermissionStatus(core.PermissionCamera, func(s core.PermissionStatus) {
				postSetPerm(permIdxCam, gens[permIdxCam], camState, s)
			})
			cx.PermissionStatus(core.PermissionLocation, func(s core.PermissionStatus) {
				postSetPerm(permIdxLoc, gens[permIdxLoc], locState, s)
			})
			cx.NotificationPermission(func(n core.NotificationPermission) {
				postSetNotif(gens[permIdxNotif], n)
			})
		})
		if d.Ctrl.Bridge != nil {
			d.Ctrl.Bridge.AlarmCapabilities(func(c platform.AlarmCapabilities) {
				cx.Post(func() {
					if !cx.Disposed() {
						alarmCaps.Set(c)
					}
				})
			})
			d.Ctrl.Bridge.GetOemProfile(func(p platform.OemProfile) {
				cx.Post(func() {
					if !cx.Disposed() {
						oemProf.Set(p)
					}
				})
			})
		}
	}

	cx.Cleanup(func() {
		probeSeq++
		gate.invalidateAll()
		if stopTimeout != nil {
			stopTimeout()
			stopTimeout = nil
		}
	})

	// Run initial probe after mount so cx.tree() is attached on every platform.
	cx.Post(func() {
		if !cx.Disposed() {
			probe()
		}
	})

	openSettings := func(p core.Permission) {
		cx.Run(func() {
			cx.OpenPermissionSettings(p, func(opened bool) {
				cx.Post(func() {
					if cx.Disposed() {
						return
					}
					if !opened {
						d.Ctrl.Toast("当前平台无法直接跳转系统设置，请在系统设置中手动开启权限", "info")
					}
				})
			})
		})
	}

	handlePermPress := func(idx int, p core.Permission, sig *core.Signal[sysPermState]) {
		cur := sig.GetUntracked()
		if cur.probed {
			switch cur.status {
			case core.PermissionGranted, core.PermissionNotGated, core.PermissionLimited:
				d.Ctrl.Toast("该权限已授权", "info")
				return
			case core.PermissionUnavailable:
				d.Ctrl.Toast("当前平台不提供此权限控制", "info")
				return
			case core.PermissionDenied:
				openSettings(p)
				return
			}
		} else if cur.timedOut {
			openSettings(p)
			return
		}
		// 手动申请推进该项独立代际，立即使同轮旧探测及超时回调失效。
		gen := gate.next(idx)
		cx.Run(func() {
			cx.RequestPermission(p, func(s core.PermissionStatus) {
				postSetPerm(idx, gen, sig, s)
				if s == core.PermissionDenied {
					cx.Post(func() {
						if !cx.Disposed() {
							d.Ctrl.Toast("权限已被拒绝，再次点击可前往系统设置开启", "info")
						}
					})
				}
			})
		})
	}

	handleNotifPress := func() {
		cur := notifState.GetUntracked()
		if cur.probed {
			switch cur.status {
			case core.NotificationsGranted:
				d.Ctrl.Toast("系统通知已授权", "info")
				return
			case core.NotificationsUnavailable:
				d.Ctrl.Toast("当前平台不提供系统通知权限控制", "info")
				return
			case core.NotificationsDenied:
				openSettings(core.PermissionNotifications)
				return
			}
		} else if cur.timedOut {
			openSettings(core.PermissionNotifications)
			return
		}
		gen := gate.next(permIdxNotif)
		cx.Run(func() {
			cx.RequestNotificationPermission(func(n core.NotificationPermission) {
				postSetNotif(gen, n)
				if n == core.NotificationsDenied {
					cx.Post(func() {
						if !cx.Disposed() {
							d.Ctrl.Toast("通知权限已被拒绝，再次点击可前往系统设置开启", "info")
						}
					})
				}
			})
		})
	}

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

	finish := func() {
		d.Ctrl.MarkPermissionsSeen()
		if d.Pop != nil {
			d.Pop()
		}
		if d.Redeem != nil && d.Redeem.Pending(d.Ctrl) != nil && d.Push != nil {
			d.Push("credits")
		}
	}

	return core.View{
		TestID: "am-screen-permissions",
		Style:  core.Style{Width: core.Pct(100), Height: core.Pct(100)},
		Children: []core.Node{
			components.PageShell("权限与授权", finish,
				components.AmButtonSmall("刷新", components.ButtonGhost, probe, "am-perm-refresh"),
				components.AmSectionTitle("系统权限"),
				components.AmCard(
					components.AmListRowFunc("麦克风", "实时语音对话与通话所需", func() string { return micState.Get().Label() }, func() {
						handlePermPress(permIdxMic, core.PermissionMicrophone, micState)
					}, "am-sysperm-mic"),
					components.AmListRowFunc("摄像头", "视频通话与视觉识图所需", func() string { return camState.Get().Label() }, func() {
						handlePermPress(permIdxCam, core.PermissionCamera, camState)
					}, "am-sysperm-cam"),
					components.AmListRowFunc("系统通知", "闹钟、来电与桌面定时提醒", func() string { return notifState.Get().Label() }, handleNotifPress, "am-sysperm-notif"),
					components.AmListRowFunc("大致定位", "用于为红莉栖提供当地天气上下文", func() string { return locState.Get().Label() }, func() {
						handlePermPress(permIdxLoc, core.PermissionLocation, locState)
					}, "am-sysperm-loc"),
				),
				components.AmSectionTitle("MCP 工具能力授权"),
				components.AmCard(permRows...),
				core.Show{
					When: func() bool { return isAndroidHost(d) },
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							TestID: "am-perm-android-section",
							Style:  core.Style{Direction: core.Column, Gap: 10},
							Children: []core.Node{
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
							},
						}
					},
				},
			),
		},
	}
}
