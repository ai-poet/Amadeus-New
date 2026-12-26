package main

import (
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

// nsgoKVAdapter bridges NSGo's engine-goroutine-only cx.Storage() to stage.KVStore
// so background goroutines (WS, Cloud API, PrefsStore, AuthStore) can read/write
// safely without violating NSGo's graph goroutine rule.
type nsgoKVAdapter struct {
	mu   sync.RWMutex
	cx   *core.Scope
	st   core.Storage
	data map[string]string
}

func newNSGoKVAdapter(cx *core.Scope) *nsgoKVAdapter {
	a := &nsgoKVAdapter{
		cx:   cx,
		data: map[string]string{},
	}
	if cx == nil {
		return a
	}
	a.st = cx.Storage()
	for _, k := range a.st.Keys() {
		if v, ok := a.st.GetItem(k); ok {
			a.data[k] = v
		}
	}
	return a
}

func (a *nsgoKVAdapter) GetString(key string) (string, bool) {
	a.mu.RLock()
	v, ok := a.data[key]
	a.mu.RUnlock()
	return v, ok
}

func (a *nsgoKVAdapter) SetString(key, value string) {
	a.mu.Lock()
	if value == "" {
		delete(a.data, key)
	} else {
		a.data[key] = value
	}
	cx := a.cx
	st := a.st
	a.mu.Unlock()

	if cx == nil || cx.Disposed() {
		return
	}
	cx.Post(func() {
		if value == "" {
			st.RemoveItem(key)
		} else {
			_ = st.SetItem(key, value)
		}
	})
}

// nsgoSecretAdapter wraps NSGo's platform Keychain / Credential Manager / Keystore
// (core.Secrets methods are explicitly safe to call from any goroutine).
type nsgoSecretAdapter struct {
	secrets core.Secrets
	enabled bool
}

func newNSGoSecretAdapter(cx *core.Scope) *nsgoSecretAdapter {
	if cx == nil {
		return &nsgoSecretAdapter{}
	}
	return &nsgoSecretAdapter{
		secrets: cx.Secrets(),
		enabled: true,
	}
}

func (s *nsgoSecretAdapter) GetSecret(key string) (string, bool) {
	if !s.enabled {
		return "", false
	}
	v, ok, err := s.secrets.Get(key)
	if err != nil || !ok {
		return "", false
	}
	return v, true
}

func (s *nsgoSecretAdapter) SetSecret(key, value string) error {
	if !s.enabled {
		return nil
	}
	return s.secrets.Set(key, value)
}

func (s *nsgoSecretAdapter) DeleteSecret(key string) error {
	if !s.enabled {
		return nil
	}
	return s.secrets.Delete(key)
}
