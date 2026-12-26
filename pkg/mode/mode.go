// Package mode is the frame's screen cycle: photo → today → week → photo on
// each button press (optionally the next photo; see Want.CycleAdvances),
// back to the same photo 5 minutes after the last press, and a
// calendar view during each scheduled slot, where a press flips between
// today and week. It is pure logic; the state
// travels in the frame's ETag (see etag.go).
package mode

import (
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"slices"
	"time"

	"github.com/directionless/photo-frame-server/pkg/cron"
)

// Mode is what the frame shows.
type Mode uint8

const (
	Photo Mode = iota
	Today
	Week
	numModes
)

func (m Mode) String() string {
	switch m {
	case Photo:
		return "photo"
	case Today:
		return "today"
	case Week:
		return "week"
	default:
		return "unknown"
	}
}

// Wake is why the frame asked for a picture.
type Wake uint8

const (
	Timer Wake = iota
	Button
)

func (w Wake) String() string {
	if w == Button {
		return "button"
	}
	return "timer"
}

// Timeout is how long the calendar stays up after the last press.
const Timeout = 5 * time.Minute

// earlyWake is how early a timer wake may arrive and still count as the
// timeout (the firmware re-sleeps wakes more than 5 s early).
const earlyWake = 30 * time.Second

// State is what the server remembers about a frame, via its ETag.
type State struct {
	Mode       Mode
	TimeoutAt  time.Time // zero in Photo; minute-aligned
	ConfigHash uint32    // hash of the last pushed Push
	Seed       uint32    // the pass's shuffle seed; see photos.Cursor
	Fit        uint32    // rank of the last fits-stream photo shown in the pass; 0 = none yet
	Misfit     uint32    // rank of the last misfit shown in the pass (the second of its pair); 0 = none yet
	LastMisfit bool      // the screen shown came from the misfit stream
	Portrait   bool      // the orientation the pass was ranked for
	Content    [4]byte   // hash of what's on screen; set by caller, used for 304
	Valid      bool      // false = no prior state

	Slot         bool      // the calendar is up because a slot started it, not a button press
	Pending      bool      // a photo tick happened while a calendar was up; advance when it ends
	TicksThrough time.Time // photo ticks up to this minute are already accounted for; minute-aligned, zero = none

	Advance bool // set by Step, consumed by Render; not in the ETag
}

// Want is what the server wants the frame configured with, from config.
type Want struct {
	Timezone      string // POSIX rule pushed to the frame
	PhotoSchedule []string
	Loc           *time.Location // the same zone, for formatting rules
	Slots         []Slot         // scheduled calendar views

	// CycleAdvances makes a press that ends the cycle (week → photo) move on
	// to the next photo, so one button can skip a photo. The timeout still
	// brings the same photo back. For firmware with a single button; one
	// with a separate skip button would leave it off.
	CycleAdvances bool
}

// Slot is a scheduled calendar view: on the given days, from From up to (not
// including) To, the frame shows View.
type Slot struct {
	Days     cron.Days
	From, To int  // minutes after local midnight; To is exclusive
	View     Mode // Today or Week
}

// Push is the X-Config-Payload "config" object.
type Push struct {
	AutoRotate bool     `json:"auto_rotate"`
	Timezone   string   `json:"timezone"`
	RotateCron []string `json:"rotate_cron"`
}

// Desired is the config the frame should run in state s: the photo schedule,
// plus an exact rule for each of the server-chosen next wake and the one
// after it (see nextWakes).
func Desired(s State, w Want, now time.Time) Push {
	rules := append([]string(nil), w.PhotoSchedule...)
	for _, t := range nextWakes(s, w, now) {
		if r := cron.ExactRule(t.In(w.Loc)); !slices.Contains(rules, r) {
			rules = append(rules, r)
		}
	}
	return Push{AutoRotate: true, Timezone: w.Timezone, RotateCron: rules}
}

// nextWakes is the server's next wake (see nextWake) and the one after it,
// found by playing a timer wake at the first forward. The second is a spare:
// every answer replaces the frame's schedule, so the frame only reaches it
// when the answer at the first never took effect (it crashed before saving
// it, or the connection dropped). Then the lost answer costs one wake, rather
// than every server wake until the next photo time.
func nextWakes(s State, w Want, now time.Time) []time.Time {
	first := nextWake(s, w, now)
	if first.IsZero() {
		return nil
	}
	then := transition(s, classify(s, Timer, first, w), first, w)
	if second := nextWake(then, w, first); second.After(first) {
		return []time.Time{first, second}
	}
	return []time.Time{first}
}

// Decision is the outcome of one fetch.
type Decision struct {
	State State
	Push  *Push // non-nil ⇒ send it
}

// Step decides the next state, in three stages: classify works out which
// triggers are true at this fetch, transition applies them, and Desired
// schedules the next wake.
//
// A slot is active when now's local weekday is in its days and
// from <= now < to, and live when it is active allowing 30 s early. The
// screen moves by the first rule that matches:
//
//   - Button on a slot's screen with a slot active now or live: flip
//     between today and week. The screen stays the slot's, with no timeout.
//   - Button otherwise: photo → today → week → photo, a slot's screen
//     counting as its view. Entering today/week sets the timeout to 5
//     minutes from now, rounded up to the minute; entering photo clears it,
//     and with CycleAdvances moves on to the next photo. The screen is no
//     longer a slot's.
//   - A timer wake or first contact with a slot live: the slot's view, with
//     Slot set and no timeout.
//   - A timer wake on a slot's screen with no slot live: back to photo.
//   - A timer wake on a pressed today/week at or after the timeout (allowing
//     30 s early): back to photo.
//   - Otherwise stay.
//
// Alongside the screen:
//
//   - No prior state: photo mode, a fresh shuffle seed, cursors 0, and
//     photo ticks counted through now; then a live slot takes over.
//   - Photo tick: on a timer wake, a photo_schedule time in
//     (TicksThrough, now + 30 s]; TicksThrough then moves to that bound,
//     floored to the minute. Several photo times passed still make one tick.
//     With no TicksThrough yet, it is set without a tick. A wake with nothing
//     to count leaves it alone (the window held no photo time), so the state,
//     and the ETag, stay the same. Button wakes leave it alone too.
//   - Advance asks Render for the next photo; Step does not know the
//     listing, so the cursors themselves move there. Advance is set by this
//     fetch alone: Step clears any left from the previous one.
//   - A tick in photo sets Advance. A tick on a calendar screen, or on a
//     wake that leaves photo for one, sets Pending instead, and returning to
//     photo applies it as Advance, once, however many ticks there were.
//   - With CycleAdvances, a press back to photo advances it once, counting
//     a pending advance as that one.
//   - Otherwise returning to photo leaves Advance unset, so the photo from
//     before the calendar comes back. Button presses never set it.
//   - The next wake (see nextWake), and the one after it as a spare, are
//     pushed as exact rules after the photo schedule. The desired config is pushed when there was no prior state or
//     it differs from what was last pushed.
func Step(prev State, wk Wake, now time.Time, w Want) Decision {
	s := transition(prev, classify(prev, wk, now, w), now, w)
	d := Desired(s, w, now)
	s.ConfigHash = hashPush(d)
	dec := Decision{State: s}
	if !prev.Valid || s.ConfigHash != prev.ConfigHash {
		dec.Push = &d
	}
	return dec
}

// triggers is what is true at one fetch.
type triggers struct {
	first        bool      // no prior state
	button       bool      // a press
	slotPress    bool      // a press on a slot's screen with a slot active now or live
	slotLive     bool      // a timer wake or first contact with a slot live
	slot         Slot      // the live slot, when slotLive
	timeoutDue   bool      // a timer wake on a pressed calendar screen at or after its timeout
	photoTick    bool      // a timer wake with a photo time since the last counted one
	ticksThrough time.Time // TicksThrough after this fetch
}

// classify works out the triggers for a fetch.
func classify(prev State, wk Wake, now time.Time, w Want) triggers {
	eff := now.Add(earlyWake)
	floor := eff.Truncate(time.Minute)
	if wk == Button && prev.Valid {
		t := triggers{button: true, ticksThrough: prev.TicksThrough}
		// On a slot's screen, a press flips the view while a slot is active
		// now, or within earlyWake (a slot shown early). A press just after
		// the slot ended, before the frame's end-of-slot wake, is a press in
		// photo mode.
		if prev.Slot {
			_, _, _, atNow := activeSlot(w, now)
			_, _, _, atEff := activeSlot(w, eff)
			t.slotPress = atNow || atEff
		}
		return t
	}
	var t triggers
	if sl, _, _, ok := activeSlot(w, eff); ok {
		t.slotLive, t.slot = true, sl
	}
	if !prev.Valid {
		t.first, t.ticksThrough = true, floor
		return t
	}
	t.timeoutDue = prev.Mode != Photo && !prev.Slot && !now.Before(prev.TimeoutAt.Add(-earlyWake))
	t.ticksThrough = prev.TicksThrough
	if prev.TicksThrough.IsZero() {
		t.ticksThrough = floor
	} else if photo, err := cron.Parse(w.PhotoSchedule); err == nil && photo.AnyIn(prev.TicksThrough.In(w.Loc), eff) {
		t.photoTick, t.ticksThrough = true, floor
	}
	return t
}

// transition gives the state after a fetch with triggers t.
func transition(prev State, t triggers, now time.Time, w Want) State {
	var s State
	if t.first {
		s = State{Mode: Photo, Seed: seedFrom(now), Valid: true, TicksThrough: t.ticksThrough}
	} else {
		s = prev
		s.Advance = false
		s.TicksThrough = t.ticksThrough
		if t.photoTick {
			if s.Mode == Photo {
				s.Advance = true
			} else {
				s.Pending = true
			}
		}
	}
	switch {
	case t.slotPress:
		if s.Mode == Today {
			s.Mode = Week
		} else {
			s.Mode = Today
		}
	case t.button:
		s.Slot = false
		s.Mode = (s.Mode + 1) % numModes
		if s.Mode == Photo {
			if w.CycleAdvances {
				s.Pending = true
			}
			s = toPhoto(s)
		} else {
			s.TimeoutAt = ceilMinute(now.Add(Timeout))
		}
	case t.slotLive:
		s.Mode, s.Slot, s.TimeoutAt = t.slot.View, true, time.Time{}
	case s.Slot:
		s = toPhoto(s)
	case t.timeoutDue:
		s = toPhoto(s)
	}
	// A tick in photo on a wake that leaves photo (a slot starting) waits
	// for the return, as Render only advances on the photo screen.
	if s.Advance && s.Mode != Photo {
		s.Advance, s.Pending = false, true
	}
	return s
}

// toPhoto puts s on the photo screen, applying a pending advance.
func toPhoto(s State) State {
	s.Mode, s.Slot, s.TimeoutAt = Photo, false, time.Time{}
	if s.Pending {
		s.Advance = true
		s.Pending = false
	}
	return s
}

// nextWake is when the frame should next wake for the server's sake, beyond
// its photo schedule; zero means no such wake. It is the earliest of: the
// timeout on a pressed calendar screen; the slot's end on a slot's screen,
// and on a today slot showing today the first quarter hour before that end;
// and the next start of a slot.
func nextWake(s State, w Want, now time.Time) time.Time {
	eff := now.Add(earlyWake)
	// Slot starts count from now, so a press in the 30 s before a start still
	// wakes for it. On a slot's screen they count from eff instead: a start in
	// (now, eff] there is the slot already showing. Elsewhere such a start
	// can't have been handled, as a timer wake would have made it live.
	from := now
	var timeout, end, refresh time.Time
	switch {
	case s.Slot:
		from = eff
		// A slot ending within earlyWake (a press in its last seconds) still
		// needs its end wake.
		sl, _, e, ok := activeSlot(w, eff)
		if !ok {
			sl, _, e, ok = activeSlot(w, now)
		}
		if ok {
			end = e
			// Redraw only a today slot showing today: on a week slot flipped
			// to today, a redraw would turn it back to week.
			if r := nextRefresh(eff, w.Loc); s.Mode == Today && sl.View == Today && r.Before(end) {
				refresh = r
			}
		}
	case s.Mode != Photo:
		timeout = s.TimeoutAt
	}
	return earliest(timeout, end, refresh, nextSlotStart(w, from))
}

func ceilMinute(t time.Time) time.Time {
	c := t.Truncate(time.Minute)
	if c.Before(t) {
		c = c.Add(time.Minute)
	}
	return c
}

func seedFrom(now time.Time) uint32 {
	h := fnv.New32a()
	_ = binary.Write(h, binary.BigEndian, now.UnixNano())
	if v := h.Sum32(); v != 0 {
		return v
	}
	return 1
}

func hashPush(p Push) uint32 {
	b, _ := json.Marshal(p) // a struct of strings and bools cannot fail
	h := fnv.New32a()
	h.Write(b)
	return h.Sum32()
}
