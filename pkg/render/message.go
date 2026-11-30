package render

import (
	"image"

	"golang.org/x/image/font"
)

// Message is a screen with a centered title and a smaller detail line, for
// conditions like an empty photo folder.
func Message(size image.Point, pal Palette, title, detail string) *image.Paletted {
	c := NewCanvas(size, pal)
	margin := size.X / 10
	maxW := size.X - 2*margin
	tf, df := Faces(48, true), Faces(28, false)
	mid := size.Y / 2
	c.centered(tf, mid-10, maxW, title, Black)
	if detail != "" {
		c.centered(df, mid+40, maxW, detail, Black)
	}
	return c.Img
}

func (c *Canvas) centered(face font.Face, y, maxW int, s string, idx uint8) {
	s = fitText(face, s, maxW)
	x := (c.Img.Bounds().Dx() - textWidth(face, s)) / 2
	c.Text(face, x, y, s, idx)
}
