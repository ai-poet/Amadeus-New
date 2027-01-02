package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

func buildCoreNotification(req host.NotifyRequest) core.Notification {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = "amadeus:notify"
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Amadeus"
	}
	n := core.Notification{
		ID:     id,
		Title:  title,
		Body:   req.Body,
		Silent: req.Silent,
	}
	if !req.Silent {
		n.Sound = core.NotificationSound{Name: sanitizeSoundName(req.SoundName)}
	}
	return n
}

// Check again on the engine thread. A notification queued before logout
// may execute after a new account is already bound.
func (h *ScopeHost) currentNotification(n core.Notification) core.Notification {
	hub := h.quoteHub()
	if hub == nil || !strings.HasPrefix(n.ID, "amadeus:reminder:") && !strings.HasPrefix(n.ID, "amadeus:videowatch:") && n.ID != petCallNotificationID {
		return n
	}
	hub.mu.RLock()
	defer hub.mu.RUnlock()
	n.Title = "Amadeus"
	if !hub.snap.validQuote(hub.now()) || hub.quotes.notification != n.ID || hub.snap.Quote.Text != n.Body {
		n.Body = "有一条提醒"
	}
	return n
}

func (h *ScopeHost) Notify(req host.NotifyRequest) (bool, error) {
	return h.NotifyContext(context.Background(), req)
}
func (h *ScopeHost) NotifyContext(ctx context.Context, req host.NotifyRequest) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	n := buildCoreNotification(req)
	type res struct {
		shown bool
		err   error
	}
	ch := make(chan res, 1)
	posted := ops.post(func() {
		if ctx.Err() != nil {
			return
		}
		err := ops.showNotification(h.currentNotification(n), func(shown bool) {
			ch <- res{shown: shown}
		})
		if err != nil {
			ch <- res{err: err}
		}
	})
	if !posted {
		return false, errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return false, r.err
		}
		if !r.shown {
			return false, errors.New("notification was not shown (system refused or notification service unavailable)")
		}
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// NotifyAsync posts a native notification onto the engine goroutine without
// blocking the caller on ops.post + <-ch (H6: safe from cx.OnHostEvent callbacks).
func (h *ScopeHost) NotifyAsync(req host.NotifyRequest, onErr func(error)) {
	ops, err := h.getOps()
	if err != nil {
		if onErr != nil {
			onErr(err)
		}
		return
	}
	n := buildCoreNotification(req)
	posted := ops.post(func() {
		if showErr := ops.showNotification(h.currentNotification(n), func(shown bool) {
			if !shown && onErr != nil {
				onErr(errors.New("notification was not shown (system refused or notification service unavailable)"))
			}
		}); showErr != nil && onErr != nil {
			onErr(showErr)
		}
	})
	if !posted && onErr != nil {
		onErr(errors.New("host scope disposed"))
	}
}

const defaultNotificationSound = "message-new-instant"

func sanitizeSoundName(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > 64 {
		return platformDefaultSound()
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return platformDefaultSound()
		}
	}
	return name
}

func platformDefaultSound() string {
	if host.CurrentPlatform() == "linux" {
		return defaultNotificationSound
	}
	return ""
}

func (h *ScopeHost) NotificationPermission() (string, error) {
	if state, ok := h.legacyGrant("notifications", false); ok {
		return state, nil
	}
	st, err := postAndWait(h, h.timeout, "notificationPermission timed out", func(ops *scopeOps, done func(string)) {
		ops.notificationPermission(func(p core.NotificationPermission) {
			done(mapNotificationPermission(p))
		})
	})
	if err != nil {
		return "unknown", err
	}
	h.setCachedPerm("notifications", st)
	return st, nil
}

func (h *ScopeHost) RequestNotificationPermission() (string, error) {
	defer h.authorizing()()
	if state, ok := h.legacyGrant("notifications", true); ok {
		return state, nil
	}
	st, err := postAndWait(h, hostPermissionWait, "requestNotificationPermission timed out", func(ops *scopeOps, done func(string)) {
		ops.requestNotificationPermission(func(p core.NotificationPermission) {
			done(mapNotificationPermission(p))
		})
	})
	if err != nil {
		return "unknown", err
	}
	h.setCachedPerm("notifications", st)
	return st, nil
}

func (h *ScopeHost) PermissionStatus(name string) (string, error) {
	if state, ok := h.legacyGrant(name, false); ok {
		return state, nil
	}
	if name == "notifications" {
		return h.NotificationPermission()
	}
	if name == "overlay" {
		res, err := h.OverlayPermission()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("overlay", res.Status)
		return res.Status, nil
	}
	if name == "usageStats" {
		res, err := h.VideoWatchStatus()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("usageStats", res.Permission)
		return res.Permission, nil
	}
	perm, ok := mapPermissionName(name)
	if !ok {
		return "unknown", fmt.Errorf("unknown permission: %s", name)
	}
	st, err := postAndWait(h, h.timeout, "permissionStatus timed out", func(ops *scopeOps, done func(string)) {
		ops.permissionStatus(perm, func(s core.PermissionStatus) {
			done(mapPermissionStatus(s))
		})
	})
	if err != nil {
		return "unknown", err
	}
	h.setCachedPerm(name, st)
	return st, nil
}

func (h *ScopeHost) RequestPermission(name string) (string, error) {
	defer h.authorizing()()
	if state, ok := h.legacyGrant(name, true); ok {
		return state, nil
	}
	if name == "notifications" {
		return h.RequestNotificationPermission()
	}
	if name == "overlay" {
		res, err := h.RequestOverlayPermission()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("overlay", res.Status)
		return res.Status, nil
	}
	if name == "usageStats" {
		_, _ = h.OpenUsageStatsSettings()
		res, err := h.VideoWatchStatus()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("usageStats", res.Permission)
		return res.Permission, nil
	}
	perm, ok := mapPermissionName(name)
	if !ok {
		return "unknown", fmt.Errorf("unknown permission: %s", name)
	}
	st, err := postAndWait(h, hostPermissionWait, "requestPermission timed out", func(ops *scopeOps, done func(string)) {
		ops.requestPermission(perm, func(s core.PermissionStatus) {
			done(mapPermissionStatus(s))
		})
	})
	if err != nil {
		return "unknown", err
	}
	h.setCachedPerm(name, st)
	return st, nil
}

func (h *ScopeHost) OpenPermissionSettings(name string) (bool, error) {
	defer h.authorizing()()
	if name == "overlay" {
		return h.OpenOverlaySettings(false)
	}
	if name == "usageStats" {
		return h.OpenUsageStatsSettings()
	}
	perm, ok := mapPermissionName(name)
	if !ok {
		return false, fmt.Errorf("unknown permission: %s", name)
	}
	return postAndWait(h, h.timeout, "openPermissionSettings timed out", func(ops *scopeOps, done func(bool)) {
		ops.openPermissionSettings(perm, done)
	})
}

func (h *ScopeHost) OpenURL(u string) (bool, error) {
	return h.OpenURLContext(context.Background(), u)
}
func (h *ScopeHost) OpenURLContext(ctx context.Context, u string) (bool, error) {
	if !host.AllowedURL(u) {
		return false, fmt.Errorf("URL scheme not allowed")
	}
	return postAndWaitContext(ctx, h, h.timeout, "openURL timed out", func(ops *scopeOps, done func(bool)) {
		ops.openURL(u, done)
	})
}

func (h *ScopeHost) ClipboardRead() (string, error) {
	return postAndWait(h, h.timeout, "clipboard read timed out", func(ops *scopeOps, done func(string)) {
		ops.readClipboard(done)
	})
}

func (h *ScopeHost) ClipboardWrite(text string) error {
	return h.ClipboardWriteContext(context.Background(), text)
}
func (h *ScopeHost) ClipboardWriteContext(ctx context.Context, text string) error {
	writeErr, err := postAndWaitContext(ctx, h, h.timeout, "clipboard write timed out", func(ops *scopeOps, done func(error)) {
		if ops.setClipboard == nil {
			done(errors.New("clipboard write unavailable"))
			return
		}
		done(ops.setClipboard(text))
	})
	if err != nil {
		return err
	}
	return writeErr
}

func (h *ScopeHost) KeepAwake(on bool) error {
	_, err := postAndWait(h, h.timeout, "keepAwake timed out", func(ops *scopeOps, done func(struct{})) {
		h.mu.Lock()
		prev := h.release
		h.release = nil
		h.mu.Unlock()
		if prev != nil {
			prev()
		}
		if on && ops.keepAwake != nil {
			rel := ops.keepAwake("amadeus:keepawake", core.KeepAwakeOptions{Display: true})
			h.mu.Lock()
			h.release = rel
			h.mu.Unlock()
		}
		done(struct{}{})
	})
	return err
}

// --- DeviceBackend ---

func (h *ScopeHost) DeviceStatus() (host.DeviceStatus, error) {
	return h.deviceStatus(false)
}

// DeviceStatusWithForeground is reserved for the explicit local 2-2 action.
func (h *ScopeHost) DeviceStatusWithForeground() (host.DeviceStatus, error) {
	return h.deviceStatus(true)
}

func (h *ScopeHost) deviceStatus(screenOnce bool) (host.DeviceStatus, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.DeviceStatus{}, err
	}
	if ops.deviceStatus == nil {
		return host.DeviceStatus{Platform: host.CurrentPlatform(), Connected: true, Network: "unknown", Foreground: true}, nil
	}
	type statusResult struct {
		st     host.DeviceStatus
		idleCh <-chan float64
	}
	ch := make(chan statusResult, 1)
	if !ops.post(func() {
		st, idleCh := ops.deviceStatus(screenOnce)
		ch <- statusResult{st: st, idleCh: idleCh}
	}) {
		return host.DeviceStatus{}, errors.New("host scope disposed")
	}
	select {
	case res := <-ch:
		st := res.st
		// 2-2: wait for the async idle sample on this goroutine (never the
		// engine's, so the engine keeps pumping the event that delivers it).
		if st.Screen != nil && res.idleCh != nil {
			if secs, ok := waitIdle(res.idleCh, idleSampleWait); ok {
				st.Screen.IdleSeconds = &secs
			}
		}
		return st, nil
	case <-time.After(h.timeout):
		return host.DeviceStatus{}, errors.New("deviceStatus timed out")
	}
}

func (h *ScopeHost) SetStatusBar(mode string, immersive *bool) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.setStatusBar == nil {
		return nil
	}
	_, err = postAndWait(h, h.timeout, "setStatusBar timed out", func(ops *scopeOps, done func(struct{})) {
		ops.setStatusBar(mode, immersive)
		done(struct{}{})
	})
	return err
}

func (h *ScopeHost) PlayHaptic(style string) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.playHaptic == nil {
		return nil
	}
	_, err = postAndWait(h, h.timeout, "playHaptic timed out", func(ops *scopeOps, done func(struct{})) {
		ops.playHaptic(style)
		done(struct{}{})
	})
	return err
}

func (h *ScopeHost) HideKeyboard() error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.dismissKeyboard == nil {
		return nil
	}
	_, err = postAndWait(h, h.timeout, "hideKeyboard timed out", func(ops *scopeOps, done func(struct{})) {
		ops.dismissKeyboard()
		done(struct{}{})
	})
	return err
}

func (h *ScopeHost) ExitApp() error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.exitApp == nil {
		return nil
	}
	_, err = postAndWait(h, h.timeout, "exitApp timed out", func(ops *scopeOps, done func(struct{})) {
		ops.exitApp()
		done(struct{}{})
	})
	return err
}

func (h *ScopeHost) Locate() (host.LocationResult, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.LocationResult{}, err
	}
	if ops.locate == nil {
		return host.LocationResult{}, errors.New("location unavailable")
	}
	// Request location permission first if not yet granted.
	if st, pErr := h.PermissionStatus("location"); pErr == nil && st == "not-asked" {
		_, _ = h.RequestPermission("location")
	}
	type res struct {
		fix core.LocationFix
		err error
	}
	ch := make(chan res, 1)
	if !ops.post(func() {
		ops.locate(func(fix core.LocationFix, err error) {
			ch <- res{fix: fix, err: err}
		})
	}) {
		return host.LocationResult{}, errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return host.LocationResult{}, r.err
		}
		acc := 0.0
		if r.fix.HorizontalAccuracy.Valid {
			acc = r.fix.HorizontalAccuracy.Value
		}
		return host.LocationResult{
			Latitude:  r.fix.Latitude,
			Longitude: r.fix.Longitude,
			Accuracy:  acc,
		}, nil
	case <-time.After(locationCallTimeout):
		return host.LocationResult{}, errors.New("location timed out")
	}
}

// --- MediaPickerBackend ---

func (h *ScopeHost) PickImages(req host.PickImagesRequest) ([]host.PickedFileInfo, error) {
	ops, err := h.getOps()
	if err != nil {
		return nil, err
	}
	if ops.pickImages == nil {
		return nil, errors.New("image picker unavailable")
	}
	linuxPortalFallback := hostPickTargetOS() == "linux"
	if linuxPortalFallback && ops.pickImagesSilent != nil && ops.pickImagesSilent() {
		return nil, errors.New(noFileChooserMessage)
	}
	store, err := h.getPickedStore()
	if err != nil {
		return nil, err
	}
	ch := make(chan []core.PickedFile, 1)
	if !ops.post(func() {
		ops.pickImages(core.PickOptions{
			Multiple:     req.Multiple,
			Limit:        req.Limit,
			MaxDimension: req.MaxDimension,
			Quality:      req.Quality,
		}, func(files []core.PickedFile) {
			// Clear any prior silence latch as soon as a real picker answers (H7).
			if ops.clearPickSilent != nil {
				ops.clearPickSilent()
			}
			ch <- files
		})
	}) {
		return nil, errors.New("host scope disposed")
	}
	wait := interactiveCallTimeout
	if linuxPortalFallback {
		wait = hostPickAnswerWait
	}
	select {
	case picked := <-ch:
		out := make([]host.PickedFileInfo, 0, len(picked))
		for _, pf := range picked {
			if pf.TooLarge > 0 && len(pf.Data) == 0 {
				return nil, fmt.Errorf("image %q exceeds size limit (%d bytes)", pf.Name, pf.TooLarge)
			}
			if len(pf.Data) == 0 {
				continue
			}
			info, err := store.Register(appserver.PickedEntry{
				Name: pf.Name,
				MIME: pf.MIME,
				Data: pf.Data,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, info)
		}
		return out, nil
	case <-time.After(wait):
		if linuxPortalFallback {
			// Linux desktop without portal/GTK schema: chooser never opens.
			if ops.notePickSilent != nil {
				ops.notePickSilent()
			}
			return nil, errors.New(noFileChooserMessage)
		}
		return nil, errors.New("image picker timed out")
	}
}

func (h *ScopeHost) PickFiles(req host.PickFilesRequest) ([]host.PickedFileInfo, error) {
	ops, err := h.getOps()
	if err != nil {
		return nil, err
	}
	if ops.pickFiles == nil {
		return nil, errors.New("file picker unavailable")
	}
	linuxPortalFallback := hostPickTargetOS() == "linux"
	if linuxPortalFallback && ops.pickImagesSilent != nil && ops.pickImagesSilent() {
		return nil, errors.New(noFileChooserMessage)
	}
	store, err := h.getPickedStore()
	if err != nil {
		return nil, err
	}
	type res struct {
		files []core.File
		err   error
	}
	ch := make(chan res, 1)
	if !ops.post(func() {
		ops.pickFiles(core.PickFilesOptions{
			Multiple: req.Multiple,
			Limit:    req.Limit,
			Types:    req.Types,
			Title:    req.Title,
		}, func(files []core.File, err error) {
			if ops.clearPickSilent != nil {
				ops.clearPickSilent()
			}
			ch <- res{files: files, err: err}
		})
	}) {
		return nil, errors.New("host scope disposed")
	}
	wait := interactiveCallTimeout
	if linuxPortalFallback {
		wait = hostPickAnswerWait
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		out := make([]host.PickedFileInfo, 0, len(r.files))
		for _, f := range r.files {
			entry := appserver.PickedEntry{
				Name:      f.Name,
				MIME:      f.MIME,
				Path:      f.Path,
				Temporary: f.Temporary,
				Size:      f.Size,
			}
			if entry.Path == "" && f.Opener != nil {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				data, err := io.ReadAll(io.LimitReader(rc, 64<<20))
				_ = rc.Close()
				if err != nil {
					return nil, err
				}
				entry.Data = data
			}
			info, err := store.Register(entry)
			if err != nil {
				return nil, err
			}
			out = append(out, info)
		}
		return out, nil
	case <-time.After(wait):
		if linuxPortalFallback {
			if ops.notePickSilent != nil {
				ops.notePickSilent()
			}
			return nil, errors.New(noFileChooserMessage)
		}
		return nil, errors.New("file picker timed out")
	}
}

func (h *ScopeHost) TakePhoto(req host.TakePhotoRequest) (*host.PickedFileInfo, error) {
	ops, err := h.getOps()
	if err != nil {
		return nil, err
	}
	if ops.takePhoto == nil {
		return nil, errors.New("camera capture unavailable")
	}
	store, err := h.getPickedStore()
	if err != nil {
		return nil, err
	}
	type res struct {
		photo *core.PickedFile
		err   error
	}
	ch := make(chan res, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	lease, err := h.media.Acquire(ctx, "camera", "photo", fmt.Sprint(time.Now().UnixNano()), time.Now().Add(interactiveCallTimeout), nil)
	if err != nil {
		return nil, err
	}
	if !ops.post(func() {
		if active, ok := h.media.Current("camera"); !ok || active != lease {
			h.media.Released(lease)
			ch <- res{err: appserver.ErrMediaBusy}
			return
		}
		ops.takePhoto(core.PhotoOptions{
			MaxDimension: req.MaxDimension,
			Quality:      req.Quality,
		}, func(photo *core.PickedFile, err error) {
			if active, live := h.media.Current("camera"); !live || active != lease {
				photo = nil
				err = appserver.ErrMediaBusy
			}
			h.media.Released(lease)
			ch <- res{photo: photo, err: err}
		})
	}) {
		h.media.Released(lease)
		return nil, errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		if r.photo == nil || len(r.photo.Data) == 0 {
			return nil, nil
		}
		info, err := store.Register(appserver.PickedEntry{
			Name: r.photo.Name,
			MIME: r.photo.MIME,
			Data: r.photo.Data,
		})
		if err != nil {
			return nil, err
		}
		return &info, nil
	case <-time.After(interactiveCallTimeout):
		return nil, errors.New("takePhoto timed out")
	}
}
