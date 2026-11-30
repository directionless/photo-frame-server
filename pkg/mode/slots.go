package mode

import "time"

// Refresh is how often a today slot is redrawn: on each quarter hour.
const Refresh = 15 * time.Minute

// slotLookahead is how many days ahead nextSlotStart looks: a week, plus one
// so today's weekday comes round again.
const slotLookahead = 8

// slotBounds is the slot's [start, end) on the local day of day.
func slotBounds(sl Slot, day time.Time) (start, end time.Time) {
	y, m, d := day.Date()
	loc := day.Location()
	start = time.Date(y, m, d, sl.From/60, sl.From%60, 0, 0, loc)
	end = time.Date(y, m, d, sl.To/60, sl.To%60, 0, 0, loc)
	return start, end
}

// activeSlot is the slot active at t, if any: t's local weekday is in its days
// and start <= t < end.
func activeSlot(w Want, t time.Time) (sl Slot, start, end time.Time, ok bool) {
	if len(w.Slots) == 0 {
		return Slot{}, time.Time{}, time.Time{}, false
	}
	lt := t.In(w.Loc)
	for _, sl := range w.Slots {
		if !sl.Days.Has(lt.Weekday()) {
			continue
		}
		start, end := slotBounds(sl, lt)
		if !t.Before(start) && t.Before(end) {
			return sl, start, end, true
		}
	}
	return Slot{}, time.Time{}, time.Time{}, false
}

// nextSlotStart is the earliest slot start strictly after after, within the
// next slotLookahead days, among slots whose end is after dismissedUntil.
// Zero means none.
func nextSlotStart(w Want, after, dismissedUntil time.Time) time.Time {
	if len(w.Slots) == 0 {
		return time.Time{}
	}
	la := after.In(w.Loc)
	y, m, d := la.Date()
	var best time.Time
	for i := range slotLookahead {
		day := time.Date(y, m, d+i, 0, 0, 0, 0, w.Loc)
		for _, sl := range w.Slots {
			if !sl.Days.Has(day.Weekday()) {
				continue
			}
			start, end := slotBounds(sl, day)
			if start.After(after) && end.After(dismissedUntil) {
				best = earliest(best, start)
			}
		}
	}
	return best
}

// nextRefresh is the first quarter hour strictly after t, in local time.
func nextRefresh(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	y, m, d := lt.Date()
	q := int(Refresh / time.Minute)
	return time.Date(y, m, d, lt.Hour(), (lt.Minute()/q+1)*q, 0, 0, loc)
}

// earliest is the earliest non-zero time of ts; zero if all are zero.
func earliest(ts ...time.Time) time.Time {
	var best time.Time
	for _, t := range ts {
		if !t.IsZero() && (best.IsZero() || t.Before(best)) {
			best = t
		}
	}
	return best
}
