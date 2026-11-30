package render

import (
	"image"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Canvas is a paletted image being drawn on.
type Canvas struct {
	Img *image.Paletted
	Pal Palette
}

// NewCanvas returns a canvas of the given size, filled white.
func NewCanvas(size image.Point, pal Palette) *Canvas {
	img := image.NewPaletted(image.Rectangle{Max: size}, pal.Colors)
	for i := range img.Pix {
		img.Pix[i] = White
	}
	return &Canvas{Img: img, Pal: pal}
}

// Rect fills r with a palette color.
func (c *Canvas) Rect(r image.Rectangle, idx uint8) {
	r = r.Intersect(c.Img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c.Img.SetColorIndex(x, y, idx)
		}
	}
}

// Text draws s with its baseline at y, starting at x, without anti-aliasing:
// a pixel is set when the glyph covers at least half of it. It returns the
// advance width.
func (c *Canvas) Text(face font.Face, x, y int, s string, idx uint8) int {
	return c.drawText(face, x, y, s, idx, c.Img.Bounds())
}

// TextFit draws s like Text, shortened with "…" to fit in maxW pixels.
func (c *Canvas) TextFit(face font.Face, x, y, maxW int, s string, idx uint8) {
	clip := image.Rect(x, c.Img.Bounds().Min.Y, x+maxW, c.Img.Bounds().Max.Y)
	c.drawText(face, x, y, fitText(face, s, maxW), idx, clip)
}

func (c *Canvas) drawText(face font.Face, x, y int, s string, idx uint8, clip image.Rectangle) int {
	bounds, adv := font.BoundString(face, s)
	r := image.Rect(x+bounds.Min.X.Floor(), y+bounds.Min.Y.Floor(), x+bounds.Max.X.Ceil(), y+bounds.Max.Y.Ceil()).
		Intersect(clip).Intersect(c.Img.Bounds())
	if !r.Empty() {
		mask := image.NewAlpha(r)
		d := font.Drawer{Dst: mask, Src: image.Opaque, Face: face, Dot: fixed.P(x, y)}
		d.DrawString(s)
		for py := r.Min.Y; py < r.Max.Y; py++ {
			for px := r.Min.X; px < r.Max.X; px++ {
				if mask.AlphaAt(px, py).A >= 128 {
					c.Img.SetColorIndex(px, py, idx)
				}
			}
		}
	}
	return adv.Ceil()
}

func textWidth(face font.Face, s string) int {
	return font.MeasureString(face, s).Ceil()
}

// fitText shortens s with a trailing "…" until it is at most maxW wide.
func fitText(face font.Face, s string, maxW int) string {
	if textWidth(face, s) <= maxW {
		return s
	}
	r := []rune(s)
	for len(r) > 0 {
		r = r[:len(r)-1]
		if t := string(r) + "…"; textWidth(face, t) <= maxW {
			return t
		}
	}
	return ""
}

var fonts = sync.OnceValue(func() [2]*opentype.Font {
	reg, err := opentype.Parse(goregular.TTF)
	if err != nil {
		panic(err)
	}
	bold, err := opentype.Parse(gobold.TTF)
	if err != nil {
		panic(err)
	}
	return [2]*opentype.Font{reg, bold}
})

// Faces returns a Go font face of the given pixel size. Faces are not safe
// for concurrent use, so each call returns a new one; the parsed fonts are
// shared.
func Faces(sizePx float64, bold bool) font.Face {
	f := fonts()[0]
	if bold {
		f = fonts()[1]
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: sizePx, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err) // only fails on invalid options
	}
	return face
}
