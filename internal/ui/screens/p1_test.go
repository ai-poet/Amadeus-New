package screens

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
)

type screenMemKV struct {
	m map[string]string
}

func (k *screenMemKV) GetString(key string) (string, bool) {
	v, ok := k.m[key]
	return v, ok
}

func (k *screenMemKV) SetString(key, val string) {
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[key] = val
}

func TestPostAuthRouteAndNavigatePostAuth(t *testing.T) {
	kv := &screenMemKV{}
	ctrl := appstate.NewAppController(appstate.ControllerOptions{KV: kv, DataDir: t.TempDir()})
	defer ctrl.Close()

	var events []string
	d := &Deps{
		Ctrl: ctrl,
		PopToRoot: func() {
			events = append(events, "popToRoot")
		},
		Push: func(name string, _ ...string) {
			events = append(events, "push:"+name)
		},
	}

	// First login/register -> route to permissions onboarding.
	if got := PostAuthRoute(d); got != "permissions" {
		t.Fatalf("first PostAuthRoute = %q, want permissions", got)
	}
	NavigatePostAuth(d)
	if len(events) != 2 || events[0] != "popToRoot" || events[1] != "push:permissions" {
		t.Fatalf("first NavigatePostAuth events = %v, want [popToRoot push:permissions]", events)
	}

	// Once seen -> route directly to root stage.
	ctrl.MarkPermissionsSeen()
	events = nil
	if got := PostAuthRoute(d); got != "root" {
		t.Fatalf("after MarkPermissionsSeen PostAuthRoute = %q, want root", got)
	}
	NavigatePostAuth(d)
	if len(events) != 1 || events[0] != "popToRoot" {
		t.Fatalf("subsequent NavigatePostAuth events = %v, want [popToRoot]", events)
	}
}

func TestFormatSystemAndNotificationPermissionStatus(t *testing.T) {
	permCases := map[core.PermissionStatus]string{
		core.PermissionGranted:     "已授权",
		core.PermissionNotGated:    "已授权",
		core.PermissionLimited:     "已授权",
		core.PermissionDenied:      "已拒绝",
		core.PermissionNotAsked:    "未申请",
		core.PermissionUnavailable: "平台不提供",
		core.PermissionUnknown:     "未知",
	}
	for st, want := range permCases {
		if got := formatSystemPermissionStatus(st); got != want {
			t.Errorf("formatSystemPermissionStatus(%v) = %q, want %q", st, got, want)
		}
	}

	notifCases := map[core.NotificationPermission]string{
		core.NotificationsGranted:     "已授权",
		core.NotificationsDenied:      "已拒绝",
		core.NotificationsNotAsked:    "未申请",
		core.NotificationsUnavailable: "平台不提供",
	}
	for st, want := range notifCases {
		if got := formatNotificationPermissionStatus(st); got != want {
			t.Errorf("formatNotificationPermissionStatus(%v) = %q, want %q", st, got, want)
		}
	}
}
