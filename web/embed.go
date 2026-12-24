// Package web embeds the built Amadeus Vue frontend (web/dist) into the binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawDist embed.FS

// Dist returns the embedded frontend filesystem rooted at dist/.
func Dist() (fs.FS, error) {
	return fs.Sub(rawDist, "dist")
}
