package screens

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// Deps holds shared dependencies passed into every screen builder.
type Deps struct {
	Ctrl           *appstate.AppController
	Snap           *core.Signal[appstate.AppSnapshot]
	StageEngine    *core.Signal[*stage.Engine]
	StageCache     *stage.AssetImageCache
	DrawerOpen     *core.Signal[bool]
	SkinPicker     *core.Signal[SkinPickerState]

	Push       func(name string, param ...string)
	Replace    func(name string, param ...string)
	Pop        func()
	PopToRoot  func()
	SwitchSkin func(skin stage.SkinID) error
}

func (d *Deps) OpenDrawer() {
	if d.DrawerOpen != nil {
		d.DrawerOpen.Set(true)
	}
}

func (d *Deps) CloseDrawer() {
	if d.DrawerOpen != nil {
		d.DrawerOpen.Set(false)
	}
}

// newAnySignal wraps core.NewSignalFunc for slices and non-comparable structs.
func newAnySignal[T any](cx *core.Scope, initial T) *core.Signal[T] {
	return core.NewSignalFunc(cx, initial, func(a, b T) bool { return false })
}
