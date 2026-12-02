package photos

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"runtime"

	"golang.org/x/image/draw"
)

// headerPeek is how much of a photo Prepare buffers to read its size and
// orientation before the full decode.
const headerPeek = 256 << 10

// maxPixels skips photos too large to decode safely in a small pod.
var maxPixels = 64_000_000

// renderSlot lets one photo decode at a time: a full-size decode is the
// biggest allocation the server makes.
var renderSlot = make(chan struct{}, 1)

// Prepare reads a photo from r and returns it at exactly size, cropped to cover,
// with its EXIF orientation applied, and the photo's EXIF metadata. It decodes once at full size, shrinks
// cheaply to about twice the target, resizes well from there, and rotates
// only the small result.
func Prepare(r io.Reader, size image.Point) (*image.RGBA, Meta, error) {
	return decodeWith(r, func(img image.Image, o int) *image.RGBA {
		target := size
		if o >= 5 { // rotated 90°: scale to the swapped size, rotate after
			target = image.Pt(size.Y, size.X)
		}
		out := scaleTo(img, coverRect(img.Bounds(), target), target)
		return orientRGBA(out, o)
	})
}

// PrepareContain reads a photo from r and returns an image of exactly size
// with the whole photo, its EXIF orientation applied, scaled to fit inside and
// centred on white, along with the photo's EXIF metadata. It shares Prepare's
// header, size-limit and decode handling.
func PrepareContain(r io.Reader, size image.Point) (*image.RGBA, Meta, error) {
	return decodeWith(r, func(img image.Image, o int) *image.RGBA {
		b := img.Bounds()
		w, h := b.Dx(), b.Dy()
		if o >= 5 { // displayed with width and height swapped
			w, h = h, w
		}
		fw, fh := size.X, size.Y
		if w*size.Y > h*size.X { // wider than the frame: fit the width
			fh = max(1, min(size.Y, (h*size.X+w/2)/w))
		} else {
			fw = max(1, min(size.X, (w*size.Y+h/2)/h))
		}
		target := image.Pt(fw, fh)
		if o >= 5 {
			target = image.Pt(fh, fw)
		}
		photo := orientRGBA(scaleTo(img, b, target), o)

		out := image.NewRGBA(image.Rectangle{Max: size})
		draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		at := image.Pt((size.X-fw)/2, (size.Y-fh)/2)
		draw.Draw(out, image.Rectangle{Min: at, Max: at.Add(image.Pt(fw, fh))}, photo, photo.Bounds().Min, draw.Src)
		return out
	})
}

// decodeWith peeks r's header, enforces the pixel limit, holds the render slot
// while it decodes the photo, and has render turn the decoded image and its
// EXIF orientation into the result.
func decodeWith(r io.Reader, render func(img image.Image, orientation int) *image.RGBA) (*image.RGBA, Meta, error) {
	br := bufio.NewReaderSize(r, headerPeek)
	head, err := br.Peek(headerPeek)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
		return nil, Meta{}, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil {
		if len(head) == headerPeek {
			return nil, Meta{}, errors.New("image size header not within the first 256 KB")
		}
		return nil, Meta{}, fmt.Errorf("decode: %w", err)
	}
	if cfg.Width*cfg.Height > maxPixels {
		return nil, Meta{}, fmt.Errorf("%d×%d is over the %d MP limit", cfg.Width, cfg.Height, maxPixels/1_000_000)
	}
	meta := ReadMeta(head)

	renderSlot <- struct{}{}
	defer func() { <-renderSlot }()
	// Collect the last photo's full-size decode before allocating this one.
	// Right after a decode, Go counts that image as live, so the next GC isn't
	// due until the heap doubles; without this, back-to-back photos (a wake's
	// render and then its prefetch) each take fresh memory from the OS, and
	// the peak is two photos rather than one. A GC on a heap this small costs
	// a few milliseconds.
	runtime.GC()
	img, _, err := image.Decode(br)
	if err != nil {
		return nil, Meta{}, fmt.Errorf("decode: %w", err)
	}
	return render(img, meta.Orientation), meta, nil
}

// scaleTo resizes the src part of img to a new image of size target: cheaply to
// about twice the target first when src is much larger, then well.
func scaleTo(img image.Image, src image.Rectangle, target image.Point) *image.RGBA {
	if src.Dx() > 2*target.X && src.Dy() > 2*target.Y {
		mid := image.NewRGBA(image.Rect(0, 0, 2*target.X, 2*target.Y))
		draw.ApproxBiLinear.Scale(mid, mid.Bounds(), img, src, draw.Src, nil)
		img, src = mid, mid.Bounds()
	}
	out := image.NewRGBA(image.Rectangle{Max: target})
	draw.CatmullRom.Scale(out, out.Bounds(), img, src, draw.Src, nil)
	return out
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
