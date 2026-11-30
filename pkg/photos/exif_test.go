package photos

import (
	"bytes"
	"encoding/binary"
	"image"
	"math"
	"testing"
	"time"
)

// ifdEntry is one entry of a test IFD: a value, or a sub-IFD it points to.
type ifdEntry struct {
	tag, typ uint16
	count    uint32
	val      []byte
	sub      []ifdEntry
}

func ascii(tag uint16, s string) ifdEntry {
	return ifdEntry{tag: tag, typ: 2, count: uint32(len(s) + 1), val: append([]byte(s), 0)}
}

func short(tag, v uint16, order binary.ByteOrder) ifdEntry {
	b := make([]byte, 2)
	order.PutUint16(b, v)
	return ifdEntry{tag: tag, typ: 3, count: 1, val: b}
}

// rationals encodes num/den pairs as a RATIONAL entry.
func rationals(tag uint16, order binary.ByteOrder, nd ...uint32) ifdEntry {
	b := make([]byte, 4*len(nd))
	for i, v := range nd {
		order.PutUint32(b[i*4:], v)
	}
	return ifdEntry{tag: tag, typ: 5, count: uint32(len(nd) / 2), val: b}
}

// buildTIFF lays out a TIFF with ifd0 as its first IFD.
func buildTIFF(order binary.ByteOrder, ifd0 []ifdEntry) []byte {
	t := make([]byte, 8)
	if order == binary.LittleEndian {
		copy(t, "II")
	} else {
		copy(t, "MM")
	}
	order.PutUint16(t[2:], 42)
	var write func(es []ifdEntry) uint32
	write = func(es []ifdEntry) uint32 {
		off := len(t)
		t = append(t, make([]byte, 2+12*len(es)+4)...)
		order.PutUint16(t[off:], uint16(len(es)))
		for i, e := range es {
			p := off + 2 + 12*i
			typ, count, val := e.typ, e.count, e.val
			if e.sub != nil {
				typ, count = 4, 1
				val = make([]byte, 4)
				order.PutUint32(val, write(e.sub))
			}
			order.PutUint16(t[p:], e.tag)
			order.PutUint16(t[p+2:], typ)
			order.PutUint32(t[p+4:], count)
			if len(val) <= 4 {
				copy(t[p+8:], val)
			} else {
				order.PutUint32(t[p+8:], uint32(len(t)))
				t = append(t, val...)
				if len(t)%2 == 1 {
					t = append(t, 0)
				}
			}
		}
		return uint32(off)
	}
	first := write(ifd0)
	order.PutUint32(t[4:], first)
	return t
}

// jpegWithTIFF returns a small JPEG with tiff as its EXIF.
func jpegWithTIFF(t *testing.T, tiff []byte) []byte {
	t.Helper()
	b := jpegWithOrientation(t, 4, 4, 0, nil)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	out := append([]byte{}, b[:2]...)
	out = append(out, seg...)
	out = append(out, payload...)
	return append(out, b[2:]...)
}

func exifJPEG(t *testing.T, order binary.ByteOrder, orient uint16, exif, gps []ifdEntry) []byte {
	ifd0 := []ifdEntry{short(0x0112, orient, order)}
	if exif != nil {
		ifd0 = append(ifd0, ifdEntry{tag: 0x8769, sub: exif})
	}
	if gps != nil {
		ifd0 = append(ifd0, ifdEntry{tag: 0x8825, sub: gps})
	}
	return jpegWithTIFF(t, buildTIFF(order, ifd0))
}

var orders = map[string]binary.ByteOrder{"little": binary.LittleEndian, "big": binary.BigEndian}

func TestMetaTaken(t *testing.T) {
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			j := exifJPEG(t, order, 6, []ifdEntry{ascii(0x9003, "2025:12:29 13:47:16"), ascii(0x9011, "+01:00")}, nil)
			m := ReadMeta(j)
			if m.Orientation != 6 {
				t.Errorf("orientation %d, want 6", m.Orientation)
			}
			if y, mo, d := m.Taken.Date(); y != 2025 || mo != time.December || d != 29 {
				t.Errorf("Taken = %v", m.Taken)
			}
			if _, off := m.Taken.Zone(); off != 3600 {
				t.Errorf("offset %d, want 3600", off)
			}
			if h := m.Taken.Hour(); h != 13 {
				t.Errorf("hour %d, want 13", h)
			}

			j = exifJPEG(t, order, 1, []ifdEntry{ascii(0x9003, "2025:12:29 13:47:16")}, nil)
			want := time.Date(2025, 12, 29, 13, 47, 16, 0, time.UTC)
			if got := ReadMeta(j).Taken; !got.Equal(want) {
				t.Errorf("without offset Taken = %v, want %v", got, want)
			}
		})
	}
}

func TestMetaTakenBogus(t *testing.T) {
	for _, s := range []string{"0000:00:00 00:00:00", "0000:01:01 00:00:00", "1899:12:31 23:59:59", "", "2025:12:29", "garbage", "2025:13:40 25:61:61"} {
		j := exifJPEG(t, binary.LittleEndian, 1, []ifdEntry{ascii(0x9003, s)}, nil)
		if got := ReadMeta(j).Taken; !got.IsZero() {
			t.Errorf("%q: Taken = %v, want zero", s, got)
		}
	}
}

func gpsEntries(order binary.ByteOrder, latRef string, lat [6]uint32, lonRef string, lon [6]uint32) []ifdEntry {
	return []ifdEntry{
		ascii(1, latRef), rationals(2, order, lat[:]...),
		ascii(3, lonRef), rationals(4, order, lon[:]...),
	}
}

func TestMetaGPS(t *testing.T) {
	lat := [6]uint32{38, 1, 42, 1, 4666, 100}
	lon := [6]uint32{9, 1, 8, 1, 143, 100}
	cases := []struct {
		latRef, lonRef string
		lat, lon       float64
	}{
		{"N", "E", 38.7130, 9.1337},
		{"N", "W", 38.7130, -9.1337},
		{"S", "E", -38.7130, 9.1337},
		{"S", "W", -38.7130, -9.1337},
	}
	for name, order := range orders {
		for _, c := range cases {
			j := exifJPEG(t, order, 1, nil, gpsEntries(order, c.latRef, lat, c.lonRef, lon))
			g := ReadMeta(j).GPS
			if g == nil {
				t.Errorf("%s %s%s: nil GPS", name, c.latRef, c.lonRef)
				continue
			}
			if math.Abs(g.Lat-c.lat) > 1e-4 || math.Abs(g.Lon-c.lon) > 1e-4 {
				t.Errorf("%s %s%s: %+v, want %v, %v", name, c.latRef, c.lonRef, *g, c.lat, c.lon)
			}
		}
	}
}

func TestMetaGPSRejects(t *testing.T) {
	le := binary.LittleEndian
	ok := [6]uint32{10, 1, 0, 1, 0, 1}
	zero := [6]uint32{}
	zero[1], zero[3], zero[5] = 1, 1, 1
	badDen := ok
	badDen[3] = 0
	big := [6]uint32{91, 1, 0, 1, 0, 1}
	cases := map[string][]ifdEntry{
		"zero zero":    gpsEntries(le, "N", zero, "E", zero),
		"zero den":     gpsEntries(le, "N", badDen, "E", ok),
		"lat 91":       gpsEntries(le, "N", big, "E", ok),
		"lon 181":      gpsEntries(le, "N", ok, "E", [6]uint32{181, 1, 0, 1, 0, 1}),
		"missing ref":  {rationals(2, le, ok[:]...), ascii(3, "E"), rationals(4, le, ok[:]...)},
		"bad ref":      gpsEntries(le, "X", ok, "E", ok),
		"missing lon":  {ascii(1, "N"), rationals(2, le, ok[:]...)},
		"wrong count":  {ascii(1, "N"), rationals(2, le, 1, 1), ascii(3, "E"), rationals(4, le, ok[:]...)},
		"empty":        {},
		"short rating": {ascii(1, "N"), {tag: 2, typ: 5, count: 3, val: []byte{1, 2}}, ascii(3, "E"), rationals(4, le, ok[:]...)},
	}
	for name, gps := range cases {
		if gps != nil && len(gps) == 0 {
			gps = []ifdEntry{}
		}
		j := exifJPEG(t, le, 1, nil, gps)
		if g := ReadMeta(j).GPS; g != nil {
			t.Errorf("%s: GPS = %+v, want nil", name, *g)
		}
	}
}

func TestMetaMalformedNeverPanics(t *testing.T) {
	good := exifJPEG(t, binary.LittleEndian, 6,
		[]ifdEntry{ascii(0x9003, "2025:12:29 13:47:16"), ascii(0x9011, "+01:00")},
		gpsEntries(binary.LittleEndian, "N", [6]uint32{38, 1, 42, 1, 4666, 100}, "W", [6]uint32{9, 1, 8, 1, 143, 100}))
	// Truncate everywhere, and corrupt every byte of the TIFF.
	for n := 0; n < len(good); n++ {
		ReadMeta(good[:n])
	}
	for i := 0; i < len(good) && i < 300; i++ {
		for _, v := range []byte{0x00, 0xFF, 0x7F} {
			b := bytes.Clone(good)
			b[i] = v
			ReadMeta(b)
		}
	}
	// A sub-IFD pointing at itself must not loop.
	le := binary.LittleEndian
	tiff := buildTIFF(le, []ifdEntry{{tag: 0x8769, sub: []ifdEntry{ascii(0x9003, "2025:12:29 13:47:16")}}})
	le.PutUint32(tiff[8+2+8:], 8) // Exif pointer -> IFD0
	ReadMeta(jpegWithTIFF(t, tiff))
}

func TestPrepareReturnsMeta(t *testing.T) {
	j := exifJPEG(t, binary.BigEndian, 1, []ifdEntry{ascii(0x9003, "2025:12:29 13:47:16")},
		gpsEntries(binary.BigEndian, "N", [6]uint32{10, 1, 0, 1, 0, 1}, "E", [6]uint32{20, 1, 0, 1, 0, 1}))
	_, m, err := Prepare(bytes.NewReader(j), image.Pt(40, 20))
	if err != nil {
		t.Fatal(err)
	}
	if m.Taken.Year() != 2025 || m.GPS == nil || m.GPS.Lat != 10 || m.GPS.Lon != 20 {
		t.Errorf("meta = %+v", m)
	}
}
