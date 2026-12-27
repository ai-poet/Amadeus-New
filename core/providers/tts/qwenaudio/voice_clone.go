package qwenaudio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// DashScope Qwen-Audio voice clone ("voice enrollment") constants. The clone
// voice produced here belongs to the DashScope account behind the API key the
// user configured in this profile; the client only talks to DashScope with
// that key (BYOK / local direct mode) and never stores the voice on a server.
const (
	// DefaultCloneTargetModel is the TTS model a cloned Qwen-Audio voice must
	// be paired with (see config.QwenAudioCloneTTSModel).
	DefaultCloneTargetModel = "qwen-audio-3.1-tts-plus"
	// CloneMaxAudioBytes caps the reference audio accepted for cloning (10MB).
	CloneMaxAudioBytes = 10 << 20

	CloneURLBeijing   = "https://cn-beijing.maas.qianwenaiapi.com/api/v1/services/audio/tts/customization"
	CloneURLSingapore = "https://ap-southeast-1.maas.qianwenaiapi.com/api/v1/services/audio/tts/customization"
	CloneURLPath      = "/api/v1/services/audio/tts/customization"

	voiceEnrollmentModel = "voice-enrollment"

	DefaultClonePollInterval = 2 * time.Second
	DefaultClonePollTimeout  = 3 * time.Minute
	MaxConsecutivePollErrors = 3
)

// ClonePoll statuses reported to the caller.
const (
	CloneStatusProcessing = "processing"
	CloneStatusReady      = "ready"
	CloneStatusFailed     = "failed"
)

// Clone client errors. Use errors.Is to classify.
var (
	ErrCloneEmptyAudio    = errors.New("音频数据不能为空")
	ErrCloneAudioTooBig   = errors.New("音频文件大小不能超过10MB")
	ErrCloneMissingAPIKey = errors.New("缺少千问 API Key，请先在方案里填写")
	ErrCloneTimeout       = errors.New("克隆音色超时（等待超过 3 分钟仍未就绪）")
	ErrCloneQueryErrors   = errors.New("查询克隆音色状态连续失败")
	ErrCloneUndeployed    = errors.New("克隆音色部署失败（UNDEPLOYED）")
)

// CloneError is an upstream HTTP error from the DashScope customization API.
// Code is the upstream `code` field when the body is a JSON error object
// (e.g. "BadRequest.ResourceNotExist").
type CloneError struct {
	StatusCode int
	Body       string
	Message    string
	Code       string
}

// IsResourceNotExist reports whether the upstream error means "no such voice".
// DashScope answers both a missing voice and a malformed/empty voice_id for
// query_voice / delete_voice with HTTP 400 code "BadRequest.ResourceNotExist"
// ("The Required resource not exist"); there is no distinct 404.
func (e *CloneError) IsResourceNotExist() bool {
	if e == nil {
		return false
	}
	if e.Code == "BadRequest.ResourceNotExist" {
		return true
	}
	if e.StatusCode == http.StatusNotFound {
		return true
	}
	if e.StatusCode != http.StatusBadRequest {
		return false
	}
	low := strings.ToLower(e.Body + " " + e.Message)
	return strings.Contains(low, "resourcenotexist") ||
		strings.Contains(low, "resource not exist") ||
		strings.Contains(low, "not found") ||
		strings.Contains(low, "not exist")
}

func (e *CloneError) Error() string {
	if strings.TrimSpace(e.Message) != "" {
		return fmt.Sprintf("克隆接口返回错误 (HTTP %d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("克隆接口返回错误 (HTTP %d): %s", e.StatusCode, e.Body)
}

// CloneClient talks to the DashScope voice-enrollment endpoint with a user API key.
type CloneClient struct {
	APIKey    string
	BaseURL   string // optional custom base (overrides Region)
	Region    string // "beijing" (default) or "singapore"
	Workspace string // optional X-DashScope-WorkSpace header
	Model     string // optional target_model override, default DefaultCloneTargetModel
	// Poll knobs (zero values fall back to defaults); exported for tests.
	PollInterval time.Duration
	PollTimeout  time.Duration
	HTTPClient   *http.Client
	// Now and Sleep are injectable for deterministic poll tests.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// NewCloneClientFromConfig builds a CloneClient from a qwenaudio TTS config map
// (the same map NewQwenAudioTTSProvider takes).
func NewCloneClientFromConfig(cfg map[string]any) *CloneClient {
	return &CloneClient{
		APIKey:    firstNonEmpty(strFromMap(cfg, "api_key"), strFromMap(cfg, "access_token")),
		BaseURL:   firstNonEmpty(strFromMap(cfg, "clone_base_url"), strFromMap(cfg, "api_base")),
		Region:    strFromMap(cfg, "region"),
		Workspace: strFromMap(cfg, "workspace"),
		Model:     strFromMap(cfg, "clone_target_model"),
	}
}

// ResolveCloneURL resolves the customization endpoint: custom base wins (with
// the customization path appended unless already present), otherwise the
// region default (beijing unless "singapore").
func ResolveCloneURL(base, region string) string {
	if b := strings.TrimSpace(base); b != "" {
		trimmed := strings.TrimRight(b, "/")
		if strings.HasSuffix(strings.ToLower(trimmed), "/customization") {
			return trimmed
		}
		return trimmed + CloneURLPath
	}
	if strings.EqualFold(strings.TrimSpace(region), "singapore") {
		return CloneURLSingapore
	}
	return CloneURLBeijing
}

// Endpoint returns the customization URL this client posts to.
func (c *CloneClient) Endpoint() string { return ResolveCloneURL(c.BaseURL, c.Region) }

// TargetModel returns the TTS model the cloned voice is created for.
func (c *CloneClient) TargetModel() string {
	if m := strings.TrimSpace(c.Model); m != "" {
		return m
	}
	return DefaultCloneTargetModel
}

// BuildVoicePrefix derives the DashScope voice prefix from a display name:
// a 1..10 char ASCII alphanumeric name is used as-is, anything else becomes
// "v" + 9 hex chars of a new UUID (always ASCII alphanumeric and ≤10 chars).
func BuildVoicePrefix(name string) string {
	trimmed := strings.TrimSpace(name)
	if len(trimmed) >= 1 && len(trimmed) <= 10 && isASCIIAlnum(trimmed) {
		return trimmed
	}
	return "v" + strings.ReplaceAll(uuid.NewString(), "-", "")[:9]
}

func isASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// AudioMIME picks the data-URI mime for reference audio from magic bytes
// first, then the filename extension, then the provided mime hint, falling
// back to audio/wav.
func AudioMIME(filename string, data []byte, hint string) string {
	if len(data) >= 12 {
		if bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")) {
			return "audio/wav"
		}
		if bytes.HasPrefix(data, []byte("fLaC")) {
			return "audio/flac"
		}
		if bytes.HasPrefix(data, []byte("OggS")) {
			return "audio/ogg"
		}
		if len(data) >= 8 && bytes.Equal(data[4:8], []byte("ftyp")) {
			return "audio/mp4" // m4a / aac in mp4 container
		}
	}
	if len(data) >= 3 && bytes.HasPrefix(data, []byte("ID3")) {
		return "audio/mpeg"
	}
	if len(data) >= 2 && data[0] == 0xFF && data[1]&0xE0 == 0xE0 && data[1]&0x06 == 0x02 {
		return "audio/mpeg" // MPEG audio frame sync (mp3 without ID3)
	}
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(filename))) {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".mp4", ".aac":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".webm":
		return "audio/webm"
	}
	h := strings.ToLower(strings.TrimSpace(hint))
	if i := strings.Index(h, ";"); i >= 0 {
		h = strings.TrimSpace(h[:i])
	}
	if strings.HasPrefix(h, "audio/") {
		return h
	}
	return "audio/wav"
}

// AudioDataURI validates the audio bytes and wraps them as a data URI.
func AudioDataURI(filename string, data []byte, hint string) (string, error) {
	if len(data) == 0 {
		return "", ErrCloneEmptyAudio
	}
	if len(data) > CloneMaxAudioBytes {
		return "", ErrCloneAudioTooBig
	}
	return "data:" + AudioMIME(filename, data, hint) + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// NormalizeLanguageHints trims hints and defaults to ["zh"].
func NormalizeLanguageHints(hints []string) []string {
	out := make([]string, 0, len(hints))
	for _, h := range hints {
		if t := strings.TrimSpace(h); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return []string{"zh"}
	}
	return out
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func (c *CloneClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *CloneClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *CloneClient) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *CloneClient) pollInterval() time.Duration {
	if c.PollInterval > 0 {
		return c.PollInterval
	}
	return DefaultClonePollInterval
}

func (c *CloneClient) pollTimeout() time.Duration {
	if c.PollTimeout > 0 {
		return c.PollTimeout
	}
	return DefaultClonePollTimeout
}

// upstreamMessage extracts a readable message from a DashScope error body
// such as {"code":"...","message":"...","request_id":"..."}.
func upstreamMessage(raw string) string {
	var parsed struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(raw), &parsed) == nil && (parsed.Message != "" || parsed.Code != "") {
		if parsed.Message != "" && parsed.Code != "" {
			return parsed.Code + ": " + parsed.Message
		}
		return firstNonEmpty(parsed.Message, parsed.Code)
	}
	return truncateRunes(raw, 300)
}

// upstreamCode extracts the `code` field of a DashScope error body ("" when
// the body is not a JSON error object).
func upstreamCode(raw string) string {
	var parsed struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(raw), &parsed) == nil {
		return strings.TrimSpace(parsed.Code)
	}
	return ""
}

func (c *CloneClient) doCustomizationRequest(ctx context.Context, payload map[string]any) ([]byte, error) {
	apiKey := strings.TrimSpace(c.APIKey)
	if apiKey == "" {
		return nil, ErrCloneMissingAPIKey
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint(), bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	if ws := strings.TrimSpace(c.Workspace); ws != "" {
		req.Header.Set("X-DashScope-WorkSpace", ws)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &CloneError{
			StatusCode: resp.StatusCode,
			Body:       truncateRunes(string(raw), 300),
			Message:    upstreamMessage(string(raw)),
			Code:       upstreamCode(string(raw)),
		}
	}
	return raw, nil
}

// CreateVoice calls action=create_voice and returns output.voice_id.
func (c *CloneClient) CreateVoice(ctx context.Context, name, filename string, audio []byte, languageHints []string) (string, error) {
	dataURI, err := AudioDataURI(filename, audio, "")
	if err != nil {
		return "", err
	}
	payload := map[string]any{
		"model": voiceEnrollmentModel,
		"input": map[string]any{
			"action":                      "create_voice",
			"target_model":                c.TargetModel(),
			"prefix":                      BuildVoicePrefix(name),
			"audio":                       dataURI,
			"language_hints":              NormalizeLanguageHints(languageHints),
			"enable_volume_normalization": "false",
		},
	}
	raw, err := c.doCustomizationRequest(ctx, payload)
	if err != nil {
		return "", err
	}
	var out struct {
		Output struct {
			VoiceID string `json:"voice_id"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.Output.VoiceID) == "" {
		return "", fmt.Errorf("create_voice 未返回有效 voice_id: %s", truncateRunes(string(raw), 300))
	}
	// query_voice / delete_voice only resolve the full voice id that
	// create_voice returned ({target_model}-{prefix}-{唯一标识}); see
	// NormalizeVoiceID.
	return NormalizeVoiceID(out.Output.VoiceID, c.TargetModel()), nil
}

// NormalizeVoiceID returns the canonical full DashScope voice id for a
// target model. Qwen-Audio voice-enrollment creates voices under the id
// "{target_model}-{prefix}-{唯一标识}" (e.g.
// "qwen-audio-3.1-tts-plus-r3voice-fd09…"), and list_voice returns exactly
// that id. query_voice and delete_voice only resolve that full id: a voice
// queried or deleted by its tail part ("r3voice-fd09…") is answered with
// HTTP 400 BadRequest.ResourceNotExist ("The Required resource not exist"),
// the same error as a voice that does not exist at all — so a truncated id
// looks like a missing voice. The documented request body for query_voice /
// delete_voice has no prefix fallback field, so a truncated id is repaired
// locally before it is sent.
//
// For targetModel "qwen-audio-3.1-tts-plus", "r3voice-fd09…" becomes
// "qwen-audio-3.1-tts-plus-r3voice-fd09…"; a full id is returned unchanged
// (modulo case of the model prefix). A bare prefix ("r3voice") becomes
// "qwen-audio-3.1-tts-plus-r3voice" as a best-effort lookup. An empty target
// model falls back to DefaultCloneTargetModel only when the id already looks
// like a Qwen-Audio / CosyVoice voice; otherwise the id is returned as-is.
func NormalizeVoiceID(voiceID, targetModel string) string {
	vid := strings.TrimSpace(voiceID)
	if vid == "" {
		return ""
	}
	tm := strings.TrimSpace(targetModel)
	if tm == "" {
		low := strings.ToLower(vid)
		if strings.HasPrefix(low, "qwen-audio") || strings.HasPrefix(low, "cosyvoice") {
			tm = DefaultCloneTargetModel
		} else {
			return vid
		}
	}
	low := strings.ToLower(vid)
	lowModel := strings.ToLower(tm)
	if strings.HasPrefix(low, lowModel) {
		rest := vid[len(lowModel):]
		// Already the full id (or a bare prefix): keep the caller's casing.
		if rest == "" || rest[0] == '-' || rest[0] == '_' {
			return tm + rest
		}
		return vid
	}
	// Another model's id (e.g. cosyvoice-v3-flash-…) belongs to that model.
	if strings.HasPrefix(low, "qwen-audio") || strings.HasPrefix(low, "cosyvoice") {
		return vid
	}
	return tm + "-" + vid
}

// QueryVoice calls action=query_voice and returns output.status verbatim
// (trimmed). Callers interpret OK / UNDEPLOYED / DEPLOYING / "".
func (c *CloneClient) QueryVoice(ctx context.Context, voiceID string) (string, error) {
	payload := map[string]any{
		"model": voiceEnrollmentModel,
		"input": map[string]any{
			"action":   "query_voice",
			"voice_id": NormalizeVoiceID(voiceID, c.TargetModel()),
		},
	}
	raw, err := c.doCustomizationRequest(ctx, payload)
	if err != nil {
		return "", err
	}
	var out struct {
		Output struct {
			Status string `json:"status"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("解析 query_voice 响应失败: %w (%s)", err, truncateRunes(string(raw), 300))
	}
	return strings.TrimSpace(out.Output.Status), nil
}

// VoiceSummary is one entry of a list_voice response.
type VoiceSummary struct {
	VoiceID     string
	TargetModel string
	Status      string
}

// ListVoices calls action=list_voice filtered by voice-name prefix and returns
// the voices the account holds for it. It is used to recover the full
// "{target_model}-{prefix}-{唯一标识}" id of a clone that was remembered with
// only its short tail.
func (c *CloneClient) ListVoices(ctx context.Context, prefix string) ([]VoiceSummary, error) {
	payload := map[string]any{
		"model": voiceEnrollmentModel,
		"input": map[string]any{
			"action":     "list_voice",
			"prefix":     strings.TrimSpace(prefix),
			"page_size":  50,
			"page_index": 0,
		},
	}
	raw, err := c.doCustomizationRequest(ctx, payload)
	if err != nil {
		return nil, err
	}
	var out struct {
		Output struct {
			VoiceList []struct {
				VoiceID     string `json:"voice_id"`
				TargetModel string `json:"target_model"`
				Status      string `json:"status"`
			} `json:"voice_list"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析 list_voice 响应失败: %w (%s)", err, truncateRunes(string(raw), 300))
	}
	list := make([]VoiceSummary, 0, len(out.Output.VoiceList))
	for _, v := range out.Output.VoiceList {
		id := strings.TrimSpace(v.VoiceID)
		if id == "" {
			continue
		}
		list = append(list, VoiceSummary{VoiceID: id, TargetModel: strings.TrimSpace(v.TargetModel), Status: strings.TrimSpace(v.Status)})
	}
	return list, nil
}

// DeleteVoice calls action=delete_voice to remove a cloned voice from the account.
func (c *CloneClient) DeleteVoice(ctx context.Context, voiceID string) error {
	payload := map[string]any{
		"model": voiceEnrollmentModel,
		"input": map[string]any{
			"action":   "delete_voice",
			"voice_id": NormalizeVoiceID(voiceID, c.TargetModel()),
		},
	}
	_, err := c.doCustomizationRequest(ctx, payload)
	return err
}

// PollResult is the terminal outcome of PollVoice.
type PollResult struct {
	Status   string // CloneStatusReady or CloneStatusFailed
	RawState string // last upstream status (OK / UNDEPLOYED / DEPLOYING / ...)
	Reason   string // machine-readable reason for failures
	Error    string // human-readable failure reason
	Attempts int
}

// PollVoice polls query_voice until the voice is ready (OK), fails
// (UNDEPLOYED), errors MaxConsecutivePollErrors times in a row, or times out
// after PollTimeout (default 3 minutes, 2s interval). DEPLOYING and an empty
// status keep polling; unknown statuses are treated like DEPLOYING. A 4xx
// other than 429 is a permanent failure. PollVoice never returns an error for
// an ordinary failed/timed-out clone — it reports CloneStatusFailed with a
// reason; only a cancelled parent ctx is returned as ctx.Err() (still after
// reporting the failure via PollResult).
func (c *CloneClient) PollVoice(ctx context.Context, voiceID string) PollResult {
	interval := c.pollInterval()
	timeout := c.pollTimeout()
	deadline := c.now().Add(timeout)

	consecutiveErrs := 0
	attempts := 0
	for {
		attempts++
		if err := ctx.Err(); err != nil {
			return PollResult{Status: CloneStatusFailed, Reason: "canceled", Error: "已取消", Attempts: attempts}
		}
		if !c.now().Before(deadline) {
			return PollResult{Status: CloneStatusFailed, Reason: "timeout", Error: ErrCloneTimeout.Error(), Attempts: attempts}
		}
		status, err := c.QueryVoice(ctx, voiceID)
		if err != nil {
			if ctx.Err() != nil {
				return PollResult{Status: CloneStatusFailed, Reason: "canceled", Error: "已取消", Attempts: attempts}
			}
			var httpErr *CloneError
			if errors.As(err, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500 && httpErr.StatusCode != http.StatusTooManyRequests {
				return PollResult{
					Status:   CloneStatusFailed,
					Reason:   fmt.Sprintf("http_%d", httpErr.StatusCode),
					Error:    httpErr.Error(),
					Attempts: attempts,
				}
			}
			consecutiveErrs++
			if consecutiveErrs >= MaxConsecutivePollErrors {
				return PollResult{
					Status:   CloneStatusFailed,
					Reason:   "query_error",
					Error:    fmt.Sprintf("%s（%d 次）：%v", ErrCloneQueryErrors.Error(), consecutiveErrs, err),
					Attempts: attempts,
				}
			}
		} else {
			consecutiveErrs = 0
			switch strings.ToUpper(strings.TrimSpace(status)) {
			case "OK":
				return PollResult{Status: CloneStatusReady, RawState: status, Reason: "ready", Attempts: attempts}
			case "UNDEPLOYED":
				return PollResult{Status: CloneStatusFailed, RawState: status, Reason: "undeployed", Error: ErrCloneUndeployed.Error(), Attempts: attempts}
			default:
				// DEPLOYING, "" or an unknown intermediate state: keep polling.
			}
		}
		remaining := deadline.Sub(c.now())
		if remaining <= 0 {
			return PollResult{Status: CloneStatusFailed, RawState: status, Reason: "timeout", Error: ErrCloneTimeout.Error(), Attempts: attempts}
		}
		wait := interval
		if remaining < wait {
			wait = remaining
		}
		if err := c.sleep(ctx, wait); err != nil {
			return PollResult{Status: CloneStatusFailed, Reason: "canceled", Error: "已取消", Attempts: attempts}
		}
		// A sleep that lands exactly on the deadline ends the poll now; there
		// is no budget left for another query.
		if !c.now().Before(deadline) {
			return PollResult{Status: CloneStatusFailed, RawState: status, Reason: "timeout", Error: ErrCloneTimeout.Error(), Attempts: attempts}
		}
	}
}
