package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/memory"
)

// Only an existing, locally bound BYOK profile can be identified before
// login. A provider ID alone (especially cloud-official) is not an account.
// The opaque value selects the file. No identity fields enter its contents.
func checkpointProfile(active appserver.BackendChangedEvent, p config.ProviderProfile) string {
	if active.Mode != appserver.BackendModeLocal || !p.Kind.IsLocalKind() ||
		active.ProfileID != p.ID || active.Kind != p.Kind || p.ID == "" ||
		strings.TrimSpace(p.APIKey) == "" || strings.TrimSpace(p.Role.Name) == "" {
		return ""
	}
	raw, _ := json.Marshal([]any{p.Kind, p.ID, p.EndpointURL, p.APIKey, p.ExtraHeaders, p.Role})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Recovery is read-only with respect to keys and commits. Do not use the
// file-backed provider fallback, mint a key or enable the v2 write tools.
type checkpointKeys struct{ secure config.SecretStore }

func (k checkpointKeys) Key(_ context.Context, profile string) ([]byte, error) {
	raw, ok, err := k.secure.Get("memory.v2." + profile)
	if err != nil || !ok {
		return nil, memory.Code("LOCKED")
	}
	return hex.DecodeString(raw)
}

func resumeCheckpoint(ctx context.Context, root string, secure config.SecretStore, profile string) {
	if secure == nil || profile == "" || root == "" {
		return
	}
	info, err := os.Lstat(filepath.Join(root, "memory", "v2", profile, "HEAD"))
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	store := memory.New(root, checkpointKeys{secure})
	if err := store.Recover(ctx, memory.Principal{ProfileID: profile, Actor: "host", SessionID: "boot"}); err != nil {
		diag.Warn("boot", "state_load_failed")
	}
}

func (k checkpointKeys) NextKey(profile string) ([]byte, error) {
	return (profileKeys{profile, k.secure}).NextKey(profile)
}
