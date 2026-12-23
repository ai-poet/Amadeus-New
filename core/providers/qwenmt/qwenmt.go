// Package qwenmt calls the DashScope OpenAI-compatible translation endpoint.
package qwenmt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	URL, APIKey, Model string
}

func (c Client) Translate(ctx context.Context, text, target string) (string, error) {
	request := struct {
		Model              string              `json:"model"`
		Messages           []map[string]string `json:"messages"`
		TranslationOptions map[string]string   `json:"translation_options"`
	}{
		Model:              c.Model,
		Messages:           []map[string]string{{"role": "user", "content": text}},
		TranslationOptions: map[string]string{"source_lang": "auto", "target_lang": target},
	}
	body, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("qwen-mt: invalid request URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("qwen-mt request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("qwen-mt: HTTP %d", resp.StatusCode)
	}
	var result struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("qwen-mt: invalid response JSON: %w", err)
	}
	if len(result.Choices) == 0 {
		return "", fmt.Errorf("qwen-mt: no choices")
	}
	out := strings.TrimSpace(result.Choices[0].Message.Content)
	if out == "" {
		return "", fmt.Errorf("qwen-mt: empty translation")
	}
	return out, nil
}
