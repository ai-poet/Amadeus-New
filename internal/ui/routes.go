package ui

import "strings"

// RouteName identifies each of the 29 production Amadeus screens (Live2D & /legacy removed).
type RouteName string

const (
	// Primary (4)
	RouteStage   RouteName = "stage"   // /chat
	RouteMemory  RouteName = "memory"  // /memory
	RouteTools   RouteName = "tools"   // /tools
	RouteProfile RouteName = "profile" // /me

	// Auth & Guide (4)
	RouteLogin            RouteName = "login"             // /login
	RouteRegister         RouteName = "register"          // /register
	RouteRetrievePassword RouteName = "retrieve-password" // /retrieve-password
	RoutePermissions      RouteName = "permissions"       // /permissions

	// Voice, Vision & History (6)
	RouteVoice          RouteName = "voice"            // /voice (TogetherView)
	RouteIncomingCall   RouteName = "call"             // /call
	RouteVision         RouteName = "vision"           // /vision
	RouteHistory        RouteName = "history"          // /history (RINE)
	RouteSessionArchive RouteName = "history-sessions" // /history/sessions
	RouteTranscript     RouteName = "transcript"       // /history/:sessionId

	// Account & Billing (8)
	RouteCredits      RouteName = "credits"       // /credits
	RouteSubscription RouteName = "subscription"  // /subscription
	RouteOrders       RouteName = "orders"        // /orders
	RouteOrderDetail  RouteName = "order-detail"  // /orders/:id
	RouteUsage        RouteName = "usage"         // /usage
	RouteModelPricing RouteName = "model-pricing" // /model-pricing
	RouteProfileEdit  RouteName = "profile-edit"  // /profile/edit
	RouteSettings     RouteName = "settings"      // /settings

	// Capabilities & Desktop System (7)
	RouteStageSettings RouteName = "stage-settings" // /stage-settings
	RouteDevices       RouteName = "devices"        // /devices
	RouteAlarms        RouteName = "alarms"         // /alarms
	RouteAlarmEdit     RouteName = "alarm-edit"     // /alarms/new & /alarms/:id
	RouteMusic         RouteName = "music"          // /music
	RouteReminders     RouteName = "reminders"      // /reminders
	RouteSystem        RouteName = "system"         // /system
)

// Route is one entry on base.Nav[Route], JSON-serializable for NSGo hot-reload retention.
type Route struct {
	Name  RouteName `json:"name"`
	Param string    `json:"param,omitempty"`
}

// RouteFromPath maps legacy hash/notification paths (e.g. "/reminders", "/orders/123") to Route.
func RouteFromPath(raw string) Route {
	p := strings.TrimSpace(raw)
	p = strings.TrimPrefix(p, "#")
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if idx := strings.IndexByte(p, '?'); idx >= 0 {
		p = p[:idx]
	}
	switch {
	case p == "/" || p == "/chat":
		return Route{Name: RouteStage}
	case p == "/memory":
		return Route{Name: RouteMemory}
	case p == "/tools":
		return Route{Name: RouteTools}
	case p == "/me":
		return Route{Name: RouteProfile}
	case p == "/login":
		return Route{Name: RouteLogin}
	case p == "/register":
		return Route{Name: RouteRegister}
	case p == "/retrieve-password":
		return Route{Name: RouteRetrievePassword}
	case p == "/permissions":
		return Route{Name: RoutePermissions}
	case p == "/voice":
		return Route{Name: RouteVoice}
	case p == "/call":
		return Route{Name: RouteIncomingCall}
	case p == "/vision":
		return Route{Name: RouteVision}
	case p == "/history":
		return Route{Name: RouteHistory}
	case p == "/history/sessions":
		return Route{Name: RouteSessionArchive}
	case strings.HasPrefix(p, "/history/"):
		return Route{Name: RouteTranscript, Param: strings.TrimPrefix(p, "/history/")}
	case p == "/credits":
		return Route{Name: RouteCredits}
	case p == "/subscription":
		return Route{Name: RouteSubscription}
	case p == "/orders":
		return Route{Name: RouteOrders}
	case strings.HasPrefix(p, "/orders/"):
		return Route{Name: RouteOrderDetail, Param: strings.TrimPrefix(p, "/orders/")}
	case p == "/usage":
		return Route{Name: RouteUsage}
	case p == "/model-pricing":
		return Route{Name: RouteModelPricing}
	case p == "/profile/edit":
		return Route{Name: RouteProfileEdit}
	case p == "/settings":
		return Route{Name: RouteSettings}
	case p == "/stage-settings":
		return Route{Name: RouteStageSettings}
	case p == "/devices":
		return Route{Name: RouteDevices}
	case p == "/alarms":
		return Route{Name: RouteAlarms}
	case p == "/alarms/new":
		return Route{Name: RouteAlarmEdit}
	case strings.HasPrefix(p, "/alarms/"):
		return Route{Name: RouteAlarmEdit, Param: strings.TrimPrefix(p, "/alarms/")}
	case p == "/music":
		return Route{Name: RouteMusic}
	case p == "/reminders":
		return Route{Name: RouteReminders}
	case p == "/system":
		return Route{Name: RouteSystem}
	default:
		return Route{Name: RouteStage}
	}
}
