package screens

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// Deps holds shared dependencies passed into every screen builder.
type Deps struct {
	Ctrl          *appstate.AppController
	Snap          *core.Signal[appstate.AppSnapshot]
	StageEngine   *core.Signal[*stage.Engine]
	StageCache    *stage.AssetImageCache
	DrawerOpen    *core.Signal[bool]
	SkinPicker    *core.Signal[SkinPickerState]
	GuestGateOpen *core.Signal[bool]

	Push       func(name string, param ...string)
	Replace    func(name string, param ...string)
	Pop        func()
	PopToRoot  func()
	SwitchSkin func(skin stage.SkinID) error
}

// PostAuthRoute mirrors onboarding.ts postAuthTarget(): first-time login/register
// routes through "permissions", subsequent logins route straight to "root" (stage).
func PostAuthRoute(d *Deps) string {
	if d != nil && d.Ctrl != nil && d.Ctrl.PermissionsSeen() {
		return "root"
	}
	return "permissions"
}

// NavigatePostAuth transitions after a successful login or registration.
func NavigatePostAuth(d *Deps) {
	if d == nil {
		return
	}
	if PostAuthRoute(d) == "permissions" {
		if d.PopToRoot != nil {
			d.PopToRoot()
		}
		if d.Push != nil {
			d.Push("permissions")
		}
		return
	}
	if d.PopToRoot != nil {
		d.PopToRoot()
	}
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
