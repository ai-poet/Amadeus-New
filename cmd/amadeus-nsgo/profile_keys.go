package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/memory"
	"github.com/ai-poet/amadeus-system-new/internal/filelock"
)

type profileKeys struct {
	profile string
	secure  config.SecretStore
}

var opaqueProfile = regexp.MustCompile("^[0-9a-f]{64}$")

// Provision only in the native secret store. Never replace a missing key
// for a store on disk. The recovery reader uses the same memory.v2 slot.
func (k profileKeys) get(kind string) ([]byte, error) {
	raw, ok, e := k.secure.Get(kind + "." + k.profile)
	key, err := hex.DecodeString(raw)
	if !ok || e != nil || err != nil || len(key) != 32 {
		return nil, memory.Code("LOCKED")
	}
	return key, nil
}
func (k profileKeys) Key(_ context.Context, profile string) ([]byte, error) {
	if profile != k.profile {
		return nil, memory.Code("FORBIDDEN")
	}
	return k.get("memory.v2")
}
func (k profileKeys) ReceiptKey() ([]byte, error) { return k.get("receipt.v2") }
func provision(root, profile string, secure config.SecretStore) (profileKeys, error) {
	k := profileKeys{profile, secure}
	if !opaqueProfile.MatchString(profile) || secure == nil || !filepath.IsAbs(root) {
		return k, memory.Code("NOT_READY")
	}
	switch secure.(type) {
	case *config.FileSecretStore, *config.FallbackSecretStore:
		return k, memory.Code("LOCKED")
	}
	r, e := os.OpenRoot(root)
	if e != nil {
		return k, e
	}
	defer r.Close()
	if fi, err := r.Lstat(".profile-writer"); err == nil && !fi.Mode().IsRegular() {
		return k, memory.Code("LOCKED")
	}
	f, e := r.OpenFile(".profile-writer", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return k, e
	}
	defer f.Close()
	if filelock.Lock(f) != nil {
		return k, memory.Code("BUSY")
	}
	for _, kind := range []string{"memory.v2", "companion.v1", "receipt.v2"} {
		name := kind + "." + profile
		_, ok, err := secure.Get(name)
		if err != nil {
			return k, err
		}
		if !ok {
			path := map[string]string{"memory.v2": "memory/v2/", "companion.v1": "companion/v1/", "receipt.v2": "receipt/v2/"}[kind] + profile
			if _, err = r.Lstat(path); !os.IsNotExist(err) {
				return k, memory.Code("LOCKED")
			}
			// Memory action receipts live inside the encrypted document HEAD.
			if kind == "receipt.v2" {
				if _, err = r.Lstat("memory/v2/" + profile); !os.IsNotExist(err) {
					return k, memory.Code("LOCKED")
				}
			}
			key := make([]byte, 32)
			rand.Read(key)
			if err = secure.Set(name, hex.EncodeToString(key)); err != nil {
				return k, err
			}
		}
		if _, err = k.get(kind); err != nil {
			return k, err
		}
	}
	return k, nil
}

// These slots are only ever accessed through the native profile keychain.
// The file-backed provider fallback is not a recovery or rotation source.
func (k profileKeys) NextKey(profile string) ([]byte, error) {
	if profile != k.profile {
		return nil, memory.Code("FORBIDDEN")
	}
	raw, ok, err := k.secure.Get("memory.v2.next." + profile)
	if err != nil {
		return nil, memory.Code("LOCKED")
	}
	if !ok {
		return nil, nil
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != 32 {
		return nil, memory.Code("LOCKED")
	}
	return key, nil
}
func (k profileKeys) setVerified(kind string, key []byte) error {
	if len(key) != 32 || k.secure.Set(kind+"."+k.profile, hex.EncodeToString(key)) != nil {
		return memory.Code("LOCKED")
	}
	got, err := k.get(kind)
	if err != nil || !bytes.Equal(key, got) {
		return memory.Code("LOCKED")
	}
	return nil
}
func (k profileKeys) StageKey(profile string, key []byte) error {
	if profile != k.profile {
		return memory.Code("FORBIDDEN")
	}
	return k.setVerified("memory.v2.next", key)
}
func (k profileKeys) FinishKey(profile string, promote []byte) error {
	if profile != k.profile {
		return memory.Code("FORBIDDEN")
	}
	if promote != nil {
		next, err := k.get("memory.v2.next")
		if err != nil || !bytes.Equal(next, promote) {
			return memory.Code("LOCKED")
		}
		if err = k.setVerified("memory.v2", next); err != nil {
			return err
		}
	}
	if k.secure.Delete("memory.v2.next."+profile) != nil {
		return memory.Code("LOCKED")
	}
	return nil
}
