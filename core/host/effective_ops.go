package host

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// The registry is independent of the wire declarations. A JSON edit cannot
// add an executable operation. "try" is a preflight, never a grant for an op.
type operationKey struct {
	id      string
	version int
	op      string
}
type executor struct {
	bridge      []string
	androidOnly bool
	manual      bool
}

var registered map[operationKey]executor

// Web routes and tools, MCP handlers and bridge entry points shipped in v1.
// Manual entries only render guidance. They never yield a permit.
var executorsV1 = map[string]string{
	"chat":              "try chat",
	"realtime.voice":    "try realtime.voice",
	"vision.camera":     "try vision.camera self.camera.take_photo",
	"vision.video":      "try vision.video",
	"pet.overlay":       "try pet.overlay",
	"pet.touch":         "try pet.touch",
	"widget.home":       "try widget.home",
	"pip.video":         "try pip.video",
	"screen.look":       "try screen.look capture screen.lookOnce screen.lookAck",
	"screen.session":    "try screen.session screen.setSessionPrefs screen.stopSession",
	"video.watch":       "try video.watch videoWatch.status videoWatch.lease",
	"notify.send":       "try notify.send self.phone.notify",
	"notify.voice":      "try notify.voice",
	"alarm.schedule":    "try alarm.schedule self.alarm.list_alarms self.alarm.add_alarm self.alarm.update_alarm self.alarm.delete_alarm self.alarm.clear_all_alarms alarm.capabilities alarm.sync",
	"call.incoming":     "try call.incoming call.consumePending",
	"reminder.local":    "try reminder.local create list delete reminder.createLocal",
	"memory.local":      "try memory.local self.memory.add self.memory.replace self.memory.remove memory_add memory_delete memory_search append delete replace",
	"session.search":    "try session.search self.memory.search_sessions",
	"music.play":        "try music.play",
	"stage.scene":       "try stage.scene self.stage.play_motion self.screen.set_theme self.stage.set_scene stage.syncState",
	"focus":             "try focus",
	"device.summary":    "try device.summary read self.device.summary",
	"device.status":     "try device.status self.get_device_status",
	"volume":            "try volume self.audio_speaker.set_volume",
	"vibrate":           "try vibrate self.phone.vibrate",
	"location":          "try location self.phone.location",
	"clipboard":         "try clipboard self.phone.read_clipboard self.phone.write_clipboard",
	"dial":              "try dial self.phone.dial dialer.open",
	"email":             "try email self.email.send self.email.list_tasks self.email.cancel_task",
	"app.open":          "try app.open self.app.open apps.launch",
	"device.control":    "try device.control",
	"notification.read": "try notification.read",
	"draft.compose":     "try draft.compose",
	"context.busy":      "try context.busy",
	"window.focus":      "try window.focus",
	"research.open":     "try research.open",
	"file.pickFiles":    "try file.pickFiles",
	"files.plan":        "try files.plan",
	"profile.transfer":  "try profile.transfer",
}

// Without a trusted v2 provider these abilities only offer manual guidance.
func manualAbility(id string) bool {
	switch id {
	case "device.control", "notification.read", "draft.compose", "context.busy", "window.focus", "research.open", "files.plan", "profile.transfer":
		return true
	}
	return false
}

func compileCatalog(c abilityCatalog) (map[operationKey]executor, error) {
	if c.Version != 1 || len(c.Items) == 0 || len(c.Keys) == 0 || len(c.Keys) > 32 {
		return nil, fmt.Errorf("invalid ability catalog v%d", c.Version)
	}
	registry := map[operationKey]executor{}
	seen := map[string]bool{}
	platforms := []string{"android", "ios", "windows", "macos", "linux", "web"}
	validPlatforms := func(ps []string) bool {
		for i, p := range ps {
			if !slices.Contains(platforms, p) || slices.Contains(ps[:i], p) {
				return false
			}
		}
		return true
	}
	for k, p := range c.Keys {
		if k == "" || !validPlatforms(p.Platforms) || !slices.Contains([]string{"runtime", "settings", "hardware", "session", "policy"}, p.Kind) {
			return nil, fmt.Errorf("invalid condition %q", k)
		}
	}
	for _, d := range c.Items {
		if (d.Version != nil && *d.Version != c.Version) || d.ID == "" || seen[d.ID] || len(d.Platforms) == 0 || !validPlatforms(d.Platforms) || len(d.Alternatives) == 0 || !validPolicy(d.AgentPolicy) || d.ManualOnly != (manualAbility(d.ID) && publicEntries[d.ID].ID == "") || !slices.Contains([]string{"read", "low", "high"}, d.Risk) {
			return nil, fmt.Errorf("invalid or duplicate ability %q", d.ID)
		}
		seen[d.ID] = true
		if len(d.BranchPlatforms) != 0 && len(d.BranchPlatforms) != len(d.Alternatives) {
			return nil, fmt.Errorf("invalid platform branches %s", d.ID)
		}
		covered := map[string]bool{}
		for i, branch := range d.Alternatives {
			ps := d.Platforms
			if len(d.BranchPlatforms) > 0 {
				ps = d.BranchPlatforms[i]
			}
			if len(ps) == 0 || !validPlatforms(ps) {
				return nil, fmt.Errorf("missing branch platforms %s", d.ID)
			}
			for _, p := range ps {
				if !slices.Contains(d.Platforms, p) {
					return nil, fmt.Errorf("invalid platform %s", p)
				}
				covered[p] = true
				for j, k := range branch {
					cond, ok := c.Keys[k]
					if !ok || slices.Contains(branch[:j], k) || (len(cond.Platforms) > 0 && !slices.Contains(cond.Platforms, p)) {
						return nil, fmt.Errorf("invalid branch %s/%s/%s", d.ID, p, k)
					}
				}
			}
		}
		if len(covered) != len(d.Platforms) {
			return nil, fmt.Errorf("incomplete platforms %s", d.ID)
		}
		for _, k := range d.Optional {
			if _, ok := c.Keys[k]; !ok {
				return nil, fmt.Errorf("invalid optional %s", k)
			}
		}
		expected := strings.Fields(executorsV1[d.ID])
		if len(expected) == 0 || len(d.Operations) != len(expected) {
			return nil, fmt.Errorf("missing executor %s", d.ID)
		}
		for _, op := range d.Operations {
			key := operationKey{d.ID, c.Version, op}
			if _, exists := registry[key]; exists || !slices.Contains(expected, op) {
				return nil, fmt.Errorf("duplicate or unknown executor %v", key)
			}
			e := executor{bridge: slices.Clone(d.BridgeOps), manual: d.ManualOnly}
			switch op {
			case "apps.launch", "dialer.open":
				e.androidOnly = true
				e.bridge = []string{"ability.execute", "ability.stopTask"}
			case "alarm.capabilities", "alarm.sync", "call.consumePending", "screen.lookOnce", "screen.lookAck":
				e.androidOnly = true
				e.bridge = append(e.bridge, op)
			case "stage.syncState":
				e.bridge = append(e.bridge, op)
			case "self.phone.read_clipboard":
				e.bridge = []string{"clipboard.read"}
			case "self.phone.write_clipboard":
				e.bridge = []string{"clipboard.write"}
			}
			for _, name := range e.bridge {
				if !slices.Contains(SupportedBridgeOps(), name) && !slices.Contains(publicOps, name) {
					return nil, fmt.Errorf("unknown bridge executor %s", name)
				}
			}
			registry[key] = e
		}
	}
	return registry, nil
}

type operationProvider interface{ SupportsOperation(string) bool }
type accessKey struct{}
type access struct {
	remote, public                bool
	screenDisabled, watchDisabled bool
	ops                           []string
}

// V2-only. Do not expose these via the legacy generic dispatch table.
var publicOps = []string{"ability.execute", "ability.stopTask"}

func (b *Bridge) withPublicOps(ops []string) []string {
	if _, ok := b.host.(PublicBackend); ok && b.v2.role == "main" && b.v2.ticket != "" && slices.Contains(ops, "ability.prepare") {
		return slices.Concat(ops, publicOps)
	}
	return ops
}
func (b *Bridge) abilityContext(req Request) context.Context {
	var snap CapabilitiesSnapshot
	if b.capabilities != nil {
		snap = b.capabilities()
	} else {
		snap = b.host.Capabilities()
	}
	ops := b.withPublicOps(snap.Capabilities.Bridge.Ops)
	if (snap.Platform != "" && snap.Platform != b.broker.platform) || snap.Capabilities.Bridge.Version != 1 {
		ops = nil
	}
	screen, fun := snap.Capabilities.ScreenCapture, snap.Capabilities.Fun
	ctx := req.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, accessKey{}, access{
		remote: req.remote, public: b.v2.ticket != "" && b.v2.role == "main", ops: ops, screenDisabled: screen.Supported && !screen.Enabled,
		watchDisabled: fun != nil && fun.VideoWatch != nil && !fun.VideoWatch.Enabled,
	})
}

// Called outside broker.mu. The caller role is assigned by the host, never
// taken from Invocation.args. Native MCP calls have no WebView transport.
func (b *PermissionBroker) supportedOps(ctx context.Context, d definition) ([]string, string) {
	ops := []string{}
	if !slices.Contains(d.Platforms, b.platform) {
		return ops, "unavailable"
	}
	if d.ManualOnly {
		return ops, "not_implemented"
	}
	a, viaBridge := ctx.Value(accessKey{}).(access)
	if a.remote {
		return ops, "role_denied"
	}
	if b.supports != nil && !b.supports(d.ID) {
		return ops, "provider_unavailable"
	}
	provider, _ := b.adapter.(operationProvider)
	has := func(name string) bool {
		return (!viaBridge || slices.Contains(a.ops, name)) && (provider == nil || provider.SupportsOperation(name))
	}
	if viaBridge {
		for _, op := range []string{"ability.list", "ability.prepare", "ability.resolve", "ability.resume", "ability.cancel"} {
			if !has(op) {
				return ops, "missing_operation"
			}
		}
	}
	if d.ID == "screen.look" && b.platform == "android" && (!has("screen.lookOnce") || !has("screen.lookAck") || !has("screen.stopSession")) {
		return ops, "missing_operation"
	}
	if d.ID == "clipboard" && !has("clipboard.read") && !has("clipboard.write") {
		return ops, "missing_operation"
	}
	reason := ""
	for _, op := range d.Operations {
		e, ok := registered[operationKey{d.ID, catalog.Version, op}]
		if !ok || e.manual || (e.androidOnly && b.platform != "android") {
			continue
		}
		if entry, public := publicEntries[op]; public && op != "file.pickFiles" || slices.Contains(d.BridgeOps, "ability.execute") {
			if !public {
				entry = publicEntries[d.ID]
			}
			if !a.public || provider == nil || !has("ability.execute") || !has("ability.stopTask") || !provider.SupportsOperation(entry.Operation) {
				reason = "missing_operation"
				continue
			}
		}
		if slices.ContainsFunc(e.bridge, func(name string) bool { return !has(name) }) {
			reason = "missing_operation"
			continue
		}
		ops = append(ops, op)
	}
	// Keep the permission preflight and the settings route discoverable.
	if len(ops) > 0 && ((d.ID == "video.watch" && a.watchDisabled) || ((d.ID == "screen.look" || d.ID == "screen.session") && a.screenDisabled)) {
		return []string{"try"}, "feature_disabled"
	}
	return ops, reason
}
