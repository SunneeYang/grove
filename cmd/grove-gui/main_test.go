package main

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestTrayIcon(t *testing.T) {
	decoded, err := png.Decode(bytes.NewReader(trayIcon()))
	if err != nil {
		t.Fatal(err)
	}
	icon, ok := decoded.(*image.NRGBA)
	if !ok || icon.Bounds() != image.Rect(0, 0, 32, 32) {
		t.Fatalf("tray icon = %T %v, want 32×32 RGBA", decoded, decoded.Bounds())
	}
	for _, corner := range []image.Point{{X: 0, Y: 0}, {X: 31, Y: 0}, {X: 0, Y: 31}, {X: 31, Y: 31}} {
		if alpha := icon.NRGBAAt(corner.X, corner.Y).A; alpha != 0 {
			t.Errorf("corner %v alpha = %d, want 0", corner, alpha)
		}
	}

	// The canopies intersect this row in three separate runs above the trunks.
	var runs []int
	inRun := false
	for x := range 32 {
		filled := icon.NRGBAAt(x, 17).A >= 128
		if filled && !inRun {
			runs = append(runs, x)
		}
		inRun = filled
	}
	if len(runs) != 3 {
		t.Errorf("row 17 has canopy runs starting at %v, want three", runs)
	}
	for _, peak := range []struct{ x, top int }{{6, 11}, {16, 5}, {25, 9}} {
		y := 0
		for y < 32 && icon.NRGBAAt(peak.x, y).A < 128 {
			y++
		}
		if y != peak.top {
			t.Errorf("canopy peak at x=%d begins at y=%d, want %d", peak.x, y, peak.top)
		}
	}
	if icon.NRGBAAt(16, 11).A != 0 || icon.NRGBAAt(16, 16).A != 255 {
		t.Error("center canopy lacks the transparent HEAD cutout")
	}
	hasAntialiasing := false
	for y := range 32 {
		for x := range 32 {
			pixel := icon.NRGBAAt(x, y)
			if pixel.R != 0 || pixel.G != 0 || pixel.B != 0 {
				t.Fatalf("pixel (%d,%d) = %v, want black", x, y, pixel)
			}
			hasAntialiasing = hasAntialiasing || (pixel.A > 0 && pixel.A < 255)
		}
	}
	if !hasAntialiasing {
		t.Error("tray icon lacks antialiased edges")
	}
}
