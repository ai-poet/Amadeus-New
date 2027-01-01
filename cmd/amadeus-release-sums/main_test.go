package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/updater/updatekey"
)

func TestDetachedReleaseSignature(t *testing.T) {
	key, err := updatekey.Generate(updatekey.Ed25519)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "SHA256SUMS.txt")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a")
	t.Setenv("NSGO_UPDATES_KEY", "")
	if check(path, key.Public(), true) == nil {
		t.Fatal("accepted missing signing key")
	}
	t.Setenv("NSGO_UPDATES_KEY", key.String())
	if err := check(path, key.Public(), true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NSGO_UPDATES_KEY", "")
	if err := check(path, key.Public(), false); err != nil {
		t.Fatal(err)
	}
	other, err := updatekey.Generate(updatekey.Ed25519)
	if err != nil {
		t.Fatal(err)
	}
	if check(path, other.Public(), false) == nil {
		t.Fatal("accepted wrong signer")
	}
	write("b")
	if check(path, key.Public(), false) == nil {
		t.Fatal("accepted changed checksums")
	}
}
