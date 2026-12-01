package photos

import (
	"image"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name  string
		photo image.Point // sized for a landscape frame
		want  Class
	}{
		{"fits 1260x1000", image.Pt(1260, 1000), Fits},
		{"too wide 1240x1000", image.Pt(1240, 1000), Neither},
		{"other orientation 790x1000", image.Pt(790, 1000), OtherOrientation},
		{"too narrow 810x1000", image.Pt(810, 1000), Neither},
		{"square", image.Pt(1000, 1000), Neither},
		{"panorama fits 2220x1000", image.Pt(2220, 1000), Fits},
		{"panorama too wide 2240x1000", image.Pt(2240, 1000), Neither},
		{"16:9", image.Pt(1920, 1080), Fits},
		{"unknown size", image.Pt(0, 0), Fits},
	}
	for _, frame := range []image.Point{image.Pt(800, 480), image.Pt(480, 800)} {
		for _, c := range cases {
			photo := c.photo
			if frame.X < frame.Y {
				// A portrait frame sees the transposed photos the same way.
				photo = image.Pt(photo.Y, photo.X)
			}
			if got := Classify(photo, frame); got != c.want {
				t.Errorf("%s: Classify(%v, %v) = %v, want %v", c.name, photo, frame, got, c.want)
			}
		}
	}
}
