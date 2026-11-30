package photos

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // register PNG decoding
	"io"
	"os"

	"golang.org/x/image/draw"
)

// Load decodes a JPEG or PNG and applies its EXIF orientation.
func Load(path string) (image.Image, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return orient(img, Orientation(bytes.NewReader(b))), nil
}

// orient returns img as it should be displayed for EXIF orientation o.
func orient(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			dst.Set(x, y, img.At(b.Min.X+sx, b.Min.Y+sy))
		}
	}
	return dst
}

// Fit scales img to cover size and crops the overflow evenly from both sides.
func Fit(img image.Image, size image.Point) image.Image {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rectangle{Max: size})
	if b.Empty() {
		return dst
	}
	// Source rectangle with the destination's aspect ratio, centered.
	sw, sh := b.Dx(), b.Dy()
	if sw*size.Y > sh*size.X { // source is wider: crop the sides
		sw = sh * size.X / size.Y
	} else {
		sh = sw * size.Y / size.X
	}
	x0 := b.Min.X + (b.Dx()-sw)/2
	y0 := b.Min.Y + (b.Dy()-sh)/2
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, image.Rect(x0, y0, x0+sw, y0+sh), draw.Src, nil)
	return dst
}

// EncodeJPEG writes img as a quality-90 JPEG.
func EncodeJPEG(w io.Writer, img image.Image) error {
	return jpeg.Encode(w, img, &jpeg.Options{Quality: 90})
}
