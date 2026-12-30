package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// androidScreenCaptureTimeout allows time for the user to confirm Android 14+'s
// MediaProjection system consent dialog when starting a new session.
var androidScreenCaptureTimeout = 45 * time.Second

type androidHostScreenReply struct {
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
// enforces Go-side sensitive-app blacklist defense-in-depth, detects FLAG_SECURE black
// screens, and guarantees the output JPEG fits within screenCaptureMaxBytes (190 KiB).
func decodeAndVerifyMobileCapture(raw []byte, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	if len(raw) == 0 {
		return host.ScreenCaptureResult{}, mapAndroidCaptureError(host.ScreenCaptureErrInternal, "Android 截屏宿主返回为空")
	}
	var resp androidHostScreenReply
	if err := json.Unmarshal(raw, &resp); err != nil {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrInternal,
			Message: "解析 Android 截屏结果失败: " + err.Error(),
			Cause:   err,
		}
	}
	if !resp.OK {
		return host.ScreenCaptureResult{}, mapAndroidCaptureError(resp.Code, resp.Message)
	}

	// Defense-in-depth: even if Kotlin allowed it, re-check foreground package in Go.
	if blocked, entry := checkSensitivePackage(resp.ForegroundPackage); blocked {
		_ = entry
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrBlockedSensitive,
			Message: sensitiveAppBlockedMessage,
		}
	}

	b64 := strings.TrimSpace(resp.ImageBase64)
	if idx := strings.IndexByte(b64, ','); strings.HasPrefix(strings.ToLower(b64), "data:") && idx >= 0 {
		b64 = strings.TrimSpace(b64[idx+1:])
	}
	if b64 == "" {
		return host.ScreenCaptureResult{}, mapAndroidCaptureError(host.ScreenCaptureErrInternal, "Android 截屏返回的图片数据为空")
	}
	imgBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		imgBytes, err = base64.RawStdEncoding.DecodeString(b64)
		if err != nil {
			return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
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
			return host.ScreenCaptureResult{}, scErr
		}
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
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
	if fgApp == "" && strings.TrimSpace(resp.ForegroundPackage) != "" {
		fgApp = videoAppDisplayName(resp.ForegroundPackage)
	}

	return host.ScreenCaptureResult{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(jpegBytes),
		MIME:              "image/jpeg",
		Width:             w,
		Height:            h,
		Bytes:             len(jpegBytes),
		CapturedAt:        capturedAt,
		Display:           display,
		ForegroundPackage: strings.TrimSpace(resp.ForegroundPackage),
		ForegroundAppName: fgApp,
		SessionActive:     resp.SessionActive,
		SessionExpiresAt:  strings.TrimSpace(resp.SessionExpiresAt),
	}, nil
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

	var cancelled sync.Mutex
	isCancelled := false
	callHost("screen.capture", payload, androidScreenCaptureTimeout, func(raw []byte, err error) {
		cancelled.Lock()
		drop := isCancelled
		cancelled.Unlock()
		if drop {
			return
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
				finish(host.ScreenCaptureResult{}, mapAndroidCaptureError(host.ScreenCaptureErrTimeout, "等待屏幕共享授权或画面超时，请重试"))
				return
			}
			finish(host.ScreenCaptureResult{}, mapAndroidCaptureError(host.ScreenCaptureErrInternal, err.Error()))
			return
		}
		go func() {
			res, decErr := decodeAndVerifyMobileCapture(raw, req)
			finish(res, decErr)
		}()
	})

	return func() {
		cancelled.Lock()
		isCancelled = true
		cancelled.Unlock()
	}
}
