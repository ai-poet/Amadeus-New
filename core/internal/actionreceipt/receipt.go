// Package actionreceipt shares B2 replay decisions between the bridge policy
// journal and the encrypted document transaction. Each owns its atomic commit.
package actionreceipt

import (
	"strings"
	"time"
)

func Retention(op string) time.Duration {
	if strings.HasPrefix(op, "memory.") || strings.HasPrefix(op, "self.memory.") || strings.HasPrefix(op, "memory_") {
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

func Final(state string) bool {
	return state == "committed" || state == "cancelled" || state == "handedOff"
}

func Expired(state string, until, now int64) bool {
	return Final(state) && until <= now
}

// Check is for an existing, unexpired business ID. Unknown outcomes must
// never fall through to the writer, even after the normal retention window.
func Check(state, stored, supplied string) string {
	if stored != supplied {
		return "CONFLICT"
	}
	if !Final(state) {
		return "RESULT_UNKNOWN"
	}
	return ""
}
