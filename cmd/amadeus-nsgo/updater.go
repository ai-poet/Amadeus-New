package main

import (
	"context"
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
	return h.updates.mapStatus(st), nil
}

// Never attach an installable identifier to an unverified cached NSGo status.
func (g *updateGate) mapStatus(st updater.State) host.AppUpdateStatus {
	out := mapUpdaterState(st)
	if g == nil {
		return out
	}
	j := g.status()
	if out.Phase == "ready" && st.Capability.Managed == updater.ManagedSelf {
		u := updater.Update{App: "Amadeus", Managed: updater.ManagedSelf, Release: st.Available, Size: st.Total}
		if c, err := g.match(u, st.Channel); err == nil {
			out.CandidateID = c.id()
		}
	}
	if j.Phase != "" && (out.Phase == "idle" || out.Phase == "ready") &&
		(out.Available == nil || out.Available.Build == j.Build && (out.CandidateID == "" || out.CandidateID == j.ID)) {
		out.Phase = j.Phase
		if j.Phase == "executing" {
			out.Phase = "unknown"
		}
	}
	return out
}

// DiscardStagedUpdate also revokes NSGo's pending install-on-quit callback.
func (h *ScopeHost) revokeDownload(ops *scopeOps) {
	if h.updates == nil || ops.updaterDiscard == nil {
		return
	}
	j := h.updates.status()
	if j.Phase != "downloaded" {
		return
	}
	ops.post(ops.updaterDiscard)
	h.updates.cancelDownload(j.ID)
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
	h.updateMu.Lock()
	defer h.updateMu.Unlock()
	return h.checkUpdate(req)
}

func (h *ScopeHost) checkUpdate(req host.AppUpdateCheckRequest) (host.AppUpdateCheckResult, error) {
	h.lastFoundUpdate = nil
	h.candidate = updateCandidate{}
	ops, err := h.getOps()
	if err != nil {
		return host.AppUpdateCheckResult{}, err
	}
	defer func() {
		if h.updates != nil && h.updates.status().ID != h.candidate.id() {
			h.revokeDownload(ops)
		}
	}()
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
	var candidateID string
	if found {
		if h.updates == nil {
			return host.AppUpdateCheckResult{}, errUpdatePolicy
		}
		st, err := h.readUpdaterStateOnEngine(ops)
		if err != nil {
			return host.AppUpdateCheckResult{}, err
		}
		if u.Restart && u.Size == 0 && u.Version == "" {
			// Platform-prepared reload has no package or URL.
			h.candidate = updateCandidate{Kind: "restart", Build: appBuild}
		} else {
			if u.Managed != updater.ManagedSelf && u.Managed != updater.ManagedPage {
				return host.AppUpdateCheckResult{}, errUpdatePolicy
			}
			h.candidate, err = h.updates.match(u, st.Channel)
			if err != nil {
				return host.AppUpdateCheckResult{}, err
			}
		}
		candidateID = h.candidate.id()
		h.lastFoundUpdate = &u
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
	st.CandidateID = candidateID

	published := ""
	if !u.Published.IsZero() {
		published = u.Published.UTC().Format(time.RFC3339)
	}
	current := u.Current
	if current == "" {
		current = appVersion
	}

	return host.AppUpdateCheckResult{
		CandidateID: candidateID, Found: found,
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

// Install is bound to one approved candidate. A cached PhaseReady is never
// authority to install. Re-read the live feed and hash the actual staged file.
func (h *ScopeHost) AppUpdateInstall(req host.AppUpdateInstallRequest, progress func(host.AppUpdateProgress)) (host.AppUpdateInstallResult, error) {
	h.updateMu.Lock()
	defer h.updateMu.Unlock()
	var empty host.AppUpdateInstallResult
	if h.updates == nil || req.CandidateID == "" {
		return empty, errUpdatePolicy
	}
	if h.lastFoundUpdate == nil || req.CandidateID != h.candidate.id() {
		st, err := h.AppUpdateStatus()
		if err != nil || st.CandidateID != req.CandidateID {
			return empty, errUpdatePolicy
		}
	}
	ctx := req.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, updaterInstallTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	ops, err := h.getOps()
	if err != nil {
		return empty, err
	}
	old := h.updates.status()
	if old.ID == req.CandidateID && old.Phase == "handedOff" {
		return host.AppUpdateInstallResult{OK: true, Mode: "install", State: "handedOff"}, nil
	}
	if old.Phase == "executing" {
		return empty, errors.New("安装结果待核，请重开应用确认")
	}
	checked, err := h.checkUpdate(host.AppUpdateCheckRequest{})
	if err != nil || checked.CandidateID != req.CandidateID || ctx.Err() != nil {
		return empty, errUpdatePolicy
	}
	u := h.lastFoundUpdate
	c := h.candidate
	if c.Kind == "restart" {
		if ops.requestRestart == nil || !ops.post(ops.requestRestart) {
			return empty, errUpdatePolicy
		}
		h.lastFoundUpdate = nil
		return host.AppUpdateInstallResult{OK: true, Mode: "restart", State: "handedOff", Status: checked.Status}, nil
	}
	if u.Managed == updater.ManagedPage {
		ok, err := h.OpenURL(u.Page)
		return host.AppUpdateInstallResult{OK: ok, Mode: "page", Page: u.Page, Opened: ok, Status: checked.Status}, err
	}
	android := updaterTargetOS() == "android"
	if android != (c.Kind == "apk") || (android && req.OnQuit) {
		return empty, errUpdatePolicy
	}
	if android {
		allowed, err := h.CanInstallPackages()
		if err != nil {
			return empty, errUpdatePolicy
		}
		if !allowed {
			_, _ = h.OpenInstallSettings()
			return host.AppUpdateInstallResult{Mode: "permission", NeedsPermission: true, Status: checked.Status}, nil
		}
	}
	if ops.updaterStaged == nil || ops.updaterDiscard == nil || ops.updaterProfile == nil || ops.updaterDownload == nil ||
		req.OnQuit && ops.updaterInstallOnQuit == nil || !req.OnQuit && ops.updaterInstall == nil {
		return empty, errUpdatePolicy
	}
	profile := ops.updaterProfile()
	if progress != nil {
		progress(host.AppUpdateProgress{Total: u.Size})
	}
	// NSGo reuses staged data only for the same URL, version and SHA-256.
	if old.ID != req.CandidateID || old.Phase != "downloaded" {
		done := make(chan error, 1)
		if !ops.post(func() {
			if ctx.Err() != nil {
				return
			}
			ops.updaterDownload(*u, func(e error) {
				if ctx.Err() != nil || e != nil {
					ops.updaterDiscard()
				}
				done <- e
			})
		}) {
			return empty, errUpdatePolicy
		}
		select {
		case e := <-done:
			if e != nil {
				return empty, errors.New("下载或校验失败，已保留当前版本")
			}
		case <-ctx.Done():
			return empty, ctx.Err()
		}
	}
	type staged struct {
		info core.UpdateCheck
		path string
		ok   bool
	}
	file, err := postAndWaitContext(ctx, h, h.timeout, "暂存检查超时", func(o *scopeOps, done func(staged)) {
		info, path, ok := ops.updaterStaged()
		done(staged{info, path, ok && o == ops})
	})
	handed := false
	defer func() {
		if !handed {
			ops.post(ops.updaterDiscard)
			_ = h.updates.record(c, "cancelled", "")
		}
	}()
	if err != nil || !file.ok || !verifyStaged(c, file.info, file.path) || ctx.Err() != nil ||
		h.updates.record(c, "downloaded", profile) != nil {
		return empty, errUpdatePolicy
	}
	if progress != nil {
		progress(host.AppUpdateProgress{Percent: 100, Bytes: u.Size, Total: u.Size})
	}
	if profile != ops.updaterProfile() || ctx.Err() != nil {
		return empty, errUpdatePolicy
	}
	if live, err := h.updates.match(*u, c.Stream); err != nil || live.id() != req.CandidateID {
		return empty, errUpdatePolicy
	}
	// Persist intent before crossing the OS boundary. After a lost callback,
	// only the next boot can tell whether the installer completed.
	if req.OnQuit && old.ID == req.CandidateID && old.Phase == "downloaded" {
		handed = true
		return host.AppUpdateInstallResult{OK: true, State: "downloaded", Mode: "onQuit", Status: checked.Status}, nil
	}
	if !req.OnQuit && h.updates.record(c, "executing", profile) != nil {
		return empty, errUpdatePolicy
	}
	done := make(chan error, 1)
	if !ops.post(func() {
		current, path, ok := ops.updaterStaged()
		if ctx.Err() != nil || !ok || file.path != path || current.SHA256 != c.ArtifactHash ||
			current.Download != c.URL || ops.updaterStatus().Channel != c.Stream || !time.Now().Before(c.Expires) || profile != ops.updaterProfile() {
			done <- errUpdatePolicy
			return
		}
		if req.OnQuit {
			ops.updaterInstallOnQuit()
			done <- nil
			return
		}
		ops.updaterInstall(func(e error) { done <- e })
	}) {
		return empty, errUpdatePolicy
	}
	select {
	case err := <-done:
		if err != nil {
			return empty, errors.New("未能启动安装，已保留当前版本")
		}
	case <-ctx.Done():
		handed = true
		return empty, errors.New("安装结果待核，请重开应用确认")
	}
	handed = true
	if !req.OnQuit && h.updates.record(c, "handedOff", profile) != nil {
		return empty, errors.New("安装结果待核，请重开应用确认")
	}
	st, _ := h.AppUpdateStatus()
	mode := "install"
	if req.OnQuit {
		mode = "onQuit"
	}
	return host.AppUpdateInstallResult{OK: true, State: st.Phase, Mode: mode, Status: st}, nil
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
		return h.updates.mapStatus(st), nil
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
	h.updateMu.Lock()
	defer h.updateMu.Unlock()
	h.lastFoundUpdate = nil
	h.candidate = updateCandidate{}
	h.revokeDownload(ops)
	ch := make(chan updater.State, 1)
	if !ops.post(func() {
		ops.updaterSetChannel(channel)
		ch <- ops.updaterStatus()
	}) {
		return host.AppUpdateStatus{}, errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		return h.updates.mapStatus(st), nil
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
		nativeUpdates.setChannel(raw.Channel)
		st := nativeUpdates.mapStatus(raw)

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
		sig += "|" + st.CandidateID
		if sig != lastSig {
			lastSig = sig
			emitEvent("appUpdate.status", st)
		}
	})
}
