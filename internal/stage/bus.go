package stage

import (
	"encoding/json"
	"sync"
	"time"
)

// SceneMode selects automatic clock-driven time of day or manual user override.
type SceneMode string

const (
	SceneModeAuto   SceneMode = "auto"
	SceneModeManual SceneMode = "manual"
)

// SceneState is the single source of truth for the stage background scene.
type SceneState struct {
	Place ScenePlace `json:"place"`
	Time  SceneTime  `json:"time"`
	Mode  SceneMode  `json:"mode"`
}

// DisplayPrefs controls stage visual animation switches.
type DisplayPrefs struct {
	AutoBlink bool `json:"autoBlink"`
	Breathing bool `json:"breathing"`
	LipSync   bool `json:"lipSync"`
}

func DefaultDisplayPrefs() DisplayPrefs {
	return DisplayPrefs{AutoBlink: true, Breathing: true, LipSync: true}
}

const (
	dayStartHour   = 6
	nightStartHour = 18

	keySceneMode  = "stage.sceneMode"
	keyScenePlace = "stage.scenePlace"
	keySceneTime  = "stage.sceneTime"
	keyDisplay    = "stage.display"
)

// TimeOfDay maps local clock hour [6, 18) to noon and outside to night.
func TimeOfDay(at time.Time) SceneTime {
	h := at.Hour()
	if h >= dayStartHour && h < nightStartHour {
		return SceneNoon
	}
	return SceneNight
}

func isPlace(v string) bool {
	return v == string(SceneDesk) || v == string(SceneLounge)
}

// NormalizeTime maps legacy 4-slot times (morning/dusk) onto noon/night.
func NormalizeTime(v string) (SceneTime, bool) {
	switch v {
	case "noon", "morning":
		return SceneNoon, true
	case "night", "dusk":
		return SceneNight, true
	default:
		return "", false
	}
}

// KVStore is a minimal string KV abstraction implemented by NSGo cx.Storage() or memory maps in tests.
type KVStore interface {
	GetString(key string) (string, bool)
	SetString(key, value string)
}

// Bus mirrors amadeus-system/src/app/stage/bus.ts as the global stage & scene coordinator.
type Bus struct {
	mu      sync.RWMutex
	engine  *Engine
	scene   SceneState
	display DisplayPrefs
	store   KVStore
	nowFn   func() time.Time

	nextID           int
	sceneListeners   map[int]func(SceneState)
	displayListeners map[int]func(DisplayPrefs)

	stopTick chan struct{}
}

// NewBus creates a StageBus with default scene (lounge, auto time of day) and display prefs.
func NewBus(store KVStore) *Bus {
	now := time.Now
	return &Bus{
		scene:            SceneState{Place: SceneLounge, Time: TimeOfDay(now()), Mode: SceneModeAuto},
		display:          DefaultDisplayPrefs(),
		store:            store,
		nowFn:            now,
		sceneListeners:   map[int]func(SceneState){},
		displayListeners: map[int]func(DisplayPrefs){},
	}
}

// SetNow overrides the clock function (for tests).
func (b *Bus) SetNow(fn func() time.Time) {
	b.mu.Lock()
	b.nowFn = fn
	b.mu.Unlock()
}

// Hydrate restores persisted scene and display preferences.
func (b *Bus) Hydrate() {
	b.mu.Lock()
	if b.store != nil {
		placeStr, _ := b.store.GetString(keyScenePlace)
		timeStr, _ := b.store.GetString(keySceneTime)
		modeStr, _ := b.store.GetString(keySceneMode)

		mode := SceneModeAuto
		if modeStr == string(SceneModeManual) {
			mode = SceneModeManual
		}
		place := SceneLounge
		if isPlace(placeStr) {
			place = ScenePlace(placeStr)
		}
		scTime := TimeOfDay(b.nowFn())
		if mode == SceneModeManual {
			if saved, ok := NormalizeTime(timeStr); ok {
				scTime = saved
			}
		}
		b.scene = SceneState{Place: place, Time: scTime, Mode: mode}

		if raw, ok := b.store.GetString(keyDisplay); ok && raw != "" {
			prefs := DefaultDisplayPrefs()
			if err := json.Unmarshal([]byte(raw), &prefs); err == nil {
				b.display = prefs
			}
		}
	}
	sc := b.scene
	dp := b.display
	sListeners := b.copySceneListenersLocked()
	dListeners := b.copyDisplayListenersLocked()
	b.mu.Unlock()

	for _, fn := range sListeners {
		fn(sc)
	}
	for _, fn := range dListeners {
		fn(dp)
	}
}

func (b *Bus) Engine() *Engine {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.engine
}

func (b *Bus) Attach(engine *Engine) {
	b.mu.Lock()
	b.engine = engine
	b.mu.Unlock()
}

// Detach detaches engine only if it is still the active engine (prevents route-switch race).
func (b *Bus) Detach(engine *Engine) {
	b.mu.Lock()
	if engine == nil || b.engine == engine {
		b.engine = nil
	}
	b.mu.Unlock()
}

func (b *Bus) Scene() SceneState {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.scene
}

func (b *Bus) Display() DisplayPrefs {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.display
}

func (b *Bus) SetScene(place ScenePlace, t SceneTime, mode SceneMode) {
	b.mu.Lock()
	if mode == "" {
		mode = b.scene.Mode
	}
	b.scene = SceneState{Place: place, Time: t, Mode: mode}
	if b.store != nil {
		b.store.SetString(keyScenePlace, string(place))
		b.store.SetString(keySceneTime, string(t))
		b.store.SetString(keySceneMode, string(mode))
	}
	sc := b.scene
	listeners := b.copySceneListenersLocked()
	b.mu.Unlock()

	for _, fn := range listeners {
		fn(sc)
	}
}

func (b *Bus) SetPlace(place ScenePlace) {
	sc := b.Scene()
	b.SetScene(place, sc.Time, sc.Mode)
}

func (b *Bus) UseAutoTime() {
	b.mu.RLock()
	place := b.scene.Place
	t := TimeOfDay(b.nowFn())
	b.mu.RUnlock()
	b.SetScene(place, t, SceneModeAuto)
}

func (b *Bus) SetDisplay(fn func(*DisplayPrefs)) {
	b.mu.Lock()
	next := b.display
	fn(&next)
	b.display = next
	if b.store != nil {
		if raw, err := json.Marshal(next); err == nil {
			b.store.SetString(keyDisplay, string(raw))
		}
	}
	listeners := b.copyDisplayListenersLocked()
	b.mu.Unlock()

	for _, l := range listeners {
		l(next)
	}
}

func (b *Bus) OnSceneChange(fn func(SceneState)) func() {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.sceneListeners[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.sceneListeners, id)
		b.mu.Unlock()
	}
}

func (b *Bus) OnDisplayChange(fn func(DisplayPrefs)) func() {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.displayListeners[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.displayListeners, id)
		b.mu.Unlock()
	}
}

// RefreshAutoTime checks clock boundaries and updates scene time when in auto mode.
func (b *Bus) RefreshAutoTime() bool {
	b.mu.Lock()
	if b.scene.Mode != SceneModeAuto {
		b.mu.Unlock()
		return false
	}
	next := TimeOfDay(b.nowFn())
	if next == b.scene.Time {
		b.mu.Unlock()
		return false
	}
	b.scene.Time = next
	if b.store != nil {
		b.store.SetString(keySceneTime, string(next))
	}
	sc := b.scene
	listeners := b.copySceneListenersLocked()
	b.mu.Unlock()

	for _, fn := range listeners {
		fn(sc)
	}
	return true
}

// StartAutoTick polls time-of-day once per minute until StopAutoTick is called.
func (b *Bus) StartAutoTick() {
	b.mu.Lock()
	if b.stopTick != nil {
		b.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	b.stopTick = ch
	b.mu.Unlock()

	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ch:
				return
			case <-ticker.C:
				b.RefreshAutoTime()
			}
		}
	}()
}

func (b *Bus) StopAutoTick() {
	b.mu.Lock()
	ch := b.stopTick
	b.stopTick = nil
	b.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (b *Bus) copySceneListenersLocked() []func(SceneState) {
	out := make([]func(SceneState), 0, len(b.sceneListeners))
	for _, fn := range b.sceneListeners {
		out = append(out, fn)
	}
	return out
}

func (b *Bus) copyDisplayListenersLocked() []func(DisplayPrefs) {
	out := make([]func(DisplayPrefs), 0, len(b.displayListeners))
	for _, fn := range b.displayListeners {
		out = append(out, fn)
	}
	return out
}
