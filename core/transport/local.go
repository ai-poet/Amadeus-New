// Package transport delivers session output in-process without a server socket.
package transport

import "time"

type Kind string

const (
	UserTranscript      Kind = "user_transcript"
	AssistantTranscript Kind = "assistant_transcript"
	SentenceStart       Kind = "sentence_start"
	SentenceEnd         Kind = "sentence_end"
	Audio               Kind = "audio"
	Emotion             Kind = "emotion"
	TTSStart            Kind = "tts_start"
	TTSStop             Kind = "tts_stop"
	SpeechStarted       Kind = "speech_started"
	SpeechStopped       Kind = "speech_stopped"
	ResponseDone        Kind = "response_done"
	Interrupted         Kind = "interrupted"
	ServerError         Kind = "error"
)

type Event struct {
	Kind       Kind
	Text       string
	PCM        []byte // PCM16 little-endian, mono.
	SampleRate int
	ResponseID string
	Err        error
	Time       time.Time
}

// ServerTransport is the output subset used by ChatSession; hello, MCP and
// input polling belonged to the WS server and aren't needed in-process.
type ServerTransport interface {
	SendAsrResult(string) error
	SendSentenceStart(string) error
	SendSentenceEnd(string) error
	SendTtsStart() error
	SendTtsStop() error
	SendAudio([]byte) error
	SendLLMEmotionOnly(string) error
	SendServerError(string) error
	Emit(Event) error
}

// LocalTransport forwards events to a callback. It can be called concurrently
// from the realtime and audio loops. The callback must return promptly and
// must not synchronously re-enter session methods.
type LocalTransport struct {
	OnEvent    func(Event) error
	SampleRate int
}

func (s LocalTransport) Emit(e Event) error {
	if s.OnEvent == nil {
		return nil
	}
	e.Time = time.Now()
	return s.OnEvent(e)
}

func (s LocalTransport) SendAsrResult(text string) error {
	return s.Emit(Event{Kind: UserTranscript, Text: text})
}

func (s LocalTransport) SendSentenceStart(text string) error {
	return s.Emit(Event{Kind: SentenceStart, Text: text})
}

func (s LocalTransport) SendSentenceEnd(text string) error {
	return s.Emit(Event{Kind: SentenceEnd, Text: text})
}

func (s LocalTransport) SendTtsStart() error { return s.Emit(Event{Kind: TTSStart}) }
func (s LocalTransport) SendTtsStop() error  { return s.Emit(Event{Kind: TTSStop}) }

func (s LocalTransport) SendAudio(pcm []byte) error {
	rate := s.SampleRate
	if rate == 0 {
		rate = 24000
	}
	return s.Emit(Event{Kind: Audio, PCM: pcm, SampleRate: rate})
}

func (s LocalTransport) SendLLMEmotionOnly(emotion string) error {
	return s.Emit(Event{Kind: Emotion, Text: emotion})
}

func (s LocalTransport) SendServerError(message string) error {
	return s.Emit(Event{Kind: ServerError, Text: message})
}

var _ ServerTransport = LocalTransport{}
