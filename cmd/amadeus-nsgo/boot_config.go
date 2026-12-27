package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
)

// D-01: cloud endpoint overrides.
//
// Cloud mode (「赛灵云端」) has always pointed at production
// (https://cyberspirit.io/xiaozhi + wss://realtime.cyberspirit.io/xiaozhi/v1).
// Test environments live on other hosts (test.cyberspirit.io), and switching
// them from outside is impossible because PUT /api/system/backend needs the
// per-launch random X-Amadeus-Token. These two overrides let the operator
// point a launch at another manager/WS endpoint without touching the defaults:
//
//	amadeus-nsgo -cloud-url https://test.cyberspirit.io/xiaozhi -cloud-ws wss://test-realtime.cyberspirit.io/xiaozhi/v1
//
// or with AMADEUS_CLOUD_MANAGER_URL / AMADEUS_CLOUD_WS_URL. A flag value wins
// over the environment variable; an empty value keeps the built-in default.
func resolveCloudOverrides(flagURL, flagWS string, getenv func(string) string) (cloudURL, cloudWS string, err error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cloudURL = firstNonBlank(flagURL, getenv("AMADEUS_CLOUD_MANAGER_URL"))
	cloudWS = firstNonBlank(flagWS, getenv("AMADEUS_CLOUD_WS_URL"))
	if cloudURL != "" {
		normalized, nErr := normalizeCloudManagerURL(cloudURL)
		if nErr != nil {
			return "", "", nErr
		}
		cloudURL = normalized
	}
	if cloudWS != "" {
		normalized, nErr := normalizeCloudWSURL(cloudWS)
		if nErr != nil {
			return "", "", nErr
		}
		cloudWS = normalized
	}
	return cloudURL, cloudWS, nil
}

func normalizeCloudManagerURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", fmt.Errorf("invalid -cloud-url / AMADEUS_CLOUD_MANAGER_URL %q", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("-cloud-url / AMADEUS_CLOUD_MANAGER_URL must use http:// or https://, got %q", raw)
	}
	return trimmed, nil
}

func normalizeCloudWSURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", fmt.Errorf("invalid -cloud-ws / AMADEUS_CLOUD_WS_URL %q", raw)
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return "", fmt.Errorf("-cloud-ws / AMADEUS_CLOUD_WS_URL must use ws:// or wss://, got %q", raw)
	}
	return trimmed, nil
}

func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// defaultCloudManager returns the effective manager URL (the override when
// set, the built-in default otherwise).
func (o appOptions) cloudManagerOrDefault() string {
	if v := strings.TrimRight(strings.TrimSpace(o.CloudManagerURL), "/"); v != "" {
		return v
	}
	return appserver.DefaultCloudManagerURL
}

func (o appOptions) cloudWSOrDefault() string {
	if v := strings.TrimSpace(o.CloudWSURL); v != "" {
		return v
	}
	return appserver.DefaultCloudWSURL
}

// homeAmadeusSecretsPath is the desktop canonical location for the plaintext
// fallback secret store when the OS keychain is unavailable:
// ~/.amadeus/secrets.json. Returns "" when the home directory is unknown.
func homeAmadeusSecretsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".amadeus", "secrets.json")
}

// readOnlySecretStore reads through to inner but refuses writes, so a legacy
// secret location (e.g. a -config directory from an older build) can still
// resolve keys without ever being written to again.
type readOnlySecretStore struct {
	inner config.SecretStore
}

func (r *readOnlySecretStore) Get(account string) (string, bool, error) {
	if r == nil || r.inner == nil {
		return "", false, nil
	}
	return r.inner.Get(account)
}

func (r *readOnlySecretStore) Set(string, string) error {
	return fmt.Errorf("legacy secret store is read-only")
}

func (r *readOnlySecretStore) Delete(string) error { return nil }
