package config

type AsrConfig struct {
	Provider string         `json:"provider"`
	Config   map[string]any `json:"config,omitempty"`
}

type TtsConfig AsrConfig
type MemoryConfig AsrConfig
type VadConfig AsrConfig

type LlmConfig struct {
	Provider string         `json:"provider"`
	Model    string         `json:"model,omitempty"`
	Config   map[string]any `json:"config,omitempty"`
}

type IntentConfig struct {
	Provider  string         `json:"provider"`
	Config    map[string]any `json:"config,omitempty"`
	Functions []string       `json:"functions,omitempty"`
}

type UserProfile struct {
	Nickname string `json:"nickname,omitempty"`
	Birthday string `json:"birthday,omitempty"`
	Bio      string `json:"bio,omitempty"`
	Email    string `json:"email,omitempty"`
}

type UConfig struct {
	SystemPrompt       string             `json:"system_prompt"`
	RoleName           string             `json:"role_name,omitempty"`
	CustomErrorMessage string             `json:"custom_error_message,omitempty"`
	UserPersona        string             `json:"user_persona,omitempty"`
	MemoryContext      string             `json:"memory_context,omitempty"`
	UserProfile        UserProfile        `json:"user_profile"`
	WakeWord           string             `json:"wake_word,omitempty"`
	Asr                AsrConfig          `json:"asr"`
	Tts                TtsConfig          `json:"tts"`
	Llm                LlmConfig          `json:"llm"`
	Vad                VadConfig          `json:"vad"`
	Memory             MemoryConfig       `json:"memory"`
	Intent             IntentConfig       `json:"intent"`
	TranslateLLM       LlmConfig          `json:"translate_llm"`
	BackgroundTaskLLM  LlmConfig          `json:"background_task_llm"`
	MemoryMode         string             `json:"memory_mode"`
	ChatHistoryConf    int                `json:"chat_history_conf"`
	HistoryPath        string             `json:"history_path,omitempty"`
	ContextMaxTokens   int                `json:"context_max_tokens,omitempty"`
	TTSLanguage        string             `json:"tts_language,omitempty"`
	NativeAudio        bool               `json:"native_audio,omitempty"`
	Skin               string             `json:"skin,omitempty"`
	SystemCapabilities SystemCapabilities `json:"system_capabilities,omitempty"`
}
