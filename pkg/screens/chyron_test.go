package screens

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"io"
	"testing"
	"time"

	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
)

// ifd is one entry of a test EXIF IFD: a value, or a sub-IFD it points to.
type ifd struct {
	tag, typ uint16
	count    uint32
	val      []byte
	sub      []ifd
}

func asciiTag(tag uint16, s string) ifd {
	return ifd{tag: tag, typ: 2, count: uint32(len(s) + 1), val: append([]byte(s), 0)}
}

func ratTag(tag uint16, nd ...uint32) ifd {
	b := make([]byte, 4*len(nd))
	for i, v := range nd {
		binary.LittleEndian.PutUint32(b[i*4:], v)
	}
	return ifd{tag: tag, typ: 5, count: uint32(len(nd) / 2), val: b}
}

// tiffOf lays out a little-endian TIFF whose first IFD is ifd0.
func tiffOf(ifd0 []ifd) []byte {
	o := binary.LittleEndian
	t := []byte("II\x2a\x00\x00\x00\x00\x00")
	var write func(es []ifd) uint32
	write = func(es []ifd) uint32 {
		off := len(t)
		t = append(t, make([]byte, 2+12*len(es)+4)...)
		o.PutUint16(t[off:], uint16(len(es)))
		for i, e := range es {
			p := off + 2 + 12*i
			typ, count, val := e.typ, e.count, e.val
			if e.sub != nil {
				typ, count, val = 4, 1, make([]byte, 4)
				o.PutUint32(val, write(e.sub))
			}
			o.PutUint16(t[p:], e.tag)
			o.PutUint16(t[p+2:], typ)
			o.PutUint32(t[p+4:], count)
			if len(val) <= 4 {
				copy(t[p+8:], val)
				continue
			}
			o.PutUint32(t[p+8:], uint32(len(t)))
			t = append(t, val...)
			if len(t)%2 == 1 {
				t = append(t, 0)
			}
		}
		return uint32(off)
	}
	first := write(ifd0)
	o.PutUint32(t[4:], first)
	return t
}

// exifPhoto is a JPEG carrying the given capture date ("" for none) and, when
// withGPS, a position in lower Manhattan.
func exifPhoto(t *testing.T, date string, withGPS bool) []byte {
	t.Helper()
	var ifd0 []ifd
	if date != "" {
		ifd0 = append(ifd0, ifd{tag: 0x8769, sub: []ifd{asciiTag(0x9003, date)}})
	}
	if withGPS {
		ifd0 = append(ifd0, ifd{tag: 0x8825, sub: []ifd{
			asciiTag(1, "N"), ratTag(2, 40, 1, 42, 1, 0, 1),
			asciiTag(3, "W"), ratTag(4, 74, 1, 0, 1, 0, 1),
		}})
	}
	b := jpegBytes(t, 120, 90)
	if ifd0 == nil {
		return b
	}
	payload := append([]byte("Exif\x00\x00"), tiffOf(ifd0)...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	out := append([]byte{}, b[:2]...)
	out = append(out, seg...)
	out = append(out, payload...)
	return append(out, b[2:]...)
}

// bytesSource serves one body for its one photo.
type bytesSource struct {
	body []byte
	p    photos.Photo
}

func newBytesSource(body []byte, taken time.Time) *bytesSource {
	s := &bytesSource{body: body}
	s.p = photos.Photo{Source: s, Name: "a.jpg", Fingerprint: "fp", Taken: taken}
	return s
}

func (*bytesSource) String() string { return "bytes" }
func (s *bytesSource) List(context.Context) ([]photos.Photo, error) {
	return []photos.Photo{s.p}, nil
}
func (s *bytesSource) Open(context.Context, photos.Photo) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s.body)), nil
}

// hasBar reports whether the bottom-left corner is darker than the same spot
// at the top, which on a flat grey photo means a dark bar was drawn.
func hasBar(t *testing.T, out Output) bool {
	t.Helper()
	img := decodeJPEG(t, out.Body)
	b := img.Bounds()
	lum := func(y int) uint32 { r, g, bl, _ := img.At(b.Min.X+2, y).RGBA(); return r + g + bl }
	return lum(b.Max.Y-3) < lum(b.Min.Y+2)-3*0x1000
}

func renderChyron(t *testing.T, s *bytesSource, on bool) Output {
	t.Helper()
	f := newFrame(t, t.TempDir(), nil)
	f.Photos = photos.NewPool(s)
	f.Chyron, f.Country = on, "US"
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false)
	return out
}

func TestChyronDrawn(t *testing.T) {
	body := exifPhoto(t, "2025:12:29 13:47:16", true)
	if !hasBar(t, renderChyron(t, newBytesSource(body, time.Time{}), true)) {
		t.Error("chyron on, photo with date and place: no bar")
	}
	if hasBar(t, renderChyron(t, newBytesSource(body, time.Time{}), false)) {
		t.Error("chyron off: bar drawn")
	}
}

func TestChyronNothingToShow(t *testing.T) {
	if hasBar(t, renderChyron(t, newBytesSource(exifPhoto(t, "", false), time.Time{}), true)) {
		t.Error("photo without date or place got a bar")
	}
}

func TestChyronSourceDate(t *testing.T) {
	body := exifPhoto(t, "", false)
	taken := time.Date(2024, 7, 4, 12, 0, 0, 0, time.UTC)
	if !hasBar(t, renderChyron(t, newBytesSource(body, taken), true)) {
		t.Error("no EXIF date but Photo.Taken set: no bar")
	}
}

func TestCacheKeyOptions(t *testing.T) {
	p := photos.Photo{Fingerprint: "fp"}
	size := image.Pt(800, 480)
	key := func(chyron bool, country string) string {
		return cacheKey(p, size, (&Frame{Chyron: chyron, Country: country}).renderOptions())
	}
	if key(true, "US") == key(false, "US") {
		t.Error("chyron on and off share a key")
	}
	if key(true, "US") == key(true, "GB") {
		t.Error("two countries share a key with the chyron on")
	}
	if key(false, "US") != key(false, "GB") {
		t.Error("country changed the key with the chyron off")
	}
}

func TestCacheKeyNoSeparatorMimicry(t *testing.T) {
	size := image.Pt(800, 480)
	a := cacheKey(photos.Photo{Fingerprint: "a|b"}, size, "c")
	b := cacheKey(photos.Photo{Fingerprint: "a"}, size, "b|c")
	if a == b {
		t.Error("moving a | between fields kept the key")
	}
}
