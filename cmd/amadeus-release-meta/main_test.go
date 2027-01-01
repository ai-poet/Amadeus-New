package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/updater/updatekey"
	"go.yaml.in/yaml/v3"
)

const (
	header  = "format: 1\nname: Amadeus\n"
	release = `version: "2.1.0"
build: "210"
published: "2026-12-31T10:00:00Z"
page: "https://github.com/ai-poet/Amadeus-New/releases/tag/v2.1.0"
notes: |-
  First line

  d21:
  signatures:
localized_notes:
  zh-Hans: "更新说明"
phased_rollout: 86400
future_field: "keep this exactly"
targets:
  android_arm64:
    - url: amadeus-2.1.0-android-arm64.apk
      size: 3
      sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
      kind: apk
`
	expiry = "2099-01-01T00:00:00Z"
	policy = `d21:
  appId: io.cyberspirit.amadeus
  androidAppId: com.amadeus.system
  minReadableSchema: 1
  maxReadableSchema: 2
  revision: 210
  expires: "2099-01-01T00:00:00Z"
  stopped: "false"
`
	path = "dist/nsgo-update.yaml"
)

func keygen(t *testing.T, alg updatekey.Algorithm) updatekey.SecretKey {
	t.Helper()
	key, err := updatekey.Generate(alg)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir("dist")
	if err != nil || len(files) != 1 {
		t.Fatal("temporary file left behind")
	}
	return string(data)
}

func fixture(t *testing.T, alg updatekey.Algorithm) updatekey.SecretKey {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, dir := range []string{"cmd/amadeus-nsgo", "dist"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key := keygen(t, alg)
	write(t, "cmd/amadeus-nsgo/nsgo.yaml",
		"name: Amadeus\nid: io.cyberspirit.amadeus\nversion: 2.1.0\nbuild_number: 210\nupdates:\n  key: "+key.Public().String()+"\n")
	t.Setenv("NSGO_UPDATES_KEY", key.String())
	t.Setenv("AMADEUS_REQUIRE_RELEASE_SIGNING", "1")
	t.Setenv("ALLOW_UNSIGNED", "false")
	return key
}

func sign(t *testing.T, body string, keys ...updatekey.SecretKey) string {
	t.Helper()
	data := body + "signatures:\n"
	for _, key := range keys {
		proof, err := key.Sign([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		data += fmt.Sprintf("  - algorithm: %s\n    key: %q\n    signature: %q\n",
			key.Public().Algorithm(), key.Public().ID(), base64.StdEncoding.EncodeToString(proof))
	}
	return data
}

func feed(a, b string) string {
	item := func(s string) string {
		return "  - " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n    ") + "\n"
	}
	return header + "releases:\n" + item(a) + item(b)
}

func signArgs() []string {
	return []string{"-file", path, "-revision", "210", "-expires", expiry}
}

func verifyArgs() []string {
	return []string{"-verify", "-file", path, "-now", "2027-01-01T00:00:00Z"}
}

func TestSignedMetadata(t *testing.T) {
	previous := strings.NewReplacer("210", "209", "2.1.0", "2.0.9").Replace(release)
	previous = previous[:strings.Index(previous, "notes:")] + `notes_file:
  url: notes.md
  size: 4
  sha256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
` + previous[strings.Index(previous, "localized_notes:"):]
	add := func(s string) string { return strings.Replace(s, "targets:", policy+"targets:", 1) }
	for _, tc := range []struct {
		name            string
		alg             updatekey.Algorithm
		input, expected string
		count           int
	}{
		{"single", updatekey.Ed25519, header + release, header + add(release), 1},
		{"history", updatekey.MLDSA65Ed25519, feed(release, previous), feed(add(release), add(previous)), 2},
		{"replace", updatekey.Ed25519,
			feed(strings.Replace(add(release), "revision: 210", "revision: 99", 1), previous+strings.Replace(policy, "false", "true", 1)),
			feed(add(release), previous+policy), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := fixture(t, tc.alg)
			other := keygen(t, updatekey.Ed25519)
			t.Setenv("NSGO_UPDATES_KEY", other.String()+" "+key.String())
			write(t, path, sign(t, tc.input, other, key))
			before, _ := os.Stat(path)
			if err := run(signArgs()); err != nil {
				t.Fatal(err)
			}
			raw := read(t)
			after, _ := os.Stat(path)
			if os.SameFile(before, after) || after.Mode().Perm()&0077 != 0 {
				t.Fatal("not an atomic private replacement")
			}
			body, tail, ok := strings.Cut(raw, "\nsignatures:\n")
			if !ok || body+"\n" != tc.expected {
				t.Fatal("unexpected change outside d21 or wrong policy")
			}
			var sigs struct {
				Signatures []struct{ Algorithm, Key, Signature string }
			}
			if yaml.Unmarshal([]byte("signatures:\n"+tail), &sigs) != nil || len(sigs.Signatures) != 1 {
				t.Fatal("client requires one signature")
			}
			sig := sigs.Signatures[0]
			pub, err := updatekey.ParsePublic(key.Public().String())
			proof, e := base64.StdEncoding.DecodeString(sig.Signature)
			if err != nil || e != nil || sig.Key != pub.ID() || sig.Algorithm != string(pub.Algorithm()) || !pub.Verify([]byte(tc.expected), proof) {
				t.Fatal("signature mismatch")
			}
			// Mirror update_policy.go's typed YAML decoding, including time.Time and string stopped.
			type Release struct {
				Build string
				D21   struct {
					AppID        string `yaml:"appId"`
					AndroidAppID string `yaml:"androidAppId"`
					Min          int    `yaml:"minReadableSchema"`
					Max          int    `yaml:"maxReadableSchema"`
					Revision     uint64
					Expires      time.Time
					Stopped      string
				}
			}
			var doc struct {
				Release  `yaml:",inline"`
				Releases []Release
			}
			if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Build != "" {
				doc.Releases = []Release{doc.Release}
			}
			if len(doc.Releases) != tc.count {
				t.Fatal("wrong release count")
			}
			for _, r := range doc.Releases {
				m := r.D21
				if m.AppID != "io.cyberspirit.amadeus" || m.AndroidAppID != "com.amadeus.system" || m.Min != 1 || m.Max != 2 ||
					m.Revision != 210 || m.Expires.Format(time.RFC3339) != expiry || m.Stopped != "false" {
					t.Fatal("client policy mismatch")
				}
			}
			t.Setenv("NSGO_UPDATES_KEY", "")
			t.Setenv("AMADEUS_REQUIRE_RELEASE_SIGNING", "")
			if err := run(append(verifyArgs(), "-public-key", pub.String(), "-revision", "210", "-expires", expiry, "-stopped", "false")); err != nil {
				t.Fatal(err)
			}
			if err := run(verifyArgs()); err != nil || read(t) != raw {
				t.Fatal("secret-free verification failed")
			}
			for _, field := range []string{"appId", "androidAppId", "minReadableSchema", "maxReadableSchema", "revision", "expires", "stopped"} {
				at := strings.LastIndex(raw, field+": ") + len(field+": ")
				changed := []byte(raw)
				changed[at] ^= 1
				write(t, path, string(changed))
				if err := run(verifyArgs()); err == nil || err.Error() != "invalid manifest signature" {
					t.Fatalf("%s not covered", field)
				}
			}
		})
	}
}

func TestRejectManifest(t *testing.T) {
	key := fixture(t, updatekey.Ed25519)
	other := keygen(t, updatekey.Ed25519)
	body := header + release
	raw := sign(t, body, key)
	for name, data := range map[string]string{
		"unsigned": body, "wrong key": sign(t, body, other), "unknown cosigner": sign(t, body, key, other),
		"repeated signer": sign(t, body, key, key), "wrong algorithm": strings.Replace(raw, "ed25519", "unknown", 1),
		"wrong key id":  strings.Replace(raw, key.Public().ID(), "0000000000000000", 1),
		"old signature": strings.Replace(raw, "targets:", policy+"targets:", 1),
		"trailing":      raw + "extra: value\n", "trailing comments": raw + "# note\n", "document": raw + "---\n",
		"extra signature fields": raw + "    extra: value\n", "no LF": strings.TrimSuffix(raw, "\n"),
		"empty": "", "large": strings.Repeat("x", maxSize+1),
		"duplicate root": sign(t, header+body, key), "duplicate nested": sign(t, body+"      size: 5\n", key),
		"invalid yaml": sign(t, body+"extra: [\n", key), "extra doc": sign(t, body+"---\n"+body, key),
		"mixed":      sign(t, body+"releases:\n  - version: test\n", key),
		"empty list": sign(t, header+"releases: []\n", key), "duplicate build": sign(t, feed(release, release), key),
		"unknown state": sign(t, body+"state: unknown\n", key), "unknown stream": sign(t, body+"channel: nightly\n", key),
		"stable prerelease": sign(t, strings.Replace(body, "2.1.0", "2.1.0-beta", 1), key),
		"future published":  sign(t, strings.Replace(body, "2026", "2100", 1), key),
		"missing build":     sign(t, strings.Replace(body, "build:", "unused:", 1), key),
		"invalid targets":   sign(t, strings.Replace(body, "targets:", "extra:", 1), key),
		"duplicate policy":  sign(t, body+policy+policy, key),
	} {
		t.Run(name, func(t *testing.T) {
			write(t, path, data)
			for _, args := range [][]string{signArgs(), verifyArgs()} {
				if err := run(args); err == nil || strings.Contains(err.Error(), "First line") || read(t) != data {
					t.Fatal("accepted, exposed or modified invalid input")
				}
			}
		})
	}
}

func TestRejectBadPolicyEvenWhenSigned(t *testing.T) {
	key := fixture(t, updatekey.Ed25519)
	for _, p := range []string{"", policy + "  extra: 1\n", policy + "  revision: 210\n",
		strings.Replace(policy, "  stopped: \"false\"\n", "", 1),
		strings.Replace(policy, "androidAppId:", "other:", 1),
		strings.Replace(policy, "com.amadeus.system", "other.app", 1),
		strings.Replace(policy, "Schema: 1", "Schema: 3", 1),
		strings.Replace(policy, "Schema: 2", "Schema: 1", 1),
		strings.Replace(policy, "Schema: 1", "Schema: 0", 1),
		strings.Replace(policy, "210", "0", 1), strings.Replace(policy, "210", "\"210\"", 1),
		strings.Replace(policy, "\"false\"", "false", 1), strings.Replace(policy, "false", "unknown", 1),
		strings.Replace(policy, expiry, "2027-01-01T00:00:00Z", 1),
		strings.Replace(policy, expiry, "2026-12-30T00:00:00Z", 1),
		strings.Replace(policy, expiry, "2099-02-29T00:00:00Z", 1),
		strings.Replace(policy, expiry, "2099-01-01T00:00:00+24:00", 1),
		strings.Replace(policy, expiry, "2099-01-01", 1),
	} {
		write(t, path, sign(t, header+release+p, key))
		if err := run(verifyArgs()); err == nil {
			t.Fatal("accepted malformed signed policy")
		}
	}
	for _, p := range []string{"", strings.Replace(policy, "210", "211", 1)} {
		write(t, path, sign(t, feed(release+policy, strings.Replace(release, "210", "209", 1)+p), key))
		if run(verifyArgs()) == nil {
			t.Fatal("accepted inconsistent history")
		}
	}
	write(t, path, sign(t, header+release+policy, key))
	for _, args := range [][]string{
		{"-revision", "211"}, {"-expires", "2099-01-01T00:00:00+00:00"}, {"-stopped", "true"},
		{"-public-key", keygen(t, updatekey.Ed25519).Public().String()}, {"-now", expiry},
	} {
		if run(append(verifyArgs(), args...)) == nil {
			t.Fatalf("accepted mismatched %s", args[0])
		}
	}
}

func TestSigningGates(t *testing.T) {
	key := fixture(t, updatekey.Ed25519)
	raw := sign(t, header+release, key)
	write(t, path, raw)
	for _, tc := range [][2]string{
		{"AMADEUS_REQUIRE_RELEASE_SIGNING", ""}, {"ALLOW_UNSIGNED", "true"}, {"NSGO_UPDATES_KEY", ""},
		{"NSGO_UPDATES_KEY", keygen(t, updatekey.Ed25519).String()}, {"NSGO_UPDATES_KEY", key.String() + " sensitive:invalid"},
	} {
		t.Run(tc[0], func(t *testing.T) {
			t.Setenv(tc[0], tc[1])
			err := run(signArgs())
			if err == nil || strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), key.String()) || read(t) != raw {
				t.Fatal("unsafe signing gate")
			}
		})
	}
	for _, args := range [][]string{
		{"-revision", "0"}, {"-revision", "010"}, {"-expires", "2001-01-01T00:00:00Z"}, {"-min-schema", "3"}, {"-max-schema", "1"},
		{"-stopped", "yes"}, {"-now", "2000-01-01T00:00:00Z"}, {"-public-key", key.Public().String()}, {"-app-id", "bad\nkey"},
	} {
		if run(append(signArgs(), args...)) == nil || read(t) != raw {
			t.Fatalf("accepted invalid %s", args[0])
		}
	}
	if err := run(append(signArgs(), "-stopped", "true", "-min-schema", "2", "-max-schema", "3")); err != nil {
		t.Fatal(err)
	}
	if err := run(append(verifyArgs(), "-stopped", "true")); err != nil {
		t.Fatal(err)
	}
}

func TestFileSafety(t *testing.T) {
	key := fixture(t, updatekey.Ed25519)
	write(t, "real", sign(t, header+release, key))
	if err := os.Symlink("../real", path); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dist", path} {
		if run(append(signArgs(), "-file", name)) == nil {
			t.Fatal("accepted nonregular input")
		}
	}
	if replaceManifest("dist", []byte("data")) == nil {
		t.Fatal("unexpected rename success")
	}
	if entries, _ := os.ReadDir("."); len(entries) != 3 {
		t.Fatal("temporary file not removed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("a", maxSize-len(sign(t, header+release+"extra: \n", key)))
	raw := sign(t, header+release+"extra: "+pad+"\n", key)
	write(t, path, raw)
	if run(signArgs()) == nil || read(t) != raw {
		t.Fatal("allowed oversized output")
	}
}

func TestAllInputSignaturesRequired(t *testing.T) {
	key := fixture(t, updatekey.Ed25519)
	other := keygen(t, updatekey.Ed25519)
	t.Setenv("NSGO_UPDATES_KEY", key.String()+" "+other.String())
	body := header + release
	both := sign(t, body, key, other)
	pos := strings.LastIndex(both, `signature: "`) + len(`signature: "`)
	broken := []byte(both)
	if broken[pos] == 'A' {
		broken[pos] = 'B'
	} else {
		broken[pos] = 'A'
	}
	for _, raw := range []string{sign(t, body, other), string(broken)} {
		write(t, path, raw)
		if run(signArgs()) == nil || read(t) != raw {
			t.Fatal("missing pinned signature or invalid co-signature accepted")
		}
	}
}
