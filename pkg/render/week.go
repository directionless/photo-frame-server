package render

import (
	"image"
	"slices"
	"time"

	"github.com/directionless/photo-frame-server/pkg/calendar"
)

// Week layout, in pixels.
const (
	weekFooterH   = 26
	weekHeaderH   = 44 // landscape: column header height
	weekLabelW    = 92 // portrait: row label width
	weekLineH     = 22
	weekPad       = 6
	weekEventSize = 16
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
func Week(v CalendarView, size image.Point, pal Palette) *image.Paletted {
	c := NewCanvas(size, pal)
	days := weekDays(v)
	y, mo, d := v.Now.Date()
	loc := v.Now.Location()
	bodyH := size.Y - weekFooterH
	landscape := size.X >= size.Y

	for i := 0; i < 7; i++ {
		start := time.Date(y, mo, d+i, 0, 0, 0, 0, loc)
		end := time.Date(y, mo, d+i+1, 0, 0, 0, 0, loc)
		ink := uint8(Black)
		if landscape {
			x0, x1 := i*size.X/7, (i+1)*size.X/7
			if i == 0 {
				c.Rect(image.Rect(x0, 0, x1, weekHeaderH), pal.Accent)
				ink = White
			} else {
				c.Rect(image.Rect(x0, weekHeaderH-2, x1, weekHeaderH), Black)
				c.Rect(image.Rect(x0, 0, x0+1, bodyH), Black)
			}
			c.TextFit(Faces(22, true), x0+weekPad, 30, x1-x0-2*weekPad, start.Format("Mon 2"), ink)
			c.dayEvents(days[i], start, end, v.Now, x0+weekPad, weekHeaderH+weekLineH, x1-x0-2*weekPad, bodyH)
		} else {
			y0, y1 := i*bodyH/7, (i+1)*bodyH/7
			if i == 0 {
				c.Rect(image.Rect(0, y0, weekLabelW, y1), pal.Accent)
				ink = White
			} else {
				c.Rect(image.Rect(0, y0, size.X, y0+1), Black)
			}
			c.Text(Faces(22, true), weekPad, y0+28, start.Format("Mon"), ink)
			c.Text(Faces(30, true), weekPad, y0+62, start.Format("2"), ink)
			x := weekLabelW + weekPad
			c.dayEvents(days[i], start, end, v.Now, x, y0+weekLineH, size.X-x-weekPad, y1)
		}
	}

	ff := Faces(16, false)
	upd := "Updated " + clock(v.Now)
	c.Rect(image.Rect(0, bodyH, size.X, bodyH+1), Black)
	c.Text(ff, size.X-weekPad-textWidth(ff, upd), size.Y-7, upd, Black)
	if v.Note != "" {
		c.TextFit(Faces(16, true), weekPad, size.Y-7, size.X/2, v.Note, pal.Accent)
	}
	return c.Img
}

// dayEvents lists one day's events from baseline y down to maxY, with a
// "+N more" line when they don't all fit.
func (c *Canvas) dayEvents(evs []calendar.Event, start, end, now time.Time, x, y, w, maxY int) {
	reg, bold := Faces(weekEventSize, false), Faces(weekEventSize, true)
	capacity := (maxY-weekPad-y)/weekLineH + 1
	if capacity < 1 {
		return
	}
	shown, more := dayShown(evs, now, capacity)
	for _, e := range shown {
		switch {
		case coversDay(e, start, end):
			c.TextFit(bold, x, y, w, e.Title, Black)
		case e.Start.Before(start):
			c.TextFit(reg, x, y, w, "… "+e.Title, Black)
		default:
			c.TextFit(reg, x, y, w, clock(e.Start)+" "+e.Title, Black)
		}
		y += weekLineH
	}
	if more > 0 {
		c.Text(reg, x, y, overflowText(more), Black)
	}
}

// dayShown picks the events that fit in capacity lines. When they overflow,
// timed events that ended before now are dropped first, earliest first; if
// they still overflow, the last line is kept for "+N more".
func dayShown(evs []calendar.Event, now time.Time, capacity int) ([]calendar.Event, int) {
	evs = slices.Clone(evs)
	for drop := len(evs) - capacity; drop > 0; drop-- {
		i := slices.IndexFunc(evs, func(e calendar.Event) bool { return !e.AllDay && !e.End.After(now) })
		if i < 0 {
			break
		}
		evs = slices.Delete(evs, i, i+1)
	}
	if len(evs) <= capacity {
		return evs, 0
	}
	return evs[:capacity-1], len(evs) - (capacity - 1)
}
