package main

import (
	"path/filepath"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
)

// D-01: -cloud-url / -cloud-ws flags and AMADEUS_CLOUD_MANAGER_URL /
// AMADEUS_CLOUD_WS_URL env vars override the cloud endpoints; flags win over
// env; empty keeps the cyberspirit.io defaults.
func TestResolveCloudOverrides(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cases := []struct {
		name    string
		flagURL string
		flagWS  string
		env     map[string]string
		wantURL string
		wantWS  string
		wantErr bool
	}{
		{
			name:    "defaults stay prod",
			wantURL: "", wantWS: "",
		},
		{
			name:    "env only",
			env:     map[string]string{"AMADEUS_CLOUD_MANAGER_URL": "https://test.cyberspirit.io/xiaozhi/", "AMADEUS_CLOUD_WS_URL": "wss://test-realtime.cyberspirit.io/xiaozhi/v1"},
			wantURL: "https://test.cyberspirit.io/xiaozhi",
			wantWS:  "wss://test-realtime.cyberspirit.io/xiaozhi/v1",
		},
		{
			name:    "flags only",
			flagURL: "http://45.192.105.236:31900/xiaozhi",
			flagWS:  "ws://45.192.105.236:31901/xiaozhi/v1",
			wantURL: "http://45.192.105.236:31900/xiaozhi",
			wantWS:  "ws://45.192.105.236:31901/xiaozhi/v1",
		},
		{
			name:    "flag wins over env",
			flagURL: "https://flag.example/xiaozhi",
			env:     map[string]string{"AMADEUS_CLOUD_MANAGER_URL": "https://env.example/xiaozhi", "AMADEUS_CLOUD_WS_URL": "wss://env.example/v1"},
			wantURL: "https://flag.example/xiaozhi",
			wantWS:  "wss://env.example/v1",
		},
		{
			name:    "bad manager scheme",
			flagURL: "ftp://example.com/xiaozhi",
			wantErr: true,
		},
		{
			name:    "bad ws scheme",
			flagWS:  "https://example.com/v1",
			wantErr: true,
		},
		{
			name:    "userinfo rejected",
			flagURL: "https://user:pass@example.com/xiaozhi",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotURL, gotWS, err := resolveCloudOverrides(tc.flagURL, tc.flagWS, env(tc.env))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got (%q, %q)", gotURL, gotWS)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotURL != tc.wantURL || gotWS != tc.wantWS {
				t.Fatalf("resolveCloudOverrides = (%q, %q), want (%q, %q)", gotURL, gotWS, tc.wantURL, tc.wantWS)
			}
		})
	}

	// Defaults used when nothing overrides.
	if got := (appOptions{}).cloudManagerOrDefault(); got != appserver.DefaultCloudManagerURL {
		t.Fatalf("default manager = %q, want %q", got, appserver.DefaultCloudManagerURL)
	}
	if got := (appOptions{}).cloudWSOrDefault(); got != appserver.DefaultCloudWSURL {
		t.Fatalf("default ws = %q, want %q", got, appserver.DefaultCloudWSURL)
	}
	if got := (appOptions{CloudManagerURL: "https://x/y/"}).cloudManagerOrDefault(); got != "https://x/y" {
		t.Fatalf("override manager = %q", got)
	}
}

func TestDefaultCloudConstants(t *testing.T) {
	if appserver.DefaultCloudManagerURL != "https://cyberspirit.io/xiaozhi" {
		t.Fatalf("DefaultCloudManagerURL = %q", appserver.DefaultCloudManagerURL)
	}
	if appserver.DefaultCloudWSURL != "wss://realtime.cyberspirit.io/xiaozhi/v1" {
		t.Fatalf("DefaultCloudWSURL = %q", appserver.DefaultCloudWSURL)
	}
}

// P2: plaintext keys live in ~/.amadeus/secrets.json on desktop, never next to
// an arbitrary -config file; legacy locations stay readable.
func TestHomeAmadeusSecretsPath(t *testing.T) {
	home := t.TempDir()
	// Windows 上 os.UserHomeDir 读 USERPROFILE，只设 HOME 会落到真实用户目录。
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	got := homeAmadeusSecretsPath()
	want := filepath.Join(home, ".amadeus", "secrets.json")
	if got != want {
		t.Fatalf("homeAmadeusSecretsPath = %q, want %q", got, want)
	}

	inner := map[string]string{}
	ro := &readOnlySecretStore{inner: stubSecretStore{inner: inner}}
	inner["provider:x:apiKey"] = "sk-ws-key"
	if v, ok, err := ro.Get("provider:x:apiKey"); err != nil || !ok || v != "sk-ws-key" {
		t.Fatalf("read-through failed: %q %v %v", v, ok, err)
	}
	if err := ro.Set("provider:x:apiKey", "new"); err == nil {
		t.Fatal("legacy secret store must refuse writes")
	}
}

type stubSecretStore struct{ inner map[string]string }

func (s stubSecretStore) Get(account string) (string, bool, error) {
	v, ok := s.inner[account]
	return v, ok, nil
}
func (s stubSecretStore) Set(account, value string) error { s.inner[account] = value; return nil }
func (s stubSecretStore) Delete(account string) error     { delete(s.inner, account); return nil }
