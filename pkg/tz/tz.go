// Package tz converts IANA time zone names to the POSIX TZ rules the
// esp32-photoframe firmware expects (it applies them with tzset).
package tz

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// dirs are searched in order, after $ZONEINFO if set.
var dirs = []string{"/usr/share/zoneinfo", "/usr/share/lib/zoneinfo", "/etc/zoneinfo"}

// POSIX returns the POSIX TZ rule for an IANA zone name, read from the footer
// of the zone's TZif (version 2 or later) file.
func POSIX(name string) (string, error) {
	if name == "" || filepath.IsAbs(name) || !fs.ValidPath(name) {
		return "", fmt.Errorf("tz: invalid zone name %q", name)
	}
	search := dirs
	if z := os.Getenv("ZONEINFO"); z != "" {
		search = append([]string{z}, dirs...)
	}
	for _, d := range search {
		// name passed fs.ValidPath above (no "..", not absolute), and comes
		// from the config file, not from a frame.
		b, err := os.ReadFile(filepath.Join(d, filepath.FromSlash(name))) //nolint:gosec // see above
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("tz: %s: %w", name, err)
		}
		return footer(name, b)
	}
	return "", fmt.Errorf("tz: zone %q not found", name)
}

// footer extracts the POSIX rule: TZif v2+ files end with "\n<rule>\n".
func footer(name string, b []byte) (string, error) {
	if !bytes.HasPrefix(b, []byte("TZif")) || len(b) < 5 || b[4] < '2' {
		return "", fmt.Errorf("tz: %s: not a TZif v2+ file", name)
	}
	b = bytes.TrimSuffix(b, []byte("\n"))
	i := bytes.LastIndexByte(b, '\n')
	if i < 0 {
		return "", fmt.Errorf("tz: %s: no footer", name)
	}
	rule := string(b[i+1:])
	if rule == "" || strings.ContainsFunc(rule, func(r rune) bool { return r < ' ' || r > '~' }) {
		return "", fmt.Errorf("tz: %s: no usable POSIX rule in footer", name)
	}
	return rule, nil
}
