//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"sync"
)

var (
	trayIconOnce  sync.Once
	trayIconBytes []byte
)

// trayIconPNG generates a lightweight 22x22 Amadeus gold-on-obsidian badge PNG
// in memory so no binary image assets need to be bundled separately.
func trayIconPNG() []byte {
	trayIconOnce.Do(func() {
		const size = 22
		img := image.NewRGBA(image.Rect(0, 0, size, size))
		cx, cy := 10.5, 10.5
		bg := color.RGBA{R: 18, G: 20, B: 26, A: 255}
		gold := color.RGBA{R: 255, G: 208, B: 64, A: 255}
		coreDot := color.RGBA{R: 255, G: 242, B: 179, A: 255}

		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				dx := float64(x) - cx
				dy := float64(y) - cy
				d2 := dx*dx + dy*dy
				switch {
				case d2 <= 9.0:
					img.SetRGBA(x, y, coreDot)
				case d2 <= 42.0 && d2 >= 25.0:
					img.SetRGBA(x, y, gold)
				case d2 <= 95.0:
					img.SetRGBA(x, y, bg)
				case d2 <= 112.0:
					img.SetRGBA(x, y, gold)
				}
			}
		}

		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		trayIconBytes = buf.Bytes()
	})
	return trayIconBytes
}
