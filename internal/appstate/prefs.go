package appstate

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// AppPrefs mirrors amadeus-system/src/app/platform/prefs.ts plus dual-backend settings.
type AppPrefs struct {
	IdleGreeting           bool                `json:"idleGreeting"`
	KeepAlive              bool                `json:"keepAlive"`
	PersistentNotification bool                `json:"persistentNotification"`
	DNDStart               string              `json:"dndStart"`
	DNDEnd                 string              `json:"dndEnd"`
	Vibration              bool                `json:"vibration"`
	ShowSubtitles          bool                `json:"showSubtitles"`
	Hour12                 bool                `json:"hour12"`
	AlarmRingtone          string              `json:"alarmRingtone"`
	SelfReview             bool                `json:"selfReview"`
	SelfTalk               bool                `json:"selfTalk"`
	HistoryContextTokens   int                 `json:"historyContextTokens"`
	BackendMode            backend.BackendMode `json:"backendMode"`
	ManagerBaseURL         string              `json:"managerBaseUrl"`
	RealtimeWSURL          string              `json:"realtimeWsUrl"`
	LocalConfigPath        string              `json:"localConfigPath"`
	UplinkFormat           string              `json:"uplinkFormat"` // "opus" (default) or "pcm"
	UserPersona            string              `json:"userPersona"`
}

func DefaultPrefs() AppPrefs {
	return AppPrefs{
		IdleGreeting:           true,
		KeepAlive:              true,
		PersistentNotification: true,
		DNDStart:               "00:30",
		DNDEnd:                 "07:00",
		Vibration:              true,
		ShowSubtitles:          true,
		Hour12:                 false,
		AlarmRingtone:          "gate-of-steiner",
		SelfReview:             true,
		SelfTalk:               true,
		HistoryContextTokens:   0,
		BackendMode:            backend.ModeCloud,
		ManagerBaseURL:         cloudapi.DefaultManagerBaseURL,
		RealtimeWSURL:          cloudapi.DefaultRealtimeWSURL,
		UplinkFormat:           "opus",
	}
}

const (
	prefsStorageKey       = "appPrefs"
	permissionsStorageKey = "am-permissions"
)

// PrefsStore manages persistent AppPrefs and sensitive MCP tool permission toggles.
type PrefsStore struct {
	mu        sync.RWMutex
	store     stage.KVStore
	prefs     AppPrefs
	perms     map[string]bool
	nextID    int
	listeners map[int]func(AppPrefs)
	permSubs  map[int]func(map[string]bool)
}

func NewPrefsStore(kv stage.KVStore) *PrefsStore {
	ps := &PrefsStore{
		store:     kv,
		prefs:     DefaultPrefs(),
		perms:     defaultSensitivePermissions(),
		listeners: map[int]func(AppPrefs){},
		permSubs:  map[int]func(map[string]bool){},
	}
	ps.Hydrate()
	return ps
}

func defaultSensitivePermissions() map[string]bool {
	return map[string]bool{
		"stage":        true,
		"alarm":        true,
		"memory":       true,
		"camera":       true,
		"notification": true,
		"vibrate":      true,
		"email":        true,
		"location":     false,
		"clipboard":    false,
		"phone":        false,
	}
}

func (p *PrefsStore) Hydrate() {
	p.mu.Lock()
	if p.store != nil {
		if raw, ok := p.store.GetString(prefsStorageKey); ok && raw != "" {
			next := DefaultPrefs()
			if err := json.Unmarshal([]byte(raw), &next); err == nil {
				if next.BackendMode == "" {
					next.BackendMode = backend.ModeCloud
				}
				if next.ManagerBaseURL == "" {
					next.ManagerBaseURL = cloudapi.DefaultManagerBaseURL
				}
				if next.RealtimeWSURL == "" {
					next.RealtimeWSURL = cloudapi.DefaultRealtimeWSURL
				}
				if next.UplinkFormat == "" {
					next.UplinkFormat = "opus"
				}
				p.prefs = next
			}
		}
		if raw, ok := p.store.GetString(permissionsStorageKey); ok && raw != "" {
			saved := map[string]bool{}
			if err := json.Unmarshal([]byte(raw), &saved); err == nil {
				merged := defaultSensitivePermissions()
				for k, v := range saved {
					merged[k] = v
				}
				p.perms = merged
			}
		}
	}
	p.mu.Unlock()
}

func (p *PrefsStore) Get() AppPrefs {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.prefs
}

func (p *PrefsStore) Update(fn func(*AppPrefs)) AppPrefs {
	p.mu.Lock()
	next := p.prefs
	fn(&next)
	p.prefs = next
	if p.store != nil {
		if raw, err := json.Marshal(next); err == nil {
			p.store.SetString(prefsStorageKey, string(raw))
		}
	}
	subs := make([]func(AppPrefs), 0, len(p.listeners))
	for _, s := range p.listeners {
		subs = append(subs, s)
	}
	p.mu.Unlock()
	for _, s := range subs {
		s(next)
	}
	return next
}

func (p *PrefsStore) OnChange(fn func(AppPrefs)) func() {
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	p.listeners[id] = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.listeners, id)
		p.mu.Unlock()
	}
}

func (p *PrefsStore) PermissionAllowed(key string) bool {
	if key == "" {
		return true
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	v, ok := p.perms[key]
	if !ok {
		return true
	}
	return v
}

func (p *PrefsStore) PermissionsSnapshot() map[string]bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	cp := make(map[string]bool, len(p.perms))
	for k, v := range p.perms {
		cp[k] = v
	}
	return cp
}

func (p *PrefsStore) SetPermission(key string, allowed bool) {
	p.mu.Lock()
	p.perms[key] = allowed
	if p.store != nil {
		if raw, err := json.Marshal(p.perms); err == nil {
			p.store.SetString(permissionsStorageKey, string(raw))
		}
	}
	snap := make(map[string]bool, len(p.perms))
	for k, v := range p.perms {
		snap[k] = v
	}
	subs := make([]func(map[string]bool), 0, len(p.permSubs))
	for _, fn := range p.permSubs {
		subs = append(subs, fn)
	}
	p.mu.Unlock()
	for _, fn := range subs {
		fn(snap)
	}
}

func (p *PrefsStore) OnPermissionsChange(fn func(map[string]bool)) func() {
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	p.permSubs[id] = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.permSubs, id)
		p.mu.Unlock()
	}
}

// FormatClock formats hour/minute in 12-hour or 24-hour format (mirrors prefs.ts).
func FormatClock(hour, minute int, hour12 bool) string {
	if !hour12 {
		return fmt.Sprintf("%02d:%02d", hour, minute)
	}
	period := "上午"
	if hour >= 12 {
		period = "下午"
	}
	h := hour % 12
	if h == 0 {
		h = 12
	}
	return fmt.Sprintf("%s %d:%02d", period, h, minute)
}

func parseHHMM(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 || len(parts[1]) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// IsInDndPeriod checks whether at falls inside [dndStart, dndEnd), supporting overnight ranges.
func IsInDndPeriod(p AppPrefs, at time.Time) bool {
	start, ok1 := parseHHMM(p.DNDStart)
	end, ok2 := parseHHMM(p.DNDEnd)
	if !ok1 || !ok2 || start == end {
		return false
	}
	now := at.Hour()*60 + at.Minute()
	if start < end {
		return now >= start && now < end
	}
	return now >= start || now < end
}
