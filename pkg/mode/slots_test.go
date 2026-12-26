package mode

import (
	"slices"
	"testing"
	"time"

	"github.com/directionless/photo-frame-server/pkg/cron"
)

// weekdays is Monday through Friday.
const weekdays cron.Days = 1<<time.Monday | 1<<time.Tuesday | 1<<time.Wednesday | 1<<time.Thursday | 1<<time.Friday

// slotWant has a 04:00 photo and a weekday 06:30–08:30 today slot.
func slotWant() Want {
	return Want{
		Timezone:      nyPOSIX,
		PhotoSchedule: []string{"0 4 *"},
		Loc:           ny,
		Slots:         []Slot{{Days: weekdays, From: 6*60 + 30, To: 8*60 + 30, View: Today}},
	}
}

// mon is a time on Monday 2026-11-30 in New York.
func mon(h, m, s int) time.Time { return time.Date(2026, 11, 30, h, m, s, 0, ny) }

// fri is a time on Friday 2026-12-04 in New York.
func fri(h, m, s int) time.Time { return time.Date(2026, 12, 4, h, m, s, 0, ny) }

func TestSlotStarts(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Photo, TicksThrough: mon(4, 0, 0)}, w, mon(4, 0, 0))
	d := Step(s, Timer, mon(6, 29, 58), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Fatalf("state = %+v", d.State)
	}
	pushes(t, d, "0 4 *", "45 6 1", "0 7 1")
}

func TestSlotLateWake(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Photo, TicksThrough: mon(4, 0, 0)}, w, mon(4, 0, 0))
	d := Step(s, Timer, mon(7, 10, 0), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Fatalf("state = %+v", d.State)
	}
	pushes(t, d, "0 4 *", "15 7 1", "30 7 1")
}

func TestSlotRefreshThenEnd(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(8, 0, 0))
	d := Step(s, Timer, mon(8, 15, 0), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Fatalf("at 08:15: %+v", d.State)
	}
	pushes(t, d, "0 4 *", "30 8 1", "30 6 2")

	d = Step(d.State, Timer, mon(8, 30, 0), w)
	if d.State.Mode != Photo || d.State.Slot {
		t.Fatalf("at 08:30: %+v", d.State)
	}
	pushes(t, d, "0 4 *", "30 6 2", "45 6 2")
}

func TestSlotPressFlips(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, Pending: true, TicksThrough: mon(6, 30, 0)}, w, mon(6, 45, 0))
	d := Step(s, Button, mon(7, 0, 10), w)
	if d.State.Mode != Week || !d.State.Slot || !d.State.TimeoutAt.IsZero() || !d.State.Pending {
		t.Fatalf("after 1st press: %+v", d.State)
	}
	pushes(t, d, "0 4 *", "30 8 1", "30 6 2") // week: no redraw, wake at the slot's end
	d = Step(d.State, Button, mon(7, 1, 0), w)
	if d.State.Mode != Today || !d.State.Slot || !d.State.TimeoutAt.IsZero() || !d.State.Pending {
		t.Fatalf("after 2nd press: %+v", d.State)
	}
	pushes(t, d, "0 4 *", "15 7 1", "30 7 1") // today: next quarter-hour redraw
	d = Step(d.State, Timer, mon(8, 30, 0), w)
	if d.State.Mode != Photo || d.State.Slot || d.State.Pending || !d.State.Advance {
		t.Errorf("at slot end: %+v", d.State)
	}
}

func TestSlotFlipRevertsOnTimer(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(6, 45, 0))
	d := Step(s, Button, mon(7, 0, 0), w)
	d = Step(d.State, Timer, mon(7, 30, 0), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Errorf("timer after flip: %+v", d.State)
	}
}

func TestWeekSlotPressFlips(t *testing.T) {
	w := slotWant()
	w.Slots[0].View = Week
	s := settled(State{Mode: Week, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(6, 30, 0))
	d := Step(s, Button, mon(7, 0, 0), w)
	if d.State.Mode != Today || !d.State.Slot || !d.State.TimeoutAt.IsZero() {
		t.Errorf("state = %+v", d.State)
	}
}

func TestPressBeforeSlot(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Photo, TicksThrough: mon(4, 0, 0)}, w, mon(4, 0, 0))
	d := Step(s, Button, mon(6, 28, 10), w)
	if d.State.Mode != Today || d.State.Slot || !d.State.TimeoutAt.Equal(mon(6, 34, 0)) {
		t.Fatalf("after press: %+v", d.State)
	}
	// 06:30 was already the next wake before the press, so nothing new is pushed.
	if d.Push != nil {
		t.Errorf("push = %+v, want none", *d.Push)
	}
	if got := Desired(d.State, w, mon(6, 28, 10)).RotateCron; !slices.Equal(got, []string{"0 4 *", "30 6 1", "45 6 1"}) {
		t.Errorf("desired rotate_cron = %q, want [\"0 4 *\" \"30 6 1\" \"45 6 1\"]", got)
	}

	d = Step(d.State, Timer, mon(6, 30, 0), w)
	if d.State.Mode != Today || !d.State.Slot || !d.State.TimeoutAt.IsZero() {
		t.Errorf("at slot start: %+v", d.State)
	}
}

func TestSlotTicksApplyOnce(t *testing.T) {
	w := slotWant()
	w.PhotoSchedule = []string{"0 * *"}
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(6, 30, 0))
	d := Step(s, Timer, mon(7, 0, 0), w)
	d = Step(d.State, Timer, mon(8, 0, 0), w)
	if d.State.Mode != Today || !d.State.Pending || d.State.Advance {
		t.Fatalf("during slot: %+v", d.State)
	}
	d = Step(d.State, Timer, mon(8, 30, 0), w)
	if d.State.Mode != Photo || !d.State.Advance || d.State.Pending {
		t.Errorf("after slot: %+v", d.State)
	}
}

func TestBackToBackSlots(t *testing.T) {
	w := slotWant()
	w.Slots = append(w.Slots, Slot{Days: weekdays, From: 8*60 + 30, To: 9 * 60, View: Week})
	inSlot := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(7, 45, 0))

	flipped := Step(inSlot, Button, mon(8, 0, 0), w)
	if flipped.State.Mode != Week || !flipped.State.Slot {
		t.Fatalf("flipped: %+v", flipped.State)
	}
	w2 := w
	w2.Slots = slices.Clone(w.Slots)
	w2.Slots[1].View = Today
	d := Step(flipped.State, Timer, mon(8, 30, 0), w2)
	if d.State.Mode != Today || !d.State.Slot {
		t.Errorf("flipped, then next slot: %+v", d.State)
	}

	d = Step(inSlot, Timer, mon(8, 30, 0), w)
	if d.State.Mode != Week || !d.State.Slot {
		t.Errorf("undismissed, then next slot: %+v", d.State)
	}

	w.PhotoSchedule = []string{"30 8 *"}
	inSlot = settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(8, 15, 0))
	d = Step(inSlot, Timer, mon(8, 30, 0), w)
	if d.State.Mode != Week || !d.State.Slot || !d.State.Pending {
		t.Errorf("next slot with a photo time: %+v", d.State)
	}
}

func TestNextStartAcrossWeekend(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: fri(6, 30, 0)}, w, fri(8, 15, 0))
	d := Step(s, Timer, fri(8, 30, 0), w)
	if d.State.Mode != Photo || d.State.Slot {
		t.Fatalf("state = %+v", d.State)
	}
	pushes(t, d, "0 4 *", "30 6 1", "45 6 1")
}

func TestSlotDST(t *testing.T) {
	w := slotWant()
	w.Slots = []Slot{{Days: 1 << time.Sunday, From: 6*60 + 30, To: 7 * 60, View: Today}}
	got := nextSlotStart(w, time.Date(2026, 3, 7, 23, 0, 0, 0, ny))
	if wantT := time.Date(2026, 3, 8, 6, 30, 0, 0, ny); !got.Equal(wantT) {
		t.Errorf("next start = %v, want %v", got, wantT)
	}
	if _, off := got.Zone(); off != -4*60*60 {
		t.Errorf("offset = %d, want EDT", off)
	}
}

func TestSlotRemovedByConfig(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, Pending: true, TicksThrough: mon(7, 0, 0)}, w, mon(7, 0, 0))
	w.Slots = nil
	d := Step(s, Timer, mon(7, 15, 0), w)
	if d.State.Mode != Photo || d.State.Slot || !d.State.Advance || d.State.Pending {
		t.Errorf("state = %+v", d.State)
	}
}

func TestOfflineThroughSlot(t *testing.T) {
	w := slotWant()
	w.PhotoSchedule = []string{"0 * *"}
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(6, 30, 0))
	d := Step(s, Timer, mon(10, 0, 0), w)
	if d.State.Mode != Photo || d.State.Slot || !d.State.Advance || d.State.Pending {
		t.Errorf("state = %+v", d.State)
	}
}

func TestFirstContactInSlot(t *testing.T) {
	d := Step(State{}, Timer, mon(7, 0, 0), slotWant())
	if d.State.Mode != Today || !d.State.Slot || !d.State.Valid || d.State.Seed == 0 {
		t.Errorf("state = %+v", d.State)
	}
	if !d.State.TicksThrough.Equal(mon(7, 0, 0)) {
		t.Errorf("ticks through = %v, want 07:00", d.State.TicksThrough)
	}
}

func TestNoSlotsUnchanged(t *testing.T) {
	w := slotWant()
	w.Slots = nil
	p := Desired(State{Mode: Photo, Valid: true}, w, mon(7, 0, 0))
	if len(p.RotateCron) != 1 || p.RotateCron[0] != "0 4 *" {
		t.Errorf("rotate_cron = %q, want [\"0 4 *\"]", p.RotateCron)
	}
}

func TestActiveSlotBounds(t *testing.T) {
	w := slotWant()
	for _, tc := range []struct {
		t  time.Time
		ok bool
	}{
		{mon(6, 29, 59), false},
		{mon(6, 30, 0), true},
		{mon(8, 29, 59), true},
		{mon(8, 30, 0), false},
		{time.Date(2026, 12, 5, 7, 0, 0, 0, ny), false}, // Saturday
	} {
		_, start, end, ok := activeSlot(w, tc.t)
		if ok != tc.ok {
			t.Errorf("activeSlot(%v) ok = %v, want %v", tc.t, ok, tc.ok)
			continue
		}
		if ok && (!start.Equal(mon(6, 30, 0)) || !end.Equal(mon(8, 30, 0))) {
			t.Errorf("activeSlot(%v) = [%v, %v)", tc.t, start, end)
		}
	}
}

func TestPressToPhotoJustBeforeSlot(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Week, TimeoutAt: mon(6, 34, 0), TicksThrough: mon(4, 0, 0)}, w, mon(6, 28, 30))
	d := Step(s, Button, mon(6, 29, 50), w)
	if d.State.Mode != Photo || d.State.Slot {
		t.Fatalf("after press: %+v", d.State)
	}
	if got := Desired(d.State, w, mon(6, 29, 50)).RotateCron; !slices.Equal(got, []string{"0 4 *", "30 6 1", "45 6 1"}) {
		t.Errorf("desired rotate_cron = %q, want [\"0 4 *\" \"30 6 1\" \"45 6 1\"]", got)
	}
	d = Step(d.State, Timer, mon(6, 30, 0), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Errorf("at slot start: %+v", d.State)
	}
}

func TestPressAfterEarlySlotStartFlips(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Photo, TicksThrough: mon(4, 0, 0)}, w, mon(4, 0, 0))
	shown := Step(s, Timer, mon(6, 29, 56), w)
	if shown.State.Mode != Today || !shown.State.Slot {
		t.Fatalf("early start: %+v", shown.State)
	}
	d := Step(shown.State, Button, mon(6, 29, 58), w)
	if d.State.Mode != Week || !d.State.Slot || !d.State.TimeoutAt.IsZero() {
		t.Fatalf("after press: %+v", d.State)
	}
	got := Desired(d.State, w, mon(6, 29, 58)).RotateCron
	if len(got) < 2 || got[1] != "30 8 1" {
		t.Errorf("desired rotate_cron = %q, want next wake \"30 8 1\"", got)
	}
}

func TestPressAfterEarlyBackToBackStartFlipsSecond(t *testing.T) {
	w := slotWant()
	w.Slots = append(w.Slots, Slot{Days: weekdays, From: 8*60 + 30, To: 9 * 60, View: Week})
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(8, 15, 0))
	shown := Step(s, Timer, mon(8, 29, 56), w)
	if shown.State.Mode != Week || !shown.State.Slot {
		t.Fatalf("early start: %+v", shown.State)
	}
	d := Step(shown.State, Button, mon(8, 29, 58), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Errorf("after press: %+v", d.State)
	}
}

func TestPressAfterSlotEnded(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(8, 15, 0))
	d := Step(s, Button, mon(8, 30, 40), w)
	if d.State.Mode != Week || d.State.Slot || !d.State.TimeoutAt.Equal(mon(8, 36, 0)) {
		t.Errorf("press after slot end: %+v", d.State)
	}
}

func TestPressInLastSecondsOfSlotFlips(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(8, 15, 0))
	d := Step(s, Button, mon(8, 29, 45), w)
	if d.State.Mode != Week || !d.State.Slot || !d.State.TimeoutAt.IsZero() {
		t.Fatalf("press 15 s before slot end: %+v", d.State)
	}
	// Still wakes at the slot's end.
	if got := Desired(d.State, w, mon(8, 29, 45)).RotateCron; !slices.Equal(got, []string{"0 4 *", "30 8 1", "30 6 2"}) {
		t.Errorf("desired rotate_cron = %q, want [\"0 4 *\" \"30 8 1\" \"30 6 2\"]", got)
	}
}

func TestWeekSlotFlippedToTodayNoRedraw(t *testing.T) {
	w := slotWant()
	w.Slots[0].View = Week
	s := settled(State{Mode: Week, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(7, 0, 0))
	d := Step(s, Button, mon(7, 14, 20), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Fatalf("after press: %+v", d.State)
	}
	// No quarter-hour redraw: it would turn the window back to week.
	if got := Desired(d.State, w, mon(7, 14, 20)).RotateCron; !slices.Equal(got, []string{"0 4 *", "30 8 1", "30 6 2"}) {
		t.Errorf("desired rotate_cron = %q, want [\"0 4 *\" \"30 8 1\" \"30 6 2\"]", got)
	}
}

// The 04:00 push carries both the slot start and the redraw after it, so a
// frame whose 06:30 answer never takes effect (it crashed before saving it,
// say) still has 06:45 to wake for.
func TestSecondWakeIsPushed(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Photo, TicksThrough: mon(0, 0, 0)}, w, mon(0, 0, 0))
	d := Step(s, Timer, mon(4, 0, 0), w)
	if got, want := Desired(d.State, w, mon(4, 0, 0)).RotateCron, []string{"0 4 *", "30 6 1", "45 6 1"}; !slices.Equal(got, want) {
		t.Errorf("rotate_cron = %q, want %q", got, want)
	}
}

func TestLostAnswerCostsOneWake(t *testing.T) {
	w := slotWant()
	at4 := Step(settled(State{Mode: Photo, TicksThrough: mon(0, 0, 0)}, w, mon(0, 0, 0)), Timer, mon(4, 0, 0), w)
	// The 06:30 answer is lost: the frame keeps its 04:00 state and schedule,
	// and wakes next on the spare rule.
	sched, err := cron.Parse(Desired(at4.State, w, mon(4, 0, 0)).RotateCron)
	if err != nil {
		t.Fatal(err)
	}
	next := sched.Next(mon(6, 30, 0))
	if !next.Equal(mon(6, 45, 0)) {
		t.Fatalf("after a lost 06:30 answer the frame wakes at %v, want 06:45", next)
	}
	d := Step(at4.State, Timer, next, w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Errorf("at 06:45: %+v", d.State)
	}
	pushes(t, d, "0 4 *", "0 7 1", "15 7 1")
}

// After the slot's last wake, the spare is the next day's start's redraw.
func TestSecondWakeAfterSlotEnd(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(8, 15, 0))
	d := Step(s, Timer, mon(8, 30, 0), w)
	pushes(t, d, "0 4 *", "30 6 2", "45 6 2")
}

// A pressed calendar's spare is whatever follows its timeout.
func TestSecondWakeAfterTimeout(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Photo, TicksThrough: mon(4, 0, 0)}, w, mon(4, 0, 0))
	d := Step(s, Button, mon(10, 0, 0), w)
	pushes(t, d, "0 4 *", "5 10 1", "30 6 2")
}

func TestTickAtSlotStartAdvancesAfter(t *testing.T) {
	w := slotWant()
	w.PhotoSchedule = []string{"30 * *"}
	w.Slots = []Slot{{Days: weekdays, From: 6*60 + 30, To: 7 * 60, View: Today}}
	s := settled(State{Mode: Photo, TicksThrough: mon(5, 30, 0)}, w, mon(5, 30, 0))
	// The photo time and the slot start coincide: the slot shows, and the
	// advance waits for photo mode rather than being lost.
	d := Step(s, Timer, mon(6, 30, 0), w)
	if d.State.Mode != Today || d.State.Advance || !d.State.Pending {
		t.Fatalf("at slot start: %+v", d.State)
	}
	d = Step(d.State, Timer, mon(7, 0, 0), w)
	if d.State.Mode != Photo || !d.State.Advance || d.State.Pending {
		t.Errorf("at slot end: %+v", d.State)
	}
}
