package photos

import (
	"image"
	"image/jpeg"
	_ "image/png" // register PNG decoding
	"io"
)

// EncodeJPEG writes img as a quality-90 JPEG.
func EncodeJPEG(w io.Writer, img image.Image) error {
	return jpeg.Encode(w, img, &jpeg.Options{Quality: 90})
}
