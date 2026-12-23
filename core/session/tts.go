package session

import (
	"context"
	"errors"
	"sync"

	"github.com/ai-poet/amadeus-system-new/core/transport"
)

// Synthesizer consumes a stream of plain text and emits 24 kHz mono PCM16.
type Synthesizer interface {
	Synthesize(context.Context, <-chan string, func([]byte) error) error
}

// Providers with sentence metadata report the spoken text after its last PCM
// frame. Other providers can only confirm completion at the end of the stream.
type sentenceSynthesizer interface {
	SynthesizeWithSentenceEnd(context.Context, <-chan string, func([]byte) error, func(string) error) error
}

type Translator interface {
	Translate(context.Context, string, string) (string, error)
}

type TTSManager struct {
	transport      transport.ServerTransport
	synthesizer    Synthesizer
	translator     Translator
	targetLanguage string

	mu     sync.Mutex
	active map[*ttsTurn]struct{} // includes direct SpeakText until TTSStop returns
}

type ttsTurn struct {
	cancel context.CancelFunc
	queue  chan omniTTSSegment
	done   chan struct{}
	err    error // written before done closes
}

func (t *TTSManager) pending() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.active) > 0
}

func (t *TTSManager) activeTurns() []*ttsTurn {
	t.mu.Lock()
	defer t.mu.Unlock()
	turns := make([]*ttsTurn, 0, len(t.active))
	for turn := range t.active {
		turns = append(turns, turn)
	}
	return turns
}

func (t *TTSManager) startTurn(ctx context.Context) *ttsTurn {
	ctx, cancel := context.WithCancel(ctx)
	turn := &ttsTurn{cancel: cancel, queue: make(chan omniTTSSegment, 64), done: make(chan struct{})}
	t.mu.Lock()
	if t.active == nil {
		t.active = make(map[*ttsTurn]struct{})
	}
	t.active[turn] = struct{}{}
	t.mu.Unlock()
	go func() {
		defer close(turn.done)
		defer cancel()
		turn.err = t.synthesizeTurn(ctx, turn.queue)
		t.mu.Lock()
		delete(t.active, turn)
		t.mu.Unlock()
	}()
	return turn
}

func (t *TTSManager) synthesizeTurn(ctx context.Context, queue <-chan omniTTSSegment) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	captions := &ttsCaptions{output: t.transport}
	var text chan string
	done := make(chan error, 1)
	defer func() {
		if text == nil {
			return // display-only response: no provider task or playback events
		}
		if err != nil {
			cancel()
		}
		close(text)
		// A failed provider cancels preparation. Keep the original failure
		// rather than reporting its cancellation as a user interruption.
		if synthErr := <-done; synthErr != nil && (err == nil || errors.Is(err, context.Canceled)) {
			err = surfaceTTSError(synthErr)
		}
		if err == nil {
			err = captions.finish()
		}
		if stopErr := t.transport.SendTtsStop(); err == nil {
			err = stopErr
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case segment, ok := <-queue:
			if !ok {
				return ctx.Err()
			}
			segment.text = t.prepareTTSText(ctx, segment.text)
			if err := ctx.Err(); err != nil {
				return err
			}
			if segment.text != "" && text == nil {
				if err := t.transport.SendTtsStart(); err != nil {
					return err
				}
				text = make(chan string, 4)
				go func() {
					done <- t.synthesize(ctx, text, captions)
					cancel() // unblock preparation on early upstream failure
				}()
			}
			if err := captions.add(segment); err != nil {
				return err
			}
			if segment.text != "" {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case text <- segment.text:
				}
			}
		}
	}
}

func (t *TTSManager) synthesize(ctx context.Context, text <-chan string, captions *ttsCaptions) error {
	emit := func(pcm []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return t.transport.SendAudio(pcm)
	}
	if synth, ok := t.synthesizer.(sentenceSynthesizer); ok {
		return synth.SynthesizeWithSentenceEnd(ctx, text, emit, captions.sentenceEnd)
	}
	return t.synthesizer.Synthesize(ctx, text, emit)
}

func (t *ttsTurn) enqueue(ctx context.Context, segment omniTTSSegment) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return t.err
	case t.queue <- segment:
		return nil
	}
}

func (t *ttsTurn) finish(ctx context.Context) error {
	close(t.queue)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return t.err
	}
}
