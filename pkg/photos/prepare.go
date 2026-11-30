package photos

import (
	"bytes"
	"fmt"
	"image"
	"os"

	"golang.org/x/image/draw"
)

// maxPixels skips photos too large to decode safely in a small pod.
var maxPixels = 64_000_000

// renderSlot lets one photo decode at a time: a full-size decode is the
// biggest allocation the server makes.
var renderSlot = make(chan struct{}, 1)

// Prepare loads a photo and returns it at exactly size, cropped to cover,
// with its EXIF orientation applied. It decodes once at full size, shrinks
// cheaply to about twice the target, resizes well from there, and rotates
// only the small result.
func Prepare(path string, size image.Point) (image.Image, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if cfg.Width*cfg.Height > maxPixels {
		return nil, fmt.Errorf("%s is %d×%d, over the %d MP limit", path, cfg.Width, cfg.Height, maxPixels/1_000_000)
	}
	o := Orientation(bytes.NewReader(b))
	target := size
	if o >= 5 { // rotated 90°: scale to the swapped size, rotate after
		target = image.Pt(size.Y, size.X)
	}

	renderSlot <- struct{}{}
	defer func() { <-renderSlot }()
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	src := coverRect(img.Bounds(), target)
	if src.Dx() > 2*target.X && src.Dy() > 2*target.Y {
		mid := image.NewRGBA(image.Rect(0, 0, 2*target.X, 2*target.Y))
		draw.ApproxBiLinear.Scale(mid, mid.Bounds(), img, src, draw.Src, nil)
		img, src = mid, mid.Bounds()
	}
	out := image.NewRGBA(image.Rectangle{Max: target})
	draw.CatmullRom.Scale(out, out.Bounds(), img, src, draw.Src, nil)
	return orientRGBA(out, o), nil
}

// coverRect is the centered part of b with size's aspect ratio, at least one
// pixel in each direction.
func coverRect(b image.Rectangle, size image.Point) image.Rectangle {
	sw, sh := b.Dx(), b.Dy()
	if sw*size.Y > sh*size.X {
		sw = sh * size.X / size.Y
	} else {
		sh = sw * size.Y / size.X
	}
	sw, sh = max(sw, 1), max(sh, 1)
	x0 := b.Min.X + (b.Dx()-sw)/2
	y0 := b.Min.Y + (b.Dy()-sh)/2
	return image.Rect(x0, y0, x0+sw, y0+sh)
}

// orientRGBA applies EXIF orientation o to a small RGBA image.
func orientRGBA(img *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return img
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			sx, sy := sourcePixel(o, x, y, w, h)
			si, di := img.PixOffset(sx, sy), dst.PixOffset(x, y)
			copy(dst.Pix[di:di+4], img.Pix[si:si+4])
		}
	}
	return dst
}

// sourcePixel maps a displayed pixel back to the stored one for EXIF
// orientation o, for a stored image w×h.
func sourcePixel(o, x, y, w, h int) (int, int) {
	switch o {
	case 2:
		return w - 1 - x, y
	case 3:
		return w - 1 - x, h - 1 - y
	case 4:
		return x, h - 1 - y
	case 5:
		return y, x
	case 6:
		return y, h - 1 - x
	case 7:
		return w - 1 - y, h - 1 - x
	case 8:
		return w - 1 - y, x
	}
	return x, y
}
