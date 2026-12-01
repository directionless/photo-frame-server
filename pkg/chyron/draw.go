package chyron

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"

	"github.com/directionless/photo-frame-server/pkg/render"
)

// Threshold is the mean luma (0-1) of the strip under the bar above which the
// bar is drawn light instead of dark.
const Threshold = 0.58

// Design values at a 480px short side; everything scales by min(w,h)/480.
const (
	barHeight   = 30.0
	fontSize    = 18.0
	padding     = 10.0
	baselineGap = 9.0
	designSide  = 480.0
)

// Draw paints a translucent bar along the bottom of img with the label's text
// right-aligned in it. It does nothing when the label is Empty. The bar is
// dark with white text, or light with black text when the photo underneath is
// bright.
func Draw(img *image.RGBA, l Label) {
	b := img.Bounds()
	DrawScaled(img, l, min(b.Dx(), b.Dy()))
}

// DrawScaled is Draw with the bar and text scaled for a screen whose short
// side is side pixels, rather than img's own. It suits painting onto a part
// of a larger image; img may be a sub-image with bounds away from the origin.
func DrawScaled(img *image.RGBA, l Label, side int) {
	if l.Empty() {
		return
	}
	b := img.Bounds()
	k := float64(side) / designSide
	barH := scaled(barHeight, k)
	pad := scaled(padding, k)

	face := render.Faces(fontSize*k, true)
	defer face.Close()
	text := l.Fit(face, b.Dx()-2*pad)
	if text == "" {
		return // too narrow for anything: no empty bar
	}

	bar, ink := color.NRGBA{0, 0, 0, 150}, color.NRGBA{255, 255, 255, 255}
	if stripLuma(img, barH) > Threshold {
		bar, ink = color.NRGBA{255, 255, 255, 170}, color.NRGBA{0, 0, 0, 255}
	}
	rect := image.Rect(b.Min.X, b.Max.Y-barH, b.Max.X, b.Max.Y).Intersect(b)
	draw.Draw(img, rect, image.NewUniform(bar), image.Point{}, draw.Over)

	d := font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(ink),
		Face: face,
	}
	w := d.MeasureString(text).Ceil()
	d.Dot = fixed.P(b.Max.X-pad-w, b.Max.Y-scaled(baselineGap, k))
	d.DrawString(text)
}

func scaled(v, k float64) int { return int(math.Round(v * k)) }

// stripLuma is the mean Rec. 709 luma (0-1, no gamma) of the bottom barH rows.
func stripLuma(img *image.RGBA, barH int) float64 {
	b := img.Bounds()
	y0 := max(b.Min.Y, b.Max.Y-barH)
	var sum float64
	n := 0
	for y := y0; y < b.Max.Y; y++ {
		row := img.Pix[(y-b.Min.Y)*img.Stride:]
		for x := 0; x < b.Dx(); x++ {
			p := row[x*4:]
			sum += 0.2126*float64(p[0]) + 0.7152*float64(p[1]) + 0.0722*float64(p[2])
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n) / 255
}
