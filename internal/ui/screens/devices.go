package screens

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// DevicesScreen implements /devices (DevicesView.vue):
// local virtual MAC device, bound ESP32 hardware list, 5-min online status,
// agent switching, and manual virtual device registration/binding.
func DevicesScreen(cx *core.Scope, d *Deps) core.Node {
	devices := newAnySignal[[]cloudapi.Device](cx, nil)
	agents := newAnySignal[[]cloudapi.Agent](cx, nil)
	loading := core.NewSignal(cx, true)

	load := func() {
		loading.Set(true)
		go func() {
			if d.Ctrl.Auth.IsLoggedIn() {
				devs, _ := d.Ctrl.Device.LoadDevices(context.Background())
				ags, _ := d.Ctrl.Device.LoadAgents(context.Background())
				cx.Post(func() {
					devices.Set(devs)
					agents.Set(ags)
				})
			}
			cx.Post(func() { loading.Set(false) })
		}()
	}
	load()

	bindVirtual := func() {
		if !d.Ctrl.Auth.IsLoggedIn() {
			d.Push("login")
			return
		}
		go func() {
			agentID := d.Ctrl.Device.ActiveAgentID()
			mac, err := d.Ctrl.Device.EnsureChatDevice(context.Background(), agentID, d.Ctrl.Auth.UserID())
			cx.Post(func() {
				if err != nil {
					d.Ctrl.Toast("绑定虚拟设备失败: "+err.Error(), "error")
					return
				}
				d.Ctrl.Toast("虚拟设备已就绪: "+mac, "success")
				load()
			})
		}()
	}

	return components.PageShell("她在哪里（设备管理）", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, load),
		components.AmEmphasisCard(
			core.Text{Content: "本机虚拟设备", Style: core.Style{Color: theme.GoldDim, FontFamily: theme.FontMono, FontSize: 11}},
			core.Text{Content: "MAC: " + d.Ctrl.Device.VirtualMAC(), Style: core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 14, FontWeight: core.FontWeightBold}},
			core.Text{Content: "Client ID: " + d.Ctrl.Device.ClientID(), Style: core.Style{Color: theme.Text2, FontFamily: theme.FontMono, FontSize: 11}},
			components.AmButtonSmall("注册并绑定本机设备", components.ButtonPrimary, bindVirtual),
		),
		components.AmSectionTitle("活跃角色（点击切换）"),
		core.Show{
			When: func() bool { return !loading.Get() && len(agents.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("暂无活跃角色", "登录账号后可在这里查看并切换活跃对话角色。", "", nil)
			},
		},
		components.AmCardIf(
			func() bool { return len(agents.Get()) > 0 },
			"am-devices-agents-card",
			core.Each(
				func() []cloudapi.Agent { return agents.Get() },
				func(a cloudapi.Agent) string { return a.ID.String() },
				func(cx *core.Scope, item func() cloudapi.Agent, _ func() int) core.Node {
					a := item()
					active := a.ID.String() == d.Ctrl.Device.ActiveAgentID()
					trailing := ""
					if active {
						trailing = "当前"
					}
					return components.AmListRow(a.AgentName, fmt.Sprintf("%s · %s", a.LLMModelName, a.TTSVoiceName), trailing, func() {
						d.Ctrl.Device.SetActiveAgentID(a.ID.String())
						d.Ctrl.Toast("已切换活跃角色："+a.AgentName, "success")
						go func() { _ = d.Ctrl.EnsureSession(context.Background(), "") }()
						load()
					})
				},
			),
		),
		components.AmSectionTitle("已绑定硬件与虚拟终端"),
		core.Show{
			When: func() bool { return !loading.Get() && len(devices.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("暂无绑定设备", "点击上方按钮自动注册本机虚拟设备，或绑定你的 ESP32 硬件。", "", nil)
			},
		},
		components.AmCardIf(
			func() bool { return len(devices.Get()) > 0 },
			"am-devices-list-card",
			core.Each(
				func() []cloudapi.Device { return devices.Get() },
				func(dev cloudapi.Device) string { return dev.ID.String() + dev.MacAddress },
				func(cx *core.Scope, item func() cloudapi.Device, _ func() int) core.Node {
					dev := item()
					name := dev.Alias
					if name == "" {
						name = dev.Board
					}
					if name == "" {
						name = dev.MacAddress
					}
					status := "离线"
					if appstate.IsDeviceOnline(dev.LastConnectedAt) {
						status = "在线"
					}
					return components.AmListRow(name, fmt.Sprintf("%s · %s", dev.MacAddress, dev.CurrentAgentName), status, nil)
				},
			),
		),
	)
}
