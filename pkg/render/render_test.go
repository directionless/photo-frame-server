package render

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"strings"
	"testing"
)

func indexes(img *image.Paletted) map[uint8]int {
	n := map[uint8]int{}
	for _, p := range img.Pix {
		n[p]++
	}
	return n
}

func TestTextNoAntialias(t *testing.T) {
	c := NewCanvas(image.Pt(400, 100), Spectra6)
	w := c.Text(Faces(32, false), 10, 60, "Hello 12:30", Black)
	if w <= 0 {
		t.Errorf("width = %d", w)
	}
	n := indexes(c.Img)
	for idx := range n {
		if idx != Black && idx != White {
			t.Errorf("found palette index %d", idx)
		}
	}
	if n[Black] < 100 {
		t.Errorf("only %d black pixels", n[Black])
	}
}

func TestFitText(t *testing.T) {
	face := Faces(24, false)
	long := strings.Repeat("Dentist appointment ", 10)
	got := FitText(face, long, 300)
	if !strings.HasSuffix(got, "…") {
		t.Errorf("FitText = %q, want trailing …", got)
	}
	if w := textWidth(face, got); w > 300 {
		t.Errorf("fitted width %d > 300", w)
	}
	if short := FitText(face, "Lunch", 300); short != "Lunch" {
		t.Errorf("short text changed to %q", short)
	}
}

func TestTextFitTruncates(t *testing.T) {
	c := NewCanvas(image.Pt(800, 100), Spectra6)
	c.TextFit(Faces(24, false), 20, 60, 300, strings.Repeat("x", 200), Black)
	b := c.Img.Bounds()
	if indexes(c.Img)[Black] == 0 {
		t.Fatal("nothing drawn")
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := 20 + 300; x < b.Max.X; x++ {
			if c.Img.ColorIndexAt(x, y) != White {
				t.Fatalf("pixel set at (%d,%d), past x+300", x, y)
			}
		}
	}
}

func TestRect(t *testing.T) {
	c := NewCanvas(image.Pt(10, 10), Spectra6)
	c.Rect(image.Rect(2, 2, 4, 4), Red)
	if n := indexes(c.Img)[Red]; n != 4 {
		t.Errorf("%d red pixels, want 4", n)
	}
}

func TestEncodeBMP24(t *testing.T) {
	img := image.NewPaletted(image.Rect(0, 0, 3, 2), Spectra6.Colors)
	img.SetColorIndex(0, 1, Blue) // bottom-left
	img.SetColorIndex(1, 1, White)
	var buf bytes.Buffer
	if err := EncodeBMP24(&buf, img); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if string(b[0:2]) != "BM" {
		t.Fatalf("magic %q", b[0:2])
	}
	le := binary.LittleEndian
	if got := le.Uint16(b[28:]); got != 24 {
		t.Errorf("biBitCount = %d", got)
	}
	if got := int32(le.Uint32(b[18:])); got != 3 {
		t.Errorf("biWidth = %d", got)
	}
	if got := int32(le.Uint32(b[22:])); got != 2 {
		t.Errorf("biHeight = %d (want positive: bottom-up)", got)
	}
	if got := le.Uint32(b[2:]); got != 54+2*12 || len(b) != 54+2*12 {
		t.Errorf("file size header %d, len %d, want %d", got, len(b), 54+2*12)
	}
	if got := le.Uint32(b[10:]); got != 54 {
		t.Errorf("pixel offset = %d", got)
	}
	// First pixel in the data is the bottom-left one, BGR: blue = (255,0,0).
	if px := b[54:57]; !bytes.Equal(px, []byte{255, 0, 0}) {
		t.Errorf("first pixel BGR = %v, want [255 0 0]", px)
	}
	if px := b[57:60]; !bytes.Equal(px, []byte{255, 255, 255}) {
		t.Errorf("second pixel BGR = %v, want white", px)
	}
}

func TestToNative(t *testing.T) {
	img := image.NewPaletted(image.Rect(0, 0, 480, 800), Spectra6.Colors)
	for i := range img.Pix {
		img.Pix[i] = White
	}
	img.SetColorIndex(0, 0, Black)
	got := ToNative(img)
	if got.Bounds().Dx() != 800 || got.Bounds().Dy() != 480 {
		t.Fatalf("size %v", got.Bounds())
	}
	if got.ColorIndexAt(799, 0) != Black {
		t.Error("top-left pixel did not move to top-right")
	}
	if n := indexes(got)[Black]; n != 1 {
		t.Errorf("%d black pixels, want 1", n)
	}
	land := image.NewPaletted(image.Rect(0, 0, 800, 480), Spectra6.Colors)
	if ToNative(land) != land {
		t.Error("landscape image was not returned as-is")
	}
}

func TestMessage(t *testing.T) {
	img := Message(image.Pt(800, 480), Mono, "No photos", "family")
	if img.Bounds().Dx() != 800 || img.Bounds().Dy() != 480 {
		t.Fatalf("size %v", img.Bounds())
	}
	n := indexes(img)
	for idx := range n {
		if idx > 1 {
			t.Errorf("index %d in mono image", idx)
		}
	}
	if n[Black] == 0 {
		t.Error("nothing drawn")
	}
	if _, ok := img.Palette[0].(color.RGBA); !ok {
		t.Error("palette not RGBA")
	}
}

// hugeImage claims bounds too big for a BMP's 32-bit sizes; its pixels are
// never read.
type hugeImage struct{ image.Image }

func (hugeImage) Bounds() image.Rectangle { return image.Rect(0, 0, 70_000, 70_000) }

func TestEncodeBMP24TooLarge(t *testing.T) {
	var buf bytes.Buffer
	if err := EncodeBMP24(&buf, hugeImage{}); err == nil {
		t.Fatal("no error for an image over the BMP size limit")
	}
	if buf.Len() != 0 {
		t.Errorf("wrote %d bytes before failing", buf.Len())
	}
}
