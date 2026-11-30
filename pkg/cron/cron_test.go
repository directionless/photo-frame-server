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

func TestParseDays(t *testing.T) {
	d, err := ParseDays("1-5")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Has(time.Monday) || !d.Has(time.Friday) || d.Has(time.Saturday) || d.Has(time.Sunday) {
		t.Errorf("1-5 = %08b", d)
	}
	d, err = ParseDays("1-7")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Has(time.Sunday) || !d.Has(time.Monday) {
		t.Errorf("1-7 = %08b, want Sunday and Monday", d)
	}
	d, err = ParseDays("7")
	if err != nil {
		t.Fatal(err)
	}
	if d != Days(1) {
		t.Errorf("7 = %08b, want Sunday only", d)
	}
	for _, bad := range []string{"8", "1 2", ""} {
		if _, err := ParseDays(bad); err == nil {
			t.Errorf("ParseDays(%q) succeeded, want error", bad)
		}
	}
}

func TestExactRule(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	// 2026-11-29 is a Sunday.
	if got := ExactRule(time.Date(2026, 11, 29, 14, 38, 0, 0, ny)); got != "38 14 0" {
		t.Errorf("ExactRule = %q, want %q", got, "38 14 0")
	}
}

func TestAnyIn(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	s := mustParse(t, "0 * *")
	at := func(h, m, sec int) time.Time { return time.Date(2026, 11, 29, h, m, sec, 0, ny) }
	tests := []struct {
		name           string
		after, through time.Time
		want           bool
	}{
		{"tick inside", at(14, 0, 0), at(15, 0, 30), true},
		{"after itself excluded", at(15, 0, 0), at(15, 40, 0), false},
		{"after truncates", at(14, 59, 31), at(15, 0, 0), true},
		{"no tick", at(15, 1, 0), at(15, 59, 59), false},
	}
	for _, tt := range tests {
		if got := s.AnyIn(tt.after, tt.through); got != tt.want {
			t.Errorf("%s: AnyIn = %v, want %v", tt.name, got, tt.want)
		}
	}
}
