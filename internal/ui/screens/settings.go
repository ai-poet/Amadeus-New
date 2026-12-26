package screens

import (
	"context"
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/media"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// SettingsScreen implements /settings (SettingsView.vue):
// conversation prefs, DND, UI & 7 Steins;Gate ringtones preview, password change,
// system keep-alive, dual-backend URL/mode config, OTA check, and logout.
func SettingsScreen(cx *core.Scope, d *Deps) core.Node {
	p0 := d.Ctrl.Prefs.Get()
	dndStart := core.NewSignal(cx, p0.DNDStart)
	dndEnd := core.NewSignal(cx, p0.DNDEnd)
	persona := core.NewSignal(cx, p0.UserPersona)
	mgrURL := core.NewSignal(cx, p0.ManagerBaseURL)
	wsURL := core.NewSignal(cx, p0.RealtimeWSURL)
	localCfg := core.NewSignal(cx, p0.LocalConfigPath)

	showChangePw := core.NewSignal(cx, false)
	oldPw := core.NewSignal(cx, "")
	newPw := core.NewSignal(cx, "")
	confirmPw := core.NewSignal(cx, "")
	updateInfo := core.NewSignal(cx, "点击检查最新版本")
	switchingMode := core.NewSignal(cx, false)

	switchBackendMode := func(mode backend.BackendMode) {
		if switchingMode.GetUntracked() {
			return
		}
		if d.SwitchBackendMode == nil {
			d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.BackendMode = mode })
			if mode == backend.ModeLocal {
				d.Ctrl.Toast("已切换至本地直连模式", "info")
			} else {
				d.Ctrl.Toast("已切换至云端 WS 模式", "info")
			}
			return
		}
		switchingMode.Set(true)
		go func() {
			err := d.SwitchBackendMode(context.Background(), mode)
			cx.Post(func() {
				switchingMode.Set(false)
				if err != nil {
					msg := appstate.UserFacingError(err.Error(), "realtime")
					if msg == "" {
						msg = "切换后端模式失败，请检查配置后重试"
					}
					d.Ctrl.Toast(msg, "error")
					return
				}
				if mode == backend.ModeLocal {
					d.Ctrl.Toast("已切换至本地直连模式", "success")
				} else {
					d.Ctrl.Toast("已切换至云端 WS 模式", "success")
				}
			})
		}()
	}

	saveServerConfig := func() {
		d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) {
			pr.DNDStart = strings.TrimSpace(dndStart.GetUntracked())
			pr.DNDEnd = strings.TrimSpace(dndEnd.GetUntracked())
			pr.UserPersona = strings.TrimSpace(persona.GetUntracked())
			if u := strings.TrimSpace(mgrURL.GetUntracked()); u != "" {
				pr.ManagerBaseURL = u
			}
			if u := strings.TrimSpace(wsURL.GetUntracked()); u != "" {
				pr.RealtimeWSURL = u
			}
			pr.LocalConfigPath = strings.TrimSpace(localCfg.GetUntracked())
		})
		d.Ctrl.Toast("配置已保存", "success")
	}

	submitPassword := func() {
		o := oldPw.GetUntracked()
		n := newPw.GetUntracked()
		cf := confirmPw.GetUntracked()
		if len(n) < 6 {
			d.Ctrl.Toast("新密码至少需要 6 位字符", "error")
			return
		}
		if n != cf {
			d.Ctrl.Toast("两次输入的新密码不一致", "error")
			return
		}
		go func() {
			resp, err := d.Ctrl.API.ChangePassword(context.Background(), o, n)
			cx.Post(func() {
				if err != nil {
					d.Ctrl.Toast("修改密码失败: "+appstate.UserFacingError(err.Error(), ""), "error")
					return
				}
				if resp != nil && resp.Token != "" {
					d.Ctrl.Auth.SetSession(resp)
				}
				oldPw.Set("")
				newPw.Set("")
				confirmPw.Set("")
				showChangePw.Set(false)
				d.Ctrl.Toast("密码已修改", "success")
			})
		}()
	}

	ringtoneRows := make([]core.Node, 0, len(media.Ringtones))
	for _, rt := range media.Ringtones {
		tone := rt
		ringtoneRows = append(ringtoneRows, core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Padding:        core.Symmetric(6, 2),
				BorderColor:    theme.Line,
				Borders:        core.Edges{Bottom: 1},
			},
			Children: []core.Node{
				core.Text{
					ContentFunc: func() string {
						if d.Snap.Get().Prefs.AlarmRingtone == tone.ID {
							return "✦ " + tone.Label
						}
						return tone.Label
					},
					StyleFunc: func() core.Style {
						col := theme.Text
						if d.Snap.Get().Prefs.AlarmRingtone == tone.ID {
							col = theme.Gold
						}
						return core.Style{Color: col, FontFamily: theme.FontMono, FontSize: 12}
					},
				},
				core.View{
					Style: core.Style{Direction: core.Row, Gap: 6},
					Children: []core.Node{
						components.AmButtonSmall("试听", components.ButtonGhost, func() {
							if d.Ctrl.Sfx != nil {
								d.Ctrl.Sfx.Play(tone.File, media.PlayOptions{Volume: 0.9})
							}
						}),
						components.AmButtonSmall("选用", components.ButtonOutline, func() {
							d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.AlarmRingtone = tone.ID })
							if d.Ctrl.Sfx != nil {
								d.Ctrl.Sfx.Stop()
							}
							d.Ctrl.Toast("已选用铃声 "+tone.Label, "info")
						}),
					},
				},
			},
		})
	}

	return components.PageShell("设置", d.Pop,
		components.AmButtonSmall("保存", components.ButtonPrimary, saveServerConfig, "am-settings-save"),
		components.AmSectionTitle("对话与陪伴"),
		components.AmCard(
			components.AmSwitchRow("空闲主动搭话", "超过 2 小时未互动时由她主动开启话题", func() bool { return d.Snap.Get().Prefs.IdleGreeting }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.IdleGreeting = on })
			}),
			components.AmSwitchRow("自动记忆整理", "每 10 轮静默回顾并写入本机长期记忆", func() bool { return d.Snap.Get().Prefs.SelfReview }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.SelfReview = on })
			}),
			components.AmSwitchRow("独处自言自语", "长按舞台麦克风进入独处模式时定时说话", func() bool { return d.Snap.Get().Prefs.SelfTalk }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.SelfTalk = on })
			}),
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter},
				Children: []core.Node{
					core.Input{Placeholder: "免打扰开始 (00:30)", Value: func() string { return dndStart.Get() }, OnChange: func(v string) { dndStart.Set(v) }, Style: core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: 4, Color: theme.TextHi, FontSize: 13, Padding: core.Symmetric(8, 10)}},
					core.Text{Content: "—", Style: core.Style{Color: theme.Text2}},
					core.Input{Placeholder: "结束 (07:00)", Value: func() string { return dndEnd.Get() }, OnChange: func(v string) { dndEnd.Set(v) }, Style: core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: 4, Color: theme.TextHi, FontSize: 13, Padding: core.Symmetric(8, 10)}},
				},
			},
			core.Input{
				Placeholder: "自定义角色覆盖设定（留空则沿用服务端默认人设）",
				Multiline:   true,
				Value:       func() string { return persona.Get() },
				OnChange:    func(v string) { persona.Set(v) },
				Style:       theme.InputStyle(),
			},
		),
		components.AmSectionTitle("界面与闹钟铃声（Steins;Gate 原声）"),
		components.AmCard(
			components.AmSwitchRow("显示舞台字幕条", "在主舞台底部展示她的实时对白", func() bool { return d.Snap.Get().Prefs.ShowSubtitles }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.ShowSubtitles = on })
			}),
			components.AmSwitchRow("12 小时制时间显示", "闹钟列表与编辑使用上午/下午格式", func() bool { return d.Snap.Get().Prefs.Hour12 }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.Hour12 = on })
			}),
			components.AmSwitchRow("触觉震动反馈", "移动端操作与来电震动提醒", func() bool { return d.Snap.Get().Prefs.Vibration }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.Vibration = on })
			}),
		),
		components.AmCard(ringtoneRows...),
		components.AmSectionTitle("系统与双后端连接"),
		components.AmCard(
			components.AmSwitchRow("后台录音保活", "移动端锁屏通话使用前台服务保持连接", func() bool { return d.Snap.Get().Prefs.KeepAlive }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.KeepAlive = on })
			}),
			components.AmSwitchRow("常驻状态栏通知", "Android 宿主 standby 前台服务常驻通知", func() bool { return d.Snap.Get().Prefs.PersistentNotification }, func(on bool) {
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.PersistentNotification = on })
			}),
			components.AmListRow("权限与保活引导", "麦克风、摄像头、敏感 MCP 与 Android 厂商设置", "", func() { d.Push("permissions") }),
			core.View{
				TestID: "am-settings-backend-row",
				Style:  core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
				Children: []core.Node{
					components.AmToggleChip(
						"云端小智 WS 模式",
						func() bool { return d.Snap.Get().Prefs.BackendMode == backend.ModeCloud },
						func() { switchBackendMode(backend.ModeCloud) },
						"am-settings-mode-cloud",
					),
					components.AmToggleChip(
						"本地直连 core/session",
						func() bool { return d.Snap.Get().Prefs.BackendMode == backend.ModeLocal },
						func() { switchBackendMode(backend.ModeLocal) },
						"am-settings-mode-local",
					),
					components.AmButtonSmallFunc(
						func() string {
							fmtName := strings.ToUpper(strings.TrimSpace(d.Snap.Get().Prefs.UplinkFormat))
							if fmtName == "" {
								fmtName = "OPUS"
							}
							return "上行音频: " + fmtName
						},
						components.ButtonGhost,
						func() {
							next := "pcm"
							if d.Snap.Get().Prefs.UplinkFormat == "pcm" {
								next = "opus"
							}
							d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.UplinkFormat = next })
							d.Ctrl.Toast("上行音频格式已设为 "+strings.ToUpper(next), "info")
						},
						"am-settings-uplink-fmt",
					),
				},
			},
			core.Input{Placeholder: "Manager API 地址", Value: func() string { return mgrURL.Get() }, OnChange: func(v string) { mgrURL.Set(v) }, Style: theme.InputStyle()},
			core.Input{Placeholder: "Realtime WS 地址", Value: func() string { return wsURL.Get() }, OnChange: func(v string) { wsURL.Set(v) }, Style: theme.InputStyle()},
			core.Input{Placeholder: "本地配置文件路径（默认 ~/.amadeus/config.json）", Value: func() string { return localCfg.Get() }, OnChange: func(v string) { localCfg.Set(v) }, Style: theme.InputStyle()},
		),
		components.AmSectionTitle("账户与关于"),
		components.AmCard(
			components.AmListRow("修改登录密码", "更新当前云端账号密码并自动轮转 Token", "", func() { showChangePw.Set(!showChangePw.GetUntracked()) }),
			core.Show{
				When: func() bool { return showChangePw.Get() },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Column, Gap: 8, Padding: core.Symmetric(8, 0)},
						Children: []core.Node{
							core.Input{Placeholder: "当前密码", Masked: true, Value: func() string { return oldPw.Get() }, OnChange: func(v string) { oldPw.Set(v) }, Style: theme.InputStyle()},
							core.Input{Placeholder: "新密码（至少 6 位）", Masked: true, Value: func() string { return newPw.Get() }, OnChange: func(v string) { newPw.Set(v) }, Style: theme.InputStyle()},
							core.Input{Placeholder: "确认新密码", Masked: true, Value: func() string { return confirmPw.Get() }, OnChange: func(v string) { confirmPw.Set(v) }, Style: theme.InputStyle()},
							components.AmButton("确认修改密码", components.ButtonPrimary, submitPassword),
						},
					}
				},
			},
			components.AmListRow("检查更新 (v2.0.0 NSGo)", updateInfo.Get(), "", func() {
				updateInfo.Set("正在检查…")
				go func() {
					v, err := d.Ctrl.API.LatestNativeVersion(context.Background())
					cx.Post(func() {
						if err != nil || v == nil {
							updateInfo.Set("当前已是最新版本")
							return
						}
						updateInfo.Set(fmt.Sprintf("发现新版本 %s", v.VersionName))
						if v.DownloadURL != "" && d.Ctrl.Bridge != nil {
							d.Ctrl.Bridge.OpenURL(v.DownloadURL, nil)
						}
					})
				}()
			}),
			core.Show{
				When: func() bool { return d.Snap.Get().LoggedIn },
				Then: func(cx *core.Scope) core.Node {
					return components.AmButton("退出登录", components.ButtonDanger, func() {
						d.Ctrl.Logout()
						d.Ctrl.Toast("已退出登录", "info")
						d.PopToRoot()
					}, "am-settings-logout")
				},
			},
		),
	)
}
