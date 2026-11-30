// Package screens turns a frame's mode into the image to send it. Every
// frontend uses it.
package screens

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"image"
	"log/slog"
	"time"

	"github.com/directionless/photo-frame-server/pkg/calendar"
	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/render"
)

// maxTries is how many photos Render tries before giving up on the pool.
const maxTries = 5

// Frame is everything needed to draw for one configured frame.
type Frame struct {
	Name     string
	Device   device.Device
	Want     mode.Want
	Photos   *photos.Pool     // its folders are shared between frames with the same path
	Calendar *calendar.Source // nil if no calendars; shared per identical URL list
	Loc      *time.Location
}

// Output is a rendered screen.
type Output struct {
	Body        []byte
	ContentType string // image/jpeg or image/bmp
	// Content identifies what is shown, for 304s. For calendar screens it
	// covers the events, date and which have ended, not the "Updated" time.
	Content [4]byte
}

// Render produces what st.Mode should show, at the device's size and colors.
// portrait swaps width and height; BMPs are always returned in the panel's
// native orientation. It returns st updated: when the photo pool's contents
// changed since st.ListHash, the shuffle restarts with a new seed.
func Render(ctx context.Context, f *Frame, st mode.State, now time.Time, portrait bool) (Output, mode.State) {
	size := f.Device.Size
	if portrait {
		size = image.Pt(size.Y, size.X)
	}
	if st.Mode == mode.Photo {
		return renderPhoto(ctx, f, st, size)
	}
	return renderCalendar(ctx, f, st, now.In(f.Loc), size, portrait), st
}

// photoBudget bounds one photo request, and openLimit one photo's fetch within
// it. The frame's own HTTP timeout is longer than the budget, so a slow source
// yields the "No photos" screen instead of a failed request. They are vars so
// tests can shrink them.
var (
	photoBudget = 20 * time.Second
	openLimit   = 15 * time.Second
)

func renderPhoto(ctx context.Context, f *Frame, st mode.State, size image.Point) (Output, mode.State) {
	ctx, cancel := context.WithTimeout(ctx, photoBudget)
	defer cancel()
	list, h, failed := f.Photos.List(ctx)
	if failed {
		metrics.PhotoErrors.WithLabelValues(f.Name, metrics.StageList).Inc()
	}
	if h != st.ListHash {
		st.Seed, st.Pos, st.ListHash = reseed(st.Seed, h), 0, h
	}
	for i, p := range photos.Pick(list, st.Seed, st.Pos) {
		if i == maxTries || ctx.Err() != nil {
			break
		}
		img, stage, err := preparePhoto(ctx, p, size)
		if err != nil {
			if ctx.Err() == nil { // otherwise the budget ran out, counted below
				metrics.PhotoErrors.WithLabelValues(f.Name, stage).Inc()
			}
			slog.Warn("skipping photo", "frame", f.Name, "source", p.Source.String(), "photo", p.Name, "err", err)
			continue
		}
		var buf bytes.Buffer
		if err := photos.EncodeJPEG(&buf, img); err != nil {
			slog.Warn("encoding photo failed", "frame", f.Name, "source", p.Source.String(), "photo", p.Name, "err", err)
			continue
		}
		return Output{Body: buf.Bytes(), ContentType: "image/jpeg", Content: hashOf(buf.Bytes())}, st
	}
	if ctx.Err() != nil {
		metrics.PhotoErrors.WithLabelValues(f.Name, metrics.StageBudget).Inc()
		slog.Warn("photo time budget spent", "frame", f.Name, "budget", photoBudget)
	}
	where := f.Photos.String()
	msg := render.Message(size, f.Device.Palette, "No photos", where)
	return bmpOutput(render.ToNative(msg), hashOf([]byte("no photos:"+where+fmt.Sprint(size)))), st
}

// preparePhoto opens p from its source and prepares it, closing it before
// returning. On error, stage says which step failed.
func preparePhoto(ctx context.Context, p photos.Photo, size image.Point) (img image.Image, stage string, err error) {
	ctx, cancel := context.WithTimeout(ctx, openLimit)
	defer cancel()
	r, err := p.Source.Open(ctx, p)
	if err != nil {
		return nil, metrics.StageRead, err
	}
	defer r.Close()
	metrics.Activity(metrics.PhotoFetch)
	img, err = photos.Prepare(r, size)
	if err != nil {
		return nil, metrics.StageDecode, err
	}
	return img, "", nil
}

func renderCalendar(ctx context.Context, f *Frame, st mode.State, now time.Time, size image.Point, portrait bool) Output {
	y, m, d := now.Date()
	from := time.Date(y, m, d, 0, 0, 0, 0, f.Loc)
	days := 1
	if st.Mode == mode.Week {
		days = 7
	}
	to := time.Date(y, m, d+days, 0, 0, 0, 0, f.Loc)
	var evs []calendar.Event
	ok := false
	if f.Calendar != nil {
		evs, ok = f.Calendar.Events(ctx, from, to)
	}
	note := calendarNote(f.Calendar != nil, ok)
	v := render.CalendarView{Now: now, Events: evs, Note: note}
	var img *image.Paletted
	if st.Mode == mode.Week {
		img = render.Week(v, size, f.Device.Palette)
	} else {
		img = render.Today(v, size, f.Device.Palette)
	}
	return bmpOutput(render.ToNative(img), calendarContent(st, portrait, now, evs, note))
}

func bmpOutput(img image.Image, content [4]byte) Output {
	var buf bytes.Buffer
	_ = render.EncodeBMP24(&buf, img) // writing to a buffer cannot fail
	return Output{Body: buf.Bytes(), ContentType: "image/bmp", Content: content}
}

// calendarContent identifies a calendar screen by what it shows: mode,
// orientation, date, note, and each event with whether it has started and
// ended. The clock itself is left out, so an unchanged calendar can be a 304.
func calendarContent(st mode.State, portrait bool, now time.Time, evs []calendar.Event, note string) [4]byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%d|%v|%s|%s\n", st.Mode, portrait, now.Format("2006-01-02"), note)
	for _, e := range evs {
		fmt.Fprintf(&b, "%s|%d|%d|%v|%v|%v\n", e.Title, e.Start.Unix(), e.End.Unix(), e.AllDay,
			!now.Before(e.Start), !e.End.After(now))
	}
	return hashOf(b.Bytes())
}

func hashOf(b []byte) [4]byte {
	s := sha256.Sum256(b)
	return [4]byte(s[:4])
}

func reseed(seed, listHash uint32) uint32 {
	h := fnv.New32a()
	_ = binary.Write(h, binary.BigEndian, [2]uint32{seed, listHash})
	if v := h.Sum32(); v != 0 {
		return v
	}
	return 1
}

// calendarNote is the line shown under a calendar that isn't complete.
func calendarNote(configured, ok bool) string {
	switch {
	case !configured:
		return "No calendars configured"
	case !ok:
		return "Calendar unavailable"
	}
	return ""
}
