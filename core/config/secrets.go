package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// SecretStore abstracts platform credential storage (NSGo cx.Secrets() in
// production, memory/file fallback in CLI and tests).
type SecretStore interface {
	Get(account string) (string, bool, error)
	Set(account, value string) error
	Delete(account string) error
}

// MemorySecretStore is an in-memory SecretStore for unit tests.
type MemorySecretStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{data: make(map[string]string)}
}

func (m *MemorySecretStore) Get(account string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[account]
	return v, ok, nil
}

func (m *MemorySecretStore) Set(account, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = make(map[string]string)
	}
	m.data[account] = value
	return nil
}

func (m *MemorySecretStore) Delete(account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, account)
	return nil
}

// FileSecretStore stores secrets in a 0600 JSON file when OS keychain/keystore
// is unavailable (e.g., headless Linux environments).
type FileSecretStore struct {
	Path string
	mu   sync.Mutex
}

func (f *FileSecretStore) readLocked() (map[string]string, error) {
	out := make(map[string]string)
	if strings.TrimSpace(f.Path) == "" {
		return out, errors.New("secret file path is empty")
	}
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (f *FileSecretStore) writeLocked(data map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return atomicWriteFile(f.Path, encoded, 0o600)
}

func (f *FileSecretStore) Get(account string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.readLocked()
	if err != nil {
		return "", false, err
	}
	v, ok := data[account]
	return v, ok, nil
}

func (f *FileSecretStore) Set(account, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.readLocked()
	if err != nil {
		return err
	}
	data[account] = value
	return f.writeLocked(data)
}

func (f *FileSecretStore) Delete(account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.readLocked()
	if err != nil {
		return err
	}
	if _, ok := data[account]; !ok {
		return nil
	}
	delete(data, account)
	return f.writeLocked(data)
}

// FallbackSecretStore tries Primary (e.g., OS keychain) first and transparently
// falls back to Secondary (e.g., 0600 file) if Primary fails.
type FallbackSecretStore struct {
	Primary   SecretStore
	Secondary SecretStore
}

func (s *FallbackSecretStore) Get(account string) (string, bool, error) {
	if s.Primary != nil {
		if val, ok, err := s.Primary.Get(account); err == nil && ok {
			return val, true, nil
		}
	}
	if s.Secondary != nil {
		return s.Secondary.Get(account)
	}
	return "", false, errors.New("no secret store configured")
}

func (s *FallbackSecretStore) Set(account, value string) error {
	if s.Primary != nil {
		if err := s.Primary.Set(account, value); err == nil {
			if s.Secondary != nil {
				_ = s.Secondary.Delete(account)
			}
			return nil
		}
	}
	if s.Secondary != nil {
		return s.Secondary.Set(account, value)
	}
	return errors.New("no secret store configured")
}

func (s *FallbackSecretStore) Delete(account string) error {
	var firstErr error
	if s.Primary != nil {
		if err := s.Primary.Delete(account); err != nil {
			firstErr = err
		}
	}
	if s.Secondary != nil {
		if err := s.Secondary.Delete(account); err == nil {
			return nil
		} else if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
