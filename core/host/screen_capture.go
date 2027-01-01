package host

import "fmt"

// ScreenCaptureError codes reported by desktop/mobile screen capture backends.
const (
	ScreenCaptureErrDisabled                = "disabled"
	ScreenCaptureErrUnsupported             = "unsupported"
	ScreenCaptureErrDenied                  = "denied"
	ScreenCaptureErrCancelled               = "cancelled"
	ScreenCaptureErrTimeout                 = "timeout"
	ScreenCaptureErrNotFound                = "not_found"
	ScreenCaptureErrInterrupted             = "interrupted"
	ScreenCaptureErrInvalid                 = "invalid_args"
	ScreenCaptureErrBlockedSensitive        = "blocked_sensitive"
	ScreenCaptureErrUsagePermissionRequired = "usage_permission_required"
	ScreenCaptureErrBlackScreen             = "black_screen"
	ScreenCaptureErrInternal                = "internal"
)

// ScreenCaptureRequest configures a one-shot screen capture.
type ScreenCaptureRequest struct {
	Epoch         uint64 `json:"epoch,omitempty"`
	Display       string `json:"display,omitempty"`
	MaxWidth      int    `json:"maxWidth,omitempty"`
	JPEGQuality   int    `json:"jpegQuality,omitempty"`
	UsePicker     bool   `json:"usePicker,omitempty"`
	KeepSession   bool   `json:"keepSession,omitempty"`
	SessionTTLSec int    `json:"sessionTtlSec,omitempty"`
}

// ScreenCaptureResult is the JPEG payload returned by one-shot screen capture.
type ScreenCaptureResult struct {
	Epoch             uint64 `json:"epoch,omitempty"`
	OK                bool   `json:"ok"`
	ImageBase64       string `json:"imageBase64"`
	MIME              string `json:"mime"`
	Width             int    `json:"width"`
	Height            int    `json:"height"`
	Bytes             int    `json:"bytes"`
	CapturedAt        string `json:"capturedAt"`
	Display           string `json:"display,omitempty"`
	ForegroundPackage string `json:"foregroundPackage,omitempty"`
	ForegroundAppName string `json:"foregroundAppName,omitempty"`
	SessionActive     bool   `json:"sessionActive,omitempty"`
	SessionExpiresAt  string `json:"sessionExpiresAt,omitempty"`
}

// ScreenCaptureStatus matches GET /api/system/screen/status response data.
type ScreenCaptureStatus struct {
	Supported  bool     `json:"supported"`
	Enabled    bool     `json:"enabled"`
	Permission string   `json:"permission,omitempty"`
	Modes      []string `json:"modes,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Platform   string   `json:"platform"`
}

// ScreenCaptureError carries a machine-readable error code plus user-facing reason.
type ScreenCaptureError struct {
	Code    string
	Message string
	Cause   error
}

func (e *ScreenCaptureError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	if e.Code != "" {
		return fmt.Sprintf("screen capture error (%s)", e.Code)
	}
	return "screen capture failed"
}

func (e *ScreenCaptureError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}
