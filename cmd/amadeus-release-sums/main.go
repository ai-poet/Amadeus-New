// Command amadeus-release-sums signs or verifies the exact bytes of SHA256SUMS.txt.
// The detached signature covers all draft assets, including the AAB, even with
// automatic updates disabled. Use the same trusted public key as NSGo preflight.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/project"
	"github.com/nsgo-dev/nsgo/updater/updatekey"
)

func main() {
	sign := flag.Bool("sign", false, "write SHA256SUMS.txt.sig before verification (official builds only)")
	dir := flag.String("dir", "cmd/amadeus-nsgo/dist/releases", "release directory")
	flag.Parse()
	if err := run(*dir, *sign); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir string, sign bool) error {
	cfg, err := project.Load("cmd/amadeus-nsgo")
	if err != nil {
		return err
	}
	key, err := updatekey.ParsePublic(cfg.Updates.Key)
	if err != nil {
		return err
	}
	if sign && (os.Getenv("AMADEUS_REQUIRE_RELEASE_SIGNING") != "1" || os.Getenv("ALLOW_UNSIGNED") != "false") {
		return errors.New("refusing to sign outside an official build")
	}
	return check(filepath.Join(dir, "SHA256SUMS.txt"), key, sign)
}

func check(path string, key updatekey.PublicKey, sign bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("empty SHA256SUMS.txt")
	}
	if sign {
		var signature []byte
		for raw := range strings.FieldsSeq(os.Getenv("NSGO_UPDATES_KEY")) {
			secret, err := updatekey.ParseSecret(raw)
			if err != nil {
				return err
			}
			if key.Equal(secret.Public()) {
				signature, err = secret.Sign(data)
				if err != nil {
					return err
				}
			}
		}
		if signature == nil {
			return errors.New("NSGO_UPDATES_KEY must match updates.key for official checksums")
		}
		if err := os.WriteFile(path+".sig", signature, 0644); err != nil {
			return err
		}
	}
	signature, err := os.ReadFile(path + ".sig")
	if err != nil {
		return err
	}
	if !key.Verify(data, signature) {
		return errors.New("invalid SHA256SUMS.txt.sig")
	}
	fmt.Println("Verified SHA256SUMS.txt with updates.key", key.ID())
	return nil
}
