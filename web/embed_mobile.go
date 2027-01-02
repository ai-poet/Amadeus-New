//go:build ios || android

// Package web embeds the built Amadeus Vue frontend (web/dist) into mobile binaries.
package web

import (
	"embed"
	"io/fs"
)

// Mobile builds (iOS / Android AAR) deliberately exclude dist/models/hand
// (~21 MB desktop-only MediaPipe WASM & hand_landmarker.task) and
// dist/sprites-hd (desktop-only 512/2048 static tiers, ~70 MB) to keep mobile
// packages lean; mobile uses the embedded 960 restored base pack.
// See web/embed_test.go for drift checks against dist/.
//go:embed all:dist/alpha8 all:dist/assets all:dist/brand dist/favicon.ico dist/favicon.svg dist/index.html all:dist/sprites all:dist/static all:dist/stickers all:dist/worklets
var rawDist embed.FS

// Dist returns the embedded frontend filesystem rooted at dist/ without desktop-only hand models.
func Dist() (fs.FS, error) {
	return fs.Sub(rawDist, "dist")
}
