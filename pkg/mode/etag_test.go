package mode

import (
	"encoding/binary"
	"hash/crc32"
	"strings"
	"testing"
	"time"
)

func sample() State {
	return State{
		Mode:       Week,
		TimeoutAt:  time.Date(2026, 11, 29, 19, 38, 0, 0, time.UTC),
		ConfigHash: 0xdeadbeef,
		Seed:       0x01020304,
		Fit:        0x0badf00d,
		Misfit:     0xcafef00d,
		Content:    [4]byte{1, 2, 3, 4},
		Valid:      true,
	}
}

func slotted() State {
	s := sample()
	s.Slot = true
	s.Pending = true
	s.TicksThrough = time.Date(2026, 11, 29, 19, 40, 0, 0, time.UTC)
	s.LastMisfit = true
	s.Portrait = true
	return s
}

// maxed is a State with every field at its largest.
func maxed() State {
	return State{
		Mode:         numModes - 1,
		TimeoutAt:    fromUnixMinutes(0xffffffff),
		ConfigHash:   0xffffffff,
		Seed:         0xffffffff,
		Fit:          0xffffffff,
		Misfit:       0xffffffff,
		LastMisfit:   true,
		Portrait:     true,
		Content:      [4]byte{0xff, 0xff, 0xff, 0xff},
		Valid:        true,
		Slot:         true,
		Pending:      true,
		TicksThrough: fromUnixMinutes(0xffffffff),
	}
}

func same(a, b State) bool {
	return a.Mode == b.Mode && a.TimeoutAt.Equal(b.TimeoutAt) && a.ConfigHash == b.ConfigHash &&
		a.Seed == b.Seed && a.Fit == b.Fit && a.Misfit == b.Misfit && a.LastMisfit == b.LastMisfit && a.Portrait == b.Portrait &&
		a.Content == b.Content && a.Valid == b.Valid &&
		a.Slot == b.Slot && a.Pending == b.Pending && a.TicksThrough.Equal(b.TicksThrough)
}

func TestRoundTrip(t *testing.T) {
	for _, s := range []State{sample(), slotted(), {Mode: Photo, Slot: true, Valid: true}, {Mode: Photo, Seed: 7, Valid: true},
		{Mode: Photo, LastMisfit: true, Valid: true}, {Mode: Today, Portrait: true, Valid: true}, maxed()} {
		e := EncodeETag(s)
		if len(e) > 127 {
			t.Errorf("etag is %d bytes", len(e))
		}
		if !strings.HasPrefix(e, `"`) || !strings.HasSuffix(e, `"`) {
			t.Errorf("etag %s is not quoted", e)
		}
		if got := DecodeETag(e); !same(got, s) {
			t.Errorf("round trip: got %+v, want %+v", got, s)
		}
	}
}

func TestAdvanceNotEncoded(t *testing.T) {
	s := sample()
	s.Advance = true
	if EncodeETag(s) != EncodeETag(sample()) {
		t.Error("Advance changed the ETag")
	}
	if DecodeETag(EncodeETag(s)).Advance {
		t.Error("Advance decoded")
	}
}

func TestDecodeRejects(t *testing.T) {
	good := EncodeETag(sample())
	body := strings.Trim(good, `"`)
	dot := strings.LastIndexByte(body, '.')
	flipped := []byte(good)
	flipped[5] ^= 0x01
	short := make([]byte, 25)
	short[0] = byte(Week)
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(short))
	v1 := make([]byte, 33) // v1's payload: a photo screen, seed 7, pos 3
	binary.BigEndian.PutUint32(v1[9:], 7)
	binary.BigEndian.PutUint32(v1[13:], 3)
	var v1crc [4]byte
	binary.BigEndian.PutUint32(v1crc[:], crc32.ChecksumIEEE(v1))
	cases := map[string]string{
		"v1":                  `"v1.` + b64.EncodeToString(v1) + "." + b64.EncodeToString(v1crc[:]) + `"`,
		"v2 prefix, v1 size":  `"v2.` + b64.EncodeToString(v1) + "." + b64.EncodeToString(v1crc[:]) + `"`,
		"old 25-byte payload": `"v1.` + b64.EncodeToString(short) + "." + b64.EncodeToString(crc[:]) + `"`,
		"empty":               "",
		"weak":                "W/" + good,
		"old version":         `"v0.` + body[3:] + `"`,
		"wrong crc":           `"` + body[:dot] + `.AAAAAA"`,
		"flipped":             string(flipped),
		"arbitrary":           `"abc123"`,
		"unquoted":            body,
		"just quotes":         `""`,
	}
	for name, e := range cases {
		if got := DecodeETag(e); got.Valid {
			t.Errorf("%s: %q decoded as valid %+v", name, e, got)
		}
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(EncodeETag(sample()))
	f.Add(`"v2.."`)
	f.Add(`"v2.AAAA.AAAA"`)
	f.Fuzz(func(t *testing.T, s string) {
		_ = DecodeETag(s)
	})
}

func TestETagLength(t *testing.T) {
	if e := EncodeETag(maxed()); len(e) > 127 {
		t.Errorf("etag %s is %d characters, want at most 127", e, len(e))
	}
}
