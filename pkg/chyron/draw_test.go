package chyron

import (
	"bytes"
	"flag"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden images")

// grayImage returns a w×h image: rows above the bottom 30 are mid-grey, the
// bottom 30 rows are uniformly grey at luma l (0–1).
func grayImage(w, h int, l float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	v := uint8(l*255 + 0.5)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{128, 128, 128, 255}
			if y >= h-30 {
				c = color.RGBA{v, v, v, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestDrawBarShade(t *testing.T) {
	t.Parallel()
	label := Label{Date: "December 2025"}
	tests := []struct {
		name  string
		luma  float64
		light bool
	}{
		{"just below threshold is dark", 0.57, false},
		{"just above threshold is light", 0.59, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			img := grayImage(800, 480, tt.luma)
			before := img.RGBAAt(2, 479)
			Draw(img, label)
			after := img.RGBAAt(2, 479) // far from the right-aligned text
			if tt.light && after.R <= before.R {
				t.Errorf("want lightened bar, %v -> %v", before, after)
			}
			if !tt.light && after.R >= before.R {
				t.Errorf("want darkened bar, %v -> %v", before, after)
			}
		})
	}
}

func TestDrawEmptyLabelUntouched(t *testing.T) {
	t.Parallel()
	img := grayImage(800, 480, 0.3)
	want := bytes.Clone(img.Pix)
	Draw(img, Label{})
	if !bytes.Equal(img.Pix, want) {
		t.Error("empty label changed the image")
	}
}

func TestDrawBarGeometry(t *testing.T) {
	t.Parallel()
	for _, size := range []image.Point{{800, 480}, {480, 800}} {
		img := grayImage(size.X, size.Y, 0.3)
		orig := bytes.Clone(img.Pix)
		Draw(img, Label{Date: "December 2025"})
		changedRows := 0
		for y := 0; y < size.Y; y++ {
			row := img.Pix[y*img.Stride : y*img.Stride+size.X*4]
			if !bytes.Equal(row, orig[y*img.Stride:y*img.Stride+size.X*4]) {
				changedRows++
				if y < size.Y-30 {
					t.Errorf("%v: row %d above the bar changed", size, y)
				}
			}
		}
		if changedRows != 30 {
			t.Errorf("%v: %d rows changed, want 30", size, changedRows)
		}
	}
}

func TestStripLuma(t *testing.T) {
	t.Parallel()
	img := grayImage(100, 100, 0.5)
	got := stripLuma(img, 30)
	if got < 0.499 || got > 0.503 {
		t.Errorf("stripLuma = %v, want ~0.5", got)
	}
}

func gradient(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 255 / (w - 1)), uint8(y * 255 / (h - 1)), 160, 255})
		}
	}
	return img
}

func TestDrawGolden(t *testing.T) {
	label := Label{Date: "December 2025", Places: []string{"Lisbon, Portugal"}}
	for _, tt := range []struct {
		name string
		w, h int
	}{{"landscape-800x480", 800, 480}, {"portrait-480x800", 480, 800}} {
		t.Run(tt.name, func(t *testing.T) {
			img := gradient(tt.w, tt.h)
			Draw(img, label)
			golden(t, tt.name, img)
		})
	}
}

func golden(t *testing.T, name string, img *image.RGBA) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name+".png")
	if *update {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	want, err := png.Decode(f)
	_ = f.Close() // read-only
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if want.Bounds() != b {
		t.Fatalf("golden size %v, got %v", want.Bounds(), b)
	}
	diff := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r1, g1, b1, _ := img.At(x, y).RGBA()
			r2, g2, b2, _ := want.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 {
				diff++
			}
		}
	}
	if diff > 0 {
		t.Errorf("%d pixels differ from %s (run with -update to accept)", diff, path)
	}
}
