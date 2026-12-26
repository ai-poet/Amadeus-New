//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

func trayMenuItems(showWindow, openReminders, quit func()) []desktop.MenuItem {
	return []desktop.MenuItem{
		{Label: "显示 Amadeus", OnSelect: showWindow},
		{Label: "提醒", OnSelect: openReminders},
		{Separator: true},
		{Label: "退出", Role: desktop.MenuQuit, OnSelect: quit},
	}
}

func setupTray(cx *core.Scope, showWindow func(), navigateTo func(string)) *desktop.Tray {
	return desktop.NewTray(cx, desktop.TrayOptions{
		Icon:    trayIconPNG(),
		Tooltip: "Amadeus",
		OnClick: showWindow,
		Menu: func() []desktop.MenuItem {
			return trayMenuItems(
				showWindow,
				func() {
					showWindow()
					navigateTo("/reminders")
				},
				func() {
					cx.Quit()
				},
			)
		},
	})
}
