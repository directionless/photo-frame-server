// Package cron implements the simplified 3-field cron rules used by the
// esp32-photoframe firmware's rotate_cron setting: "minute hour day-of-week".
//
// Each field accepts *, a, a-b, */n, a-b/n and comma lists of those. Minutes
// are 0-59, hours 0-23, days of week 0-7 where both 0 and 7 are Sunday. Rules
// are evaluated in the location of the time passed in.
package cron

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MaxRules is the firmware's limit on rotate_cron rules.
const MaxRules = 7

// maxScan bounds Next: any valid rule matches at least once a week.
const maxScan = 8 * 24 * time.Hour

type rule struct {
	minute, hour, dow uint64 // bit i set = value i matches
}

// Schedule is a parsed set of rules. The next wake is the earliest time
// matching any rule.
type Schedule struct {
	rules []rule
}

// Parse parses 1 to MaxRules rules.
func Parse(rules []string) (Schedule, error) {
	if len(rules) == 0 {
		return Schedule{}, errors.New("cron: no rules")
	}
	if len(rules) > MaxRules {
		return Schedule{}, fmt.Errorf("cron: %d rules, at most %d allowed", len(rules), MaxRules)
	}
	s := Schedule{rules: make([]rule, 0, len(rules))}
	for _, r := range rules {
		p, err := parseRule(r)
		if err != nil {
			return Schedule{}, fmt.Errorf("cron: rule %q: %w", r, err)
		}
		s.rules = append(s.rules, p)
	}
	return s, nil
}

func parseRule(r string) (rule, error) {
	f := strings.Fields(r)
	if len(f) != 3 {
		return rule{}, fmt.Errorf("want 3 fields (minute hour day-of-week), got %d", len(f))
	}
	m, err := parseField(f[0], 0, 59)
	if err != nil {
		return rule{}, fmt.Errorf("minute: %w", err)
	}
	h, err := parseField(f[1], 0, 23)
	if err != nil {
		return rule{}, fmt.Errorf("hour: %w", err)
	}
	d, err := parseField(f[2], 0, 7)
	if err != nil {
		return rule{}, fmt.Errorf("day-of-week: %w", err)
	}
	if d&(1<<7) != 0 { // 7 is also Sunday
		d |= 1
	}
	return rule{minute: m, hour: h, dow: d}, nil
}

func parseField(f string, lo, hi int) (uint64, error) {
	var mask uint64
	for _, part := range strings.Split(f, ",") {
		step := 1
		if base, s, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("bad step %q", s)
			}
			step, part = n, base
		}
		a, b := lo, hi
		switch {
		case part == "*":
		case strings.Contains(part, "-"):
			x, y, _ := strings.Cut(part, "-")
			var err1, err2 error
			a, err1 = strconv.Atoi(x)
			b, err2 = strconv.Atoi(y)
			if err1 != nil || err2 != nil {
				return 0, fmt.Errorf("bad range %q", part)
			}
		default:
			n, err := strconv.Atoi(part)
			if err != nil {
				return 0, fmt.Errorf("bad value %q", part)
			}
			a, b = n, n
			if step != 1 {
				return 0, fmt.Errorf("step needs * or a range: %q", part)
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("%q outside %d-%d", part, lo, hi)
		}
		for v := a; v <= b; v += step {
			mask |= 1 << v
		}
	}
	return mask, nil
}

func (r rule) matches(t time.Time) bool {
	return r.minute&(1<<t.Minute()) != 0 &&
		r.hour&(1<<t.Hour()) != 0 &&
		r.dow&(1<<int(t.Weekday())) != 0
}

func (s Schedule) matches(t time.Time) bool {
	for _, r := range s.rules {
		if r.matches(t) {
			return true
		}
	}
	return false
}

// Next returns the first matching minute strictly after t, in t's location.
// It returns the zero time if nothing matches within 8 days.
func (s Schedule) Next(t time.Time) time.Time {
	loc := t.Location()
	c := t.Truncate(time.Minute)
	for end := t.Add(maxScan); c.Before(end); {
		c = c.Add(time.Minute)
		if l := c.In(loc); s.matches(l) {
			return l
		}
	}
	return time.Time{}
}

// AnyIn reports whether some matching minute m satisfies
// trunc(after) < m <= through.
func (s Schedule) AnyIn(after, through time.Time) bool {
	n := s.Next(after)
	return !n.IsZero() && !n.After(through)
}

// Days is a set of weekdays: bit i set means time.Weekday(i) matches. Sunday
// is bit 0; bit 7 is never set.
type Days uint8

// ParseDays parses one day-of-week field, folding 7 into Sunday (0).
func ParseDays(field string) (Days, error) {
	if n := len(strings.Fields(field)); n != 1 {
		return 0, fmt.Errorf("cron: want 1 day-of-week field, got %d", n)
	}
	m, err := parseField(strings.TrimSpace(field), 0, 7)
	if err != nil {
		return 0, fmt.Errorf("cron: day-of-week %q: %w", field, err)
	}
	if m&(1<<7) != 0 {
		m |= 1
	}
	return Days(m & 0x7f), nil
}

// Has reports whether w is in the set.
func (d Days) Has(w time.Weekday) bool {
	return d&(1<<uint(w)) != 0
}

// ExactRule is a rule matching only t's minute, hour and weekday, in t's
// location: "M H DOW".
func ExactRule(t time.Time) string {
	return fmt.Sprintf("%d %d %d", t.Minute(), t.Hour(), int(t.Weekday()))
}
