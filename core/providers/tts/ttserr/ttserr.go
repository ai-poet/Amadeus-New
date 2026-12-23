// Package ttserr 定义 TTS 上游失败的统一错误类型与异步错误回传通道。
//
// 背景：多数流式 provider（siliconflow/openai/cosyvoice 等）在 TextToSpeechStream
// 里起 goroutine 发请求，HTTP 非 200 时只打一行日志然后 close channel，调用方
// （chat.TTSManager.handleTts）拿不到任何错误，前端表现为「有文字、没声音、也没反应」。
//
// 这里提供两件事：
//  1. ProviderError：带 provider / 上游状态码 / 响应体（已脱敏截断）的结构化错误，
//     调用方用 errors.As（As）取值，不依赖日志文本或字符串解析。
//  2. Sink：随 context 传入 provider，异步 goroutine 失败时通过 Report 回报，
//     上层在音频 channel 关闭后读取，从而把「静默失败」变成可观测失败。
package ttserr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// MaxBodyLen 是保留的上游响应体最大长度（按 rune 计）。
const MaxBodyLen = 200

// ProviderError 描述一次 TTS 上游合成失败。
type ProviderError struct {
	Provider string // 提供者名，如 siliconflow / cosyvoice / indextts_vllm
	Model    string // 模型标识（provider 已知时填）
	Voice    string // 音色标识（provider 已知时填）
	Status   int    // 上游 HTTP 状态码；0 表示没有拿到响应
	Body     string // 上游响应体，已脱敏并截断到 MaxBodyLen
	Err      error  // 底层错误（网络错误、解析错误等），可为 nil
}

// Wrap 构造一个 ProviderError；body 会脱敏并截断，err 可为 nil。
func Wrap(provider string, status int, body string, err error) *ProviderError {
	return &ProviderError{
		Provider: strings.TrimSpace(provider),
		Status:   status,
		Body:     Sanitize(body),
		Err:      err,
	}
}

// WithModelVoice 补全模型与音色信息，返回自身以便链式调用。
func (e *ProviderError) WithModelVoice(model, voice string) *ProviderError {
	if e == nil {
		return nil
	}
	if e.Model == "" {
		e.Model = strings.TrimSpace(model)
	}
	if e.Voice == "" {
		e.Voice = strings.TrimSpace(voice)
	}
	return e
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "tts provider err: <nil>"
	}
	var b strings.Builder
	b.WriteString("tts provider err")
	if e.Provider != "" {
		fmt.Fprintf(&b, " provider=%s", e.Provider)
	}
	if e.Status > 0 {
		fmt.Fprintf(&b, " status=%d", e.Status)
	}
	if e.Model != "" {
		fmt.Fprintf(&b, " model=%s", e.Model)
	}
	if e.Voice != "" {
		fmt.Fprintf(&b, " voice=%s", e.Voice)
	}
	if e.Err != nil {
		fmt.Fprintf(&b, ": %v", e.Err)
	}
	if e.Body != "" {
		fmt.Fprintf(&b, " body=%s", e.Body)
	}
	return b.String()
}

// Unwrap 支持 errors.Is / errors.As 继续向内查找。
func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// As 从错误链里取出 ProviderError。
func As(err error) (*ProviderError, bool) {
	var target *ProviderError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

// 需要脱敏的凭证字段名（大小写不敏感）。
var secretKeys = []string{
	"api_key", "api-key", "apikey", "access_token", "access-token", "accesstoken",
	"authorization", "secret", "password", "token",
}

// Sanitize 去掉响应体里的凭证信息，并截断到 MaxBodyLen。
// 响应体来自上游，可能回显请求头或密钥，进入日志/前端前必须过一遍。
func Sanitize(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	body = redactBearer(body)
	for _, key := range secretKeys {
		body = redactKey(body, key)
	}
	return truncateRunes(body, MaxBodyLen)
}

func redactBearer(body string) string {
	lower := strings.ToLower(body)
	var out strings.Builder
	cursor := 0
	for {
		idx := strings.Index(lower[cursor:], "bearer ")
		if idx < 0 {
			break
		}
		start := cursor + idx
		out.WriteString(body[cursor : start+len("bearer ")])
		end := start + len("bearer ")
		for end < len(body) && !isSecretDelimiter(body[end]) {
			end++
		}
		out.WriteString("***")
		cursor = end
	}
	out.WriteString(body[cursor:])
	return out.String()
}

func redactKey(body, key string) string {
	lower := strings.ToLower(body)
	var out strings.Builder
	cursor := 0
	for {
		idx := strings.Index(lower[cursor:], key)
		if idx < 0 {
			break
		}
		start := cursor + idx
		// 只处理 "key": "value" / key=value 形态；前缀是字母数字时视为更长标识符的一部分，跳过。
		if start > 0 && isIdentChar(body[start-1]) {
			out.WriteString(body[cursor : start+len(key)])
			cursor = start + len(key)
			continue
		}
		out.WriteString(body[cursor : start+len(key)])
		rest := start + len(key)
		// 跳过引号与分隔符
		skip := rest
		for skip < len(body) && (body[skip] == '"' || body[skip] == '\'' || body[skip] == ' ' || body[skip] == '\t') {
			skip++
		}
		if skip < len(body) && (body[skip] == ':' || body[skip] == '=') {
			skip++
			for skip < len(body) && (body[skip] == ' ' || body[skip] == '"' || body[skip] == '\'') {
				skip++
			}
			end := skip
			for end < len(body) && !isSecretDelimiter(body[end]) {
				end++
			}
			if end > skip {
				out.WriteString(body[rest:skip])
				out.WriteString("***")
				cursor = end
				continue
			}
		}
		cursor = rest
	}
	out.WriteString(body[cursor:])
	return out.String()
}

func isSecretDelimiter(c byte) bool {
	switch c {
	case '"', '\'', ',', '}', ' ', '\t', '\n', '\r', '&', ';':
		return true
	default:
		return false
	}
}

func isIdentChar(c byte) bool {
	return c == '_' || c == '-' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

// Sink 收集一次 TTS 请求里由 provider 异步上报的失败，首个错误生效。
type Sink struct {
	mu  sync.Mutex
	err error
}

// Err 返回已上报的错误（可能为 nil）。
func (s *Sink) Err() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Set 记录错误，仅首次生效，避免后续错误覆盖首个根因。
func (s *Sink) Set(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err == nil {
		s.err = err
	}
}

type sinkKey struct{}

// WithSink 在 ctx 上挂一个 Sink；调用方拿返回值读取异步失败。
func WithSink(ctx context.Context) (context.Context, *Sink) {
	sink := &Sink{}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sinkKey{}, sink), sink
}

// SinkFromContext 取出 ctx 上的 Sink，没有则返回 nil。
func SinkFromContext(ctx context.Context) *Sink {
	if ctx == nil {
		return nil
	}
	sink, _ := ctx.Value(sinkKey{}).(*Sink)
	return sink
}

// Report 把 provider 内部（通常在 goroutine 里）发生的失败回传给上层。
// 没有 Sink 时是纯 no-op（返回入参错误，方便顺手 `return Report(ctx, err)`）。
func Report(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	SinkFromContext(ctx).Set(err)
	return err
}
