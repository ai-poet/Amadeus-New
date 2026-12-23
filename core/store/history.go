package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// JSONHistory is intended for one local session at a time. Each write is an
// atomic replacement, so a failed write leaves the previous snapshot intact.
type JSONHistory struct {
	mu       sync.Mutex
	path     string
	messages []Message
}

func OpenJSON(path string) (*JSONHistory, error) {
	s := &JSONHistory{path: path}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 8<<20))
	if err := d.Decode(&s.messages); err != nil {
		return nil, fmt.Errorf("decode local history: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, errors.New("local history contains trailing data")
	}
	if len(s.messages) > maxMessages {
		s.messages = slices.Clone(s.messages[len(s.messages)-maxMessages:])
	}
	return s, nil
}

func (s *JSONHistory) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.messages)
}

func (s *JSONHistory) Append(msg Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := appendBounded(slices.Clone(s.messages), msg)
	f, err := os.CreateTemp(filepath.Dir(s.path), ".history-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(next); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	s.messages = next
	return nil
}
