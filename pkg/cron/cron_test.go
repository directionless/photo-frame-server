package cron

import (
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func mustParse(t *testing.T, rules ...string) Schedule {
	t.Helper()
	s, err := Parse(rules)
	if err != nil {
		t.Fatalf("Parse(%q): %v", rules, err)
	}
	return s
}

func TestParse(t *testing.T) {
	for _, r := range []string{"0 * *", "*/30 8-22 1-5", "0 10 0,6", "0 7 5-7"} {
		if _, err := Parse([]string{r}); err != nil {
			t.Errorf("Parse(%q) = %v, want ok", r, err)
		}
	}
	for _, r := range []string{"60 * *", "* 24 *", "* * 8", "* *", ""} {
		if _, err := Parse([]string{r}); err == nil {
			t.Errorf("Parse(%q) ok, want error", r)
		}
	}
	eight := []string{"0 * *", "1 * *", "2 * *", "3 * *", "4 * *", "5 * *", "6 * *", "7 * *"}
	if _, err := Parse(eight); err == nil {
		t.Error("Parse of 8 rules ok, want error")
	}
	if _, err := Parse(nil); err == nil {
		t.Error("Parse of no rules ok, want error")
	}
}

func TestNext(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	cases := []struct {
		rule string
		from time.Time
		want time.Time
	}{
		{"0 * *", time.Date(2026, 11, 29, 14, 5, 0, 0, ny), time.Date(2026, 11, 29, 15, 0, 0, 0, ny)},
		{"0 7 *", time.Date(2026, 11, 29, 7, 0, 0, 0, ny), time.Date(2026, 11, 30, 7, 0, 0, 0, ny)},
		// 2026-11-27 is a Friday.
		{"0 10 0,6", time.Date(2026, 11, 27, 12, 0, 0, 0, ny), time.Date(2026, 11, 28, 10, 0, 0, 0, ny)},
		// dow 7 is Sunday: from Saturday noon to Sunday 09:00.
		{"0 9 7", time.Date(2026, 11, 28, 12, 0, 0, 0, ny), time.Date(2026, 11, 29, 9, 0, 0, 0, ny)},
		{"*/30 8-22 1-5", time.Date(2026, 11, 27, 22, 30, 0, 0, ny), time.Date(2026, 11, 30, 8, 0, 0, 0, ny)},
	}
	for _, c := range cases {
		got := mustParse(t, c.rule).Next(c.from)
		if !got.Equal(c.want) {
			t.Errorf("%q.Next(%v) = %v, want %v", c.rule, c.from, got, c.want)
		}
	}
}

func TestNextEarliestOfRules(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	s := mustParse(t, "0 * *", "38 14 *")
	from := time.Date(2026, 11, 29, 14, 32, 10, 0, ny)
	if got, want := s.Next(from), time.Date(2026, 11, 29, 14, 38, 0, 0, ny); !got.Equal(want) {
		t.Errorf("Next = %v, want %v", got, want)
	}
}

func TestDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	// Spring forward: 02:30 does not exist on 2026-03-08.
	got := mustParse(t, "30 2 *").Next(time.Date(2026, 3, 8, 0, 0, 0, 0, ny))
	if want := time.Date(2026, 3, 9, 2, 30, 0, 0, ny); !got.Equal(want) {
		t.Errorf("spring forward: got %v, want %v", got, want)
	}
	// Fall back: 01:30 EDT, the next "0 * *" is the repeated 01:00, now EST.
	edt := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).In(ny) // 01:30 EDT
	got = mustParse(t, "0 * *").Next(edt)
	want := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC) // 01:00 EST
	if !got.Equal(want) {
		t.Errorf("fall back: got %v, want %v", got, want)
	}
}

func TestTimeoutRule(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	if got := TimeoutRule(time.Date(2026, 11, 29, 14, 37, 12, 0, ny)); got != "37 14 *" {
		t.Errorf("TimeoutRule = %q, want %q", got, "37 14 *")
	}
}
