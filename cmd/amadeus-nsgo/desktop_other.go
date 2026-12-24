//go:build !linux || android

package main

// libPresent is unused outside Linux desktop builds; declared here so shared
// tests compile cleanly across platforms.
var libPresent = func(candidates ...string) bool { return true }

// desktopLibsCheck is a no-op outside Linux desktop environments.
func desktopLibsCheck() error {
	return nil
}
