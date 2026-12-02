package mode

import (
	"bytes"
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
	s.TicksThrough = time.Date(2026, 11, 29, 19, 40, 0, 0, time.UTC)
	return s
}

func same(a, b State) bool {
	return a.Mode == b.Mode && a.TimeoutAt.Equal(b.TimeoutAt) && a.ConfigHash == b.ConfigHash &&
		a.Seed == b.Seed && a.Pos == b.Pos && a.ListHash == b.ListHash && a.Content == b.Content && a.Valid == b.Valid &&
		a.Slot == b.Slot && a.Pending == b.Pending && a.TicksThrough.Equal(b.TicksThrough)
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

func TestDecodeIgnoresOldDismissal(t *testing.T) {
	s := State{Mode: Photo, Seed: 7, Pos: 3, Valid: true}
	etag := EncodeETag(s)
	body := strings.TrimPrefix(strings.Trim(etag, `"`), etagPrefix)
	ps, _, _ := strings.Cut(body, ".")
	p, _ := b64.DecodeString(ps)
	if !bytes.Equal(p[25:29], []byte{0, 0, 0, 0}) {
		t.Fatalf("reserved bytes = %x, want zero", p[25:29])
	}
	binary.BigEndian.PutUint32(p[25:], 29_000_000) // an old dismissed-until
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(p))
	old := `"` + etagPrefix + b64.EncodeToString(p) + "." + b64.EncodeToString(crc[:]) + `"`
	got := DecodeETag(old)
	if !got.Valid || got.Seed != 7 || got.Pos != 3 {
		t.Errorf("decoded = %+v", got)
	}
}
