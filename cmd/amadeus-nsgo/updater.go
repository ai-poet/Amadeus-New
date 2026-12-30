package main

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

var (
	updaterTargetOS       = func() string { return runtime.GOOS }
	updaterCheckTimeout   = 35 * time.Second
	updaterNotesTimeout   = 10 * time.Second
	updaterInstallTimeout = interactiveCallTimeout
)

func mapUpdaterManaged(m updater.Managed) string {
	switch m {
	case updater.ManagedSelf:
		return "self"
	case updater.ManagedPage:
		return "page"
	case updater.ManagedDevelopment:
		return "development"
	case updater.ManagedChannel:
		return "channel"
	case updater.ManagedStore:
		return "store"
	default:
		return "unavailable"
	}
}

func mapUpdaterPhase(p updater.Phase) string {
	switch p {
	case updater.PhaseDownloading:
		return "downloading"
	case updater.PhaseInstalling:
		return "installing"
	case updater.PhaseReady:
		return "ready"
	default:
		return "idle"
	}
}

func mapUpdaterOriginKind(k updater.OriginKind) string {
	switch k {
	case updater.OriginAppImage:
		return "appimage"
	case updater.OriginBinary:
		return "binary"
	case updater.OriginPackage:
		return "package"
	case updater.OriginPortable:
		return "portable"
	case updater.OriginBundle:
		return "bundle"
	default:
		return "unknown"
	}
}

func mapUpdaterRelease(r updater.Release, notesOverride string) host.AppUpdateRelease {
	published := ""
	if !r.Published.IsZero() {
		published = r.Published.UTC().Format(time.RFC3339)
	}
	notes := strings.TrimSpace(r.Notes.Markdown)
	if strings.TrimSpace(notesOverride) != "" {
		notes = strings.TrimSpace(notesOverride)
	}
	return host.AppUpdateRelease{
		Version:   r.Version,
		Build:     r.Build,
		Channel:   r.Channel,
		Published: published,
		Page:      r.Page,
		Notes:     notes,
		Language:  r.Notes.Language,
		NotesSize: r.Notes.Size,
	}
}

func mapUpdaterState(st updater.State) host.AppUpdateStatus {
	out := host.AppUpdateStatus{
		Supported:          st.Capability.Managed != updater.ManagedUnavailable,
		Managed:            mapUpdaterManaged(st.Capability.Managed),
		Store:              st.Capability.Store,
		Channels:           st.Capability.Channels,
		Channel:            st.Channel,
		AutomaticChecks:    st.AutomaticChecks,
		AutomaticDownloads: st.AutomaticDownloads,
		Phase:              mapUpdaterPhase(st.Phase),
		Loaded:             st.Loaded,
		Total:              st.Total,
		Percent:            int(math.Round(st.Fraction() * 100)),
		CurrentVersion:     appVersion,
		CurrentBuild:       appBuild,
	}
	if !st.LastCheck.IsZero() {
		out.LastCheck = st.LastCheck.UTC().Format(time.RFC3339)
	}
	if len(st.Releases) > 0 {
		out.Releases = make([]host.AppUpdateRelease, len(st.Releases))
		for i, r := range st.Releases {
			out.Releases[i] = mapUpdaterRelease(r, "")
		}
	}
	if st.Available.Version != "" {
		avail := mapUpdaterRelease(st.Available, "")
		out.Available = &avail
	}
	if st.Capability.Origin.Kind != updater.OriginUnknown || st.Capability.Origin.Manager != "" {
		out.Origin = &host.AppUpdateOrigin{
			Kind:     mapUpdaterOriginKind(st.Capability.Origin.Kind),
			Manager:  st.Capability.Origin.Manager,
			Package:  st.Capability.Origin.Package,
			Direct:   st.Capability.Origin.Direct,
			Writable: st.Capability.Origin.Writable,
		}
	}
	return out
}

func combineReleaseNotes(releases []host.AppUpdateRelease) string {
	var parts []string
	for _, r := range releases {
		text := strings.TrimSpace(r.Notes)
		if text == "" {
			continue
		}
		if len(releases) > 1 && strings.TrimSpace(r.Version) != "" {
			parts = append(parts, fmt.Sprintf("v%s\n%s", strings.TrimPrefix(r.Version, "v"), text))
		} else {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (h *ScopeHost) setLastFoundUpdate(u *updater.Update) {
	h.mu.Lock()
	if u == nil {
		h.lastFoundUpdate = nil
	} else {
		cp := *u
		h.lastFoundUpdate = &cp
	}
	h.mu.Unlock()
}

func (h *ScopeHost) getLastFoundUpdate() *updater.Update {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.lastFoundUpdate == nil {
		return nil
	}
	cp := *h.lastFoundUpdate
	return &cp
}

func (h *ScopeHost) readUpdaterStateOnEngine(ops *scopeOps) (updater.State, error) {
	if ops.updaterStatus == nil {
		return updater.State{}, errors.New("native updater unavailable")
	}
	ch := make(chan updater.State, 1)
	if !ops.post(func() {
		ch <- ops.updaterStatus()
	}) {
		return updater.State{}, errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		return st, nil
	case <-time.After(h.timeout):
		return updater.State{}, errors.New("appUpdate.status timed out")
	}
}

// AppUpdateStatus reads the current NSGo native updater status without network I/O.
func (h *ScopeHost) AppUpdateStatus() (host.AppUpdateStatus, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.AppUpdateStatus{}, err
	}
	if ops.updaterStatus == nil {
		return host.AppUpdateStatus{
			Supported:      false,
			Managed:        "unavailable",
			Phase:          "idle",
			CurrentVersion: appVersion,
			CurrentBuild:   appBuild,
		}, nil
	}
	st, err := h.readUpdaterStateOnEngine(ops)
	if err != nil {
		return host.AppUpdateStatus{}, err
	}
	return mapUpdaterState(st), nil
}

func (h *ScopeHost) loadUpdaterNotes(ops *scopeOps, releases []updater.Release) []string {
	notes := make([]string, len(releases))
	for i, r := range releases {
		notes[i] = strings.TrimSpace(r.Notes.Markdown)
	}
	if ops.updaterLoadNotes == nil {
		return notes
	}
	for i, r := range releases {
		if notes[i] != "" || r.Notes.Size == 0 {
			continue
		}
		type noteRes struct {
			md  string
			err error
		}
		ch := make(chan noteRes, 1)
		if !ops.post(func() {
			ops.updaterLoadNotes(r.Notes, func(md string, err error) {
				ch <- noteRes{md: md, err: err}
			})
		}) {
			break
		}
		select {
		case res := <-ch:
			if res.err == nil && strings.TrimSpace(res.md) != "" {
				notes[i] = strings.TrimSpace(res.md)
			}
		case <-time.After(updaterNotesTimeout):
		}
	}
	return notes
}

// AppUpdateCheck checks for a newer release via NSGo updater.Find and loads release notes.
func (h *ScopeHost) AppUpdateCheck(req host.AppUpdateCheckRequest) (host.AppUpdateCheckResult, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.AppUpdateCheckResult{}, err
	}
	if ops.updaterFind == nil {
		return host.AppUpdateCheckResult{}, errors.New("native updater unavailable")
	}

	ch := make(chan updater.Update, 1)
	if !ops.post(func() {
		ops.updaterFind(req.Background, func(u updater.Update) {
			ch <- u
		})
	}) {
		return host.AppUpdateCheckResult{}, errors.New("host scope disposed")
	}

	var u updater.Update
	select {
	case u = <-ch:
	case <-time.After(updaterCheckTimeout):
		return host.AppUpdateCheckResult{}, errors.New("检查更新超时，请稍后重试")
	}

	if u.Err != nil {
		return host.AppUpdateCheckResult{}, u.Err
	}

	found := u.Found()
	if found {
		h.setLastFoundUpdate(&u)
	}

	var mappedReleases []host.AppUpdateRelease
	if len(u.Releases) > 0 {
		loadedNotes := h.loadUpdaterNotes(ops, u.Releases)
		mappedReleases = make([]host.AppUpdateRelease, len(u.Releases))
		for i, r := range u.Releases {
			mappedReleases[i] = mapUpdaterRelease(r, loadedNotes[i])
		}
	} else if u.Version != "" {
		mappedReleases = []host.AppUpdateRelease{mapUpdaterRelease(u.Release, "")}
	}

	st, stErr := h.AppUpdateStatus()
	if stErr != nil {
		st = host.AppUpdateStatus{
			Supported:      u.Managed != updater.ManagedUnavailable,
			Managed:        mapUpdaterManaged(u.Managed),
			Store:          u.Store,
			Phase:          "idle",
			CurrentVersion: appVersion,
			CurrentBuild:   appBuild,
		}
	}
	if !found && st.Phase != "ready" {
		h.setLastFoundUpdate(nil)
	}

	published := ""
	if !u.Published.IsZero() {
		published = u.Published.UTC().Format(time.RFC3339)
	}
	current := u.Current
	if current == "" {
		current = appVersion
	}

	return host.AppUpdateCheckResult{
		Found:      found,
		App:        u.App,
		Current:    current,
		Version:    u.Version,
		Build:      u.Build,
		Channel:    u.Channel,
		Published:  published,
		Page:       u.Page,
		Notes:      combineReleaseNotes(mappedReleases),
		Size:       u.Size,
		CanInstall: u.Size > 0,
		Restart:    u.Restart,
		Shown:      u.Shown,
		Managed:    mapUpdaterManaged(u.Managed),
		Store:      u.Store,
		Releases:   mappedReleases,
		Status:     st,
	}, nil
}

// AppUpdateInstall downloads (if needed) and installs the latest found NSGo update.
func (h *ScopeHost) AppUpdateInstall(req host.AppUpdateInstallRequest, onProgress func(host.AppUpdateProgress)) (host.AppUpdateInstallResult, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.AppUpdateInstallResult{}, err
	}
	if ops.updaterStatus == nil {
		return host.AppUpdateInstallResult{}, errors.New("native updater unavailable")
	}

	rawSt, err := h.readUpdaterStateOnEngine(ops)
	if err != nil {
		return host.AppUpdateInstallResult{}, err
	}
	u := h.getLastFoundUpdate()

	if u == nil && rawSt.Phase != updater.PhaseReady {
		checkRes, checkErr := h.AppUpdateCheck(host.AppUpdateCheckRequest{Background: false})
		if checkErr != nil {
			return host.AppUpdateInstallResult{}, checkErr
		}
		if !checkRes.Found {
			return host.AppUpdateInstallResult{
				OK:      false,
				Mode:    "noop",
				Message: "当前已是最新版本",
				Status:  checkRes.Status,
			}, nil
		}
		u = h.getLastFoundUpdate()
		if rawSt2, err2 := h.readUpdaterStateOnEngine(ops); err2 == nil {
			rawSt = rawSt2
		}
	}

	wantVer := strings.TrimSpace(req.Version)
	if wantVer != "" && u != nil && u.Version != "" && u.Version != wantVer {
		return host.AppUpdateInstallResult{}, fmt.Errorf("待安装版本已变更为 %s，请重新检查更新", u.Version)
	}

	st := mapUpdaterState(rawSt)

	// 1. Platform-prepared update (e.g. Web reload): restart directly.
	if u != nil && u.Restart {
		if ops.requestRestart != nil {
			_ = ops.post(func() {
				ops.requestRestart()
			})
		}
		return host.AppUpdateInstallResult{
			OK:      true,
			Mode:    "restart",
			Message: "正在重启以应用新版本…",
			Status:  st,
		}, nil
	}

	// 2. Page-only / store-page update (Size == 0 and nothing staged): open the release/store URL.
	if rawSt.Phase != updater.PhaseReady && (u == nil || u.Size <= 0) {
		page := ""
		if u != nil {
			page = strings.TrimSpace(u.Page)
		}
		if page != "" && host.AllowedURL(page) {
			opened, openErr := h.OpenURL(page)
			if openErr != nil {
				return host.AppUpdateInstallResult{}, openErr
			}
			return host.AppUpdateInstallResult{
				OK:      opened,
				Mode:    "page",
				Opened:  opened,
				Page:    page,
				Message: "已打开更新页面",
				Status:  st,
			}, nil
		}
		return host.AppUpdateInstallResult{}, errors.New("当前安装方式不支持应用内自动安装，请前往发布页或应用商店更新")
	}

	// 3. Android direct APK update requires install-unknown-apps permission before invoking installer.
	if updaterTargetOS() == "android" && ops.canInstallPackages != nil {
		allowed, permErr := h.CanInstallPackages()
		if permErr == nil && !allowed {
			_, _ = h.OpenInstallSettings()
			return host.AppUpdateInstallResult{
				OK:              false,
				Mode:            "permission",
				NeedsPermission: true,
				Message:         "请先在系统设置中允许安装应用更新，授权后再次点击安装",
				Status:          st,
			}, nil
		}
	}

	// 4. Download verified package if not already staged in PhaseReady.
	if rawSt.Phase != updater.PhaseReady {
		if ops.updaterDownload == nil || u == nil {
			return host.AppUpdateInstallResult{}, errors.New("native updater download unavailable")
		}
		if onProgress != nil {
			onProgress(host.AppUpdateProgress{Percent: 0, Bytes: 0, Total: u.Size})
		}
		dlCh := make(chan error, 1)
		target := *u
		if !ops.post(func() {
			ops.updaterDownload(target, func(dlErr error) {
				dlCh <- dlErr
			})
		}) {
			return host.AppUpdateInstallResult{}, errors.New("host scope disposed")
		}
		select {
		case dlErr := <-dlCh:
			if dlErr != nil {
				return host.AppUpdateInstallResult{}, fmt.Errorf("下载更新包失败: %w", dlErr)
			}
		case <-time.After(updaterInstallTimeout):
			return host.AppUpdateInstallResult{}, errors.New("下载更新包超时")
		}
		if onProgress != nil {
			onProgress(host.AppUpdateProgress{Percent: 100, Bytes: u.Size, Total: u.Size})
		}
	}

	// 5. Schedule install on quit (desktop) or trigger immediate install + restart/installer.
	if req.OnQuit && updaterTargetOS() != "android" {
		if ops.updaterInstallOnQuit == nil {
			return host.AppUpdateInstallResult{}, errors.New("install on quit unavailable")
		}
		doneCh := make(chan struct{}, 1)
		if !ops.post(func() {
			ops.updaterInstallOnQuit()
			doneCh <- struct{}{}
		}) {
			return host.AppUpdateInstallResult{}, errors.New("host scope disposed")
		}
		select {
		case <-doneCh:
		case <-time.After(h.timeout):
			return host.AppUpdateInstallResult{}, errors.New("设置退出时安装超时")
		}
		freshSt, _ := h.AppUpdateStatus()
		return host.AppUpdateInstallResult{
			OK:      true,
			Mode:    "onQuit",
			Message: "新版本已下载完成，将在退出应用时自动安装",
			Status:  freshSt,
		}, nil
	}

	if ops.updaterInstall == nil {
		return host.AppUpdateInstallResult{}, errors.New("native updater install unavailable")
	}
	instCh := make(chan error, 1)
	if !ops.post(func() {
		ops.updaterInstall(func(instErr error) {
			instCh <- instErr
		})
	}) {
		return host.AppUpdateInstallResult{}, errors.New("host scope disposed")
	}
	select {
	case instErr := <-instCh:
		if instErr != nil {
			return host.AppUpdateInstallResult{}, fmt.Errorf("启动更新安装失败: %w", instErr)
		}
	case <-time.After(updaterInstallTimeout):
		return host.AppUpdateInstallResult{}, errors.New("安装更新超时")
	}

	freshSt, _ := h.AppUpdateStatus()
	msg := "更新已准备就绪，正在重启以完成安装…"
	if updaterTargetOS() == "android" {
		msg = "已调起系统安装器，请按提示完成更新"
	}
	return host.AppUpdateInstallResult{
		OK:      true,
		Mode:    "install",
		Message: msg,
		Status:  freshSt,
	}, nil
}

// AppUpdateSetAuto persists automatic check and/or automatic download preferences.
func (h *ScopeHost) AppUpdateSetAuto(req host.AppUpdateAutoRequest) (host.AppUpdateStatus, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.AppUpdateStatus{}, err
	}
	if ops.updaterStatus == nil {
		return host.AppUpdateStatus{}, errors.New("native updater unavailable")
	}
	ch := make(chan updater.State, 1)
	if !ops.post(func() {
		if req.AutomaticChecks != nil && ops.updaterSetAutoChecks != nil {
			ops.updaterSetAutoChecks(*req.AutomaticChecks)
		}
		if req.AutomaticDownloads != nil && ops.updaterSetAutoDownloads != nil {
			ops.updaterSetAutoDownloads(*req.AutomaticDownloads)
		}
		ch <- ops.updaterStatus()
	}) {
		return host.AppUpdateStatus{}, errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		return mapUpdaterState(st), nil
	case <-time.After(h.timeout):
		return host.AppUpdateStatus{}, errors.New("appUpdate.setAuto timed out")
	}
}

// AppUpdateSetChannel updates the NSGo release channel preference and clears cached finds.
func (h *ScopeHost) AppUpdateSetChannel(channel string) (host.AppUpdateStatus, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.AppUpdateStatus{}, err
	}
	if ops.updaterStatus == nil || ops.updaterSetChannel == nil {
		return host.AppUpdateStatus{}, errors.New("native updater unavailable")
	}
	h.setLastFoundUpdate(nil)
	ch := make(chan updater.State, 1)
	if !ops.post(func() {
		ops.updaterSetChannel(channel)
		ch <- ops.updaterStatus()
	}) {
		return host.AppUpdateStatus{}, errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		return mapUpdaterState(st), nil
	case <-time.After(h.timeout):
		return host.AppUpdateStatus{}, errors.New("appUpdate.setChannel timed out")
	}
}

// attachUpdaterObserver watches NSGo's reactive updater.Status(cx) signal and
// streams throttled status and download-progress events into the WebView bridge.
func attachUpdaterObserver(cx *core.Scope, emitEvent func(string, any)) {
	if cx == nil || emitEvent == nil {
		return
	}
	var lastSig string
	lastPercent := -1
	cx.Effect(func() {
		raw := updater.Status(cx)
		st := mapUpdaterState(raw)

		if st.Phase == "downloading" && st.Percent != lastPercent {
			lastPercent = st.Percent
			emitEvent("appUpdate.progress", host.AppUpdateProgress{
				Percent: st.Percent,
				Bytes:   st.Loaded,
				Total:   st.Total,
			})
		} else if st.Phase != "downloading" {
			lastPercent = -1
		}

		availVer := ""
		if st.Available != nil {
			availVer = st.Available.Version
		}
		sig := fmt.Sprintf("%t|%s|%s|%t|%s|%t|%t|%s|%d|%s|%s",
			st.Supported, st.Managed, st.Store, st.Channels, st.Channel,
			st.AutomaticChecks, st.AutomaticDownloads, st.Phase, st.Percent,
			availVer, st.LastCheck)
		if sig != lastSig {
			lastSig = sig
			emitEvent("appUpdate.status", st)
		}
	})
}
