//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const hotkeysStorageKey = "desktop.hotkeys.v1"

type hotKeyPref struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Combination string `json:"combination"`
	Enabled     bool   `json:"enabled"`
}

func defaultHotKeyPrefs() []hotKeyPref {
	return []hotKeyPref{
		{
			ID:          "summon",
			Label:       "唤起快捷输入 / 主窗口",
			Combination: "alt+space",
			Enabled:     true,
		},
		{
			ID:          "toggle_pet",
			Label:       "显示 / 隐藏透明桌宠",
			Combination: "alt+shift+p",
			Enabled:     true,
		},
	}
}

type desktopPetActions interface {
	Toggle() error
	ToggleQuickInputOrShowMain(showMain func())
	ToggleSkin()
	ToggleAlwaysOnTop()
	ToggleClickThroughLocked()
	Status() host.PetStatus
}

type desktopMenuManager struct {
	cx         *core.Scope
	pet        desktopPetActions
	showWindow func()
	navigateTo func(string)
	prefsSig   *core.Signal[[]hotKeyPref]

	mu     sync.RWMutex
	prefs  []hotKeyPref
	states map[string]string
}

func setupDesktopMenuAndHotKeys(cx *core.Scope, pet desktopPetActions, showWindow func(), navigateTo func(string)) *desktopMenuManager {
	if cx == nil {
		return nil
	}
	initial := loadHotKeyPrefs(cx)
	mgr := &desktopMenuManager{
		cx:         cx,
		pet:        pet,
		showWindow: showWindow,
		navigateTo: navigateTo,
		prefsSig:   core.NewSignalFunc(cx, append([]hotKeyPref(nil), initial...), nil),
		prefs:      initial,
		states:     make(map[string]string),
	}
	mgr.installMenu()
	mgr.bindHotKeysEffect()
	return mgr
}

func loadHotKeyPrefs(cx *core.Scope) []hotKeyPref {
	defaults := defaultHotKeyPrefs()
	if cx == nil {
		return defaults
	}
	raw, ok := cx.Storage().GetItem(hotkeysStorageKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return defaults
	}
	var saved []hotKeyPref
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || len(saved) == 0 {
		return defaults
	}
	byID := make(map[string]hotKeyPref, len(saved))
	for _, s := range saved {
		byID[s.ID] = s
	}
	out := make([]hotKeyPref, 0, len(defaults))
	for _, d := range defaults {
		if s, found := byID[d.ID]; found {
			if strings.TrimSpace(s.Combination) != "" {
				d.Combination = strings.TrimSpace(s.Combination)
			}
			d.Enabled = s.Enabled
		}
		out = append(out, d)
	}
	return out
}

func (m *desktopMenuManager) savePrefsLocked() {
	if m.cx == nil {
		return
	}
	if raw, err := json.Marshal(m.prefs); err == nil {
		_ = m.cx.Storage().SetItem(hotkeysStorageKey, string(raw))
	}
}

func (m *desktopMenuManager) installMenu() {
	if m.cx == nil {
		return
	}
	openRoute := func(path string) {
		if m.showWindow != nil {
			m.showWindow()
		}
		if m.navigateTo != nil {
			m.navigateTo(path)
		}
	}

	items := []desktop.MenuItem{
		{
			Label: "Amadeus",
			Items: []desktop.MenuItem{
				{Label: "关于 Amadeus", Role: desktop.MenuAbout},
				{Separator: true},
				{Label: "偏好设置…", Shortcut: "mod+,", OnSelect: func() { openRoute("/settings") }},
				{Label: "连接与模型（Provider）…", Shortcut: "mod+shift+m", OnSelect: func() { openRoute("/providers") }},
				{Label: "定时提醒…", OnSelect: func() { openRoute("/reminders") }},
				{Separator: true},
				{Label: "隐藏 Amadeus", Role: desktop.MenuHide},
				{Label: "隐藏其他", Role: desktop.MenuHideOthers},
				{Label: "全部显示", Role: desktop.MenuShowAll},
				{Separator: true},
				{Label: "退出 Amadeus", Role: desktop.MenuQuit, OnSelect: func() { m.cx.Quit() }},
			},
		},
		{
			Label: "编辑",
			Items: []desktop.MenuItem{
				{Label: "撤销", Role: desktop.MenuUndo},
				{Label: "重做", Role: desktop.MenuRedo},
				{Separator: true},
				{Label: "剪切", Role: desktop.MenuCut},
				{Label: "复制", Role: desktop.MenuCopy},
				{Label: "粘贴", Role: desktop.MenuPaste},
				{Label: "全选", Role: desktop.MenuSelectAll},
			},
		},
		{
			Label: "桌宠",
			Items: []desktop.MenuItem{
				{
					Label:    "显示 / 隐藏桌宠",
					Shortcut: "mod+shift+p",
					OnSelect: func() {
						if m.pet != nil {
							_ = m.pet.Toggle()
						}
					},
				},
				{
					Label: "切换桌宠服装（默认 / 圣诞）",
					OnSelect: func() {
						if m.pet != nil {
							m.pet.ToggleSkin()
						}
					},
				},
				{Separator: true},
				{
					Label: "切换始终置顶",
					OnSelect: func() {
						if m.pet != nil {
							m.pet.ToggleAlwaysOnTop()
						}
					},
				},
				{
					Label: "切换锁定鼠标穿透",
					OnSelect: func() {
						if m.pet != nil {
							m.pet.ToggleClickThroughLocked()
						}
					},
				},
			},
		},
		{
			Label: "窗口",
			Role:  desktop.MenuWindowMenu,
			Items: []desktop.MenuItem{
				{Label: "最小化", Role: desktop.MenuMinimize},
				{Label: "缩放", Role: desktop.MenuZoom},
				{Separator: true},
				{Label: "显示主窗口", OnSelect: func() {
					if m.showWindow != nil {
						m.showWindow()
					}
				}},
				{Label: "前置全部窗口", Role: desktop.MenuBringAllToFront},
			},
		},
	}
	desktop.SetApplicationMenu(m.cx, items)
}

func (m *desktopMenuManager) bindHotKeysEffect() {
	if m.cx == nil || m.cx.Disposed() {
		return
	}
	// Each time prefsSig changes, NSGo disposes the previous effect owner
	// (unregistering old global shortcuts) before registering the new set.
	m.cx.Effect(func() {
		curPrefs := m.prefsSig.Get()
		m.mu.Lock()
		m.states = make(map[string]string, len(curPrefs))
		for _, p := range curPrefs {
			if !p.Enabled || strings.TrimSpace(p.Combination) == "" {
				m.states[p.ID] = "disabled"
			} else {
				m.states[p.ID] = "pending"
			}
		}
		m.mu.Unlock()

		for _, pref := range curPrefs {
			p := pref
			if !p.Enabled || strings.TrimSpace(p.Combination) == "" {
				continue
			}
			var action func()
			switch p.ID {
			case "summon":
				action = func() {
					if m.pet != nil {
						m.pet.ToggleQuickInputOrShowMain(m.showWindow)
						return
					}
					if m.showWindow != nil {
						m.showWindow()
					}
				}
			case "toggle_pet":
				action = func() {
					if m.pet != nil {
						_ = m.pet.Toggle()
					}
				}
			default:
				continue
			}
			hk := desktop.RegisterHotKey(m.cx, p.Combination, action)
			if hk == nil {
				m.mu.Lock()
				m.states[p.ID] = "unsupported"
				m.mu.Unlock()
				continue
			}
			m.cx.Effect(func() {
				st := mapHotKeyState(hk.State())
				m.mu.Lock()
				m.states[p.ID] = st
				m.mu.Unlock()
			})
		}
	})
}

func mapHotKeyState(st desktop.HotKeyState) string {
	switch st {
	case desktop.HotKeyRegistered:
		return "registered"
	case desktop.HotKeyTaken:
		return "taken"
	case desktop.HotKeyPending:
		return "pending"
	default:
		return "unsupported"
	}
}

func (m *desktopMenuManager) Capabilities() []host.HotKeyCap {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]host.HotKeyCap, 0, len(m.prefs))
	for _, p := range m.prefs {
		st := m.states[p.ID]
		if st == "" {
			if p.Enabled {
				st = "pending"
			} else {
				st = "disabled"
			}
		}
		out = append(out, host.HotKeyCap{
			ID:          p.ID,
			Label:       p.Label,
			Combination: p.Combination,
			Enabled:     p.Enabled,
			State:       st,
		})
	}
	return out
}

func (m *desktopMenuManager) UpdateHotKey(req host.HotKeyUpdateRequest) ([]host.HotKeyCap, error) {
	if m == nil || m.cx == nil || m.cx.Disposed() {
		return nil, errors.New("desktop menu manager unavailable")
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return nil, errors.New("hotkey id is required")
	}
	done := make(chan error, 1)
	m.cx.Post(func() {
		if m.cx.Disposed() {
			done <- errors.New("app scope disposed")
			return
		}
		m.mu.Lock()
		found := false
		for i := range m.prefs {
			if m.prefs[i].ID == id {
				found = true
				if req.Enabled != nil {
					m.prefs[i].Enabled = *req.Enabled
				}
				if req.Combination != nil {
					comb := strings.TrimSpace(*req.Combination)
					if comb == "" {
						m.mu.Unlock()
						done <- errors.New("快捷键组合不能为空")
						return
					}
					m.prefs[i].Combination = comb
				}
				break
			}
		}
		if !found {
			m.mu.Unlock()
			done <- errors.New("未知的快捷键项")
			return
		}
		m.savePrefsLocked()
		nextCopy := append([]hotKeyPref(nil), m.prefs...)
		m.mu.Unlock()
		m.prefsSig.Set(nextCopy)
		done <- nil
	})
	if err := <-done; err != nil {
		return nil, err
	}
	return m.Capabilities(), nil
}
