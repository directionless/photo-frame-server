// Package screens turns a frame's mode into the image to send it. Every
// frontend uses it.
package screens

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"log/slog"
	"strconv"
	"time"

	"github.com/directionless/photo-frame-server/pkg/calendar"
	"github.com/directionless/photo-frame-server/pkg/chyron"
	"github.com/directionless/photo-frame-server/pkg/chyron/places"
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
	Cache    *photos.Cache // finished photos, shared by all frames; nil for none
	Chyron   bool          // draw each photo's date and place on it
	Misfit   photos.Misfit // what to do with photos shaped for the other orientation
	Country  string        // the frame's ISO country code, or ""; shapes how places are worded

	prefetch prefetchSlot // the frame's next photo, prepared ahead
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
		out, res, err := f.photoOutput(ctx, p, size)
		metrics.PhotoCache.WithLabelValues(f.Name, string(res)).Inc()
		if err != nil {
			// After the budget ran out, the failure is counted once below.
			if stage := errorStage(err); stage != "" && ctx.Err() == nil {
				metrics.PhotoErrors.WithLabelValues(f.Name, stage).Inc()
			}
			slog.Warn("skipping photo", "frame", f.Name, "source", p.Source.String(), "photo", p.Name, "err", err)
			continue
		}
		f.startPrefetch(list, st.Seed, st.Pos+1, size)
		return out, st
	}
	if ctx.Err() != nil {
		metrics.PhotoErrors.WithLabelValues(f.Name, metrics.StageBudget).Inc()
		slog.Warn("photo time budget spent", "frame", f.Name, "budget", photoBudget)
	}
	where := f.Photos.String()
	msg := render.Message(size, f.Device.Palette, "No photos", where)
	return bmpOutput(render.ToNative(msg), hashOf([]byte("no photos:"+where+fmt.Sprint(size)))), st
}

// renderVersion is part of every cache key. Bump it whenever a change alters
// how a photo is drawn, so images drawn the old way aren't reused.
const renderVersion = 2

// cacheKey names p drawn at size with the frame's render options (the
// per-frame settings that change the drawn image, from renderOptions). Frames
// with the same size and options share entries, and so does the same photo
// reached through two sources. Each field is written with its length in front,
// so no field's content can mimic a separator.
func cacheKey(p photos.Photo, size image.Point, options string) string {
	h := sha256.New()
	for _, field := range []string{strconv.Itoa(renderVersion), p.Fingerprint, fmt.Sprintf("%dx%d", size.X, size.Y), options} {
		fmt.Fprintf(h, "%d:%s", len(field), field)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// renderOptions is the part of f's settings that changes how a photo is drawn,
// for cacheKey. The photoOutput and prefetch lookups must both use it, or the
// prefetch slot would never hit.
func (f *Frame) renderOptions() string {
	if !f.Chyron {
		return ""
	}
	return "chyron|" + f.Country + "|" + places.Version()
}

// cacheResult says where photoOutput found its image, as a metrics.PhotoCache
// result.
type cacheResult string

const (
	cacheHitPrefetch cacheResult = metrics.CacheHitPrefetch // the frame's prefetched photo
	cacheHitDisk     cacheResult = metrics.CacheHitDisk
	cacheMiss        cacheResult = metrics.CacheMiss
)

// stageError is a photo failure at a metrics.PhotoErrors stage.
type stageError struct {
	stage string
	err   error
}

func (e *stageError) Error() string { return e.err.Error() }
func (e *stageError) Unwrap() error { return e.err }

// errorStage is the metrics.PhotoErrors stage err failed at, or "" for a
// failure that isn't counted.
func errorStage(err error) string {
	if se, ok := errors.AsType[*stageError](err); ok {
		return se.stage
	}
	return ""
}

// photoOutput is p drawn at size, ready to send: from the frame's prefetch
// slot or the disk cache, or opened, prepared and encoded, then stored in the
// disk cache. It counts no metrics, so a request and a prefetch can each count
// their own; the result says where the image came from, and errorStage(err)
// at which stage it failed.
func (f *Frame) photoOutput(ctx context.Context, p photos.Photo, size image.Point) (Output, cacheResult, error) {
	key := cacheKey(p, size, f.renderOptions())
	if out, ok := f.prefetch.get(key); ok {
		return out, cacheHitPrefetch, nil
	}
	if f.Cache != nil {
		if body, ct, ok := f.Cache.Get(key); ok {
			return Output{Body: body, ContentType: ct, Content: hashOf(body)}, cacheHitDisk, nil
		}
	}
	res := cacheMiss // the slot lookup always runs, so finding nothing is a miss
	img, err := f.preparePhoto(ctx, p, size)
	if err != nil {
		return Output{}, res, err
	}
	var buf bytes.Buffer
	if err := photos.EncodeJPEG(&buf, img); err != nil {
		return Output{}, res, fmt.Errorf("encoding: %w", err)
	}
	f.Cache.Put(key, buf.Bytes(), "image/jpeg")
	return Output{Body: buf.Bytes(), ContentType: "image/jpeg", Content: hashOf(buf.Bytes())}, res, nil
}

// preparePhoto opens p from its source and prepares it, closing it before
// returning. Its errors are *stageError.
// When the frame has the chyron on, it is drawn on the result.
func (f *Frame) preparePhoto(ctx context.Context, p photos.Photo, size image.Point) (image.Image, error) {
	ctx, cancel := context.WithTimeout(ctx, openLimit)
	defer cancel()
	r, err := p.Source.Open(ctx, p)
	if err != nil {
		return nil, &stageError{metrics.StageRead, err}
	}
	defer r.Close()
	metrics.Activity(metrics.PhotoFetch)
	img, meta, err := photos.Prepare(r, size)
	if err != nil {
		return nil, &stageError{metrics.StageDecode, err}
	}
	if f.Chyron {
		taken := meta.Taken
		if taken.IsZero() {
			taken = p.Taken
		}
		chyron.Draw(img, chyron.NewLabel(taken, meta.GPS, f.Country))
	}
	return img, nil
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
// orientation, date, note, and each event with whether it is soon enough to
// highlight, has started and has ended. The clock itself is left out, so an
// unchanged calendar can be a 304.
func calendarContent(st mode.State, portrait bool, now time.Time, evs []calendar.Event, note string) [4]byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%d|%v|%s|%s\n", st.Mode, portrait, now.Format("2006-01-02"), note)
	for _, e := range evs {
		fmt.Fprintf(&b, "%s|%d|%d|%v|%v|%v|%v\n", e.Title, e.Start.Unix(), e.End.Unix(), e.AllDay,
			render.Soon(e, now), !now.Before(e.Start), !e.End.After(now))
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
