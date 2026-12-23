package omni

import (
	"errors"
	"strings"

	"github.com/gorilla/websocket"
)

func IsIdleCloseReason(reason string) bool {
	reason = strings.ToLower(reason)
	return strings.Contains(reason, "no user input") || strings.Contains(reason, "300 seconds")
}

func IsIdleCloseError(err error) bool {
	if err == nil {
		return false
	}
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		return closeErr.Code == websocket.CloseInvalidFramePayloadData && IsIdleCloseReason(closeErr.Text)
	}
	// 部分包装只保留了关闭码和错误文本。
	msg := err.Error()
	return strings.Contains(msg, "1007") && IsIdleCloseReason(msg)
}
