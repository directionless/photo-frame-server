package render

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func TestBatteryBarRect(t *testing.T) {
	for _, c := range []struct {
		size image.Point
		h    int
	}{
		{image.Pt(800, 480), 30},
		{image.Pt(480, 800), 30},
		{image.Pt(1600, 960), 60},
	} {
		want := image.Rect(0, 0, c.size.X, c.h)
		if got := BatteryBarRect(c.size); got != want {
			t.Errorf("BatteryBarRect(%v) = %v, want %v", c.size, got, want)
		}
	}
}

// hasIndex reports whether any pixel of img inside r has index idx.
func hasIndex(img *image.Paletted, r image.Rectangle, idx uint8) bool {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if img.ColorIndexAt(x, y) == idx {
				return true
			}
		}
	}
	return false
}

func TestCanvasBatteryBarSpectra(t *testing.T) {
	c := NewCanvas(image.Pt(800, 480), Spectra6)
	c.BatteryBar()
	for _, p := range []image.Point{{2, 2}, {797, 27}} {
		if got := c.Img.ColorIndexAt(p.X, p.Y); got != Red {
			t.Errorf("at %v index %d, want red", p, got)
		}
	}
	if got := c.Img.ColorIndexAt(2, 31); got != White {
		t.Errorf("below the bar index %d, want white", got)
	}
	if !hasIndex(c.Img, image.Rect(266, 0, 534, 30), White) {
		t.Error("no white text in the middle of the bar")
	}
}

func TestCanvasBatteryBarMono(t *testing.T) {
	c := NewCanvas(image.Pt(800, 480), Mono)
	c.BatteryBar()
	if got := c.Img.ColorIndexAt(2, 2); got != Black {
		t.Errorf("bar index %d, want black", got)
	}
	if !hasIndex(c.Img, image.Rect(266, 0, 534, 30), White) {
		t.Error("no white text in the middle of the bar")
	}
}

func greyRGBA(r image.Rectangle) *image.RGBA {
	img := image.NewRGBA(r)
	draw.Draw(img, r, image.NewUniform(color.RGBA{128, 128, 128, 255}), image.Point{}, draw.Src)
	return img
}

func hasWhite(img *image.RGBA, r image.Rectangle) bool {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if c := img.RGBAAt(x, y); c.R > 240 && c.G > 240 && c.B > 240 {
				return true
			}
		}
	}
	return false
}

func TestBatteryBarRGBA(t *testing.T) {
	img := greyRGBA(image.Rect(0, 0, 800, 480))
	BatteryBarRGBA(img)
	if got := img.RGBAAt(2, 2); got != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("bar = %v, want red", got)
	}
	if got := img.RGBAAt(2, 31); got != (color.RGBA{128, 128, 128, 255}) {
		t.Errorf("below the bar = %v, want grey", got)
	}
	if !hasWhite(img, image.Rect(266, 0, 534, 30)) {
		t.Error("no white text in the middle of the bar")
	}
}

func TestBatteryBarRGBASubImage(t *testing.T) {
	full := greyRGBA(image.Rect(0, 0, 800, 580))
	sub := full.SubImage(image.Rect(0, 100, 800, 580)).(*image.RGBA)
	BatteryBarRGBA(sub)
	if got := full.RGBAAt(2, 102); got != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("bar = %v, want red", got)
	}
	if got := full.RGBAAt(2, 2); got != (color.RGBA{128, 128, 128, 255}) {
		t.Errorf("above the sub-image = %v, want grey", got)
	}
}
