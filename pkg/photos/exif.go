package photos

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"time"
)

// GPS is a place on Earth, in degrees; south and west are negative.
type GPS struct{ Lat, Lon float64 }

// Meta is what a photo's EXIF says about it.
type Meta struct {
	Orientation int       // 1–8
	Taken       time.Time // zero if unknown; wall-clock time in its recorded offset (or UTC if none)
	GPS         *GPS      // nil if unknown
}

// Orientation returns the EXIF orientation (1–8) of a JPEG, or 1 if it has
// none or it can't be read.
func Orientation(r io.Reader) int {
	b, _ := io.ReadAll(io.LimitReader(r, 256<<10)) // EXIF sits near the start
	return ReadMeta(b).Orientation
}

// ReadMeta reads the EXIF of a JPEG's first bytes in one walk. Anything it
// can't read is left unknown (orientation 1). It never panics on bad input.
func ReadMeta(b []byte) Meta {
	m := Meta{Orientation: 1}
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return m
	}
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xFF {
			return m
		}
		marker := b[i+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan, end of image
			return m
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			return m
		}
		seg := b[i+4 : i+2+n]
		if marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			readTIFF(seg[6:], &m)
			return m
		}
		i += 2 + n
	}
	return m
}

// tiffReader reads one TIFF structure, checking every offset.
type tiffReader struct {
	t     []byte
	order binary.ByteOrder
}

// entry is one 12-byte IFD entry.
type entry struct {
	tag, typ uint16
	count    uint32
	p        int // offset of the entry
}

// entries lists the entries of the IFD at off, or none if it's out of range.
func (r tiffReader) entries(off int) []entry {
	if off < 8 || off+2 > len(r.t) {
		return nil
	}
	count := int(r.order.Uint16(r.t[off:]))
	var out []entry
	for e := 0; e < count; e++ {
		p := off + 2 + e*12
		if p+12 > len(r.t) {
			break
		}
		out = append(out, entry{r.order.Uint16(r.t[p:]), r.order.Uint16(r.t[p+2:]), r.order.Uint32(r.t[p+4:]), p})
	}
	return out
}

// value returns the n bytes of e's value, inline or at its offset.
func (r tiffReader) value(e entry, n uint64) []byte {
	if n <= 4 {
		return r.t[e.p+8 : e.p+8+int(n)]
	}
	off := uint64(r.order.Uint32(r.t[e.p+8:]))
	if off+n > uint64(len(r.t)) {
		return nil
	}
	return r.t[off : off+n]
}

func (r tiffReader) ascii(e entry) string {
	if e.typ != 2 || e.count == 0 {
		return ""
	}
	v := r.value(e, uint64(e.count))
	if i := bytes.IndexByte(v, 0); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(string(v))
}

// subIFD is the offset an entry like ExifIFD or GPSIFD points to.
func (r tiffReader) subIFD(e entry) int {
	if e.typ != 4 || e.count != 1 {
		return 0
	}
	off := r.order.Uint32(r.t[e.p+8:])
	if uint64(off) > uint64(len(r.t)) {
		return 0
	}
	return int(off)
}

// dms reads three rationals (degrees, minutes, seconds) as degrees.
func (r tiffReader) dms(e entry) (float64, bool) {
	if e.typ != 5 || e.count != 3 {
		return 0, false
	}
	v := r.value(e, 24)
	if v == nil {
		return 0, false
	}
	var f [3]float64
	for i := range f {
		num, den := r.order.Uint32(v[i*8:]), r.order.Uint32(v[i*8+4:])
		if den == 0 {
			return 0, false
		}
		f[i] = float64(num) / float64(den)
	}
	return f[0] + f[1]/60 + f[2]/3600, true
}

func readTIFF(t []byte, m *Meta) {
	if len(t) < 8 {
		return
	}
	r := tiffReader{t: t}
	switch string(t[:2]) {
	case "II":
		r.order = binary.LittleEndian
	case "MM":
		r.order = binary.BigEndian
	default:
		return
	}
	if r.order.Uint16(t[2:]) != 42 {
		return
	}
	var exifOff, gpsOff int
	for _, e := range r.entries(int(r.order.Uint32(t[4:]))) {
		switch {
		case e.tag == 0x0112 && e.typ == 3:
			if v := int(r.order.Uint16(t[e.p+8:])); v >= 1 && v <= 8 {
				m.Orientation = v
			}
		case e.tag == 0x8769:
			exifOff = r.subIFD(e)
		case e.tag == 0x8825:
			gpsOff = r.subIFD(e)
		}
	}
	if exifOff > 0 {
		m.Taken = r.taken(exifOff)
	}
	if gpsOff > 0 {
		m.GPS = r.gps(gpsOff)
	}
}

// minYear is the earliest capture year believed; cameras with an unset clock
// write years like 0000.
const minYear = 1900

// taken reads DateTimeOriginal (with its offset, if any) from an Exif IFD.
func (r tiffReader) taken(off int) time.Time {
	var date, offset string
	for _, e := range r.entries(off) {
		switch e.tag {
		case 0x9003:
			date = r.ascii(e)
		case 0x9011:
			offset = r.ascii(e)
		}
	}
	loc := time.UTC
	if offset != "" {
		if t, err := time.Parse("-07:00", offset); err == nil {
			_, secs := t.Zone()
			loc = time.FixedZone("", secs)
		}
	}
	t, err := time.ParseInLocation("2006:01:02 15:04:05", date, loc)
	if err != nil || t.Year() < minYear {
		return time.Time{}
	}
	return t
}

// gps reads the position from a GPS IFD, or nil if it's missing, malformed,
// out of range, or exactly 0°, 0° (what cameras write for "no fix").
func (r tiffReader) gps(off int) *GPS {
	var latRef, lonRef string
	var lat, lon float64
	var haveLat, haveLon bool
	for _, e := range r.entries(off) {
		switch e.tag {
		case 1:
			latRef = r.ascii(e)
		case 2:
			lat, haveLat = r.dms(e)
		case 3:
			lonRef = r.ascii(e)
		case 4:
			lon, haveLon = r.dms(e)
		}
	}
	if !haveLat || !haveLon {
		return nil
	}
	switch latRef {
	case "N":
	case "S":
		lat = -lat
	default:
		return nil
	}
	switch lonRef {
	case "E":
	case "W":
		lon = -lon
	default:
		return nil
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 || (lat == 0 && lon == 0) {
		return nil
	}
	return &GPS{Lat: lat, Lon: lon}
}
