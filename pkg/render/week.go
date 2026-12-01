package render

import (
	"image"
	"slices"
	"time"

	"github.com/directionless/photo-frame-server/pkg/calendar"
)

// Week layout, in pixels.
const (
	weekFooterH = 26
	weekHeaderH = 44 // landscape: column header height
	weekLabelW  = 92 // portrait: row label width
	weekLineH   = 22
	// Landscape lists each event on several lines: the time, then the title
	// wrapped to at most weekTitleLines, weekTimeH apart. The next event
	// starts weekEntryGap below, with a dotted rule weekRuleDY under the
	// last line.
	weekTimeH      = 17
	weekTitleLines = 2
	weekEntryGap   = 26
	weekRuleDY     = 9
	weekPad        = 6
	weekEventSize  = 16
)

// weekDays returns the events of the 7 days starting on v.Now's date.
func weekDays(v CalendarView) [7][]calendar.Event {
	var out [7][]calendar.Event
	y, m, d := v.Now.Date()
	loc := v.Now.Location()
	for i := range out {
		start := time.Date(y, m, d+i, 0, 0, 0, 0, loc)
		out[i] = onDay(v.Events, start, time.Date(y, m, d+i+1, 0, 0, 0, 0, loc))
	}
	return out
}

// Week draws 7 days starting today: columns in landscape, rows in portrait.
// Saturday and Sunday are tinted, so the weekend anchors the week wherever
// it falls. Today's header is the highlight color, or on a weekend the
// tint's color at full strength, to match the tint under it.
func Week(v CalendarView, size image.Point, pal Palette) *image.Paletted {
	c := NewCanvas(size, pal)
	days := weekDays(v)
	y, mo, d := v.Now.Date()
	loc := v.Now.Location()
	bodyH := size.Y - weekFooterH
	landscape := size.X >= size.Y
	todayFill := pal.Highlight
	if isWeekend(v.Now) {
		todayFill = pal.Weekend.Color
	}

	for i := 0; i < 7; i++ {
		start := time.Date(y, mo, d+i, 0, 0, 0, 0, loc)
		end := time.Date(y, mo, d+i+1, 0, 0, 0, 0, loc)
		weekend := isWeekend(start)
		ink := Black
		if landscape {
			x0, x1 := i*size.X/7, (i+1)*size.X/7
			if weekend {
				c.Shade(image.Rect(x0, weekHeaderH, x1, bodyH), pal.Weekend)
			}
			if i == 0 {
				c.Rect(image.Rect(x0, 0, x1, weekHeaderH), todayFill)
				ink = inkOn(todayFill)
			} else {
				c.Rect(image.Rect(x0, weekHeaderH-2, x1, weekHeaderH), Black)
				c.Rect(image.Rect(x0, 0, x0+1, bodyH), Black)
			}
			c.TextFit(Faces(22, true), x0+weekPad, 30, x1-x0-2*weekPad, start.Format("Mon 2"), ink)
			c.dayEvents(days[i], start, end, v.Now, x0+weekPad, weekHeaderH+weekLineH, x1-x0-2*weekPad, bodyH, true)
		} else {
			y0, y1 := i*bodyH/7, (i+1)*bodyH/7
			if weekend {
				c.Shade(image.Rect(weekLabelW, y0, size.X, y1), pal.Weekend)
			}
			if i == 0 {
				c.Rect(image.Rect(0, y0, weekLabelW, y1), todayFill)
				ink = inkOn(todayFill)
			} else {
				c.Rect(image.Rect(0, y0, size.X, y0+1), Black)
			}
			c.Text(Faces(22, true), weekPad, y0+28, start.Format("Mon"), ink)
			c.Text(Faces(30, true), weekPad, y0+62, start.Format("2"), ink)
			x := weekLabelW + weekPad
			c.dayEvents(days[i], start, end, v.Now, x, y0+weekLineH, size.X-x-weekPad, y1, false)
		}
	}

	ff := Faces(16, false)
	upd := "Updated " + clock(v.Now)
	c.Rect(image.Rect(0, bodyH, size.X, bodyH+1), Black)
	c.Text(ff, size.X-weekPad-textWidth(ff, upd), size.Y-7, upd, Black)
	if v.Note != "" {
		c.TextFit(Faces(16, true), weekPad, size.Y-7, size.X/2, v.Note, pal.Alert)
	}
	return c.Img
}

// weekLine is one line of a day's list, with its baseline (or, for a rule,
// its row) below the first line's baseline.
type weekLine struct {
	Text string
	Bold bool
	Rule bool // a dotted separator, not text
	Y    int
}

func isWeekend(t time.Time) bool {
	return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday
}

// dayEvents lists one day's events from baseline y down to maxY, in width w,
// with a "+N more" line when they don't all fit. twoLine is for narrow
// columns: see dayPlan.
func (c *Canvas) dayEvents(evs []calendar.Event, start, end, now time.Time, x, y, w, maxY int, twoLine bool) {
	reg, bold := Faces(weekEventSize, false), Faces(weekEventSize, true)
	for _, l := range dayPlan(evs, start, end, now, w, maxY-weekPad-y+weekLineH, twoLine) {
		switch {
		case l.Rule:
			c.DottedLine(x, x+w, y+l.Y)
		case l.Bold:
			c.TextFit(bold, x, y+l.Y, w, l.Text, Black)
		default:
			c.TextFit(reg, x, y+l.Y, w, l.Text, Black)
		}
	}
}

// dayPlan lays out one day's events in width w and avail pixels of height.
// Whole-day events are bold. On one line each, timed events read
// "9:00 Title", or "… Title" if they started the day before. With twoLine,
// "9:00" or "until 0:30" goes in bold on its own line, titles wrap to
// weekTitleLines, and a dotted rule separates events.
func dayPlan(evs []calendar.Event, start, end, now time.Time, w, avail int, twoLine bool) []weekLine {
	reg, bold := Faces(weekEventSize, false), Faces(weekEventSize, true)
	// entry is e's lines, with Y from its first baseline.
	entry := func(e calendar.Event) []weekLine {
		allDay := coversDay(e, start, end)
		if !twoLine {
			switch {
			case allDay:
				return []weekLine{{Text: e.Title, Bold: true}}
			case e.Start.Before(start):
				return []weekLine{{Text: "… " + e.Title}}
			}
			return []weekLine{{Text: clock(e.Start) + " " + e.Title}}
		}
		var out []weekLine
		face := bold
		if !allDay {
			when := clock(e.Start)
			if e.Start.Before(start) {
				when = "until " + clock(e.End)
			}
			out = append(out, weekLine{Text: when, Bold: true})
			face = reg
		}
		for _, t := range wrapText(face, e.Title, w, weekTitleLines) {
			out = append(out, weekLine{Text: t, Bold: allDay, Y: len(out) * weekTimeH})
		}
		return out
	}
	height := func(e calendar.Event) int {
		if !twoLine {
			return weekLineH
		}
		return (len(entry(e))-1)*weekTimeH + weekEntryGap
	}
	shown, more := dayShown(evs, now, avail, height)
	var out []weekLine
	y := 0
	for i, e := range shown {
		lines := entry(e)
		if twoLine && i > 0 {
			out = append(out, weekLine{Rule: true, Y: y - weekEntryGap + weekRuleDY})
		}
		for _, l := range lines {
			l.Y += y
			out = append(out, l)
		}
		y += height(e)
	}
	if more > 0 {
		out = append(out, weekLine{Text: overflowText(more), Y: y})
	}
	return out
}

// dayShown picks the events that fit in avail pixels, each taking height(e).
// When they overflow, timed events that ended before now are dropped first,
// earliest first; if they still overflow, weekLineH is kept for "+N more".
func dayShown(evs []calendar.Event, now time.Time, avail int, height func(calendar.Event) int) ([]calendar.Event, int) {
	evs = slices.Clone(evs)
	total := 0
	for _, e := range evs {
		total += height(e)
	}
	for total > avail {
		i := slices.IndexFunc(evs, func(e calendar.Event) bool { return !e.AllDay && !e.End.After(now) })
		if i < 0 {
			break
		}
		total -= height(evs[i])
		evs = slices.Delete(evs, i, i+1)
	}
	if total <= avail {
		return evs, 0
	}
	n, used := 0, 0
	for n < len(evs) && used+height(evs[n]) <= avail-weekLineH {
		used += height(evs[n])
		n++
	}
	return evs[:n], len(evs) - n
}
