package mode

import (
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"time"
)

// ETag wire format: "v1.<base64url payload>.<base64url CRC32 of payload>",
// quoted. Not signed: a forged ETag can only produce cosmetic effects, and
// decoding has to be robust to garbage either way.
const (
	etagPrefix  = "v1."
	payloadSize = 25 // mode 1 | timeout 4 | config 4 | seed 4 | pos 4 | list 4 | content 4
)

var b64 = base64.RawURLEncoding

// EncodeETag encodes s as a quoted ETag of at most 128 bytes.
func EncodeETag(s State) string {
	p := make([]byte, payloadSize)
	p[0] = byte(s.Mode)
	var minutes uint32
	if !s.TimeoutAt.IsZero() {
		minutes = uint32(s.TimeoutAt.Unix() / 60)
	}
	binary.BigEndian.PutUint32(p[1:], minutes)
	binary.BigEndian.PutUint32(p[5:], s.ConfigHash)
	binary.BigEndian.PutUint32(p[9:], s.Seed)
	binary.BigEndian.PutUint32(p[13:], s.Pos)
	binary.BigEndian.PutUint32(p[17:], s.ListHash)
	copy(p[21:], s.Content[:])
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(p))
	return `"` + etagPrefix + b64.EncodeToString(p) + "." + b64.EncodeToString(crc[:]) + `"`
}

// DecodeETag decodes an ETag from EncodeETag. Anything else, including a
// corrupted or foreign ETag, returns a State with Valid false.
func DecodeETag(etag string) State {
	if len(etag) < 2 || len(etag) > 128 || etag[0] != '"' || etag[len(etag)-1] != '"' {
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
	m := Mode(p[0])
	if m >= numModes {
		return State{}
	}
	s := State{
		Mode:       m,
		ConfigHash: binary.BigEndian.Uint32(p[5:]),
		Seed:       binary.BigEndian.Uint32(p[9:]),
		Pos:        binary.BigEndian.Uint32(p[13:]),
		ListHash:   binary.BigEndian.Uint32(p[17:]),
		Valid:      true,
	}
	if minutes := binary.BigEndian.Uint32(p[1:]); minutes != 0 {
		s.TimeoutAt = time.Unix(int64(minutes)*60, 0).UTC()
	}
	copy(s.Content[:], p[21:])
	return s
}
