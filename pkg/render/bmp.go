package render

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"math"
)

// EncodeBMP24 writes img as an uncompressed 24-bit bottom-up BMP, the only
// BMP form the esp32-photoframe firmware reads.
func EncodeBMP24(w io.Writer, img image.Image) error {
	b := img.Bounds()
	width, height := b.Dx(), b.Dy()
	rowSize := (width*3 + 3) &^ 3
	dataSize := rowSize * height
	const headerSize = 14 + 40
	// The header stores the sizes as 32 bits; bigger can't be a BMP.
	if headerSize+dataSize > math.MaxUint32 {
		return fmt.Errorf("render: %dx%d image is too large for a BMP", width, height)
	}

	bw := bufio.NewWriter(w)
	le := binary.LittleEndian
	hdr := make([]byte, headerSize)
	copy(hdr, "BM")
	// The size check above keeps these in range.
	le.PutUint32(hdr[2:], uint32(headerSize+dataSize)) //nolint:gosec // range checked above
	le.PutUint32(hdr[10:], headerSize)
	le.PutUint32(hdr[14:], 40)
	le.PutUint32(hdr[18:], uint32(width))  //nolint:gosec // range checked above
	le.PutUint32(hdr[22:], uint32(height)) //nolint:gosec // range checked above; positive: bottom-up
	le.PutUint16(hdr[26:], 1)
	le.PutUint16(hdr[28:], 24)
	le.PutUint32(hdr[34:], uint32(dataSize)) //nolint:gosec // range checked above
	le.PutUint32(hdr[38:], 2835)             // 72 DPI
	le.PutUint32(hdr[42:], 2835)
	if _, err := bw.Write(hdr); err != nil {
		return err
	}
	row := make([]byte, rowSize)
	for y := b.Max.Y - 1; y >= b.Min.Y; y-- {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			i := (x - b.Min.X) * 3
			// RGBA's 16-bit channels shifted down by 8 always fit a byte.
			row[i], row[i+1], row[i+2] = byte(bl>>8), byte(g>>8), byte(r>>8) //nolint:gosec // see above
		}
		if _, err := bw.Write(row); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// ToNative turns a portrait image into the panel's landscape orientation by
// rotating it 90° clockwise. A landscape image is returned unchanged.
func ToNative(img *image.Paletted) *image.Paletted {
	b := img.Bounds()
	if b.Dx() >= b.Dy() {
		return img
	}
	out := image.NewPaletted(image.Rect(0, 0, b.Dy(), b.Dx()), img.Palette)
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.SetColorIndex(b.Dy()-1-y, x, img.ColorIndexAt(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}
