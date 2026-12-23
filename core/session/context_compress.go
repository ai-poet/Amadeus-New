package session

import (
	"context"
	"strings"
	"unicode/utf8"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

const (
	contextSummaryMarker          = "【历史摘要】"
	contextMessageOverhead        = 4
	contextCompressMethodNone     = "none"
	contextCompressMethodSummary  = "summary"
	contextCompressMethodTruncate = "truncate"
)

var contextCompressKeepRoundCandidates = []int{6, 3, 1}

// P1 deliberately avoids a tokenizer that downloads vocabulary at runtime.
func estimateTokens(text, _ string) int { return utf8.RuneCountInString(text) }

// contextCompressRequest 是一次压缩的输入。
type contextCompressRequest struct {
	// SystemPrompt 本轮 system prompt（不参与裁剪，只计入总量）。
	SystemPrompt string
	// History 历史消息（不含本轮）。
	History []*chatMessage
	// Current 本轮消息（用户这一句），只计入总量，不会被压缩掉。
	Current []*chatMessage
	// MaxTokens 上下文上限，<=0 表示禁用压缩。
	MaxTokens int
	// Language 摘要语言（"zh"/"en"）。
	Language string
	// Model 当前对话使用的 LLM 模型名，本地估算不下载 tokenizer。
	Model string
}

// contextCompressOutcome 是一次压缩的结果。
type contextCompressOutcome struct {
	Messages   []*chatMessage
	Before     int
	After      int
	KeepRounds int
	Method     string
}

// compressContext 执行一次上下文压缩，纯逻辑（摘要函数由调用方注入，便于单测）。
//
// 幂等与可预期：
//   - 未超限直接返回原历史（Method=none）；
//   - 超限时按 K=6/3/1 依次尝试：把「更早的对话」从原始历史里切出来做摘要，
//     每次切片都以原始历史为基准，不会在上一轮摘要结果上滚雪球；
//   - 摘要仍放不下就换更小的 K；全部放不下或摘要失败则丢弃最旧的一半。
func compressContext(
	ctx context.Context,
	req contextCompressRequest,
	summarize func(context.Context, []*chatMessage, string) (string, error),
) contextCompressOutcome {
	before := countContextTokens(req.SystemPrompt, req.History, req.Current, req.Model)
	out := contextCompressOutcome{
		Messages: req.History,
		Before:   before,
		After:    before,
		Method:   contextCompressMethodNone,
	}
	if req.MaxTokens <= 0 || len(req.History) == 0 || before <= req.MaxTokens {
		return out
	}

	// 历史里的 system 消息（例如旧的长摘要）无条件保留，再参与摘要。
	pinned, history := splitSystemMessages(req.History)

	for _, keep := range contextCompressKeepRoundCandidates {
		older, kept := splitHistoryByRounds(history, keep)
		if len(older) == 0 || summarize == nil {
			// 历史本身不足 K 轮，没有可摘要的更早部分。
			continue
		}
		summary, err := summarize(ctx, older, req.Language)
		if err != nil || strings.TrimSpace(summary) == "" {
			if err != nil {
				log.Warnf("上下文压缩: 摘要模型调用失败，退化为截断: %v", err)
			}
			break
		}
		candidate := composeCompressedHistory(pinned, summary, kept)
		after := countContextTokens(req.SystemPrompt, candidate, req.Current, req.Model)
		if after <= req.MaxTokens {
			out.Messages = candidate
			out.After = after
			out.KeepRounds = keep
			out.Method = contextCompressMethodSummary
			return out
		}
	}

	// 退化路径：直接丢弃最旧的一半，直到放得下（本轮与最新消息永远保留）。
	truncated := truncateOldestHalf(pinned, history, req.SystemPrompt, req.Current, req.MaxTokens, req.Model)
	out.Messages = truncated
	out.After = countContextTokens(req.SystemPrompt, truncated, req.Current, req.Model)
	out.Method = contextCompressMethodTruncate
	return out
}

// countContextTokens 保守估算 system + 历史 + 本轮 的总 token。
func countContextTokens(systemPrompt string, history, current []*chatMessage, model string) int {
	total := estimateTokens(systemPrompt, model)
	for _, msg := range history {
		total += countMessageTokens(msg, model)
	}
	for _, msg := range current {
		total += countMessageTokens(msg, model)
	}
	return total
}

func countMessageTokens(msg *chatMessage, model string) int {
	if msg == nil {
		return 0
	}
	n := contextMessageOverhead + estimateTokens(msg.Content, model)
	return n
}

// estimateContextTokens 兼容包装：按字符估算。
func estimateContextTokens(systemPrompt string, history, current []*chatMessage) int {
	return countContextTokens(systemPrompt, history, current, "")
}

func estimateMessageTokens(msg *chatMessage) int {
	return countMessageTokens(msg, "")
}

// splitSystemMessages 把历史里的 system 消息与其余消息分开。
func splitSystemMessages(messages []*chatMessage) (system, rest []*chatMessage) {
	for _, msg := range messages {
		if msg != nil && msg.Role == roleSystem {
			system = append(system, msg)
			continue
		}
		rest = append(rest, msg)
	}
	return system, rest
}

// splitHistoryByRounds 以「用户消息」为一轮的起点，切出最后 keepRounds 轮。
// 返回 (更早的消息, 保留的消息)；历史不足 keepRounds 轮时返回 (nil, 全部)。
func splitHistoryByRounds(history []*chatMessage, keepRounds int) (older, kept []*chatMessage) {
	if keepRounds <= 0 {
		return nil, history
	}
	rounds := 0
	split := 0
	for i := len(history) - 1; i >= 0; i-- {
		if history[i] != nil && history[i].Role == roleUser {
			rounds++
			if rounds == keepRounds {
				split = i
				break
			}
		}
	}
	return history[:split], history[split:]
}

// composeCompressedHistory 拼出压缩后的历史：[pinned system] + [一条摘要] + 保留轮次。
func composeCompressedHistory(pinned []*chatMessage, summary string, kept []*chatMessage) []*chatMessage {
	out := make([]*chatMessage, 0, len(pinned)+1+len(kept))
	out = append(out, pinned...)
	out = append(out, contextSummaryMessage(summary))
	out = append(out, kept...)
	return out
}

func contextSummaryMessage(summary string) *chatMessage {
	return &chatMessage{Role: roleAssistant, Content: contextSummaryMarker + "\n" + strings.TrimSpace(summary)}
}

// isContextSummaryMessage 判断一条消息是否是上下文压缩生成的摘要。
func isContextSummaryMessage(msg *chatMessage) bool {
	return msg != nil && msg.Role == roleAssistant && strings.HasPrefix(msg.Content, contextSummaryMarker)
}

// truncateOldestHalf 反复丢弃最旧的一半，直到总量落进上限。
func truncateOldestHalf(pinned, history []*chatMessage, systemPrompt string, current []*chatMessage, maxTokens int, model string) []*chatMessage {
	kept := history
	for len(kept) > 1 {
		if countContextTokens(systemPrompt, composeKept(pinned, kept), current, model) <= maxTokens {
			break
		}
		kept = kept[len(kept)/2:]
	}
	return composeKept(pinned, kept)
}

func composeKept(pinned, kept []*chatMessage) []*chatMessage {
	if len(pinned) == 0 {
		return kept
	}
	out := make([]*chatMessage, 0, len(pinned)+len(kept))
	out = append(out, pinned...)
	out = append(out, kept...)
	return out
}

func (s *ChatSession) maybeCompressContext(ctx context.Context, history []*chatMessage) []*chatMessage {
	budget := s.clientState.DeviceConfig.ContextMaxTokens
	if budget <= 0 {
		return history
	}
	return compressContext(ctx, contextCompressRequest{
		SystemPrompt: s.effectiveInstructions(), History: history, MaxTokens: budget, Language: "zh",
	}, nil).Messages
}
