package mode

import (
	"slices"
	"testing"
	"time"
)

var ny = func() *time.Location {
	l, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return l
}()

const nyPOSIX = "EST5EDT,M3.2.0,M11.1.0"

func want() Want {
	return Want{Timezone: nyPOSIX, PhotoSchedule: []string{"0 * *"}, Loc: ny}
}

func at(h, m, s int) time.Time { return time.Date(2026, 11, 29, h, m, s, 0, ny) }

// settled returns s as Step would leave it after pushing its desired config.
func settled(s State, w Want, now time.Time) State {
	s.Valid = true
	s.ConfigHash = hashPush(Desired(s, w, now))
	return s
}

func pushes(t *testing.T, d Decision, want ...string) {
	t.Helper()
	if d.Push == nil {
		t.Fatalf("no push, want rotate_cron %q", want)
	}
	if !slices.Equal(d.Push.RotateCron, want) {
		t.Errorf("rotate_cron = %q, want %q", d.Push.RotateCron, want)
	}
}

func TestFirstContact(t *testing.T) {
	d := Step(State{}, Timer, at(9, 0, 3), want())
	if d.State.Mode != Photo || !d.State.Valid {
		t.Fatalf("state = %+v", d.State)
	}
	if d.Push == nil {
		t.Fatal("no push on first contact")
	}
	wantPush := Push{AutoRotate: true, Timezone: nyPOSIX, RotateCron: []string{"0 * *"}}
	if d.Push.AutoRotate != wantPush.AutoRotate || d.Push.Timezone != wantPush.Timezone || !slices.Equal(d.Push.RotateCron, wantPush.RotateCron) {
		t.Errorf("push = %+v, want %+v", *d.Push, wantPush)
	}
	if d.State.Seed == 0 {
		t.Error("seed is zero")
	}
	if d.State.Advance {
		t.Error("advance on first contact")
	}
	if !d.State.TicksThrough.Equal(at(9, 0, 0)) {
		t.Errorf("ticks through = %v, want 09:00", d.State.TicksThrough)
	}
	other := Step(State{}, Timer, at(9, 0, 4), want())
	if other.State.Seed == d.State.Seed {
		t.Error("different times gave the same seed")
	}
}

func TestButtonCycle(t *testing.T) {
	w := want()
	s := settled(State{Mode: Photo, Seed: 1}, w, at(14, 32, 0))

	d := Step(s, Button, at(14, 32, 10), w)
	if d.State.Mode != Today || !d.State.TimeoutAt.Equal(at(14, 38, 0)) {
		t.Fatalf("after 1st press: %+v", d.State)
	}
	pushes(t, d, "0 * *", "38 14 0")

	d = Step(d.State, Button, at(14, 33, 20), w)
	if d.State.Mode != Week || !d.State.TimeoutAt.Equal(at(14, 39, 0)) {
		t.Fatalf("after 2nd press: %+v", d.State)
	}
	pushes(t, d, "0 * *", "39 14 0")

	d = Step(d.State, Button, at(14, 34, 0), w)
	if d.State.Mode != Photo || !d.State.TimeoutAt.IsZero() {
		t.Fatalf("after 3rd press: %+v", d.State)
	}
	pushes(t, d, "0 * *")
}

func TestTimeoutReturns(t *testing.T) {
	w := want()
	s := settled(State{Mode: Today, TimeoutAt: at(14, 38, 0)}, w, at(14, 33, 0))
	d := Step(s, Timer, at(14, 38, 4), w)
	if d.State.Mode != Photo {
		t.Fatalf("mode = %v", d.State.Mode)
	}
	pushes(t, d, "0 * *")
}

func TestTimeoutAllowsEarlyWake(t *testing.T) {
	w := want()
	s := settled(State{Mode: Week, TimeoutAt: at(14, 38, 0)}, w, at(14, 33, 0))
	// The firmware may wake up to 5 s early.
	if d := Step(s, Timer, at(14, 37, 56), w); d.State.Mode != Photo {
		t.Errorf("mode = %v, want photo", d.State.Mode)
	}
}

func TestHourlySlotDuringCalendar(t *testing.T) {
	w := want()
	s := settled(State{Mode: Today, TimeoutAt: at(15, 3, 0)}, w, at(14, 58, 0))
	d := Step(s, Timer, at(15, 0, 20), w)
	if d.State.Mode != Today {
		t.Errorf("mode = %v, want today", d.State.Mode)
	}
	if d.Push != nil {
		t.Errorf("push = %+v, want none", *d.Push)
	}
}

func TestTimerInPhotoNoPush(t *testing.T) {
	w := want()
	s := settled(State{Mode: Photo, Seed: 5, TicksThrough: at(15, 0, 0)}, w, at(15, 0, 0))
	d := Step(s, Timer, at(16, 0, 2), w)
	if d.State.Mode != Photo || !d.State.Advance || d.State.Seed != 5 {
		t.Errorf("state = %+v", d.State)
	}
	if d.Push != nil {
		t.Errorf("push = %+v, want none", *d.Push)
	}
}

func TestCalendarKeepsPhoto(t *testing.T) {
	w := want()
	s := settled(State{Mode: Photo, Seed: 9}, w, at(10, 0, 0))
	d := Step(s, Button, at(10, 0, 0), w)
	d = Step(d.State, Button, at(10, 0, 30), w)
	d = Step(d.State, Button, at(10, 1, 0), w)
	if d.State.Mode != Photo || d.State.Advance {
		t.Errorf("via buttons: %+v", d.State)
	}
	d = Step(s, Button, at(10, 0, 0), w)
	d = Step(d.State, Timer, d.State.TimeoutAt.Add(2*time.Second), w)
	if d.State.Mode != Photo || d.State.Advance {
		t.Errorf("via timeout: %+v", d.State)
	}
}

func TestConfigChangePushes(t *testing.T) {
	daily := Want{Timezone: nyPOSIX, PhotoSchedule: []string{"0 7 *"}, Loc: ny}
	s := settled(State{Mode: Photo, Seed: 1}, daily, at(8, 0, 0))
	pushes(t, Step(s, Timer, at(8, 0, 0), want()), "0 * *")

	utc := Want{Timezone: "UTC0", PhotoSchedule: []string{"0 * *"}, Loc: ny}
	s = settled(State{Mode: Photo, Seed: 1}, utc, at(8, 0, 0))
	d := Step(s, Timer, at(8, 0, 0), want())
	if d.Push == nil || d.Push.Timezone != nyPOSIX {
		t.Errorf("push = %+v, want timezone %q", d.Push, nyPOSIX)
	}
}

func TestTickDuringCalendarPending(t *testing.T) {
	w := want()
	s := settled(State{Mode: Today, TimeoutAt: at(15, 3, 0), TicksThrough: at(14, 0, 0)}, w, at(14, 58, 0))
	d := Step(s, Timer, at(15, 0, 20), w)
	if d.State.Mode != Today || !d.State.Pending || d.State.Advance {
		t.Fatalf("after tick: %+v", d.State)
	}
	if d.Push != nil {
		t.Errorf("push = %+v, want none", *d.Push)
	}
	d = Step(d.State, Timer, at(15, 3, 0), w)
	if d.State.Mode != Photo || !d.State.Advance || d.State.Pending {
		t.Errorf("after timeout: %+v", d.State)
	}
}

func TestTwoTicksOneAdvance(t *testing.T) {
	w := want()
	s := settled(State{Mode: Week, TimeoutAt: at(16, 3, 0), TicksThrough: at(14, 0, 0)}, w, at(14, 58, 0))
	d := Step(s, Timer, at(15, 0, 20), w)
	d = Step(d.State, Timer, at(16, 0, 20), w)
	if !d.State.Pending || d.State.Advance {
		t.Fatalf("after ticks: %+v", d.State)
	}
	d = Step(d.State, Button, at(16, 1, 0), w)
	if d.State.Mode != Photo || !d.State.Advance || d.State.Pending {
		t.Errorf("after press: %+v", d.State)
	}
}

func TestEarlyTickCountedOnce(t *testing.T) {
	w := want()
	s := settled(State{Mode: Photo, TicksThrough: at(14, 0, 0)}, w, at(14, 0, 0))
	d := Step(s, Timer, at(14, 59, 31), w)
	if !d.State.Advance {
		t.Fatal("early wake: no advance")
	}
	d = Step(d.State, Timer, at(15, 0, 10), w)
	if d.State.Advance {
		t.Error("on-time wake after early one: advanced again")
	}
}

func TestNoTicksNoAdvance(t *testing.T) {
	w := want()
	s := settled(State{Mode: Photo, TicksThrough: at(15, 0, 0)}, w, at(15, 0, 0))
	d := Step(s, Timer, at(15, 20, 0), w)
	if d.State.Advance {
		t.Error("advanced with no tick")
	}
	if !d.State.TicksThrough.Equal(at(15, 0, 0)) {
		t.Errorf("ticks through = %v, want 15:00 (unchanged)", d.State.TicksThrough)
	}
}

func TestOfflineManyTicks(t *testing.T) {
	w := want()
	s := settled(State{Mode: Photo, TicksThrough: at(9, 0, 0)}, w, at(9, 0, 0))
	if d := Step(s, Timer, at(15, 0, 0), w); !d.State.Advance {
		t.Error("no advance")
	}
}

func TestTickAndTimeoutSameWake(t *testing.T) {
	w := want()
	s := settled(State{Mode: Today, TimeoutAt: at(16, 0, 0), TicksThrough: at(15, 0, 0)}, w, at(15, 55, 0))
	d := Step(s, Timer, at(16, 0, 5), w)
	if d.State.Mode != Photo || !d.State.Advance || d.State.Pending {
		t.Errorf("state = %+v", d.State)
	}
}

func TestCycleAdvances(t *testing.T) {
	w := want()
	w.CycleAdvances = true
	s := settled(State{Mode: Photo, Seed: 9}, w, at(10, 0, 0))

	// Pressing all the way round moves on to the next photo.
	d := Step(s, Button, at(10, 0, 0), w)
	d = Step(d.State, Button, at(10, 0, 30), w)
	d = Step(d.State, Button, at(10, 1, 0), w)
	if d.State.Mode != Photo || !d.State.Advance {
		t.Errorf("via buttons: %+v", d.State)
	}

	// The timeout still brings the same photo back.
	d = Step(s, Button, at(10, 0, 0), w)
	d = Step(d.State, Timer, d.State.TimeoutAt.Add(2*time.Second), w)
	if d.State.Mode != Photo || d.State.Advance {
		t.Errorf("via timeout: %+v", d.State)
	}

	// A photo tick while the calendar was up already made the next photo
	// due; pressing through shows that one rather than skipping it too.
	p := settled(State{Mode: Week, Seed: 9, Pending: true, TimeoutAt: at(10, 5, 0)}, w, at(10, 0, 0))
	if d = Step(p, Button, at(10, 1, 0), w); d.State.Mode != Photo || !d.State.Advance || d.State.Pending {
		t.Errorf("with pending: %+v", d.State)
	}
}

func TestCalendarReturnDoesNotAdvance(t *testing.T) {
	w := want()
	s := settled(State{Mode: Photo, Seed: 9, TicksThrough: at(10, 0, 0)}, w, at(10, 0, 0))
	d := Step(s, Button, at(10, 0, 0), w)
	d = Step(d.State, Button, at(10, 0, 30), w)
	d = Step(d.State, Button, at(10, 1, 0), w)
	if d.State.Mode != Photo || d.State.Advance {
		t.Errorf("back to photo: %+v", d.State)
	}
}

func TestPendingReturnAdvancesOnce(t *testing.T) {
	w := want()
	s := settled(State{Mode: Today, TimeoutAt: at(15, 3, 0), TicksThrough: at(14, 0, 0)}, w, at(14, 58, 0))
	d := Step(s, Timer, at(15, 0, 20), w)
	if d.State.Advance || !d.State.Pending {
		t.Fatalf("tick on the calendar: %+v", d.State)
	}
	d = Step(d.State, Timer, at(15, 3, 0), w)
	if d.State.Mode != Photo || !d.State.Advance || d.State.Pending {
		t.Fatalf("back to photo: %+v", d.State)
	}
	// The advance belongs to that fetch only; the next one without a tick
	// re-shows the same photo.
	d = Step(d.State, Timer, at(15, 20, 0), w)
	if d.State.Advance {
		t.Errorf("next wake: %+v", d.State)
	}
}
