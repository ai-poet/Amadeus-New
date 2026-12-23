// Package store implements bounded, on-device conversation history.
package store

import (
	"slices"
	"sync"
	"time"
)

const maxMessages = 200

type Message struct {
	Role string    `json:"role"`
	Text string    `json:"text"`
	Time time.Time `json:"time"`
}

type History interface {
	Append(Message) error
	Messages() []Message
}

type Memory struct {
	mu       sync.Mutex
	messages []Message
}

func (s *Memory) Append(msg Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = appendBounded(s.messages, msg)
	return nil
}

func (s *Memory) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.messages)
}

func appendBounded(messages []Message, msg Message) []Message {
	if len(messages) >= maxMessages {
		copy(messages, messages[1:])
		messages[len(messages)-1] = msg
		return messages
	}
	return append(messages, msg)
}
