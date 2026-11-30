package mode

import (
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

func same(a, b State) bool {
	return a.Mode == b.Mode && a.TimeoutAt.Equal(b.TimeoutAt) && a.ConfigHash == b.ConfigHash &&
		a.Seed == b.Seed && a.Pos == b.Pos && a.ListHash == b.ListHash && a.Content == b.Content && a.Valid == b.Valid
}

func TestRoundTrip(t *testing.T) {
	for _, s := range []State{sample(), {Mode: Photo, Seed: 7, Valid: true}} {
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
	cases := map[string]string{
		"empty":       "",
		"weak":        "W/" + good,
		"old version": `"v0.` + body[3:] + `"`,
		"wrong crc":   `"` + body[:dot] + `.AAAAAA"`,
		"flipped":     string(flipped),
		"arbitrary":   `"abc123"`,
		"unquoted":    body,
		"just quotes": `""`,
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
