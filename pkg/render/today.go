package render

import (
	"fmt"
	"image"
	"slices"
	"sort"
	"time"

	"golang.org/x/image/font"

	"github.com/directionless/photo-frame-server/pkg/calendar"
)

// CalendarView is what the calendar screens show.
type CalendarView struct {
	Now    time.Time // in the display location
	Events []calendar.Event
	Note   string // e.g. "Calendar unavailable"; empty normally
}

// Today layout, in pixels.
const (
	todayMargin    = 24
	todayRuleY     = 80
	todayFirstBase = 127
	todayLineH     = 44
	todayNoteH     = 32
)

// HighlightLead is how far ahead an event is highlighted: one starting later
// than this isn't marked yet, so the screen isn't pointing at the evening
// first thing in the morning.
const HighlightLead = 2 * time.Hour

// Soon reports whether e has started or starts within HighlightLead of now.
// The day view highlights the first timed event that is Soon and hasn't
// ended.
func Soon(e calendar.Event, now time.Time) bool {
	return !e.Start.After(now.Add(HighlightLead))
}

type item struct {
	When, Title string
	Highlight   bool // the first timed event in progress or starting soon
	Ended       bool // a timed event that is over
}

func dayBounds(t time.Time) (start, end time.Time) {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location()), time.Date(y, m, d+1, 0, 0, 0, 0, t.Location())
}

// coversDay reports whether e should be shown as "all day" on [start, end).
func coversDay(e calendar.Event, start, end time.Time) bool {
	return e.AllDay || (!e.Start.After(start) && !e.End.Before(end))
}

// onDay returns the events overlapping [start, end): whole-day ones first,
// then by start time.
func onDay(evs []calendar.Event, start, end time.Time) []calendar.Event {
	var out []calendar.Event
	for _, e := range evs {
		if e.Start.Before(end) && (e.End.After(start) || !e.Start.Before(start)) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ai, aj := coversDay(out[i], start, end), coversDay(out[j], start, end)
		if ai != aj {
			return ai
		}
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].Title < out[j].Title
	})
	return out
}

func clock(t time.Time) string { return fmt.Sprintf("%d:%02d", t.Hour(), t.Minute()) }

func todayItems(v CalendarView) []item {
	start, end := dayBounds(v.Now)
	var items []item
	highlighted := false
	for _, e := range onDay(v.Events, start, end) {
		it := item{Title: e.Title}
		switch {
		case coversDay(e, start, end):
			it.When = "All day"
		case e.Start.Before(start):
			it.When = "until " + clock(e.End)
		default:
			it.When = clock(e.Start)
		}
		if it.When != "All day" {
			if !e.End.After(v.Now) {
				it.Ended = true
			} else if !highlighted && Soon(e, v.Now) {
				it.Highlight, highlighted = true, true
			}
		}
		items = append(items, it)
	}
	return items
}

func (it item) line() string { return it.When + "  " + it.Title }

// todayLines returns at most maxLines of today's entries as text, and how
// many did not fit.
func todayLines(v CalendarView, maxLines int) ([]string, int) {
	items := todayItems(v)
	more := 0
	if len(items) > maxLines {
		more = len(items) - maxLines
		items = items[:maxLines]
	}
	lines := make([]string, len(items))
	for i, it := range items {
		lines[i] = it.line()
	}
	return lines, more
}

func todayCapacity(size image.Point, note bool) int {
	limit := size.Y - todayMargin
	if note {
		limit -= todayNoteH
	}
	return (limit-todayFirstBase)/todayLineH + 1
}

// todayPlan is what Today draws: the entries that fit and the overflow count.
// When entries overflow, events that have ended are dropped first, earliest
// first; if they still overflow, the last line is used for "+N more".
func todayPlan(v CalendarView, size image.Point) ([]item, int) {
	items := todayItems(v)
	capacity := todayCapacity(size, v.Note != "")
	for drop := len(items) - capacity; drop > 0; drop-- {
		i := slices.IndexFunc(items, func(it item) bool { return it.Ended })
		if i < 0 {
			break
		}
		items = slices.Delete(items, i, i+1)
	}
	if len(items) <= capacity {
		return items, 0
	}
	shown := capacity - 1
	return items[:shown], len(items) - shown
}

func overflowText(n int) string { return fmt.Sprintf("+%d more", n) }

// todayDrawn is the text of each line Today draws, in order.
func todayDrawn(v CalendarView, size image.Point) []string {
	items, more := todayPlan(v, size)
	var out []string
	for _, it := range items {
		out = append(out, it.line())
	}
	if more > 0 {
		out = append(out, overflowText(more))
	}
	return out
}

// Today draws the day's schedule.
func Today(v CalendarView, size image.Point, pal Palette) *image.Paletted {
	c := NewCanvas(size, pal)
	m, w := todayMargin, size.X

	upd := "Updated " + clock(v.Now)
	uf := Faces(20, false)
	uw := textWidth(uf, upd)
	c.Text(uf, w-m-uw, 56, upd, Black)
	hf := Faces(40, true)
	c.TextFit(hf, m, 60, w-2*m-uw-16, dateHeader(hf, v.Now, w-2*m-uw-16), Black)
	c.Rect(image.Rect(m, todayRuleY, w-m, todayRuleY+3), Black)

	timeFace, titleFace := Faces(28, true), Faces(28, false)
	timeW := textWidth(timeFace, "until 23:59") + 16
	items, more := todayPlan(v, size)
	y := todayFirstBase
	for _, it := range items {
		col := Black
		if it.Highlight {
			col = pal.Highlight
			c.Rect(image.Rect(m-16, y-24, m-8, y+6), pal.Highlight)
		}
		c.Text(timeFace, m, y, it.When, col)
		c.TextFit(titleFace, m+timeW, y, w-m-(m+timeW), it.Title, Black)
		y += todayLineH
	}
	if more > 0 {
		c.Text(titleFace, m, y, overflowText(more), Black)
	}
	if len(items) == 0 {
		c.Text(titleFace, m, todayFirstBase, "Nothing scheduled", Black)
	}
	if v.Note != "" {
		c.TextFit(Faces(22, true), m, size.Y-m+4, w-2*m, v.Note, pal.Alert)
	}
	return c.Img
}

// dateHeader is the long date if it fits in maxW, else a short one.
func dateHeader(face font.Face, t time.Time, maxW int) string {
	if long := t.Format("Monday, January 2"); textWidth(face, long) <= maxW {
		return long
	}
	return t.Format("Mon, Jan 2")
}
