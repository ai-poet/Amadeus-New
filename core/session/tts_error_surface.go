package session

import (
	"context"
	"errors"
	"fmt"

	"github.com/ai-poet/amadeus-system-new/core/providers/tts/ttserr"
)

// Do not replace a synthesis failure with an empty audio stream.
func surfaceTTSError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if failure, ok := ttserr.As(err); ok {
		return fmt.Errorf("语音合成失败 (%s): %w", failure.Provider, err)
	}
	return fmt.Errorf("语音合成失败: %w", err)
}
