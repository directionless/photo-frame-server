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
		Pos:        4242,
		ListHash:   0xcafef00d,
		Content:    [4]byte{1, 2, 3, 4},
		Valid:      true,
	}
}

func slotted() State {
	s := sample()
	s.Slot = true
	s.Pending = true
	s.DismissedUntil = time.Date(2026, 11, 29, 20, 5, 0, 0, time.UTC)
	s.TicksThrough = time.Date(2026, 11, 29, 19, 40, 0, 0, time.UTC)
	return s
}

func same(a, b State) bool {
	return a.Mode == b.Mode && a.TimeoutAt.Equal(b.TimeoutAt) && a.ConfigHash == b.ConfigHash &&
		a.Seed == b.Seed && a.Pos == b.Pos && a.ListHash == b.ListHash && a.Content == b.Content && a.Valid == b.Valid &&
		a.Slot == b.Slot && a.Pending == b.Pending && a.DismissedUntil.Equal(b.DismissedUntil) && a.TicksThrough.Equal(b.TicksThrough)
}

func TestRoundTrip(t *testing.T) {
	for _, s := range []State{sample(), slotted(), {Mode: Photo, Slot: true, Valid: true}, {Mode: Photo, Seed: 7, Valid: true}} {
		e := EncodeETag(s)
		if len(e) > 128 {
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
	cases := map[string]string{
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
	f.Add(`"v1.."`)
	f.Add(`"v1.AAAA.AAAA"`)
	f.Fuzz(func(t *testing.T, s string) {
		_ = DecodeETag(s)
	})
}
