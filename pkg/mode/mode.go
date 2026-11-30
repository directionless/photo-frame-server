// Package mode is the frame's screen cycle: photo → today → week → photo on
// each button press, back to photo 5 minutes after the last press. It is pure
// logic; the state travels in the frame's ETag (see etag.go).
package mode

import (
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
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
	Seed       uint32    // shuffle seed, random per frame
	Pos        uint32    // position in the photo sequence; see photos.Pick
	ListHash   uint32    // hash of the photo pool's listing when Seed was chosen
	Content    [4]byte   // hash of what's on screen; set by caller, used for 304
	Valid      bool      // false = no prior state

	Slot           bool      // the calendar is up because a slot started it, not a button press
	Pending        bool      // a photo tick happened while a calendar was up; advance when it ends
	DismissedUntil time.Time // a button press ended a slot; it stays dismissed until then; minute-aligned, zero = none
	TicksThrough   time.Time // photo ticks up to this minute are already accounted for; minute-aligned, zero = none
}

// Want is what the server wants the frame configured with, from config.
type Want struct {
	Timezone      string // POSIX rule pushed to the frame
	PhotoSchedule []string
	Loc           *time.Location // the same zone, for formatting rules
	Slots         []Slot         // scheduled calendar views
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
// plus a rule for the timeout minute while the calendar is up.
func Desired(s State, w Want) Push {
	rules := append([]string(nil), w.PhotoSchedule...)
	if s.Mode != Photo && !s.TimeoutAt.IsZero() {
		rules = append(rules, cron.ExactRule(s.TimeoutAt.In(w.Loc)))
	}
	return Push{AutoRotate: true, Timezone: w.Timezone, RotateCron: rules}
}

// Decision is the outcome of one fetch.
type Decision struct {
	State State
	Push  *Push // non-nil ⇒ send it
}

// Step decides the next state.
//
//   - No prior state: photo mode, a fresh shuffle seed, position 0.
//   - Button: photo → today → week → photo. Entering today/week sets the
//     timeout to 5 minutes from now, rounded up to the minute; entering photo
//     clears it.
//   - Timer in today/week at or after the timeout (allowing 30 s early): back
//     to photo. Otherwise stay.
//   - Timer in photo: the next photo (Pos+1).
//   - Returning to photo keeps Pos, so the photo from before the calendar
//     comes back. Button presses never change Pos.
//   - The desired config is pushed when there was no prior state or it
//     differs from what was last pushed.
func Step(prev State, wk Wake, now time.Time, w Want) Decision {
	s := prev
	if !prev.Valid {
		s = State{Mode: Photo, Seed: seedFrom(now), Valid: true}
	} else {
		switch {
		case wk == Button:
			s.Mode = (s.Mode + 1) % numModes
			if s.Mode == Photo {
				s.TimeoutAt = time.Time{}
			} else {
				s.TimeoutAt = ceilMinute(now.Add(Timeout))
			}
		case s.Mode != Photo:
			if !now.Before(s.TimeoutAt.Add(-earlyWake)) {
				s.Mode, s.TimeoutAt = Photo, time.Time{}
			}
		default:
			s.Pos++
		}
	}
	d := Desired(s, w)
	s.ConfigHash = hashPush(d)
	dec := Decision{State: s}
	if !prev.Valid || s.ConfigHash != prev.ConfigHash {
		dec.Push = &d
	}
	return dec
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
