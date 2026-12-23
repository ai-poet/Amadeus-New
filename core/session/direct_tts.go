package session

import (
	"context"
	"strings"
)

type suppressTTSKey struct{}
type diaryContextKey struct{}

func withSuppressTTS(ctx context.Context, suppress bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if !suppress {
		return ctx
	}
	return context.WithValue(ctx, suppressTTSKey{}, true)
}

func suppressTTSFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	value, _ := ctx.Value(suppressTTSKey{}).(bool)
	return value
}

func withDiaryContext(ctx context.Context, diary string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	diary = strings.TrimSpace(diary)
	if diary == "" {
		return ctx
	}
	return context.WithValue(ctx, diaryContextKey{}, diary)
}

func diaryContextFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(diaryContextKey{}).(string)
	return strings.TrimSpace(value)
}

// SpeakText synthesizes text directly without inserting it into realtime
// history. Do not call it while realtime output is playing on the same sink.
func (s *ChatSession) SpeakText(ctx context.Context, text string) error {
	if s.ttsManager == nil {
		return ErrNoExternalTTS
	}
	if segment, ok := omniTTSTailSegment(text); ok {
		turn := s.ttsManager.startTurn(ctx)
		stop := context.AfterFunc(s.ctx, turn.cancel)
		defer stop()
		turn.queue <- segment
		close(turn.queue)
		<-turn.done
		return turn.err
	}
	return nil
}
