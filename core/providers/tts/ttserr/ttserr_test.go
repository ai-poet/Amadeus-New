package ttserr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestAsExtractsProviderAndStatusFromWrap(t *testing.T) {
	wrapped := fmt.Errorf("生成 TTS 音频失败: %w", Wrap("siliconflow", 403, `{"code":30004,"message":"Model is private. You can not access it"}`, nil).
		WithModelVoice("IndexTTS-2", "alex"))

	providerErr, ok := As(wrapped)
	if !ok {
		t.Fatalf("errors.As 未能取出 ProviderError: %v", wrapped)
	}
	if providerErr.Provider != "siliconflow" || providerErr.Status != 403 {
		t.Fatalf("provider=%q status=%d, want siliconflow/403", providerErr.Provider, providerErr.Status)
	}
	if providerErr.Model != "IndexTTS-2" || providerErr.Voice != "alex" {
		t.Fatalf("model=%q voice=%q, want IndexTTS-2/alex", providerErr.Model, providerErr.Voice)
	}
	if !strings.Contains(providerErr.Error(), "status=403") {
		t.Fatalf("Error() 未带状态码: %s", providerErr.Error())
	}
}

func TestAsReturnsFalseForPlainError(t *testing.T) {
	if _, ok := As(errors.New("boom")); ok {
		t.Fatal("普通错误不应被识别为 ProviderError")
	}
}

func TestSanitizeRedactsCredentialsAndTruncates(t *testing.T) {
	raw := `{"access_token":"sk-live-abcdef","api_key": "sk-key-12345","message":"Model is private"} Authorization: Bearer sk-bearer-secret`
	sanitized := Sanitize(raw)
	for _, secret := range []string{"sk-live-abcdef", "sk-key-12345", "sk-bearer-secret"} {
		if strings.Contains(sanitized, secret) {
			t.Fatalf("脱敏后仍包含 %q: %s", secret, sanitized)
		}
	}
	if !strings.Contains(sanitized, "Model is private") {
		t.Fatalf("脱敏误删了正常内容: %s", sanitized)
	}

	long := strings.Repeat("长", MaxBodyLen*2)
	if got := Sanitize(long); len([]rune(got)) != MaxBodyLen {
		t.Fatalf("截断后长度=%d, want %d", len([]rune(got)), MaxBodyLen)
	}
}

func TestSinkKeepsFirstReportedError(t *testing.T) {
	ctx, sink := WithSink(context.Background())
	first := Wrap("siliconflow", 403, "first", nil)
	second := Wrap("cosyvoice", 500, "second", nil)

	Report(ctx, first)
	Report(ctx, second)

	if sink.Err() != first {
		t.Fatalf("Sink 应保留首个错误，当前: %v", sink.Err())
	}
	if err := Report(context.Background(), second); err != second {
		t.Fatal("无 Sink 时 Report 应原样返回错误")
	}
}
