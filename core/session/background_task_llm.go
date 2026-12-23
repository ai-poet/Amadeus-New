package session

import (
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

// Retain the background-model selection boundary, without instantiating the
// server provider pool or using qwen-mt for non-translation tasks.
func (s *ChatSession) backgroundTaskLLM() (config.LlmConfig, bool) {
	candidate := s.clientState.DeviceConfig.BackgroundTaskLLM
	return candidate, strings.TrimSpace(candidate.Provider) != "" && !isOmniProvider(candidate.Provider)
}
