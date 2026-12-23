package omni

import (
	"errors"
	"fmt"
	"testing"

	"github.com/gorilla/websocket"
)

func TestIsIdleCloseError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{fmt.Errorf("read: %w", &websocket.CloseError{Code: 1007, Text: "No User INPUT received"}), true},
		{&websocket.CloseError{Code: 1007, Text: "idle for 300 SECONDS."}, true},
		{errors.New("wrapped: close 1007: NO USER INPUT"), true},
		{errors.New("close 1007 after 300 seconds"), true},
		{&websocket.CloseError{Code: 1000, Text: "no user input"}, false},
		{&websocket.CloseError{Code: 1007, Text: "malformed JSON"}, false},
		{errors.New("no user input after 300 seconds"), false},
		{errors.New("close 1007: invalid payload"), false},
	} {
		if got := IsIdleCloseError(tc.err); got != tc.want {
			t.Errorf("IsIdleCloseError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
