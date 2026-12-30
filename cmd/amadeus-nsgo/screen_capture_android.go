//go:build android

package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func platformScreenCaptureSupported(_ *core.Scope) bool {
	return cachedPlatformScreenCap.Load()
}

func startPlatformScreenCapture(
	scopeHost *ScopeHost,
	_ *core.Scope,
	req host.ScreenCaptureRequest,
	onDone func(host.ScreenCaptureResult, error),
) (cancel func()) {
	if scopeHost == nil || !scopeHost.HasAndroidHost() {
		if onDone != nil {
			onDone(host.ScreenCaptureResult{}, mapAndroidCaptureError(
				host.ScreenCaptureErrUnsupported,
				"当前安装包未接入 Android 屏幕查看宿主",
			))
		}
		return func() {}
	}
	nb := scopeHost.getNativeBridge()
	if nb == nil {
		if onDone != nil {
			onDone(host.ScreenCaptureResult{}, mapAndroidCaptureError(
				host.ScreenCaptureErrUnsupported,
				"Android 宿主桥未就绪",
			))
		}
		return func() {}
	}
	return startAndroidScreenCaptureWithCaller(nb.CallHostJSONTimeout, req, onDone)
}

func startDesktopScreenCapture(
	cx *core.Scope,
	req host.ScreenCaptureRequest,
	onDone func(host.ScreenCaptureResult, error),
) (cancel func()) {
	return startPlatformScreenCapture(nil, cx, req, onDone)
}

func captureScreenJPEG(_ context.Context, _ *core.Scope, _ host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	return host.ScreenCaptureResult{}, mapAndroidCaptureError(
		host.ScreenCaptureErrUnsupported,
		"请通过 ScopeHost.CaptureScreen 发起 Android 屏幕捕获",
	)
}
