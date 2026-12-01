package photos

import "image"

// Class says how well a photo's shape suits a frame.
type Class uint8

const (
	// Fits means the photo suits the frame's orientation: matching its shape
	// to the frame's loses little of it. It is the zero value, and the class
	// of a photo of unknown size.
	Fits Class = iota
	// OtherOrientation means the photo would fit the frame turned the other
	// way.
	OtherOrientation
	// Neither means the photo suits the frame in neither orientation.
	Neither
)

// FitLoss is the most that a photo's aspect ratio may differ from a frame's,
// as 1 - min/max of the two ratios, for the photo to count as fitting.
const FitLoss = 0.25

// Classify reports how well a photo of the given displayed size suits a frame
// of the given size. A zero dimension on either axis counts as Fits.
func Classify(photo, frame image.Point) Class {
	if photo.X <= 0 || photo.Y <= 0 || frame.X <= 0 || frame.Y <= 0 {
		return Fits
	}
	a := float64(photo.X) / float64(photo.Y)
	f := float64(frame.X) / float64(frame.Y)
	switch {
	case shapeLoss(a, f) <= FitLoss:
		return Fits
	case shapeLoss(a, 1/f) <= FitLoss:
		return OtherOrientation
	}
	return Neither
}

// shapeLoss is 1 - min(x, y)/max(x, y).
func shapeLoss(x, y float64) float64 {
	if x > y {
		x, y = y, x
	}
	return 1 - x/y
}
