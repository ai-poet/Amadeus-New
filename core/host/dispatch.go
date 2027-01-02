package host

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

func (b *Bridge) dispatch(req Request) Response {
	return b.dispatchContext(context.Background(), req)
}

func (b *Bridge) dispatchContext(ctx context.Context, req Request) Response {
	switch req.Op {
	case "media.acquire", "audioBg.activateCapture", "camera.takePhoto", "screen.lookOnce":
		if ctx.Err() != nil {
			return errResp("cancelled", "采集已取消")
		}
	}
	if req.Op == "bridge.ready" {
		replayed := b.MarkReady()
		return Response{OK: true, Result: map[string]any{"ok": true, "replayed": replayed}}
	}
	if req.Op == "system.capabilities" {
		if b.capabilities != nil {
			return Response{OK: true, Result: b.directory(b.capabilities(), req)}
		}
		if b.host != nil {
			return Response{OK: true, Result: b.directory(b.host.Capabilities(), req)}
		}
		return errResp("unavailable", "capabilities unavailable")
	}

	if req.Op == "diagnostics.local" {
		return b.localDiagnostics(req)
	}

	if b.host == nil {
		return errResp("unavailable", "host backend unavailable")
	}

	switch req.Op {
	case "profile.data":
		return b.profile(req)
	case "quote.sync":
		m, ok := b.host.(interface {
			SyncQuote(QuoteProjection) QuoteProjection
		})
		q := QuoteProjection{Redacted: true}
		if !ok || !req.localUI || unmarshalArgs(req.Args, &q) != nil {
			return errResp("denied", "local projection required")
		}
		return Response{OK: true, Result: m.SyncQuote(q)}
	case "media.acquire", "media.release", "media.check":
		if req.remote {
			return errResp("denied", "local media required")
		}
		m, ok := b.host.(interface {
			MediaCommand(string, MediaRequest) (any, error)
		})
		var q MediaRequest
		if !ok || unmarshalArgs(req.Args, &q) != nil {
			return errResp("invalid", "invalid media request")
		}
		q.StartContext = ctx
		result, err := m.MediaCommand(req.Op, q)
		if err != nil {
			return errResp("busy", err.Error())
		}
		return Response{OK: true, Result: result}
	case "ability.list", "ability.prepare", "ability.resolve", "ability.resume", "ability.cancel", "ability.setPolicy", "permission.probeMany", "device.summary", "videoWatch.lease":
		return b.dispatchAbility(req)
	case "notify", "notification.permission", "notification.request", "permission.status", "permission.request", "permission.openSettings", "clipboard.read", "clipboard.write", "openUrl", "keepAwake":
		return b.dispatchCore(req)
	case "device.status", "statusBar.set", "haptics", "keyboard.hide", "app.exit", "location.current":
		return b.dispatchDevice(req)
	case "file.pickImages", "file.pickFiles", "camera.takePhoto":
		return b.dispatchMedia(req)
	case "appUpdate.canInstall", "appUpdate.openInstallSettings", "appUpdate.downloadAndInstall", "appUpdate.status", "appUpdate.check", "appUpdate.install", "appUpdate.setAuto", "appUpdate.setChannel":
		return b.dispatchAppUpdate(req)
	case "stage.syncState", "pet.control", "pet.hand", "hotkeys.update":
		return b.dispatchStageAndPet(req)
	case "overlay.permission", "overlay.requestPermission", "overlay.openSettings", "widget.status", "widget.refresh", "widget.pin", "pip.status", "pip.setState", "videoWatch.status", "videoWatch.openUsageSettings", "videoWatch.blacklist", "screen.mobileStatus", "screen.lookOnce", "screen.stopSession", "screen.lookAck", "screen.consumePendingLook", "screen.setSessionPrefs":
		return b.dispatchMobileCompanion(req)
	case "alarm.sync", "alarm.capabilities", "alarm.openExactSettings", "alarm.openFullScreenSettings",
		"call.consumePending",
		"audioBg.startBackground", "audioBg.stopBackground", "audioBg.activateCapture", "audioBg.deactivateCapture",
		"audioBg.getStatus", "audioBg.wasServiceKilled", "audioBg.isBatteryOptimizationExempt",
		"audioBg.requestBatteryOptimizationExemption", "audioBg.getOemProfile",
		"audioBg.openManufacturerBatterySettings", "audioBg.openBackgroundPopupSettings":
		return b.dispatchAndroidHost(ctx, req)

	default:
		return errResp("unsupported", fmt.Sprintf("unsupported op: %s", req.Op))
	}
}

// Context-aware hooks recheck the deadline on the native UI queue.
type actionBackend interface {
	NotifyContext(context.Context, NotifyRequest) (bool, error)
	OpenURLContext(context.Context, string) (bool, error)
	ClipboardWriteContext(context.Context, string) error
}

func (b *Bridge) dispatchCore(req Request) Response {
	notify, open, write := b.host.Notify, b.host.OpenURL, b.host.ClipboardWrite
	if h, ok := b.host.(actionBackend); ok && req.ctx != nil {
		notify = func(n NotifyRequest) (bool, error) { return h.NotifyContext(req.ctx, n) }
		open = func(url string) (bool, error) { return h.OpenURLContext(req.ctx, url) }
		write = func(text string) error { return h.ClipboardWriteContext(req.ctx, text) }
	}
	switch req.Op {
	case "notify":
		var args struct {
			Title     string `json:"title"`
			Body      string `json:"body"`
			ID        string `json:"id"`
			Silent    bool   `json:"silent"`
			SoundName string `json:"soundName"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		body := strings.TrimSpace(args.Body)
		if body == "" {
			return errResp("invalid_args", "body is required")
		}
		title := strings.TrimSpace(args.Title)
		if title == "" {
			title = "Amadeus"
		}
		id := strings.TrimSpace(args.ID)
		if id == "" {
			id = "amadeus:bridge:" + req.ID
		}
		if req.ctx != nil && req.ctx.Value(actionKey{}) != nil {
			if !b.consumeTarget(req, req.ID, "notify.send", "self.phone.notify", map[string]string{"title": title, "body": body}) {
				return errResp("denied", "notification approval required")
			}
		}
		shown, err := notify(NotifyRequest{
			ID:        id,
			Title:     title,
			Body:      body,
			Silent:    args.Silent,
			SoundName: strings.TrimSpace(args.SoundName),
		})
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"shown": shown}}

	case "notification.permission":
		status, err := b.host.NotificationPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "notification.request":
		status, err := b.host.RequestNotificationPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.status":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		status, err := b.host.PermissionStatus(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.request":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		status, err := b.host.RequestPermission(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.openSettings":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		opened, err := b.host.OpenPermissionSettings(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "clipboard.read":
		var q struct {
			RequestID string `json:"requestId"`
		}
		if b.broker != nil && (unmarshalArgs(req.Args, &q) != nil || !b.consumeTarget(req, q.RequestID, "clipboard", "self.phone.read_clipboard", map[string]string{})) {
			return errResp("denied", "clipboard approval required")
		}
		text, err := b.host.ClipboardRead()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"text": text}}

	case "clipboard.write":
		var args struct {
			RequestID string `json:"requestId"`
			Text      string `json:"text"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !b.consumeTarget(req, args.RequestID, "clipboard", "self.phone.write_clipboard", map[string]string{"text": args.Text}) {
			return errResp("denied", "clipboard approval required")
		}
		if err := write(args.Text); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "openUrl":
		var args struct {
			RequestID string `json:"requestId"`
			URL       string `json:"url"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !AllowedURL(args.URL) {
			return errResp("denied", "URL scheme is not allowed")
		}
		if !b.approvedURL(req, args.RequestID, args.URL) {
			return errResp("denied", "target approval required")
		}
		opened, err := open(args.URL)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "keepAwake":
		var args struct {
			On bool `json:"on"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := b.host.KeepAwake(args.On); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	default:
		return errResp("unsupported_op", "unknown op: "+req.Op)
	}
}

func (b *Bridge) dispatchDevice(req Request) Response {
	switch req.Op {
	case "device.status":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "device.status unsupported")
		}
		var args struct {
			ScreenOnce bool `json:"screenOnce"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if args.ScreenOnce && (!req.localUI || req.remote) {
			return errResp("denied", "请亲自点按本次轻量看屏")
		}
		read := dev.DeviceStatus
		manual, supported := dev.(interface{ DeviceStatusWithForeground() (DeviceStatus, error) })
		if args.ScreenOnce && supported {
			read = manual.DeviceStatusWithForeground
		}
		st, err := read()
		if !args.ScreenOnce || !supported {
			st.Screen = nil
		}
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "statusBar.set":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "statusBar.set unsupported")
		}
		var args struct {
			Mode      string `json:"mode"`
			Immersive *bool  `json:"immersive"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := dev.SetStatusBar(strings.TrimSpace(args.Mode), args.Immersive); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "haptics":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "haptics unsupported")
		}
		var args struct {
			Style string `json:"style"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := dev.PlayHaptic(strings.TrimSpace(args.Style)); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "keyboard.hide":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "keyboard.hide unsupported")
		}
		if err := dev.HideKeyboard(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "app.exit":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "app.exit unsupported")
		}
		if err := dev.ExitApp(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "location.current":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "location.current unsupported")
		}
		loc, err := dev.Locate()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: loc}

	default:
		return errResp("unsupported_op", "unknown op: "+req.Op)
	}
}

func (b *Bridge) dispatchMedia(req Request) Response {
	switch req.Op {
	case "file.pickImages":
		picker, ok := b.host.(MediaPickerBackend)
		if !ok {
			return errResp("unsupported", "file.pickImages unsupported")
		}
		var args PickImagesRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		files, err := picker.PickImages(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		if files == nil {
			files = []PickedFileInfo{}
		}
		return Response{OK: true, Result: map[string]any{"files": files}}

	case "file.pickFiles":
		picker, ok := b.host.(MediaPickerBackend)
		if !ok {
			return errResp("unsupported", "file.pickFiles unsupported")
		}
		var args PickFilesRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		files, err := picker.PickFiles(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		if files == nil {
			files = []PickedFileInfo{}
		}
		return Response{OK: true, Result: map[string]any{"files": files}}

	case "camera.takePhoto":
		picker, ok := b.host.(MediaPickerBackend)
		if !ok {
			return errResp("unsupported", "camera.takePhoto unsupported")
		}
		var args TakePhotoRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		photo, err := picker.TakePhoto(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"file": photo}}

	default:
		return errResp("unsupported_op", "unknown op: "+req.Op)
	}
}

func (b *Bridge) dispatchAppUpdate(req Request) Response {
	var install AppUpdateInstallRequest
	if req.Op == "appUpdate.install" || req.Op == "appUpdate.downloadAndInstall" {
		if req.remote || (b.v2.ticket != "" && !req.localUI) || !validFields(req.Args, operations[req.Op].Fields) || unmarshalArgs(req.Args, &install) != nil {
			return errResp("denied", "需要本机已核验的候选")
		}
		if raw, err := hex.DecodeString(install.CandidateID); err != nil || len(raw) != 32 {
			return errResp("denied", "更新候选无效")
		}
		install.Context = req.ctx
	}
	switch req.Op {
	case "appUpdate.canInstall":
		upd, ok := b.host.(AppUpdateBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.canInstall unsupported")
		}
		allowed, err := upd.CanInstallPackages()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"allowed": allowed}}

	case "appUpdate.openInstallSettings":
		upd, ok := b.host.(AppUpdateBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.openInstallSettings unsupported")
		}
		opened, err := upd.OpenInstallSettings()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "appUpdate.downloadAndInstall":
		upd, ok := b.host.(AppUpdateBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.downloadAndInstall unsupported")
		}
		err := upd.DownloadAndInstallAPK(install.Context, install.CandidateID, func(p AppUpdateProgress) {
			b.EmitEvent("appUpdate.progress", p)
		})
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "appUpdate.status":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.status unsupported")
		}
		st, err := upd.AppUpdateStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "appUpdate.check":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.check unsupported")
		}
		var args AppUpdateCheckRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := upd.AppUpdateCheck(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "appUpdate.install":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.install unsupported")
		}
		res, err := upd.AppUpdateInstall(install, func(p AppUpdateProgress) {
			b.EmitEvent("appUpdate.progress", p)
		})
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "appUpdate.setAuto":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.setAuto unsupported")
		}
		var args AppUpdateAutoRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if args.AutomaticChecks == nil && args.AutomaticDownloads == nil {
			return errResp("invalid_args", "automaticChecks or automaticDownloads is required")
		}
		st, err := upd.AppUpdateSetAuto(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "appUpdate.setChannel":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.setChannel unsupported")
		}
		var args struct {
			Channel string `json:"channel"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		ch := strings.TrimSpace(args.Channel)
		if ch != "" && !validUpdateChannel(ch) {
			return errResp("invalid_args", "channel must start with letter/digit and use only letters, digits, '.', '-', '_'")
		}
		st, err := upd.AppUpdateSetChannel(ch)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	default:
		return errResp("unsupported_op", "unknown op: "+req.Op)
	}
}

func (b *Bridge) dispatchStageAndPet(req Request) Response {
	switch req.Op {
	case "stage.syncState":
		syncer, ok := b.host.(StageSyncBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"ok": true}}
		}
		var args StageStatePayload
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if (args.DailySummary != nil || args.TodoCount != nil || args.ChatActivity) && (req.remote || !req.localUI || args.StateSubject == "") {
			return errResp("denied", "local state required")
		}
		if args.Contact != nil {
			contacts, ok := b.host.(interface {
				Contact(ContactCommand) (ContactStatus, error)
			})
			if !req.localUI || !ok {
				return errResp("denied", "local contact required")
			}
			result, err := contacts.Contact(*args.Contact)
			if err != nil {
				return errResp("failed", "contact unavailable")
			}
			return Response{OK: true, Result: result}
		}
		if err := syncer.SyncStageState(args); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "pet.control":
		pet, ok := b.host.(PetControlBackend)
		if !ok {
			return Response{OK: true, Result: PetStatus{Supported: false, Reason: "仅桌面端支持透明桌宠"}}
		}
		var args PetControlRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if strings.EqualFold(strings.TrimSpace(args.Action), PetControlActionBubble) {
			if args.Text == nil || strings.TrimSpace(*args.Text) == "" {
				return errResp("invalid_args", "text is required for bubble action")
			}
		}
		st, err := pet.ControlPet(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "pet.hand":
		ph, ok := b.host.(PetHandBackend)
		if !ok {
			return Response{OK: true, Result: PetHandResult{Accepted: false, Reason: "仅桌面端支持透明桌宠"}}
		}
		var args PetHandRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := ph.HandlePetHand(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "hotkeys.update":
		hk, ok := b.host.(HotKeyBackend)
		if !ok {
			return errResp("unsupported", "global hotkeys unsupported on this platform")
		}
		var args HotKeyUpdateRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		list, err := hk.UpdateHotKey(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"hotkeys": list}}

	default:
		return errResp("unsupported_op", "unknown op: "+req.Op)
	}
}

func (b *Bridge) dispatchMobileCompanion(req Request) Response {
	switch req.Op {
	case "overlay.permission":
		ov, ok := b.host.(OverlayBackend)
		if !ok {
			return Response{OK: true, Result: OverlayPermissionResult{Status: "unavailable", Supported: false}}
		}
		res, err := ov.OverlayPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "overlay.requestPermission":
		ov, ok := b.host.(OverlayBackend)
		if !ok {
			return Response{OK: true, Result: OverlayPermissionResult{Status: "unavailable", Supported: false}}
		}
		res, err := ov.RequestOverlayPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "overlay.openSettings":
		ov, ok := b.host.(OverlayBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"opened": false}}
		}
		var args struct {
			PreferSystem bool `json:"preferSystem"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		opened, err := ov.OpenOverlaySettings(args.PreferSystem)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "widget.status":
		wb, ok := b.host.(WidgetBackend)
		if !ok {
			return Response{OK: true, Result: WidgetStatusResult{Available: false, CanPin: false, Kind: "companion"}}
		}
		res, err := wb.WidgetStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "widget.refresh":
		wb, ok := b.host.(WidgetBackend)
		if !ok {
			return Response{OK: true, Result: WidgetRefreshResult{OK: true, Updated: false, Reason: "当前平台不支持桌面小组件"}}
		}
		res, err := wb.RefreshWidget()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "widget.pin":
		wb, ok := b.host.(WidgetBackend)
		if !ok {
			return Response{OK: true, Result: WidgetPinResult{Supported: false, Requested: false, Reason: "当前平台不支持一键添加小组件"}}
		}
		var args struct {
			Kind string `json:"kind"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := wb.PinWidget(strings.TrimSpace(args.Kind))
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "pip.status":
		pb, ok := b.host.(PipBackend)
		if !ok {
			return Response{OK: true, Result: PipStatusResult{OK: true, Supported: false}}
		}
		res, err := pb.PipStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "pip.setState":
		pb, ok := b.host.(PipBackend)
		if !ok {
			return Response{OK: true, Result: PipStatusResult{OK: true, Supported: false}}
		}
		var args PipStateRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := pb.SetPipState(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "videoWatch.status":
		vw, ok := b.host.(VideoWatchBackend)
		if !ok {
			return Response{OK: true, Result: VideoWatchStatusResult{Supported: false, Permission: "unavailable", Reason: "仅 Android 端支持刷视频时长感知"}}
		}
		res, err := vw.VideoWatchStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "videoWatch.openUsageSettings":
		vw, ok := b.host.(VideoWatchBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"opened": false}}
		}
		opened, err := vw.OpenUsageStatsSettings()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "videoWatch.blacklist":
		vw, ok := b.host.(VideoWatchBackend)
		if !ok {
			return Response{OK: true, Result: SensitiveBlacklistResult{Message: "这个页面不方便看哦", Entries: []SensitiveAppEntry{}}}
		}
		res, err := vw.SensitiveBlacklist()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.mobileStatus":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileScreenStatusResult{Supported: false, Reason: "仅 Android 端支持按需单帧看屏点评"}}
		}
		res, err := ms.MobileScreenStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.lookOnce":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileLookLastResult{Status: "error", Code: ScreenCaptureErrUnsupported, Message: "仅 Android 端支持按需单帧看屏点评"}}
		}
		var args MobileScreenLookRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if b.broker != nil {
			if !req.localUI || req.remote {
				return errResp("denied", "请亲自点按本次看屏")
			}
			ctx := b.abilityContext(req)
			in := Invocation{"look/" + req.ID, "screen.look", "screen.lookOnce", req.Args}
			out, e := b.broker.Prepare(ctx, in)
			if e == nil && out.State == "pending_user" && out.Reason == "confirm" {
				out, e = b.broker.Resolve(ctx, Resolution{RequestID: in.RequestID, Action: "confirm"}, true)
			}
			if e != nil || out.State != "ready" || b.broker.ConsumeApproved(ctx, out.ContinuationID, in) != nil {
				_, _ = ms.StopMobileScreenSession()
				return errResp("denied", "未获本次许可，已请求停止看屏。可以口述给我听。")
			}
		}
		res, err := ms.TriggerMobileLookOnce(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.stopSession":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileScreenStatusResult{Supported: false}}
		}
		res, err := ms.StopMobileScreenSession()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.lookAck":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"ok": false}}
		}
		var args MobileScreenLookAck
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := ms.AckMobileScreenLook(args); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "screen.consumePendingLook":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: PendingLookFrame{Pending: false}}
		}
		res, err := ms.ConsumePendingLookFrame()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.setSessionPrefs":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileScreenStatusResult{Supported: false}}
		}
		var args MobileScreenSessionPrefsRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := ms.SetMobileScreenSessionPrefs(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	default:
		return errResp("unsupported_op", "unknown op: "+req.Op)
	}
}

func (b *Bridge) dispatchAndroidHost(ctx context.Context, req Request) Response {
	ah, ok := b.host.(AndroidHostBackend)
	if !ok {
		return errResp("unsupported", fmt.Sprintf("unsupported op: %s", req.Op))
	}
	if req.Op == "audioBg.activateCapture" || req.Op == "audioBg.deactivateCapture" || req.Op == "audioBg.stopBackground" {
		if req.remote {
			return errResp("denied", "local media required")
		}
		var args MediaRequest
		if len(req.Args) > 0 && unmarshalArgs(req.Args, &args) != nil {
			return errResp("invalid_args", "invalid audio session")
		}
		if m, ok := ah.(interface {
			AudioBgCommand(string, MediaRequest) (AudioBgStatus, error)
		}); ok && (args.SessionID != "" || args.Epoch != 0) {
			args.StartContext = ctx
			st, err := m.AudioBgCommand(req.Op, args)
			if err != nil {
				return errResp("failed", err.Error())
			}
			return Response{OK: true, Result: st}
		}
	}
	switch req.Op {
	case "alarm.sync":
		if req.remote {
			return errResp("denied", "local alarm required")
		}
		var args struct {
			Subject     string        `json:"subject"`
			Alarms      []AlarmRecord `json:"alarms"`
			Appointment *Appointment  `json:"appointment,omitempty"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		var caps AlarmCapabilities
		var err error
		if args.Appointment != nil {
			local, ok := ah.(interface {
				SyncAppointment(string, Appointment) (AlarmCapabilities, error)
			})
			if !req.localUI || !ok || args.Alarms != nil {
				return errResp("denied", "local appointment required")
			}
			caps, err = local.SyncAppointment(args.Subject, *args.Appointment)
		} else if scoped, ok := ah.(interface {
			AlarmSyncFor(string, []AlarmRecord) (AlarmCapabilities, error)
		}); ok {
			caps, err = scoped.AlarmSyncFor(args.Subject, args.Alarms)
		} else {
			caps, err = ah.AlarmSync(args.Alarms)
		}
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: caps}
	case "alarm.capabilities":
		if req.remote {
			return errResp("denied", "local alarm required")
		}
		caps, err := ah.AlarmCapabilities()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: caps}
	case "alarm.openExactSettings":
		if err := ah.OpenExactAlarmSettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	case "alarm.openFullScreenSettings":
		if err := ah.OpenFullScreenIntentSettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	case "call.consumePending":
		if req.remote {
			return errResp("denied", "local call required")
		}
		call, err := ah.ConsumePendingCall()
		if err != nil {
			return errResp("failed", err.Error())
		}
		if call == nil {
			return Response{OK: true, Result: IncomingCallPayload{Pending: false}}
		}
		return Response{OK: true, Result: call}
	case "audioBg.startBackground":
		st, err := ah.AudioBgStartBackground()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.stopBackground":
		st, err := ah.AudioBgStopBackground()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.activateCapture":
		st, err := ah.AudioBgActivateCapture()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.deactivateCapture":
		st, err := ah.AudioBgDeactivateCapture()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.getStatus":
		st, err := ah.AudioBgGetStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.wasServiceKilled":
		killed, err := ah.AudioBgWasServiceKilled()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"killed": killed}}
	case "audioBg.isBatteryOptimizationExempt":
		exempt, err := ah.AudioBgIsBatteryOptimizationExempt()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"exempt": exempt}}
	case "audioBg.requestBatteryOptimizationExemption":
		st, err := ah.AudioBgRequestBatteryOptimizationExemption()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.getOemProfile":
		prof, err := ah.AudioBgGetOemProfile()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: prof}
	case "audioBg.openManufacturerBatterySettings":
		if err := ah.AudioBgOpenManufacturerBatterySettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	case "audioBg.openBackgroundPopupSettings":
		if err := ah.AudioBgOpenBackgroundPopupSettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	default:
		return errResp("unsupported", fmt.Sprintf("unsupported op: %s", req.Op))
	}
}
