package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// BatteryText is what the low-battery bar says. It carries no percentage:
// a frame may not refresh for hours, and a number would go stale.
const BatteryText = "Battery Low"

// Design values at a 480px short side, matching the chyron's bar.
const (
	batteryBarHeight   = 30.0
	batteryFontSize    = 18.0
	batteryBaselineGap = 9.0
	batteryDesignSide  = 480.0
)

// batteryGeometry is the bar's rectangle for a screen of size, the font size
// of its text, and the text's baseline y, all relative to the screen's origin.
func batteryGeometry(size image.Point) (rect image.Rectangle, fontPx float64, baseline int) {
	k := float64(min(size.X, size.Y)) / batteryDesignSide
	h := int(math.Round(batteryBarHeight * k))
	return image.Rect(0, 0, size.X, h), batteryFontSize * k, h - int(math.Round(batteryBaselineGap*k))
}

// BatteryBarRect is the area the low-battery bar covers on a screen of size:
// the full width along the top.
func BatteryBarRect(size image.Point) image.Rectangle {
	r, _, _ := batteryGeometry(size)
	return r
}

// BatteryBar paints the low-battery bar across the top of the canvas: the
// palette's Alert color, with BatteryText centred in ink that reads on it.
func (c *Canvas) BatteryBar() {
	b := c.Img.Bounds()
	rect, px, baseline := batteryGeometry(b.Size())
	c.Rect(rect.Add(b.Min), c.Pal.Alert)
	face := Faces(px, true)
	defer face.Close()
	x := b.Min.X + (rect.Dx()-textWidth(face, BatteryText))/2
	c.Text(face, x, b.Min.Y+baseline, BatteryText, inkOn(c.Pal.Alert))
}

// BatteryBarRGBA paints the low-battery bar across the top of img in pure
// red, with BatteryText centred in white. img may be a sub-image.
func BatteryBarRGBA(img *image.RGBA) {
	b := img.Bounds()
	rect, px, baseline := batteryGeometry(b.Size())
	draw.Draw(img, rect.Add(b.Min), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	face := Faces(px, true)
	defer face.Close()
	d := font.Drawer{Dst: img, Src: image.White, Face: face}
	d.Dot = fixed.P(b.Min.X+(rect.Dx()-textWidth(face, BatteryText))/2, b.Min.Y+baseline)
	d.DrawString(BatteryText)
}
