//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

func trayMenuItems(showWindow, openReminders, quit func()) []desktop.MenuItem {
	items := []desktop.MenuItem{
		{Label: "显示 Amadeus", OnSelect: showWindow},
		{Label: "提醒", OnSelect: openReminders},
	}

	if togglePtr := desktopPetTrayHooks.togglePet.Load(); togglePtr != nil && *togglePtr != nil {
		petVisible := false
		if visPtr := desktopPetTrayHooks.isPetVisible.Load(); visPtr != nil && *visPtr != nil {
			petVisible = (*visPtr)()
		}
		label := "开启透明桌宠"
		if petVisible {
			label = "隐藏透明桌宠"
		}
		items = append(items, desktop.MenuItem{Separator: true})
		items = append(items, desktop.MenuItem{Label: label, OnSelect: *togglePtr})

		if lockPtr := desktopPetTrayHooks.isPetClickLock.Load(); lockPtr != nil && *lockPtr != nil && (*lockPtr)() {
			if unlockPtr := desktopPetTrayHooks.unlockPet.Load(); unlockPtr != nil && *unlockPtr != nil {
				items = append(items, desktop.MenuItem{Label: "解锁桌宠穿透", OnSelect: *unlockPtr})
			}
		}
	}

	items = append(items,
		desktop.MenuItem{Separator: true},
		desktop.MenuItem{Label: "退出", Role: desktop.MenuQuit, OnSelect: quit},
	)
	return items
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
