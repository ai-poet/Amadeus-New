package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func buildContextRounds(rounds int, filler string) []*chatMessage {
	out := make([]*chatMessage, 0, rounds*2)
	for i := 1; i <= rounds; i++ {
		out = append(out, &chatMessage{Role: roleUser, Content: fmt.Sprintf("第%d轮用户：%s", i, filler)})
		out = append(out, &chatMessage{Role: roleAssistant, Content: fmt.Sprintf("第%d轮助手：%s", i, filler)})
	}
	return out
}

func countContextSummaries(messages []*chatMessage) int {
	n := 0
	for _, msg := range messages {
		if isContextSummaryMessage(msg) {
			n++
		}
	}
	return n
}

func TestCompressContextNoopWhenUnderLimit(t *testing.T) {
	history := buildContextRounds(10, strings.Repeat("短", 20))
	before := estimateContextTokens("系统提示", history, nil)

	out := compressContext(context.Background(), contextCompressRequest{
		SystemPrompt: "系统提示",
		History:      history,
		MaxTokens:    before + 1000,
		Language:     "zh",
	}, func(context.Context, []*chatMessage, string) (string, error) {
		t.Fatal("未超限不应调用摘要模型")
		return "", nil
	})

	if out.Method != contextCompressMethodNone {
		t.Fatalf("method = %q, want none", out.Method)
	}
	if len(out.Messages) != len(history) {
		t.Fatalf("历史被修改: %d != %d", len(out.Messages), len(history))
	}
	if out.Before != before || out.After != before {
		t.Fatalf("before/after = %d/%d, want %d", out.Before, out.After, before)
	}
}

func TestCompressContextKeepsLastSixRoundsWithSummary(t *testing.T) {
	filler := strings.Repeat("配", 100)
	history := buildContextRounds(12, filler)
	before := estimateContextTokens("你是小智", history, nil)

	// 12 轮总计约 2700+ token；保留 6 轮（12 条）+ 摘要约 1500 token，落入 2000 上限内。
	const maxTokens = 2000
	out := compressContext(context.Background(), contextCompressRequest{
		SystemPrompt: "你是小智",
		History:      history,
		MaxTokens:    maxTokens,
		Language:     "zh",
	}, fakeSummary(strings.Repeat("摘", 100)))

	if out.Method != contextCompressMethodSummary {
		t.Fatalf("method = %q, want summary", out.Method)
	}
	if out.KeepRounds != 6 {
		t.Fatalf("keep_rounds = %d, want 6", out.KeepRounds)
	}
	if out.Before != before || out.Before <= maxTokens {
		t.Fatalf("before = %d, want > %d (原值 %d)", out.Before, maxTokens, before)
	}
	if out.After > maxTokens {
		t.Fatalf("压缩后 %d 仍超过上限 %d", out.After, maxTokens)
	}
	if !isContextSummaryMessage(out.Messages[0]) {
		t.Fatalf("首条消息不是摘要: %+v", out.Messages[0])
	}
	if len(out.Messages) != 1+12 {
		t.Fatalf("消息数 = %d, want 13", len(out.Messages))
	}
	// 保留部分必须是最后 6 轮，且时序不变。
	if out.Messages[1].Content != history[len(history)-12].Content {
		t.Fatalf("保留部分起点不对: %q", out.Messages[1].Content)
	}
	if out.Messages[len(out.Messages)-1].Content != history[len(history)-1].Content {
		t.Fatalf("最后一条不是最新消息: %q", out.Messages[len(out.Messages)-1].Content)
	}
}

func TestCompressContextHalvesKeepRounds(t *testing.T) {
	filler := strings.Repeat("配", 100)
	history := buildContextRounds(10, filler)

	// 按字符估算时 6 轮 + 摘要约 1500 > 1100；3 轮 + 摘要约 850 <= 1100。
	const maxTokens = 1100
	out := compressContext(context.Background(), contextCompressRequest{
		SystemPrompt: "你是小智",
		History:      history,
		MaxTokens:    maxTokens,
		Language:     "zh",
	}, fakeSummary(strings.Repeat("摘", 100)))

	if out.Method != contextCompressMethodSummary {
		t.Fatalf("method = %q, want summary", out.Method)
	}
	if out.KeepRounds != 3 {
		t.Fatalf("keep_rounds = %d, want 3", out.KeepRounds)
	}
	if out.After > maxTokens {
		t.Fatalf("压缩后 %d 仍超过上限 %d", out.After, maxTokens)
	}
	if len(out.Messages) != 1+6 {
		t.Fatalf("消息数 = %d, want 7", len(out.Messages))
	}
}

func TestCompressContextSummaryTimeoutFallsBackToTruncate(t *testing.T) {
	filler := strings.Repeat("配", 100)
	history := buildContextRounds(10, filler)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	timeoutSummary := func(ctx context.Context, _ []*chatMessage, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	out := compressContext(ctx, contextCompressRequest{
		SystemPrompt: "你是小智",
		History:      history,
		MaxTokens:    700,
		Language:     "zh",
	}, timeoutSummary)

	if out.Method != contextCompressMethodTruncate {
		t.Fatalf("method = %q, want truncate", out.Method)
	}
	if out.After > 700 {
		t.Fatalf("截断后 %d 仍超过上限 700", out.After)
	}
	if len(out.Messages) == 0 {
		t.Fatal("截断后历史为空")
	}
	if countContextSummaries(out.Messages) != 0 {
		t.Fatal("降级路径不应伪造摘要")
	}
	if last := out.Messages[len(out.Messages)-1].Content; last != history[len(history)-1].Content {
		t.Fatalf("最新一条被丢掉: %q", last)
	}
}

func TestCompressContextTruncateRespectsLimit(t *testing.T) {
	filler := strings.Repeat("配", 200) // 每条 ≈ 144 token
	history := buildContextRounds(16, filler)

	out := compressContext(context.Background(), contextCompressRequest{
		SystemPrompt: "你是小智",
		History:      history,
		MaxTokens:    500,
		Language:     "zh",
	}, func(context.Context, []*chatMessage, string) (string, error) {
		return "", errors.New("摘要不可用")
	})

	if out.Method != contextCompressMethodTruncate {
		t.Fatalf("method = %q", out.Method)
	}
	if out.After > 500 {
		t.Fatalf("截断后 %d 仍超过上限 500", out.After)
	}
	if len(out.Messages) >= len(history) {
		t.Fatalf("没有丢弃任何消息: %d >= %d", len(out.Messages), len(history))
	}
}

func TestCompressContextCountsCurrentTurnWithoutDroppingIt(t *testing.T) {
	filler := strings.Repeat("配", 100)
	history := buildContextRounds(10, filler)
	current := []*chatMessage{&chatMessage{Role: roleUser, Content: "这一轮的问题"}}

	out := compressContext(context.Background(), contextCompressRequest{
		SystemPrompt: "你是小智",
		History:      history,
		Current:      current,
		MaxTokens:    700,
		Language:     "zh",
	}, fakeSummary(strings.Repeat("摘", 100)))

	if out.Method != contextCompressMethodSummary {
		t.Fatalf("method = %q", out.Method)
	}
	if estimateContextTokens("你是小智", out.Messages, current) != out.After {
		t.Fatalf("after 口径与返回的历史不一致")
	}
	if out.After > 700 {
		t.Fatalf("含本轮后 %d 超过上限 700", out.After)
	}
}

func fakeSummary(text string) func(context.Context, []*chatMessage, string) (string, error) {
	return func(context.Context, []*chatMessage, string) (string, error) {
		return text, nil
	}
}
