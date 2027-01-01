package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/nsgo-dev/nsgo/updater/updatekey"
)

func TestUpdaterSignedYAMLPolicy(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	key, err := updatekey.Generate(updatekey.Ed25519)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(body string) []byte {
		proof, e := key.Sign([]byte(body))
		if e != nil {
			t.Fatal(e)
		}
		return []byte(body + fmt.Sprintf("signatures:\n  - algorithm: ed25519\n    key: %q\n    signature: %q\n", key.Public().ID(), base64.StdEncoding.EncodeToString(proof)))
	}
	body := `format: 1
name: Amadeus
version: "2.1.0"
build: "210"
published: "2026-12-31T10:00:00Z"
page: "https://github.com/ai-poet/Amadeus-New/releases/tag/v2.1.0"
d21:
  appId: com.amadeus.system
  minReadableSchema: 1
  maxReadableSchema: 2
  revision: 5
  expires: "2027-02-01T00:00:00Z"
targets:
  android_arm64:
    - url: amadeus-2.1.0-android-arm64.apk
      size: 3
      sha256: "` + digest([]byte("apk")) + `"
      kind: apk
`
	parse := func(raw []byte) ([]updateCandidate, error) {
		return signedUpdates(raw, key.Public(), "android_arm64", "", appBuild, now)
	}
	list, e := parse(sign(body))
	if e != nil || len(list) != 1 {
		t.Fatalf("valid signed feed: %v %v", list, e)
	}
	c := list[0]
	if c.ArtifactHash != digest([]byte("apk")) || c.SignerID != key.Public().ID() || c.Target != "android_arm64" || c.Build != "210" {
		t.Fatal(c)
	}
	for _, pair := range [][2]string{{"com.amadeus.system", "wrong.app"}, {"android_arm64", "android_x64"}, {"kind: apk", "kind: aab"}, {"2.1.0", "2.1.0-beta"}, {"210", appBuild}, {"210", "100"}, {"210", "210x"}, {"revision: 5", "revision: 0"}, {"revision: 5", "revision: 6\n  stopped: true"}, {"2027-02-01", "2026-12-31"}, {"minReadableSchema: 1", "minReadableSchema: 3"}, {"maxReadableSchema: 2", "maxReadableSchema: 1"}, {"amadeus-2.1.0-android-arm64.apk", "https://example.org/bad.apk"}, {"github.com", "github.com.attacker.test"}, {digest([]byte("apk")), "deadbeef"}, {"d21:", "channel: beta\nd21:"}, {"d21:", "unknown:"}} {
		changed := strings.ReplaceAll(body, pair[0], pair[1])
		if got, e := parse(sign(changed)); e == nil && len(got) > 0 {
			t.Errorf("accepted %v", pair)
		}
	}
	corrupt := sign(body)
	corrupt[1] ^= 1
	for _, raw := range [][]byte{corrupt, []byte(body), append(sign(body), []byte("d21: {}\n")...)} {
		if _, e := parse(raw); e == nil {
			t.Fatal("unsigned content")
		}
	}
	other, _ := updatekey.Generate(updatekey.Ed25519)
	if _, err := signedUpdates(sign(body), other.Public(), "android_arm64", "", appBuild, now); err == nil {
		t.Fatal("wrong signer")
	}
	beta := strings.Replace(body, "d21:", "channel: beta\nd21:", 1)
	if v, e := signedUpdates(sign(beta), key.Public(), "android_arm64", "beta", appBuild, now); e != nil || len(v) != 1 {
		t.Fatal("beta channel")
	}
	root := t.TempDir()
	g := updateGate{}
	g.start(root, nil)
	if g.applyFeed(list, nil) != nil {
		t.Fatal("accept")
	}
	restarted := updateGate{}
	restarted.start(root, nil)
	for _, field := range []string{"revision", "hash", "old build"} {
		next := c
		switch field {
		case "revision":
			next.Revision--
		case "hash":
			next.ArtifactHash = digest([]byte("new"))
		case "old build":
			next.Build = "209"
			next.Revision++
		}
		if next.id() == c.id() || restarted.applyFeed([]updateCandidate{next}, nil) == nil {
			t.Fatal(field)
		}
	}
	stopped := strings.Replace(body, "revision: 5", "revision: 6\n  stopped: \"true\"", 1)
	if restarted.applyFeed(parse(sign(stopped))) == nil || len(restarted.candidates) != 0 {
		t.Fatal("stop must revoke candidate")
	}
	restarted.start(root, nil)
	if restarted.applyFeed(list, nil) == nil {
		t.Fatal("stop lost after restart")
	}
	c.Revision = 7
	if restarted.applyFeed([]updateCandidate{c}, nil) == nil {
		t.Fatal("stopped build reused")
	}
	c.Build = "211"
	if restarted.applyFeed([]updateCandidate{c}, nil) != nil {
		t.Fatal("compatible repair refused")
	}
	for _, s := range []string{"http://github.com/ai-poet/Amadeus-New/releases/download/v2/x.apk", "https://github.com/other/project/releases/download/v2/x.apk", "https://github.com@evil.example.org/test", "https://example.org/file"} {
		u, _ := url.Parse(s)
		if githubAsset(u) {
			t.Fatal("bad source")
		}
	}
}

func TestUpdaterVerifyAfterReopen(t *testing.T) {
	for _, tc := range []struct {
		build    string
		readable bool
		want     string
	}{
		{"210", true, "cancelled"}, {appBuild, false, "unknown"}, {appBuild, true, "verified"},
	} {
		root := t.TempDir()
		g := updateGate{}
		g.start(root, nil)
		c := updateCandidate{Build: tc.build, MinReadableSchema: 1, MaxReadableSchema: 2}
		if g.record(c, "handedOff", "opaque") != nil {
			t.Fatal("handoff")
		}
		next := updateGate{}
		next.start(root, func(profile string) bool { return profile == "opaque" && tc.readable })
		if got := next.status(); got.Phase != tc.want || got.Profile != "" {
			t.Fatal(got)
		}
	}
}

func TestUpdaterBadPackageCancelAndHandoff(t *testing.T) {
	for _, scenario := range []string{"tamper", "offline", "cancel", "installer failure", "revoke", "changed", "success"} {
		t.Run(scenario, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "update.AppImage")
			c := updateCandidate{Build: "210", Version: "2.1.0", Kind: "appimage", URL: releaseRoot + "latest/download/amadeus.AppImage", Size: 3, ArtifactHash: digest([]byte("app")), Expires: time.Now().Add(time.Hour)}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			installs, checks, schedules := 0, 0, 0
			h := newTestUpdaterScopeHost(t, scopeOps{
				post:           func(fn func()) bool { fn(); return true },
				updaterProfile: func() string { return "profile" },
				updaterStatus: func() updater.State {
					return updater.State{Capability: updater.Capability{Managed: updater.ManagedSelf}}
				},
				updaterFind: func(_ bool, done func(updater.Update)) {
					checks++
					if scenario == "offline" && checks > 1 || scenario == "revoke" && checks > 3 {
						done(updater.Update{Err: errUpdatePolicy})
						return
					}
					done(updater.Update{App: "Amadeus", Managed: updater.ManagedSelf, Size: 3, Release: updater.Release{Version: c.Version, Build: c.Build, Page: releaseRoot + "tag/v" + c.Version}})
				},
				updaterDownload: func(_ updater.Update, done func(error)) {
					content := "app"
					if scenario == "tamper" {
						content = "apP"
					}
					if e := os.WriteFile(path, []byte(content), 0600); e != nil {
						t.Fatal(e)
					}
					if scenario == "cancel" {
						cancel()
					}
					done(nil)
				},
				updaterStaged: func() (core.UpdateCheck, string, bool) {
					return core.UpdateCheck{Download: c.URL, SHA256: c.ArtifactHash, Size: c.Size, Version: c.Version}, path, true
				},
				updaterDiscard:       func() { _ = os.Remove(path) },
				updaterInstallOnQuit: func() { schedules++ },
				updaterInstall: func(done func(error)) {
					installs++
					if scenario == "installer failure" {
						done(errUpdatePolicy)
					} else {
						done(nil)
					}
				},
			})
			h.updates.candidates = []updateCandidate{c}
			found, err := h.AppUpdateCheck(host.AppUpdateCheckRequest{})
			if err != nil {
				t.Fatal(err)
			}
			req := host.AppUpdateInstallRequest{CandidateID: found.CandidateID, Context: ctx}
			if scenario == "revoke" {
				req.OnQuit = true
				for range 2 {
					res, e := h.AppUpdateInstall(req, nil)
					if e != nil || res.State != "downloaded" || schedules != 1 {
						t.Fatal("duplicate or premature handoff", res, e)
					}
				}
				if _, e := h.AppUpdateCheck(host.AppUpdateCheckRequest{}); e == nil || h.updates.status().Phase != "cancelled" {
					t.Fatal("scheduled update not revoked")
				}
				if _, e := os.Stat(path); !os.IsNotExist(e) {
					t.Fatal("staging survived stop")
				}
				return
			}
			result, err := h.AppUpdateInstall(req, func(p host.AppUpdateProgress) {
				if p.Percent == 100 && scenario == "changed" {
					h.updates.candidates[0].Revision++
				}
			})
			if scenario == "success" {
				if err != nil || !result.OK || result.Status.Phase != "handedOff" {
					t.Fatal(result, err)
				}
				if _, err = h.AppUpdateInstall(req, nil); err != nil || installs != 1 {
					t.Fatal("duplicate installer")
				}
			} else {
				if err == nil || result.OK || installs != 0 && scenario != "installer failure" {
					t.Fatal("unsafe handoff", err)
				}
				if _, e := os.Stat(path); !os.IsNotExist(e) {
					t.Fatal("staged package left behind")
				}
				st, _ := h.AppUpdateStatus()
				if st.CurrentBuild != appBuild || st.Phase == "verified" {
					t.Fatal("old build lost")
				}
			}
		})
	}
}
