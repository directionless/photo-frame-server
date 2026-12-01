package render

import (
	"image"
	"strings"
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

// DottedLine draws every other pixel of row y from x0 up to x1 in black:
// the panels have no grey, and at their resolution this reads as one.
func (c *Canvas) DottedLine(x0, x1, y int) {
	for x := x0; x < x1; x += 2 {
		if (image.Point{x, y}).In(c.Img.Bounds()) {
			c.Img.SetColorIndex(x, y, Black)
		}
	}
}

// Shade tints r with one pixel of t.Color in every t.Every×t.Every block,
// a light shade of a color the panel can only show at full strength. Draw
// it before what goes on top.
func (c *Canvas) Shade(r image.Rectangle, t Tint) {
	r = r.Intersect(c.Img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if x%t.Every == 0 && y%t.Every == 0 {
				c.Img.SetColorIndex(x, y, t.Color)
			}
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
	c.drawText(face, x, y, FitText(face, s, maxW), idx, clip)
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

// FitText shortens s with a trailing "…" until it is at most maxW wide.
func FitText(face font.Face, s string, maxW int) string {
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

// wrapText breaks s at spaces into at most maxLines lines, each at most maxW
// wide. Text left over for the last line is shortened with "…", as is a
// word too long for a line by itself. It returns at least one line.
func wrapText(face font.Face, s string, maxW, maxLines int) []string {
	words := strings.Fields(s)
	var out []string
	for len(out) < maxLines-1 && len(words) > 0 && textWidth(face, words[0]) <= maxW {
		n := 1
		for n < len(words) && textWidth(face, strings.Join(words[:n+1], " ")) <= maxW {
			n++
		}
		out = append(out, strings.Join(words[:n], " "))
		words = words[n:]
	}
	if len(words) > 0 || len(out) == 0 {
		out = append(out, FitText(face, strings.Join(words, " "), maxW))
	}
	return out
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
