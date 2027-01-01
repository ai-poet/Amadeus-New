package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// androidScreenCaptureTimeout allows time for the user to confirm Android 14+'s
// MediaProjection system consent dialog when starting a new session.
var androidScreenCaptureTimeout = 45 * time.Second

type androidHostScreenReply struct {
	Epoch             uint64 `json:"epoch,omitempty"`
	OK                bool   `json:"ok"`
	Code              string `json:"code,omitempty"`
	Message           string `json:"message,omitempty"`
	BlockedPackage    string `json:"blockedPackage,omitempty"`
	Category          string `json:"category,omitempty"`
	Label             string `json:"label,omitempty"`
	ImageBase64       string `json:"imageBase64,omitempty"`
	MIME              string `json:"mime,omitempty"`
	Width             int    `json:"width,omitempty"`
	Height            int    `json:"height,omitempty"`
	Bytes             int    `json:"bytes,omitempty"`
	CapturedAt        string `json:"capturedAt,omitempty"`
	Display           string `json:"display,omitempty"`
	ForegroundPackage string `json:"foregroundPackage,omitempty"`
	ForegroundAppName string `json:"foregroundAppName,omitempty"`
	SessionActive     bool   `json:"sessionActive,omitempty"`
	SessionExpiresAt  string `json:"sessionExpiresAt,omitempty"`
}

func mapAndroidCaptureError(code, msg string) *host.ScreenCaptureError {
	c := strings.ToLower(strings.TrimSpace(code))
	m := strings.TrimSpace(msg)
	switch c {
	case host.ScreenCaptureErrBlockedSensitive:
		if m == "" {
			m = sensitiveAppBlockedMessage
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrBlockedSensitive, Message: m}
	case host.ScreenCaptureErrUsagePermissionRequired:
		if m == "" {
			m = "请先授予「使用情况访问权限」，启用隐私黑名单保护后再使用「看看这条」"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrUsagePermissionRequired, Message: m}
	case host.ScreenCaptureErrBlackScreen:
		if m == "" {
			m = "当前画面受版权或隐私保护（黑屏），我看不到内容哦"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrBlackScreen, Message: m}
	case host.ScreenCaptureErrCancelled:
		if m == "" {
			m = "已取消屏幕共享授权"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrCancelled, Message: m}
	case host.ScreenCaptureErrDenied:
		if m == "" {
			m = "未授予屏幕共享权限，请在弹窗中允许后再试"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrDenied, Message: m}
	case host.ScreenCaptureErrTimeout:
		if m == "" {
			m = "等待屏幕画面超时，请重试"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrTimeout, Message: m}
	case host.ScreenCaptureErrInterrupted:
		if m == "" {
			m = "投屏会话已结束，请重新触发"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrInterrupted, Message: m}
	case host.ScreenCaptureErrUnsupported:
		if m == "" {
			m = "当前设备不支持 Android 屏幕捕获"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrUnsupported, Message: m}
	default:
		if m == "" {
			m = "截屏失败，请稍后重试"
		}
		return &host.ScreenCaptureError{Code: host.ScreenCaptureErrInternal, Message: m}
	}
}

// decodeAndVerifyMobileCapture validates the Kotlin ScreenCaptureManager JSON reply,
// enforces fail-closed Go-side foreground package & sensitive-app blacklist checks,
// detects FLAG_SECURE black screens, and guarantees the output JPEG fits within
// screenCaptureMaxBytes (190 KiB).
func decodeAndVerifyMobileCapture(raw []byte, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	res, _, err := decodeAndVerifyMobileCaptureWithSession(raw, req)
	return res, err
}

func decodeAndVerifyMobileCaptureWithSession(raw []byte, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, bool, error) {
	if len(raw) == 0 {
		return host.ScreenCaptureResult{}, false, mapAndroidCaptureError(host.ScreenCaptureErrInternal, "Android 截屏宿主返回为空")
	}
	var resp androidHostScreenReply
	if err := json.Unmarshal(raw, &resp); err != nil {
		return host.ScreenCaptureResult{}, false, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrInternal,
			Message: "解析 Android 截屏结果失败: " + err.Error(),
			Cause:   err,
		}
	}
	if resp.Epoch != 0 && req.Epoch != 0 && resp.Epoch != req.Epoch {
		return host.ScreenCaptureResult{}, false, mapAndroidCaptureError(host.ScreenCaptureErrInterrupted, "截屏代次不匹配")
	}
	if !resp.OK {
		return host.ScreenCaptureResult{}, resp.SessionActive, mapAndroidCaptureError(resp.Code, resp.Message)
	}

	// Consistency & defense-in-depth fail-closed privacy check over the live
	// post-capture foreground package reported by Kotlin ScreenCaptureManager:
	// never accept a capture without a verified non-sensitive foreground package.
	fgPkg := strings.TrimSpace(resp.ForegroundPackage)
	if fgPkg == "" {
		return host.ScreenCaptureResult{}, resp.SessionActive, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrBlockedSensitive,
			Message: "暂时无法确认当前前台应用，为保护隐私已拦截本次看屏（请确认已授予「使用情况访问权限」）",
		}
	}
	if blocked, entry := checkSensitivePackage(fgPkg); blocked {
		_ = entry
		return host.ScreenCaptureResult{}, resp.SessionActive, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrBlockedSensitive,
			Message: sensitiveAppBlockedMessage,
		}
	}

	b64 := strings.TrimSpace(resp.ImageBase64)
	if idx := strings.IndexByte(b64, ','); strings.HasPrefix(strings.ToLower(b64), "data:") && idx >= 0 {
		b64 = strings.TrimSpace(b64[idx+1:])
	}
	if b64 == "" {
		return host.ScreenCaptureResult{}, resp.SessionActive, mapAndroidCaptureError(host.ScreenCaptureErrInternal, "Android 截屏返回的图片数据为空")
	}
	imgBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		imgBytes, err = base64.RawStdEncoding.DecodeString(b64)
		if err != nil {
			return host.ScreenCaptureResult{}, resp.SessionActive, &host.ScreenCaptureError{
				Code:    host.ScreenCaptureErrInternal,
				Message: "Android 截屏 base64 解码失败: " + err.Error(),
				Cause:   err,
			}
		}
	}

	maxW := req.MaxWidth
	if maxW <= 0 {
		maxW = defaultScreenCaptureMaxWidth
	}
	quality := req.JPEGQuality
	if quality <= 0 || quality > 100 {
		quality = defaultScreenCaptureJPEGQuality
	}

	jpegBytes, w, h, err := encodeImageBytesAsJPEGUnderLimit(imgBytes, maxW, quality, screenCaptureMaxBytes)
	if err != nil {
		var scErr *host.ScreenCaptureError
		if errors.As(err, &scErr) {
			return host.ScreenCaptureResult{}, resp.SessionActive, scErr
		}
		return host.ScreenCaptureResult{}, resp.SessionActive, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrInternal,
			Message: "截屏压缩失败: " + err.Error(),
			Cause:   err,
		}
	}

	capturedAt := strings.TrimSpace(resp.CapturedAt)
	if capturedAt == "" {
		capturedAt = time.Now().UTC().Format(time.RFC3339)
	}
	display := strings.TrimSpace(resp.Display)
	if display == "" {
		display = "android-main"
	}
	fgApp := strings.TrimSpace(resp.ForegroundAppName)
	if fgApp == "" && fgPkg != "" {
		fgApp = videoAppDisplayName(fgPkg)
	}

	return host.ScreenCaptureResult{
		OK:                true,
		Epoch:             resp.Epoch,
		ImageBase64:       base64.StdEncoding.EncodeToString(jpegBytes),
		MIME:              "image/jpeg",
		Width:             w,
		Height:            h,
		Bytes:             len(jpegBytes),
		CapturedAt:        capturedAt,
		Display:           display,
		ForegroundPackage: fgPkg,
		ForegroundAppName: fgApp,
		SessionActive:     resp.SessionActive,
		SessionExpiresAt:  strings.TrimSpace(resp.SessionExpiresAt),
	}, resp.SessionActive, nil
}

type androidHostCaller func(method string, payload any, timeout time.Duration, done func([]byte, error))

// startAndroidScreenCaptureWithCaller invokes Kotlin's screen.capture handler via
// callHost, verifies/compresses the returned frame to <= 190 KiB JPEG, and delivers
// the result asynchronously to onDone.
func startAndroidScreenCaptureWithCaller(
	callHost androidHostCaller,
	req host.ScreenCaptureRequest,
	onDone func(host.ScreenCaptureResult, error),
) (cancel func()) {
	var once sync.Once
	finish := func(res host.ScreenCaptureResult, err error) {
		once.Do(func() {
			if onDone != nil {
				onDone(res, err)
			}
		})
	}
	if callHost == nil {
		finish(host.ScreenCaptureResult{}, mapAndroidCaptureError(
			host.ScreenCaptureErrUnsupported,
			"当前安装包未接入 Android 屏幕查看宿主",
		))
		return func() {}
	}

	maxW := req.MaxWidth
	if maxW <= 0 {
		maxW = defaultScreenCaptureMaxWidth
	}
	quality := req.JPEGQuality
	if quality <= 0 || quality > 100 {
		quality = defaultScreenCaptureJPEGQuality
	}
	ttl := req.SessionTTLSec
	if req.KeepSession && ttl <= 0 {
		ttl = 180
	}
	payload := map[string]any{
		"maxWidth":      maxW,
		"jpegQuality":   quality,
		"keepSession":   req.KeepSession,
		"sessionTtlSec": ttl,
	}

	if req.Epoch != 0 {
		payload["epoch"] = req.Epoch
	}
	var stopOnce sync.Once
	stopHostSession := func() {
		// The commentary controller owns cancellation and the release receipt for
		// tagged requests. A second, unscoped stop here could kill its successor.
		if req.Epoch != 0 {
			return
		}
		stopOnce.Do(func() {
			callHost("screen.stopSession", nil, 3*time.Second, func([]byte, error) {})
		})
	}

	var completed atomic.Bool
	var cancelled sync.Mutex
	isCancelled := false
	callHost("screen.capture", payload, androidScreenCaptureTimeout, func(raw []byte, err error) {
		cancelled.Lock()
		drop := isCancelled
		cancelled.Unlock()
		if drop {
			stopHostSession()
			return
		}
		if err != nil {
			completed.Store(true)
			// C12: Unconditionally release any active/half-started MediaProjection session
			// across BOTH timeout and non-timeout callHost error branches.
			stopHostSession()
			if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
				finish(host.ScreenCaptureResult{}, mapAndroidCaptureError(host.ScreenCaptureErrTimeout, "等待屏幕共享授权或画面超时，请重试"))
				return
			}
			finish(host.ScreenCaptureResult{}, mapAndroidCaptureError(host.ScreenCaptureErrInternal, err.Error()))
			return
		}
		go func() {
			res, sessionActive, decErr := decodeAndVerifyMobileCaptureWithSession(raw, req)
			completed.Store(true)
			if decErr != nil {
				_ = sessionActive
				// C12: Stop session uniformly on all decode/privacy/host-reply error paths.
				stopHostSession()
			}
			finish(res, decErr)
		}()
	})

	return func() {
		cancelled.Lock()
		wasCancelled := isCancelled
		isCancelled = true
		cancelled.Unlock()
		if !wasCancelled && !completed.Load() {
			stopHostSession()
		}
	}
}
