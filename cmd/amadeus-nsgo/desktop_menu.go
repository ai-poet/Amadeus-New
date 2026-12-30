//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/updater"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const hotkeysStorageKey = "desktop.hotkeys.v1"

const hotKeyRebindTimeout = 2 * time.Second

var (
	// ErrHotKeyTaken indicates the requested combination is already held by
	// another shortcut or application; the previous combination is preserved.
	ErrHotKeyTaken = errors.New("快捷键组合已被占用，已保留原组合")
	// ErrHotKeyUnsupported indicates the platform/session cannot register this
	// global shortcut; the previous combination is preserved.
	ErrHotKeyUnsupported = errors.New("当前平台或会话不支持该全局快捷键")
)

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
		{
			ID:          "summon_dialog",
			Label:       "唤起她并聚焦输入框",
			Combination: "ctrl+shift+a",
			Enabled:     true,
		},
	}
}

// hotKeyCombinationShared reports whether combination belongs to the family of
// combinations that GNOME and KDE (and several desktop helpers) bind by default
// for system actions such as focus/launch. On Windows and X11 both the desktop
// and the app still receive the press, so the shortcut works (NSGo reports it
// as registered); the UI only warns that the key press is shared.
func hotKeyCombinationShared(raw string) bool {
	norm := normalizeHotKeyCombination(raw)
	switch norm {
	case "ctrl+alt+left", "ctrl+alt+right", "ctrl+alt+up", "ctrl+alt+down",
		"ctrl+alt+home", "ctrl+alt+pageup", "ctrl+alt+pagedown",
		"ctrl+alt+l", "ctrl+alt+delete", "ctrl+alt+t", "ctrl+alt+d",
		"super+d", "super+l", "super+l+shift", "super+tab", "super+left", "super+right":
		return true
	}
	if strings.HasPrefix(norm, "super+") && len(norm) == len("super+")+1 && norm[len("super+")] >= '0' && norm[len("super+")] <= '9' {
		return true
	}
	return false
}

func normalizeHotKeyCombination(raw string) string {
	parts := strings.Split(strings.TrimSpace(raw), "+")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.ToLower(strings.TrimSpace(p))
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "+")
}

type desktopPetActions interface {
	Toggle() error
	ToggleQuickInputOrShowMain(showMain func())
	ToggleSkin()
	ToggleAlwaysOnTop()
	ToggleClickThroughLocked()
	Status() host.PetStatus
}

type rebindAttempt struct {
	id             string
	oldCombination string
	newCombination string
	oldEnabled     bool
	oldState       string
	seq            uint64
	resultCh       chan string
}

type desktopMenuManager struct {
	cx             *core.Scope
	pet            desktopPetActions
	showWindow     func()
	navigateTo     func(string)
	emitEvent      func(string, any)
	onStateChanged func()
	// Per-hotkey reactive signals (DEEP-07): updating one shortcut only
	// disposes and re-registers that shortcut's own Effect, never flickering
	// unrelated hotkeys back to "pending".
	prefSigs map[string]*core.Signal[hotKeyPref]

	mu            sync.RWMutex
	prefs         []hotKeyPref
	states        map[string]string
	shared        map[string]bool
	pendingRebind map[string]*rebindAttempt
	rebindSeq     uint64
	settleWaiters []chan struct{}
}

func setupDesktopMenuAndHotKeys(
	cx *core.Scope,
	pet desktopPetActions,
	showWindow func(),
	navigateTo func(string),
	emitEvent func(string, any),
	onStateChanged func(),
) *desktopMenuManager {
	if cx == nil {
		return nil
	}
	initial := loadHotKeyPrefs(cx)
	prefSigs := make(map[string]*core.Signal[hotKeyPref], len(initial))
	for _, p := range initial {
		prefSigs[p.ID] = core.NewSignal(cx, p)
	}
	mgr := &desktopMenuManager{
		cx:             cx,
		pet:            pet,
		showWindow:     showWindow,
		navigateTo:     navigateTo,
		emitEvent:      emitEvent,
		onStateChanged: onStateChanged,
		prefSigs:       prefSigs,
		prefs:          initial,
		states:         make(map[string]string),
		shared:         make(map[string]bool),
		pendingRebind:  make(map[string]*rebindAttempt),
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
				{Label: "检查更新…", OnSelect: func() { updater.Check(m.cx) }},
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

func (m *desktopMenuManager) actionForHotKey(id string) func() {
	switch id {
	case "summon":
		return func() {
			if m.pet != nil {
				m.pet.ToggleQuickInputOrShowMain(m.showWindow)
				return
			}
			if m.showWindow != nil {
				m.showWindow()
			}
		}
	case "toggle_pet":
		return func() {
			if m.pet != nil {
				_ = m.pet.Toggle()
			}
		}
	case "summon_dialog":
		return func() {
			// Non-disruptive: if the main window is already active and
			// visible in the foreground, only focus the chat input.
			alreadyFront := false
			if m.cx != nil && !m.cx.Disposed() {
				w := m.cx.MainWindow()
				alreadyFront = m.cx.Env().Lifecycle() == core.LifecycleActive && (w == nil || w.Visible())
			}
			if !alreadyFront && m.showWindow != nil {
				m.showWindow()
			}
			if m.emitEvent != nil {
				m.emitEvent("dialog.focusInput", map[string]any{
					"source": "hotkey",
					"id":     "summon_dialog",
				})
			}
		}
	default:
		return nil
	}
}

func (m *desktopMenuManager) bindHotKeysEffect() {
	if m.cx == nil || m.cx.Disposed() {
		return
	}
	// Each hotkey gets its own independent Effect keyed to prefSigs[id], so
	// updating or rolling back one hotkey never disposes or resets unrelated
	// hotkeys to "pending" (DEEP-07).
	for _, initPref := range m.prefs {
		id := initPref.ID
		sig := m.prefSigs[id]
		action := m.actionForHotKey(id)
		if sig == nil || action == nil {
			continue
		}
		m.cx.Effect(func() {
			p := sig.Get()
			comb := strings.TrimSpace(p.Combination)
			m.mu.Lock()
			if !p.Enabled || comb == "" {
				m.states[id] = "disabled"
				m.shared[id] = false
				m.notifySettleWaitersLocked()
				m.mu.Unlock()
				return
			}
			m.states[id] = "pending"
			m.shared[id] = false
			m.mu.Unlock()

			hk := desktop.RegisterHotKey(m.cx, comb, action)
			if hk == nil {
				m.handleHotKeyState(id, comb, "unsupported")
				return
			}
			m.cx.Effect(func() {
				st := mapHotKeyState(hk.State())
				m.handleHotKeyState(id, comb, st)
			})
		})
	}
}

func (m *desktopMenuManager) handleHotKeyState(id, combination, st string) {
	var rollbackPref *hotKeyPref
	var notifyChanged bool

	m.mu.Lock()
	prevState := m.states[id]
	m.states[id] = st
	m.shared[id] = st == "registered" && hotKeyCombinationShared(combination)
	if prevState != st {
		notifyChanged = true
	}
	if st != "pending" {
		if att, ok := m.pendingRebind[id]; ok && att.newCombination == combination {
			delete(m.pendingRebind, id)
			switch st {
			case "registered":
				m.savePrefsLocked()
				select {
				case att.resultCh <- "registered":
				default:
				}
			case "taken", "unsupported":
				// Preserve the old combination without crashing.
				for i := range m.prefs {
					if m.prefs[i].ID == id {
						m.prefs[i].Combination = att.oldCombination
						m.prefs[i].Enabled = att.oldEnabled
						if st == "taken" || att.oldState == "registered" || !att.oldEnabled {
							cp := m.prefs[i]
							rollbackPref = &cp
						}
						break
					}
				}
				m.savePrefsLocked()
				select {
				case att.resultCh <- st:
				default:
				}
			}
		}
	}
	m.notifySettleWaitersLocked()
	onChanged := m.onStateChanged
	m.mu.Unlock()

	if rollbackPref != nil && m.cx != nil && !m.cx.Disposed() {
		rp := *rollbackPref
		m.cx.Post(func() {
			if !m.cx.Disposed() {
				if sig := m.prefSigs[rp.ID]; sig != nil {
					sig.Set(rp)
				}
			}
		})
	}
	if notifyChanged && onChanged != nil && st != "pending" {
		onChanged()
	}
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
		if !p.Enabled || strings.TrimSpace(p.Combination) == "" {
			st = "disabled"
		} else if st == "" {
			st = "pending"
		}
		out = append(out, host.HotKeyCap{
			ID:                p.ID,
			Label:             p.Label,
			Combination:       p.Combination,
			Enabled:           p.Enabled,
			State:             st,
			SharedCombination: st == "registered" && m.shared[p.ID],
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

	type scheduleRes struct {
		attempt *rebindAttempt
		err     error
	}
	done := make(chan scheduleRes, 1)
	m.cx.Post(func() {
		if m.cx.Disposed() {
			done <- scheduleRes{err: errors.New("app scope disposed")}
			return
		}
		m.mu.Lock()
		idx := -1
		for i := range m.prefs {
			if m.prefs[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			m.mu.Unlock()
			done <- scheduleRes{err: errors.New("未知的快捷键项")}
			return
		}

		oldComb := m.prefs[idx].Combination
		oldEnabled := m.prefs[idx].Enabled
		oldState := m.states[id]

		nextComb := oldComb
		nextEnabled := oldEnabled
		if req.Enabled != nil {
			nextEnabled = *req.Enabled
		}
		if req.Combination != nil {
			comb := normalizeHotKeyCombination(*req.Combination)
			if comb == "" {
				m.mu.Unlock()
				done <- scheduleRes{err: errors.New("快捷键组合不能为空")}
				return
			}
			nextComb = comb
		}

		// Check duplicate combination against other enabled hotkeys before applying.
		if nextEnabled {
			normNext := normalizeHotKeyCombination(nextComb)
			for j, other := range m.prefs {
				if j == idx || !other.Enabled {
					continue
				}
				if normalizeHotKeyCombination(other.Combination) == normNext {
					m.mu.Unlock()
					done <- scheduleRes{err: fmt.Errorf("%w（%s）", ErrHotKeyTaken, nextComb)}
					return
				}
			}
		}

		var attempt *rebindAttempt
		combChanged := nextComb != oldComb
		if nextEnabled && (combChanged || !oldEnabled) {
			m.rebindSeq++
			attempt = &rebindAttempt{
				id:             id,
				oldCombination: oldComb,
				newCombination: nextComb,
				oldEnabled:     oldEnabled,
				oldState:       oldState,
				seq:            m.rebindSeq,
				resultCh:       make(chan string, 1),
			}
			m.pendingRebind[id] = attempt
		} else {
			delete(m.pendingRebind, id)
		}

		m.prefs[idx].Combination = nextComb
		m.prefs[idx].Enabled = nextEnabled
		if !nextEnabled {
			m.states[id] = "disabled"
		} else if combChanged || !oldEnabled {
			m.states[id] = "pending"
		}
		if attempt == nil {
			m.savePrefsLocked()
		}
		updatedPref := m.prefs[idx]
		m.mu.Unlock()

		if sig := m.prefSigs[id]; sig != nil {
			sig.Set(updatedPref)
		}
		done <- scheduleRes{attempt: attempt}
	})

	res := <-done
	if res.err != nil {
		return m.Capabilities(), res.err
	}
	if res.attempt != nil {
		select {
		case outcome := <-res.attempt.resultCh:
			switch outcome {
			case "taken":
				m.waitAllEnabledSettled(500 * time.Millisecond)
				return m.Capabilities(), fmt.Errorf("%w（%s）", ErrHotKeyTaken, res.attempt.newCombination)
			case "unsupported":
				m.waitAllEnabledSettled(500 * time.Millisecond)
				return m.Capabilities(), fmt.Errorf("%w（%s）", ErrHotKeyUnsupported, res.attempt.newCombination)
			}
		case <-time.After(hotKeyRebindTimeout):
			// Platform (e.g. Wayland global-shortcuts portal) is still pending;
			// pendingRebind stays armed to rollback if declined later.
		}
	}
	// NSGo's rt.sendHotKeys() momentarily resets every registered hotkey to
	// Pending and re-applies the batch; wait briefly for all enabled hotkeys
	// to finish reporting their state so UpdateHotKey never returns an
	// unrelated shortcut stuck in "pending" (DEEP-07).
	m.waitAllEnabledSettled(500 * time.Millisecond)
	return m.Capabilities(), nil
}

func (m *desktopMenuManager) allEnabledSettledLocked() bool {
	for _, p := range m.prefs {
		if !p.Enabled || strings.TrimSpace(p.Combination) == "" {
			continue
		}
		st := m.states[p.ID]
		if st == "" || st == "pending" {
			return false
		}
	}
	return true
}

func (m *desktopMenuManager) notifySettleWaitersLocked() {
	if !m.allEnabledSettledLocked() || len(m.settleWaiters) == 0 {
		return
	}
	for _, ch := range m.settleWaiters {
		close(ch)
	}
	m.settleWaiters = nil
}

func (m *desktopMenuManager) waitAllEnabledSettled(timeout time.Duration) {
	m.mu.Lock()
	if m.allEnabledSettledLocked() {
		m.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	m.settleWaiters = append(m.settleWaiters, ch)
	m.mu.Unlock()

	select {
	case <-ch:
	case <-time.After(timeout):
	}
}
