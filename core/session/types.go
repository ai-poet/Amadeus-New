package session

import "github.com/ai-poet/amadeus-system-new/core/config"

const (
	InputSampleRate = 16000
	InputFrameMS    = 60
	InputFrameBytes = InputSampleRate * InputFrameMS / 1000 * 2
)

type AudioFormat struct {
	Format                              string
	SampleRate, Channels, FrameDuration int
}

type ClientState struct {
	DeviceID, AgentID, SessionID string
	InputAudioFormat             AudioFormat
	DeviceConfig                 config.UConfig
}

const (
	roleUser      = "user"
	roleAssistant = "assistant"
	roleSystem    = "system"
)

type chatMessage struct {
	Role, Content string
}
