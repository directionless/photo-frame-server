package mode

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"log/slog"
	"strings"
	"time"
)

// ETag wire format: "v2.<base64url payload>.<base64url CRC32 of payload>",
// quoted. Not signed: a forged ETag can only produce cosmetic effects, and
// decoding has to be robust to garbage either way. A v1 ETag (which held a
// position rather than cursors) decodes as no prior state.
const (
	etagPrefix  = "v2."
	payloadSize = 29 // mode+flags 1 | timeout 4 | config 4 | seed 4 | fit 4 | misfit 4 | content 4 | ticks 4

	// Flags in byte 0, alongside the mode.
	flagPortrait   = 0x10
	flagLastMisfit = 0x20
	flagPending    = 0x40
	flagSlot       = 0x80
	flags          = flagPortrait | flagLastMisfit | flagPending | flagSlot
)

var b64 = base64.RawURLEncoding

// EncodeETag encodes s as a quoted ETag of at most 127 bytes. Advance is
// left out: it is for this fetch only.
func EncodeETag(s State) string {
	p := make([]byte, payloadSize)
	p[0] = byte(s.Mode)
	for _, f := range []struct {
		on   bool
		flag byte
	}{{s.Portrait, flagPortrait}, {s.LastMisfit, flagLastMisfit}, {s.Pending, flagPending}, {s.Slot, flagSlot}} {
		if f.on {
			p[0] |= f.flag
		}
	}
	binary.BigEndian.PutUint32(p[1:], unixMinutes(s.TimeoutAt))
	binary.BigEndian.PutUint32(p[5:], s.ConfigHash)
	binary.BigEndian.PutUint32(p[9:], s.Seed)
	binary.BigEndian.PutUint32(p[13:], s.Fit)
	binary.BigEndian.PutUint32(p[17:], s.Misfit)
	copy(p[21:], s.Content[:])
	binary.BigEndian.PutUint32(p[25:], unixMinutes(s.TicksThrough))
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(p))
	return `"` + etagPrefix + b64.EncodeToString(p) + "." + b64.EncodeToString(crc[:]) + `"`
}

// unixMinutes is t as Unix minutes, 0 for the zero time. They fit 32 bits
// until the year 10136.
func unixMinutes(t time.Time) uint32 {
	if t.IsZero() {
		return 0
	}
	return uint32(t.Unix() / 60) //nolint:gosec // see above
}

// fromUnixMinutes is the inverse of unixMinutes.
func fromUnixMinutes(m uint32) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return time.Unix(int64(m)*60, 0).UTC()
}

// DecodeETag decodes an ETag from EncodeETag. Anything else, including a
// corrupted or foreign ETag, returns a State with Valid false.
func DecodeETag(etag string) State {
	if len(etag) < 2 || len(etag) > 127 || etag[0] != '"' || etag[len(etag)-1] != '"' {
		return State{}
	}
	body, ok := strings.CutPrefix(etag[1:len(etag)-1], etagPrefix)
	if !ok {
		return State{}
	}
	ps, cs, ok := strings.Cut(body, ".")
	if !ok {
		return State{}
	}
	p, err := b64.DecodeString(ps)
	if err != nil || len(p) != payloadSize {
		return State{}
	}
	c, err := b64.DecodeString(cs)
	if err != nil || len(c) != 4 || binary.BigEndian.Uint32(c) != crc32.ChecksumIEEE(p) {
		return State{}
	}
	m := Mode(p[0] &^ flags)
	if m >= numModes {
		return State{}
	}
	s := State{
		Mode:       m,
		ConfigHash: binary.BigEndian.Uint32(p[5:]),
		Seed:       binary.BigEndian.Uint32(p[9:]),
		Fit:        binary.BigEndian.Uint32(p[13:]),
		Misfit:     binary.BigEndian.Uint32(p[17:]),
		LastMisfit: p[0]&flagLastMisfit != 0,
		Portrait:   p[0]&flagPortrait != 0,
		Valid:      true,

		Slot:         p[0]&flagSlot != 0,
		Pending:      p[0]&flagPending != 0,
		TimeoutAt:    fromUnixMinutes(binary.BigEndian.Uint32(p[1:])),
		TicksThrough: fromUnixMinutes(binary.BigEndian.Uint32(p[25:])),
	}
	copy(s.Content[:], p[21:])
	return s
}

// LogValue shows a State's fields in logs, for -debug.
func (s State) LogValue() slog.Value {
	attrs := []slog.Attr{slog.Bool("valid", s.Valid), slog.String("mode", s.Mode.String())}
	if !s.TimeoutAt.IsZero() {
		attrs = append(attrs, slog.Time("timeout_at", s.TimeoutAt))
	}
	if !s.TicksThrough.IsZero() {
		attrs = append(attrs, slog.Time("ticks_through", s.TicksThrough))
	}
	return slog.GroupValue(append(attrs,
		slog.Bool("slot", s.Slot),
		slog.Bool("pending", s.Pending),
		slog.String("seed", fmt.Sprintf("%08x", s.Seed)),
		slog.String("fit", fmt.Sprintf("%08x", s.Fit)),
		slog.String("misfit", fmt.Sprintf("%08x", s.Misfit)),
		slog.Bool("last_misfit", s.LastMisfit),
		slog.Bool("portrait", s.Portrait),
		slog.String("config_hash", fmt.Sprintf("%08x", s.ConfigHash)),
		slog.String("content", fmt.Sprintf("%x", s.Content)),
	)...)
}
