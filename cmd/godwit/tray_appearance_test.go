package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestTrayAppearance(t *testing.T) {
	for _, mode := range []string{"", "light", "dark", "color"} {
		raw, template, err := renderTrayImage(trayBoxFor("linux"), mode)
		if err != nil || template != (mode == "") {
			t.Fatalf("%q: template=%t, err=%v", mode, template, err)
		}
		im, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if im.Bounds().Dx() != 32 || im.Bounds().Dy() != 32 {
			t.Fatal(im.Bounds())
		}
		match := false
		for y := range 32 {
			for x := range 32 {
				r, g, b, a := im.At(x, y).RGBA()
				if a < 0xf000 {
					continue
				}
				switch mode {
				case "light":
					match = match || min(r, g, b) > 0xe000
				case "color":
					match = match || max(r, g, b)-min(r, g, b) > 0x1000
				default:
					match = match || max(r, g, b) < 0x1000
				}
			}
		}
		if !match {
			t.Errorf("no matching pixels for %q", mode)
		}
	}
}
