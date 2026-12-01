package render

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/directionless/photo-frame-server/pkg/calendar"
)

var update = flag.Bool("update", false, "rewrite golden images")

var ny = func() *time.Location {
	l, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return l
}()

func d(day, h, m int) time.Time { return time.Date(2026, 11, day, h, m, 0, 0, ny) }

func fixture() CalendarView {
	ev := []calendar.Event{
		{Title: "Grandma visiting", Start: d(28, 0, 0), End: time.Date(2026, 12, 2, 0, 0, 0, 0, ny), AllDay: true},
		{Title: "Recycling day", Start: d(29, 0, 0), End: d(30, 0, 0), AllDay: true},
		{Title: "Late movie", Start: d(29, 23, 30), End: d(30, 0, 30)},
		{Title: strings.Repeat("Very long meeting title that goes on ", 4), Start: d(29, 16, 0), End: d(29, 17, 0)},
		{Title: "Dentist", Start: d(30, 9, 0), End: d(30, 10, 0)},
		{Title: "Book club", Start: time.Date(2026, 12, 3, 19, 0, 0, 0, ny), End: time.Date(2026, 12, 3, 21, 0, 0, 0, ny)},
	}
	for i := 0; i < 11; i++ {
		ev = append(ev, calendar.Event{Title: fmt.Sprintf("Event %d", i+1), Start: d(29, 7+i, 15), End: d(29, 7+i, 45)})
	}
	return CalendarView{Now: d(29, 14, 32), Events: ev}
}

func TestGolden(t *testing.T) {
	for _, screen := range []struct {
		name string
		fn   func(CalendarView, image.Point, Palette) *image.Paletted
	}{{"today", Today}, {"week", Week}} {
		for _, pal := range []Palette{Spectra6, Mono} {
			for _, size := range []image.Point{{800, 480}, {480, 800}} {
				name := fmt.Sprintf("%s-%s-%dx%d", screen.name, pal.Name, size.X, size.Y)
				t.Run(name, func(t *testing.T) {
					img := screen.fn(fixture(), size, pal)
					if img.Bounds().Size() != size {
						t.Fatalf("size %v, want %v", img.Bounds().Size(), size)
					}
					golden(t, name, img)
				})
			}
		}
	}
}

func golden(t *testing.T, name string, img *image.Paletted) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name+".png")
	if *update {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	want, err := png.Decode(f)
	_ = f.Close() // read-only
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if want.Bounds() != b {
		t.Fatalf("golden size %v, got %v", want.Bounds(), b)
	}
	diff := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r1, g1, b1, _ := img.At(x, y).RGBA()
			r2, g2, b2, _ := want.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 {
				diff++
			}
		}
	}
	if diff > 0 {
		t.Errorf("%d pixels differ from %s (run with -update if the change is intended)", diff, path)
	}
}

func TestOnlyPaletteColors(t *testing.T) {
	for _, pal := range []Palette{Spectra6, Mono} {
		for _, fn := range []func(CalendarView, image.Point, Palette) *image.Paletted{Today, Week} {
			v := fixture()
			v.Note = "Calendar unavailable"
			img := fn(v, image.Pt(800, 480), pal)
			for _, p := range img.Pix {
				if int(p) >= len(pal.Colors) {
					t.Fatalf("%s: index %d outside palette", pal.Name, p)
				}
			}
		}
	}
}

func TestOverflow(t *testing.T) {
	v := CalendarView{Now: d(29, 0, 0)} // none of the events has ended
	for i := 0; i < 30; i++ {
		v.Events = append(v.Events, calendar.Event{Title: fmt.Sprintf("E%d", i), Start: d(29, 0, i), End: d(29, 0, i+1)})
	}
	lines, more := todayLines(v, 6)
	if len(lines) != 6 || more != 24 {
		t.Errorf("todayLines = %d lines, %d more; want 6, 24", len(lines), more)
	}
	lines, more = todayLines(v, 40)
	if len(lines) != 30 || more != 0 {
		t.Errorf("roomy todayLines = %d lines, %d more", len(lines), more)
	}
	// What the screen draws ends with a "+N more" line, and the counts add up.
	drawn := todayDrawn(v, image.Pt(800, 480))
	last := drawn[len(drawn)-1]
	var n int
	if _, err := fmt.Sscanf(last, "+%d more", &n); err != nil {
		t.Fatalf("last drawn line %q is not +N more", last)
	}
	if shown := len(drawn) - 1; shown+n != 30 {
		t.Errorf("%d shown + %d more != 30", shown, n)
	}
}

func TestTodayOrder(t *testing.T) {
	lines, _ := todayLines(fixture(), 50)
	if !strings.HasPrefix(lines[0], "All day") || !strings.HasPrefix(lines[1], "All day") {
		t.Errorf("all-day events not first: %q", lines[:2])
	}
	if !strings.HasPrefix(lines[2], "7:15") {
		t.Errorf("first timed event = %q", lines[2])
	}
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "23:30") {
		t.Errorf("last event = %q", last)
	}
}

func TestMultiDayOnEachDay(t *testing.T) {
	days := weekDays(fixture())
	has := func(i int, title string) bool {
		for _, e := range days[i] {
			if e.Title == title {
				return true
			}
		}
		return false
	}
	for i := 0; i < 3; i++ {
		if !has(i, "Grandma visiting") {
			t.Errorf("day %d lacks the multi-day event", i)
		}
	}
	if has(3, "Grandma visiting") {
		t.Error("multi-day event shown on Dec 2, after it ended")
	}
	if !has(1, "Late movie") {
		t.Error("event crossing midnight missing from the next day")
	}
	if !has(4, "Book club") {
		t.Error("Dec 3 lacks Book club")
	}
}

func TestDSTDay(t *testing.T) {
	v := CalendarView{
		Now:    time.Date(2026, 3, 8, 9, 0, 0, 0, ny),
		Events: []calendar.Event{{Title: "Early", Start: time.Date(2026, 3, 8, 1, 30, 0, 0, ny), End: time.Date(2026, 3, 8, 3, 30, 0, 0, ny)}},
	}
	lines, _ := todayLines(v, 10)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "1:30") {
		t.Errorf("lines = %q", lines)
	}
}

func TestPastEventsDropFirst(t *testing.T) {
	drawn := todayDrawn(fixture(), image.Pt(800, 480)) // now is 14:32
	if !slices.Contains(drawn, "14:15  Event 8") {
		t.Errorf("current event missing from %q", drawn)
	}
	if slices.Contains(drawn, "7:15  Event 1") {
		t.Errorf("an ended event is shown while later ones overflow: %q", drawn)
	}
	if !strings.HasPrefix(drawn[0], "All day") {
		t.Errorf("all-day events should stay: %q", drawn)
	}
}

func TestDateHeaderFallback(t *testing.T) {
	face := Faces(40, true)
	if got := dateHeader(face, d(29, 9, 0), 800); got != "Sunday, November 29" {
		t.Errorf("wide header = %q", got)
	}
	if got := dateHeader(face, d(29, 9, 0), 250); got != "Sun, Nov 29" {
		t.Errorf("narrow header = %q", got)
	}
}

func TestDayShownDropsEnded(t *testing.T) {
	v := fixture() // now 14:32 on the 29th
	start, end := dayBounds(v.Now)
	one := func(calendar.Event) int { return weekLineH }
	shown, more := dayShown(onDay(v.Events, start, end), v.Now, 6*weekLineH, one)
	if len(shown)+more == 0 || len(shown) > 6 {
		t.Fatalf("shown %d, more %d", len(shown), more)
	}
	for _, e := range shown {
		if !e.AllDay && !e.End.After(v.Now) && more > 0 {
			t.Errorf("ended event %q shown while others overflow", e.Title)
		}
	}
	if len(shown)+more != len(onDay(v.Events, start, end))-countEnded(onDay(v.Events, start, end), v.Now) {
		t.Errorf("counts don't add up: shown %d + more %d", len(shown), more)
	}
}

func countEnded(evs []calendar.Event, now time.Time) int {
	n := 0
	for _, e := range evs {
		if !e.AllDay && !e.End.After(now) {
			n++
		}
	}
	return n
}

func TestHighlightWindow(t *testing.T) {
	now := d(29, 10, 0)
	cases := []struct {
		name       string
		start, end time.Time
		want       bool
	}{
		{"in progress", d(29, 9, 30), d(29, 10, 30), true},
		{"started yesterday", d(28, 20, 0), d(29, 11, 0), true},
		{"starts now", now, d(29, 11, 0), true},
		{"starts in 2h", now.Add(HighlightLead), d(29, 13, 0), true},
		{"starts just past 2h", now.Add(HighlightLead + time.Minute), d(29, 13, 0), false},
		{"later today", d(29, 16, 20), d(29, 17, 0), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := CalendarView{Now: now, Events: []calendar.Event{{Title: "E", Start: c.start, End: c.end}}}
			items := todayItems(v)
			if len(items) != 1 || items[0].Highlight != c.want {
				t.Errorf("items %+v, want Highlight=%v", items, c.want)
			}
		})
	}
}

func TestHighlightOnlyFirst(t *testing.T) {
	v := CalendarView{Now: d(29, 10, 0), Events: []calendar.Event{
		{Title: "Done", Start: d(29, 8, 0), End: d(29, 9, 0)},
		{Title: "Soon", Start: d(29, 10, 30), End: d(29, 11, 0)},
		{Title: "Also soon", Start: d(29, 11, 0), End: d(29, 11, 30)},
	}}
	var got []bool
	for _, it := range todayItems(v) {
		got = append(got, it.Highlight)
	}
	if want := []bool{false, true, false}; !slices.Equal(got, want) {
		t.Errorf("Highlight = %v, want %v", got, want)
	}
}

// count returns how many pixels of img are palette index i.
func count(img *image.Paletted, i uint8) int {
	n := 0
	for _, p := range img.Pix {
		if p == i {
			n++
		}
	}
	return n
}

func TestColorRoles(t *testing.T) {
	// Monday the 30th: on a weekend the week view's today is green instead.
	soon := CalendarView{Now: d(30, 10, 0), Events: []calendar.Event{{Title: "Soon", Start: d(30, 10, 30), End: d(30, 11, 0)}}}
	for _, s := range []struct {
		name string
		fn   func(CalendarView, image.Point, Palette) *image.Paletted
	}{{"today", Today}, {"week", Week}} {
		t.Run(s.name, func(t *testing.T) {
			img := s.fn(soon, image.Pt(800, 480), Spectra6)
			if count(img, Blue) == 0 {
				t.Error("no blue highlight")
			}
			if count(img, Red) != 0 {
				t.Error("red drawn with nothing wrong")
			}
			bad := soon
			bad.Note = "Calendar unavailable"
			if count(s.fn(bad, image.Pt(800, 480), Spectra6), Red) == 0 {
				t.Error("note not drawn in red")
			}
		})
	}
}

// planText is the text of each line in p, rules left out.
func planText(p []weekLine) []string {
	var out []string
	for _, l := range p {
		if !l.Rule {
			out = append(out, l.Text)
		}
	}
	return out
}

// textLines is p without its rules.
func textLines(p []weekLine) []weekLine {
	return slices.DeleteFunc(slices.Clone(p), func(l weekLine) bool { return l.Rule })
}

func TestWeekTwoLines(t *testing.T) {
	now := d(29, 8, 0)
	start, end := dayBounds(now)
	evs := []calendar.Event{
		{Title: "Grandma visiting", Start: d(28, 0, 0), End: d(30, 0, 0), AllDay: true},
		{Title: "Late movie", Start: d(28, 23, 0), End: d(29, 0, 30)},
		{Title: "Dentist", Start: d(29, 9, 0), End: d(29, 10, 0)},
	}
	evs = onDay(evs, start, end)
	got := planText(dayPlan(evs, start, end, now, 1000, 1000, true))
	want := []string{"Grandma visiting", "until 0:30", "Late movie", "9:00", "Dentist"}
	if !slices.Equal(got, want) {
		t.Errorf("two-line plan %q, want %q", got, want)
	}
	got = planText(dayPlan(evs, start, end, now, 1000, 1000, false))
	want = []string{"Grandma visiting", "… Late movie", "9:00 Dentist"}
	if !slices.Equal(got, want) {
		t.Errorf("one-line plan %q, want %q", got, want)
	}
}

func TestWeekTwoLinesGrouped(t *testing.T) {
	now := d(29, 8, 0)
	start, end := dayBounds(now)
	evs := []calendar.Event{
		{Title: "A", Start: d(29, 9, 0), End: d(29, 10, 0)},
		{Title: "B", Start: d(29, 11, 0), End: d(29, 12, 0)},
	}
	p := textLines(dayPlan(evs, start, end, now, 1000, 1000, true))
	if len(p) != 4 {
		t.Fatalf("plan %+v", p)
	}
	inEntry, between := p[1].Y-p[0].Y, p[2].Y-p[1].Y
	if !p[0].Bold || p[1].Bold {
		t.Error("want the time bold and the title regular")
	}
	if inEntry >= between {
		t.Errorf("time-to-title gap %d not tighter than the gap between entries %d", inEntry, between)
	}
}

func TestWeekTwoLinesOverflow(t *testing.T) {
	now := d(29, 0, 0)
	start, end := dayBounds(now)
	var evs []calendar.Event
	for i := 0; i < 10; i++ {
		evs = append(evs, calendar.Event{Title: fmt.Sprintf("E%d", i), Start: d(29, 9+i, 0), End: d(29, 9+i, 30)})
	}
	avail := 300
	p := textLines(dayPlan(evs, start, end, now, 1000, avail, true))
	last := p[len(p)-1]
	if !strings.HasPrefix(last.Text, "+") || !strings.HasSuffix(last.Text, "more") {
		t.Fatalf("last line %q, want +N more", last.Text)
	}
	if last.Y > avail-weekLineH {
		t.Errorf("+N more at %d, past the last baseline %d", last.Y, avail-weekLineH)
	}
	shown := (len(p) - 1) / 2
	if want := fmt.Sprintf("+%d more", 10-shown); last.Text != want {
		t.Errorf("last line %q, want %q", last.Text, want)
	}
}

func TestWrapText(t *testing.T) {
	f := Faces(weekEventSize, false)
	w := textWidth(f, "Cookies and")
	cases := []struct {
		in   string
		want []string
	}{
		{"Kung Fu", []string{"Kung Fu"}},
		{"Cookies and cocoa", []string{"Cookies and", "cocoa"}},
		{"Cookies and cocoa night at the library", []string{"Cookies and", FitText(f, "cocoa night at the library", w)}},
		{"Supercalifragilistic", []string{FitText(f, "Supercalifragilistic", w)}},
	}
	for _, c := range cases {
		got := wrapText(f, c.in, w, 2)
		if !slices.Equal(got, c.want) {
			t.Errorf("wrapText(%q) = %q, want %q", c.in, got, c.want)
		}
		for _, l := range got {
			if textWidth(f, l) > w {
				t.Errorf("wrapText(%q): line %q wider than %d", c.in, l, w)
			}
		}
	}
	if got := wrapText(f, "Cookies and cocoa night at the library", w, 2); !strings.HasSuffix(got[1], "…") {
		t.Errorf("second line %q should end in … when text is left over", got[1])
	}
}

func TestWeekWrapsTitles(t *testing.T) {
	now := d(29, 8, 0)
	start, end := dayBounds(now)
	f := Faces(weekEventSize, false)
	w := textWidth(f, "Cookies and")
	evs := []calendar.Event{{Title: "Cookies and cocoa", Start: d(29, 14, 0), End: d(29, 15, 0)}}
	got := planText(dayPlan(evs, start, end, now, w, 1000, true))
	if want := []string{"14:00", "Cookies and", "cocoa"}; !slices.Equal(got, want) {
		t.Errorf("plan %q, want %q", got, want)
	}
}

func TestWeekRulesBetweenEvents(t *testing.T) {
	now := d(29, 8, 0)
	start, end := dayBounds(now)
	evs := []calendar.Event{
		{Title: "All day thing", Start: d(29, 0, 0), End: d(30, 0, 0), AllDay: true},
		{Title: "A", Start: d(29, 9, 0), End: d(29, 10, 0)},
		{Title: "B", Start: d(29, 11, 0), End: d(29, 12, 0)},
	}
	p := dayPlan(evs, start, end, now, 1000, 1000, true)
	var rules []int
	for i, l := range p {
		if l.Rule {
			rules = append(rules, i)
		}
	}
	if len(rules) != 2 {
		t.Fatalf("%d rules in %+v, want one between each pair of events", len(rules), p)
	}
	for _, i := range rules {
		if i == 0 || i == len(p)-1 {
			t.Fatalf("rule at the edge of %+v", p)
		}
		if !(p[i-1].Y < p[i].Y && p[i].Y < p[i+1].Y) {
			t.Errorf("rule at %d not between lines at %d and %d", p[i].Y, p[i-1].Y, p[i+1].Y)
		}
	}
	if one := dayPlan(evs, start, end, now, 1000, 1000, false); len(textLines(one)) != len(one) {
		t.Error("portrait (one-line) plan has rules")
	}
}

func TestDottedRule(t *testing.T) {
	c := NewCanvas(image.Pt(20, 3), Mono)
	c.DottedLine(2, 12, 1)
	n := count(c.Img, Black)
	if n != 5 {
		t.Errorf("%d black pixels, want 5 (every other one across 10)", n)
	}
}

func TestWeekendShaded(t *testing.T) {
	// From Sunday the 29th: columns are Sun (today) Mon Tue Wed Thu Fri Sat.
	v := CalendarView{Now: d(29, 9, 0)}
	for _, pal := range []Palette{Spectra6, Mono} {
		t.Run(pal.Name, func(t *testing.T) {
			tint := func(img *image.Paletted, r image.Rectangle) int {
				n := 0
				for y := r.Min.Y; y < r.Max.Y; y++ {
					for x := r.Min.X; x < r.Max.X; x++ {
						if img.ColorIndexAt(x, y) == pal.Weekend.Color {
							n++
						}
					}
				}
				return n
			}
			land := Week(v, image.Pt(800, 480), pal)
			col := func(i int) image.Rectangle { // inside column i's body, clear of its borders
				return image.Rect(i*800/7+4, 200, (i+1)*800/7-4, 300)
			}
			if tint(land, col(6)) == 0 || tint(land, col(0)) == 0 {
				t.Error("landscape: Saturday or Sunday column not tinted")
			}
			if n := tint(land, col(3)); n != 0 {
				t.Errorf("landscape: Wednesday has %d tinted pixels, want none", n)
			}
			port := Week(v, image.Pt(480, 800), pal)
			bodyH := 800 - weekFooterH
			row := func(i int) image.Rectangle {
				return image.Rect(weekLabelW+200, i*bodyH/7+4, 470, (i+1)*bodyH/7-4)
			}
			if tint(port, row(6)) == 0 {
				t.Error("portrait: Saturday row not tinted")
			}
			if n := tint(port, row(3)); n != 0 {
				t.Errorf("portrait: Wednesday has %d tinted pixels, want none", n)
			}
		})
	}
}

func TestWeekendTints(t *testing.T) {
	if Spectra6.Weekend.Color != Green {
		t.Errorf("Spectra6 weekend tint is index %d, want green", Spectra6.Weekend.Color)
	}
	if Mono.Weekend.Color != Black {
		t.Errorf("Mono weekend tint is index %d, want black", Mono.Weekend.Color)
	}
}

func TestShade(t *testing.T) {
	for _, c := range []struct {
		pal  Palette
		tint Tint
		want int
	}{
		{Mono, Tint{Color: Black, Every: 3}, 9},
		{Spectra6, Tint{Color: Green, Every: 2}, 16},
	} {
		cv := NewCanvas(image.Pt(8, 8), c.pal)
		cv.Shade(image.Rect(0, 0, 8, 8), c.tint)
		if n := count(cv.Img, c.tint.Color); n != c.want {
			t.Errorf("%+v: %d of 64 pixels, want %d", c.tint, n, c.want)
		}
	}
}

func TestWeekendTodayIsGreen(t *testing.T) {
	sat := CalendarView{Now: time.Date(2026, 12, 5, 9, 0, 0, 0, ny)}
	for _, size := range []image.Point{{800, 480}, {480, 800}} {
		img := Week(sat, size, Spectra6)
		if n := count(img, Blue); n != 0 {
			t.Errorf("%v: %d blue pixels on a Saturday, want none", size, n)
		}
		corner := img.ColorIndexAt(2, 2) // inside today's header or label
		if corner != Green {
			t.Errorf("%v: today's header is index %d, want solid green", size, corner)
		}
		header := image.Rect(0, 0, weekLabelW, weekHeaderH)
		dark := 0
		for y := header.Min.Y; y < header.Max.Y; y++ {
			for x := header.Min.X; x < header.Max.X; x++ {
				if img.ColorIndexAt(x, y) == Black {
					dark++
				}
			}
		}
		if dark == 0 {
			t.Errorf("%v: no black text on the green header", size)
		}
	}
	mon := Week(CalendarView{Now: d(30, 9, 0)}, image.Pt(800, 480), Spectra6)
	if mon.ColorIndexAt(2, 2) != Blue {
		t.Error("a weekday's today header isn't blue")
	}
}
