package memory

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
)

// KeyProvider must retrieve the existing profile key from a trusted local host.
// Neither this package nor the MCP bridge generates a substitute on failure.
type KeyProvider interface {
	Key(context.Context, string) ([]byte, error)
}
type Vault interface {
	Seal([]byte, []byte) []byte
	Open([]byte, []byte) ([]byte, error)
}
type aesVault struct{ cipher.AEAD }

func (v aesVault) Seal(data, aad []byte) []byte          { return v.AEAD.Seal(nil, nil, data, aad) }
func (v aesVault) Open(data, aad []byte) ([]byte, error) { return v.AEAD.Open(nil, nil, data, aad) }
func unlock(ctx context.Context, provider KeyProvider, profile string) (Vault, error) {
	if provider == nil {
		return nil, Code("LOCKED")
	}
	key, err := provider.Key(ctx, profile)
	if err != nil || len(key) != 32 {
		return nil, Code("LOCKED")
	}
	return newVault(key)
}
func newVault(key []byte) (Vault, error) {
	if len(key) != 32 {
		return nil, Code("LOCKED")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, Code("LOCKED")
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, Code("LOCKED")
	}
	return aesVault{aead}, nil
}
func aad(profile, kind, id string, revision uint64) []byte {
	b, _ := json.Marshal([]any{2, profile, kind, id, revision})
	return b
}
