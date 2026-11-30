package tz

import "testing"

func TestPOSIX(t *testing.T) {
	cases := map[string]string{
		"America/New_York": "EST5EDT,M3.2.0,M11.1.0",
		"Europe/London":    "GMT0BST,M3.5.0/1,M10.5.0",
		"UTC":              "UTC0",
	}
	for name, want := range cases {
		got, err := POSIX(name)
		if err != nil {
			t.Errorf("POSIX(%q): %v", name, err)
			continue
		}
		if got != want {
			t.Errorf("POSIX(%q) = %q, want %q", name, got, want)
		}
	}
	for _, bad := range []string{"Not/AZone", "", "../../etc/passwd", "/etc/localtime"} {
		if _, err := POSIX(bad); err == nil {
			t.Errorf("POSIX(%q) ok, want error", bad)
		}
	}
}
