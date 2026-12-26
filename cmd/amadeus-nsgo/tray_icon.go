//go:build (darwin && !ios) || windows || (linux && !android)

package main

import _ "embed"

//go:embed assets/TrayIcon.png
var trayIconBytes []byte

// trayIconPNG returns the embedded 44x44 (@2x for 22pt) Amadeus emblem badge
// used by the desktop system tray / macOS menu bar extra.
func trayIconPNG() []byte {
	return trayIconBytes
}
