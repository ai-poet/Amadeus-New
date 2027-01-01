// Command amadeus-release-meta adds D21 after the last NSGo manifest merge,
// or verifies a finished feed without access to any signing secrets.
package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/project"
	"github.com/nsgo-dev/nsgo/updater/updatekey"
)

const maxSize = 1 << 20 // NSGo updatemanifest.MaxSize and signedUpdates

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("amadeus-release-meta", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // Flag errors may include untrusted input.
	file := fs.String("file", "", "signed nsgo-update.yaml")
	verify := fs.Bool("verify", false, "verify without writing")
	public := fs.String("public-key", "", "override updates.key for verification only")
	clock := fs.String("now", "", "RFC3339 verification time for tests")
	var want metadata
	fs.StringVar(&want.AppID, "app-id", "io.cyberspirit.amadeus", "desktop application ID")
	fs.StringVar(&want.AndroidAppID, "android-app-id", "com.amadeus.system", "Android application ID")
	fs.IntVar(&want.Min, "min-schema", 1, "minimum readable schema")
	fs.IntVar(&want.Max, "max-schema", 2, "maximum readable schema")
	revision := fs.String("revision", "", "positive decimal feed revision")
	fs.StringVar(&want.Expires, "expires", "", "RFC3339 expiration")
	fs.StringVar(&want.Stopped, "stopped", "false", "true or false")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(os.Stdout)
			fs.PrintDefaults()
			return nil
		}
		return errors.New("invalid release metadata arguments")
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if fs.NArg() != 0 || *file == "" || !*verify && (set["public-key"] || set["now"]) {
		return errors.New("invalid release metadata arguments")
	}
	if set["revision"] || !*verify {
		if !decimal.MatchString(*revision) {
			return errors.New("invalid d21 revision")
		}
		want.Revision, _ = strconv.ParseUint(*revision, 10, 64)
	}
	now := time.Now()
	if set["now"] {
		var ok bool
		if now, ok = timestamp(*clock); !ok {
			return errors.New("invalid verification time")
		}
	}
	if !set["public-key"] {
		cfg, err := project.Load("cmd/amadeus-nsgo")
		if err != nil {
			return errors.New("cannot load updates.key")
		}
		*public = cfg.Updates.Key
	}
	key, err := updatekey.ParsePublic(*public)
	if err != nil {
		return errors.New("invalid updates.key")
	}
	trusted := map[string]updatekey.PublicKey{key.ID(): key}
	var signer updatekey.SecretKey
	if !*verify {
		if os.Getenv("AMADEUS_REQUIRE_RELEASE_SIGNING") != "1" || os.Getenv("ALLOW_UNSIGNED") == "true" {
			return errors.New("refusing to sign outside an official build")
		}
		for raw := range strings.FieldsSeq(os.Getenv("NSGO_UPDATES_KEY")) {
			secret, err := updatekey.ParseSecret(raw)
			if err != nil {
				return errors.New("invalid update signing key")
			}
			pub := secret.Public()
			trusted[pub.ID()] = pub
			if pub.Equal(key) {
				signer = secret
			}
		}
		if !signer.Public().Equal(key) {
			return errors.New("missing signing key matching updates.key")
		}
		if !want.valid(now) {
			return errors.New("invalid d21 signing parameters")
		}
	}
	data, err := readManifest(*file)
	if err != nil {
		return err
	}
	body, err := authenticated(data, key, trusted)
	if err != nil {
		return err
	}
	if *verify {
		return verifyBody(body, now, want, set)
	}
	body, err = withMetadata(body, now, want)
	if err != nil {
		return err
	}
	if err := verifyBody(body, now, want, set); err != nil {
		return err
	}
	// NSGo can sign with a key ring. The Amadeus client accepts exactly
	// one signature, so only emit the one pinned in the project.
	proof, err := signer.Sign(body)
	if err != nil || !key.Verify(body, proof) {
		return errors.New("manifest signing failed")
	}
	signed := fmt.Appendf(body, "signatures:\n  - algorithm: %s\n    key: %q\n    signature: %q\n",
		key.Algorithm(), key.ID(), base64.StdEncoding.EncodeToString(proof))
	if len(signed) > maxSize {
		return errors.New("signed manifest too large")
	}
	return replaceManifest(*file, signed)
}

// NSGo emits plain or double-quoted signature scalars, one per line.
// Consume the entire unsigned suffix before decoding any policy fields.
var signature = regexp.MustCompile(`^  - algorithm: ("?[a-z0-9-]+"?)\n    key: ("?[a-f0-9]{16}"?)\n    signature: ("?[a-zA-Z0-9+/]+=*"?)\n`)

func authenticated(data []byte, pinned updatekey.PublicKey, trusted map[string]updatekey.PublicKey) ([]byte, error) {
	bad := errors.New("invalid manifest signature")
	i := bytes.Index(data, []byte("\nsignatures:\n"))
	if i <= 0 || data[i-1] == '\n' {
		return nil, bad
	}
	body, tail := data[:i+1], data[i+len("\nsignatures:\n"):]
	seen := map[string]bool{}
	for len(tail) > 0 {
		m := signature.FindSubmatch(tail)
		if m == nil {
			return nil, bad
		}
		for j := 1; j <= 3; j++ {
			if m[j][0] == '"' && m[j][len(m[j])-1] == '"' {
				m[j] = m[j][1 : len(m[j])-1]
			}
		}
		id := string(m[2])
		key, ok := trusted[id]
		proof, err := base64.StdEncoding.Strict().DecodeString(string(m[3]))
		if !ok || seen[id] || string(key.Algorithm()) != string(m[1]) || err != nil || !key.Verify(body, proof) {
			return nil, bad
		}
		seen[id] = true
		tail = tail[len(m[0]):]
	}
	if !seen[pinned.ID()] || !trusted[pinned.ID()].Equal(pinned) {
		return nil, bad
	}
	return body, nil
}

func readManifest(path string) ([]byte, error) {
	bad := errors.New("invalid manifest file or size")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, bad
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, bad
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(data) > maxSize {
		return nil, bad
	}
	return data, nil
}

func replaceManifest(path string, signed []byte) error {
	bad := errors.New("cannot replace update manifest")
	f, err := os.CreateTemp(filepath.Dir(path), ".release-meta-*")
	if err != nil {
		return bad
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(signed); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return bad
	}
	if os.Rename(f.Name(), path) != nil {
		return bad
	}
	return nil
}
