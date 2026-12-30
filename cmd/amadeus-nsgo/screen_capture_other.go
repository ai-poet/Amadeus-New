//go:build !((darwin && !ios) || windows || (linux && !android) || android)

package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func platformScreenCaptureSupported(_ *core.Scope) bool {
	return false
}

func startPlatformScreenCapture(
	_ *ScopeHost,
	cx *core.Scope,
	req host.ScreenCaptureRequest,
	onDone func(host.ScreenCaptureResult, error),
) (cancel func()) {
	return startDesktopScreenCapture(cx, req, onDone)
}

func startDesktopScreenCapture(
	_ *core.Scope,
	_ host.ScreenCaptureRequest,
	onDone func(host.ScreenCaptureResult, error),
) (cancel func()) {
	capInfo := resolveScreenCaptureCapability(host.CurrentPlatform(), "", false)
	if onDone != nil {
		onDone(host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: capInfo.Reason,
		})
	}
	return func() {}
}

func captureScreenJPEG(_ context.Context, _ *core.Scope, _ host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	capInfo := resolveScreenCaptureCapability(host.CurrentPlatform(), "", false)
	return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
		Code:    host.ScreenCaptureErrUnsupported,
		Message: capInfo.Reason,
	}
}
