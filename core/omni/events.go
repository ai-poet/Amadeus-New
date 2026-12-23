package omni

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// Dialect 区分上游 Realtime WebSocket 协议方言。
type Dialect string

const (
	DialectAuto   Dialect = ""
	DialectOpenAI Dialect = "openai"
	DialectQwen   Dialect = "qwen"
)

// DetectDialect 按显式配置、URL 主机/路径或模型名识别协议方言。
func DetectDialect(rawURL, model, explicit string) Dialect {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case string(DialectQwen), "dashscope", "aliyun":
		return DialectQwen
	case string(DialectOpenAI):
		return DialectOpenAI
	}
	lowerURL := strings.ToLower(strings.TrimSpace(rawURL))
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(lowerURL, "qianwen") ||
		strings.Contains(lowerURL, "dashscope") ||
		strings.Contains(lowerURL, "aliyuncs") ||
		strings.HasPrefix(lowerModel, "qwen") {
		return DialectQwen
	}
	return DialectOpenAI
}

// ResolveUpstreamURL 在 model 非空且 URL 未带 model 查询参数时自动追加 ?model=...
func ResolveUpstreamURL(rawURL, model string) string {
	rawURL = strings.TrimSpace(rawURL)
	model = strings.TrimSpace(model)
	if rawURL == "" || model == "" {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	query := parsed.Query()
	if strings.TrimSpace(query.Get("model")) != "" {
		return rawURL
	}
	query.Set("model", model)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// Realtime 客户端事件名。上游协议不定义项目私有事件。
const (
	EventSessionUpdate          = "session.update"
	EventInputAudioBufferAppend = "input_audio_buffer.append"
	EventInputAudioBufferCommit = "input_audio_buffer.commit"
	EventInputAudioBufferClear  = "input_audio_buffer.clear"
	EventInputImageBufferAppend = "input_image_buffer.append"
	EventResponseCreate         = "response.create"
	EventResponseCancel         = "response.cancel"
	EventConversationItemCreate = "conversation.item.create"
	EventConversationItemDelete = "conversation.item.delete"
)

// Realtime 服务端事件名。
const (
	EventSessionCreated                     = "session.created"
	EventSessionUpdated                     = "session.updated"
	EventConversationItemDeleted            = "conversation.item.deleted"
	EventInputAudioBufferCommitted          = "input_audio_buffer.committed"
	EventInputAudioBufferSpeechStarted      = "input_audio_buffer.speech_started"
	EventInputAudioBufferSpeechStopped      = "input_audio_buffer.speech_stopped"
	EventResponseCreated                    = "response.created"
	EventResponseAudioDelta                 = "response.audio.delta"
	EventResponseAudioDone                  = "response.audio.done"
	EventResponseAudioTranscriptDelta       = "response.audio_transcript.delta"
	EventResponseAudioTranscriptDone        = "response.audio_transcript.done"
	EventResponseTextDelta                  = "response.text.delta"
	EventResponseTextDone                   = "response.text.done"
	EventResponseOutputTextDelta            = "response.output_text.delta"
	EventResponseOutputTextDone             = "response.output_text.done"
	EventResponseOutputAudioTranscriptDelta = "response.output_audio_transcript.delta"
	EventResponseOutputAudioTranscriptDone  = "response.output_audio_transcript.done"
	EventInputTranscriptDelta               = "conversation.item.input_audio_transcription.delta"
	EventInputTranscriptCompleted           = "conversation.item.input_audio_transcription.completed"
	EventInputTranscriptFailed              = "conversation.item.input_audio_transcription.failed"
	EventResponseFunctionCallArgsDone       = "response.function_call_arguments.done"
	EventResponseDone                       = "response.done"
	EventError                              = "error"
)

// AudioFormat 同时兼容 OpenAI Realtime（type/rate）和 Qwen-Omni-Realtime（type/sample_rate/...）。
type AudioFormat struct {
	Type          string `json:"type"`
	Rate          int    `json:"rate,omitempty"`
	SampleRate    int    `json:"sample_rate,omitempty"`
	SampleFormat  string `json:"sample_format,omitempty"`
	Channels      int    `json:"channels,omitempty"`
	Packing       string `json:"packing,omitempty"`
	ChannelLayout string `json:"channel_layout,omitempty"`
}

func (f AudioFormat) MarshalJSON() ([]byte, error) {
	if f.Rate == 0 && f.SampleRate == 0 && f.SampleFormat == "" && f.Channels == 0 && f.Packing == "" && f.ChannelLayout == "" {
		return json.Marshal(f.Type)
	}
	type audioFormat AudioFormat
	return json.Marshal(audioFormat(f))
}

func (f *AudioFormat) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err == nil {
		f.Type = name
		f.Rate = 0
		f.SampleRate = 0
		return nil
	}
	type audioFormat AudioFormat
	var value audioFormat
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("omni: 解码音频格式: %w", err)
	}
	*f = AudioFormat(value)
	return nil
}

type TurnDetection struct {
	Type              string   `json:"type"`
	Threshold         *float64 `json:"threshold,omitempty"`
	PrefixPaddingMS   *int     `json:"prefix_padding_ms,omitempty"`
	SilenceDurationMS *int     `json:"silence_duration_ms,omitempty"`
	CreateResponse    *bool    `json:"create_response,omitempty"`
}

type SessionAudioInput struct {
	Transcription *InputTranscription `json:"transcription,omitempty"`
	Format        AudioFormat         `json:"format"`
	TurnDetection *TurnDetection      `json:"turn_detection,omitempty"`
}

type InputTranscription struct {
	Model string `json:"model"`
}

type SessionAudioOutput struct {
	Voice  string      `json:"voice,omitempty"`
	Format AudioFormat `json:"format"`
}

type SessionAudio struct {
	Input  *SessionAudioInput  `json:"input,omitempty"`
	Output *SessionAudioOutput `json:"output,omitempty"`
}

type SessionVideoInput struct {
	RepresentationCompact string `json:"representation_compact,omitempty"`
}

type SessionVideo struct {
	Input *SessionVideoInput `json:"input,omitempty"`
}

type SearchOptions struct {
	EnableSource bool `json:"enable_source,omitempty"`
}

type Tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type SessionConfig struct {
	Modalities              []string            `json:"modalities,omitempty"`
	Voice                   string              `json:"voice,omitempty"`
	Audio                   *SessionAudio       `json:"audio,omitempty"`
	Video                   *SessionVideo       `json:"video,omitempty"`
	InputAudioTranscription *InputTranscription `json:"input_audio_transcription,omitempty"`
	TurnDetection           *TurnDetection      `json:"turn_detection,omitempty"`
	Tools                   []Tool              `json:"tools,omitempty"`
	Instructions            string              `json:"instructions,omitempty"`
	EnableSearch            *bool               `json:"enable_search,omitempty"`
	SearchOptions           *SearchOptions      `json:"search_options,omitempty"`
}

func DefaultSessionConfig() SessionConfig {
	return SessionConfig{
		Modalities: []string{"text", "audio"},
		Audio: &SessionAudio{
			Input: &SessionAudioInput{
				Format: AudioFormat{Type: "audio/pcm", Rate: 16000},
			},
			Output: &SessionAudioOutput{
				Format: AudioFormat{Type: "audio/pcm", Rate: 24000},
			},
		},
		TurnDetection: &TurnDetection{Type: "server_vad"},
	}
}

// DefaultQwenSessionConfig 生成符合 Qwen3.8/3.5-Omni-Realtime WebSocket 规范的会话配置。
// 当 textOnly=true（external_tts 模式）时，仅请求文本输出以降低延迟并避免多余音频输出计费。
func DefaultQwenSessionConfig(textOnly bool, voice, transcriptionModel string) SessionConfig {
	modalities := []string{"text", "audio"}
	if textOnly {
		modalities = []string{"text"}
	}
	voice = strings.TrimSpace(voice)
	if voice == "" && !textOnly {
		voice = "Tina"
	}
	transcriptionModel = strings.TrimSpace(transcriptionModel)
	if transcriptionModel == "" {
		transcriptionModel = "qwen3-asr-flash-realtime"
	}
	audioCfg := &SessionAudio{
		Input: &SessionAudioInput{
			Format: AudioFormat{
				Type:          "pcm",
				SampleRate:    16000,
				SampleFormat:  "s16le",
				Channels:      1,
				Packing:       "interleaved",
				ChannelLayout: "mono",
			},
		},
	}
	if !textOnly {
		audioCfg.Output = &SessionAudioOutput{
			Voice: voice,
			Format: AudioFormat{
				Type:       "pcm",
				SampleRate: 24000,
			},
		}
	}
	return SessionConfig{
		Modalities: modalities,
		Voice:      voice,
		Audio:      audioCfg,
		InputAudioTranscription: &InputTranscription{
			Model: transcriptionModel,
		},
		TurnDetection: &TurnDetection{Type: "server_vad"},
	}
}

type SessionUpdateEvent struct {
	EventID string        `json:"event_id,omitempty"`
	Type    string        `json:"type"`
	Session SessionConfig `json:"session"`
}

type InputAudioBufferAppendEvent struct {
	EventID string `json:"event_id,omitempty"`
	Type    string `json:"type"`
	Audio   string `json:"audio"`
}

type InputAudioBufferCommitEvent struct {
	EventID string `json:"event_id,omitempty"`
	Type    string `json:"type"`
}

type InputAudioBufferClearEvent struct {
	EventID string `json:"event_id,omitempty"`
	Type    string `json:"type"`
}

type InputImageBufferAppendEvent struct {
	EventID string `json:"event_id,omitempty"`
	Type    string `json:"type"`
	Image   string `json:"image"`
}

type ResponseRequest struct {
	Modalities   []string `json:"modalities,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
}

type ResponseCreateEvent struct {
	EventID  string           `json:"event_id,omitempty"`
	Type     string           `json:"type"`
	Response *ResponseRequest `json:"response,omitempty"`
}

type ResponseCancelEvent struct {
	EventID    string `json:"event_id,omitempty"`
	Type       string `json:"type"`
	ResponseID string `json:"response_id,omitempty"`
}

type ConversationContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type ConversationItem struct {
	ID        string                `json:"id,omitempty"`
	Type      string                `json:"type"`
	Role      string                `json:"role,omitempty"`
	CallID    string                `json:"call_id,omitempty"`
	Name      string                `json:"name,omitempty"`
	Arguments string                `json:"arguments,omitempty"`
	Output    string                `json:"output,omitempty"`
	Content   []ConversationContent `json:"content,omitempty"`
}

type ConversationItemCreateEvent struct {
	EventID string           `json:"event_id,omitempty"`
	Type    string           `json:"type"`
	Item    ConversationItem `json:"item"`
}

type ConversationItemDeleteEvent struct {
	EventID string `json:"event_id,omitempty"`
	Type    string `json:"type"`
	ItemID  string `json:"item_id"`
}

type ConversationItemDeletedEvent struct {
	EventID string `json:"event_id"`
	Type    string `json:"type"`
	ItemID  string `json:"item_id"`
}

type SessionEvent struct {
	EventID string        `json:"event_id"`
	Type    string        `json:"type"`
	Session SessionConfig `json:"session"`
}

type SpeechEvent struct {
	EventID      string `json:"event_id"`
	Type         string `json:"type"`
	ItemID       string `json:"item_id"`
	AudioStartMS int    `json:"audio_start_ms,omitempty"`
	AudioEndMS   int    `json:"audio_end_ms,omitempty"`
}

// IncompleteDetails 描述 response 未完整完成的原因（如 max_output_tokens、content_filter）。
type IncompleteDetails struct {
	Reason string `json:"reason,omitempty"`
}

type Response struct {
	ID                string             `json:"id"`
	Status            string             `json:"status,omitempty"`
	IncompleteDetails *IncompleteDetails `json:"incomplete_details,omitempty"`
	Usage             *ResponseUsage     `json:"usage,omitempty"`
}

type ResponseEvent struct {
	EventID  string   `json:"event_id"`
	Type     string   `json:"type"`
	Response Response `json:"response"`
}

type AudioDeltaEvent struct {
	EventID      string `json:"event_id"`
	Type         string `json:"type"`
	ResponseID   string `json:"response_id"`
	ItemID       string `json:"item_id"`
	OutputIndex  int    `json:"output_index"`
	ContentIndex int    `json:"content_index"`
	Delta        string `json:"delta"`
}

type AudioTranscriptDeltaEvent struct {
	Text         string `json:"text,omitempty"`
	Transcript   string `json:"transcript,omitempty"`
	EventID      string `json:"event_id"`
	Type         string `json:"type"`
	ResponseID   string `json:"response_id"`
	ItemID       string `json:"item_id"`
	OutputIndex  int    `json:"output_index"`
	ContentIndex int    `json:"content_index"`
	Delta        string `json:"delta"`
}

type InputTranscriptEvent struct {
	EventID    string `json:"event_id"`
	Type       string `json:"type,omitempty"`
	ItemID     string `json:"item_id"`
	Transcript string `json:"transcript,omitempty"`
	Text       string `json:"text,omitempty"`
	Stash      string `json:"stash,omitempty"`
}

type InputTranscriptFailedEvent struct {
	EventID string      `json:"event_id"`
	Type    string      `json:"type"`
	ItemID  string      `json:"item_id"`
	Error   ErrorDetail `json:"error"`
}

type InputAudioBufferCommittedEvent struct {
	EventID        string `json:"event_id"`
	Type           string `json:"type"`
	ItemID         string `json:"item_id,omitempty"`
	PreviousItemID string `json:"previous_item_id,omitempty"`
}

type SearchUsage struct {
	Count    int    `json:"count,omitempty"`
	Strategy string `json:"strategy,omitempty"`
}

type UsagePlugins struct {
	Search *SearchUsage `json:"search,omitempty"`
}

type FunctionCallArgumentsDoneEvent struct {
	EventID     string `json:"event_id"`
	Type        string `json:"type"`
	ResponseID  string `json:"response_id"`
	ItemID      string `json:"item_id"`
	OutputIndex int    `json:"output_index"`
	CallID      string `json:"call_id"`
	Name        string `json:"name"`
	Arguments   string `json:"arguments"`
}

type ResponseUsage struct {
	TotalTokens        int             `json:"total_tokens"`
	InputTokens        int             `json:"input_tokens"`
	OutputTokens       int             `json:"output_tokens"`
	InputTokenDetails  *TokenDetails   `json:"input_tokens_details,omitempty"`
	OutputTokenDetails *TokenDetails   `json:"output_tokens_details,omitempty"`
	Plugins            *UsagePlugins   `json:"plugins,omitempty"`
	Raw                json.RawMessage `json:"-"`
}

// UnmarshalJSON 同时兼容千问 Qwen-Omni-Realtime（复数 input_tokens_details / output_tokens_details）
// 与 OpenAI Realtime / new-api（单数 input_token_details / output_token_details）。
func (u *ResponseUsage) UnmarshalJSON(data []byte) error {
	var decoded struct {
		TotalTokens         int           `json:"total_tokens"`
		InputTokens         int           `json:"input_tokens"`
		OutputTokens        int           `json:"output_tokens"`
		InputTokensDetails  *TokenDetails `json:"input_tokens_details,omitempty"`
		OutputTokensDetails *TokenDetails `json:"output_tokens_details,omitempty"`
		InputTokenDetails   *TokenDetails `json:"input_token_details,omitempty"`
		OutputTokenDetails  *TokenDetails `json:"output_token_details,omitempty"`
		Plugins             *UsagePlugins `json:"plugins,omitempty"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	inDetails := decoded.InputTokensDetails
	if inDetails == nil {
		inDetails = decoded.InputTokenDetails
	}
	outDetails := decoded.OutputTokensDetails
	if outDetails == nil {
		outDetails = decoded.OutputTokenDetails
	}
	*u = ResponseUsage{
		TotalTokens:        decoded.TotalTokens,
		InputTokens:        decoded.InputTokens,
		OutputTokens:       decoded.OutputTokens,
		InputTokenDetails:  inDetails,
		OutputTokenDetails: outDetails,
		Plugins:            decoded.Plugins,
		Raw:                append(json.RawMessage(nil), data...),
	}
	return nil
}

type CachedTokenDetails struct {
	TextTokens  int `json:"text_tokens,omitempty"`
	AudioTokens int `json:"audio_tokens,omitempty"`
}

// TokenDetails 兼容 OpenAI Realtime 与 Qwen-Omni-Realtime 的明细字段；缺失保持零值。
type TokenDetails struct {
	CachedTokens        int                 `json:"cached_tokens,omitempty"`
	CachedTokensDetails *CachedTokenDetails `json:"cached_tokens_details,omitempty"`
	TextTokens          int                 `json:"text_tokens,omitempty"`
	AudioTokens         int                 `json:"audio_tokens,omitempty"`
	ImageTokens         int                 `json:"image_tokens,omitempty"`
	ReasoningTokens     int                 `json:"reasoning_tokens,omitempty"`
}

type ErrorDetail struct {
	Type    string `json:"type,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Param   string `json:"param,omitempty"`
	EventID string `json:"event_id,omitempty"`
}

type ErrorEvent struct {
	EventID string      `json:"event_id"`
	Type    string      `json:"type"`
	Error   ErrorDetail `json:"error"`
}

type UnknownEvent struct {
	Type string
}

type eventEnvelope struct {
	Type string `json:"type"`
}

// DecodeServerEvent 只按官方 type 分派；未知事件和未知字段均被忽略。
func DecodeServerEvent(data []byte) (any, error) {
	var envelope eventEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("omni: 解码事件信封: %w", err)
	}
	var target any
	switch envelope.Type {
	case EventSessionCreated, EventSessionUpdated:
		target = &SessionEvent{}
	case EventConversationItemDeleted:
		target = &ConversationItemDeletedEvent{}
	case EventInputAudioBufferCommitted:
		target = &InputAudioBufferCommittedEvent{}
	case EventInputAudioBufferSpeechStarted, EventInputAudioBufferSpeechStopped:
		target = &SpeechEvent{}
	case EventResponseCreated, EventResponseDone:
		target = &ResponseEvent{}
	case EventResponseAudioDelta:
		target = &AudioDeltaEvent{}
	case EventResponseAudioTranscriptDelta, EventResponseAudioTranscriptDone,
		EventResponseTextDelta, EventResponseTextDone,
		EventResponseOutputAudioTranscriptDelta, EventResponseOutputAudioTranscriptDone,
		EventResponseOutputTextDelta, EventResponseOutputTextDone:
		target = &AudioTranscriptDeltaEvent{}
	case EventInputTranscriptDelta, EventInputTranscriptCompleted:
		target = &InputTranscriptEvent{}
	case EventInputTranscriptFailed:
		target = &InputTranscriptFailedEvent{}
	case EventResponseFunctionCallArgsDone:
		target = &FunctionCallArgumentsDoneEvent{}
	case EventError:
		target = &ErrorEvent{}
	default:
		return UnknownEvent{Type: envelope.Type}, nil
	}
	if err := json.Unmarshal(data, target); err != nil {
		return nil, fmt.Errorf("omni: 解码 %s 事件: %w", envelope.Type, err)
	}
	return target, nil
}
