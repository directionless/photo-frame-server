// Package screens turns a frame's mode into the image to send it. Every
// frontend uses it.
package screens

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/directionless/photo-frame-server/pkg/calendar"
	"github.com/directionless/photo-frame-server/pkg/chyron"
	"github.com/directionless/photo-frame-server/pkg/chyron/places"
	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/render"
)

// maxTries is how many screens Render tries before giving up on the pool;
// it is applied as min(maxTries, len(list)).
const maxTries = 5

// newLabel builds a chyron label. It is a variable so tests can see whether
// a render looked up places.
var newLabel = chyron.NewLabel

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
// native orientation. It returns st updated: on a photo screen, the cursors
// moved to the screen shown, and Advance cleared.
// lowBattery draws the "Battery Low" bar across the top; it is never cached.
func Render(ctx context.Context, f *Frame, st mode.State, now time.Time, portrait, lowBattery bool) (Output, mode.State) {
	size := f.Device.Size
	if portrait {
		size = image.Pt(size.Y, size.X)
	}
	if st.Mode == mode.Photo {
		return renderPhoto(ctx, f, st, size, lowBattery)
	}
	return renderCalendar(ctx, f, st, now.In(f.Loc), size, portrait, lowBattery), st
}

// photoBudget bounds one photo request, and openLimit one photo's fetch within
// it. The frame's own HTTP timeout is longer than the budget, so a slow source
// yields the "No photos" screen instead of a failed request. They are vars so
// tests can shrink them.
var (
	photoBudget = 20 * time.Second
	openLimit   = 15 * time.Second
)

func renderPhoto(ctx context.Context, f *Frame, st mode.State, size image.Point, lowBattery bool) (Output, mode.State) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, photoBudget)
	defer cancel()
	advance := st.Advance
	st.Advance = false
	list, _, failed := f.Photos.List(ctx)
	listTook := time.Since(start)
	metrics.FrameRequestPhotoSeconds.WithLabelValues(f.Name, metrics.TimingList).Observe(listTook.Seconds())
	if failed {
		metrics.PhotoErrors.WithLabelValues(f.Name, metrics.StageList).Inc()
	}
	// A portrait screen groups photos differently from a landscape one (the
	// streams change meaning), so turning the frame starts a new pass.
	if portrait := size.X < size.Y; st.Portrait != portrait {
		st = withCursor(st, photos.Cursor{Seed: photos.NextSeed(st.Seed)})
		st.Portrait = portrait
	}
	// Without an advance the screen already shown comes back, if its photos
	// are still in the album.
	limit := min(maxTries, len(list))
	var screens []photos.Screen
	if cur, ok := photos.Current(list, cursorOf(st), size, f.Misfit); ok && !advance && limit > 0 {
		screens = append(screens, cur)
	}
	screens = append(screens, photos.Next(list, cursorOf(st), size, f.Misfit, limit-len(screens))...)
	for i, s := range screens {
		if ctx.Err() != nil {
			break
		}
		// A screen being prefetched is finished there rather than started
		// again here.
		f.prefetch.wait(ctx, cacheKey(s, size, f.renderOptions()))
		out, res, tm, err := f.photoOutput(ctx, s, size)
		metrics.PhotoCache.WithLabelValues(f.Name, string(res)).Inc()
		tm.observe(metrics.FrameRequestPhotoSeconds, f.Name, res, err)
		if err != nil {
			// After the budget ran out, the failure is counted once below.
			if stage := errorStage(err); stage != "" && ctx.Err() == nil {
				metrics.PhotoErrors.WithLabelValues(f.Name, stage).Inc()
			}
			slog.Warn("skipping screen", "frame", f.Name, "photos", screenNames(s), "seed", hex32(s.After.Seed), "tries", i+1, "err", err)
			continue
		}
		st = withCursor(st, s.After)
		attrs := append([]any{"frame", f.Name, "photos", screenNames(s)}, passAttrs(list, s, size, f.Misfit)...)
		slog.Info("photo screen", append(attrs, "cache", string(res), "tries", i+1,
			"took", ms(time.Since(start)), "list_took", ms(listTook), "fetch_took", ms(tm.fetch), "draw_took", ms(tm.draw))...)
		f.startPrefetch(list, s.After, size, f.Misfit)
		if lowBattery {
			if barred, err := withBatteryBar(out); err != nil {
				slog.Warn("drawing the battery bar", "frame", f.Name, "err", err)
			} else {
				out = barred
			}
		}
		return out, st
	}
	if ctx.Err() != nil {
		metrics.PhotoErrors.WithLabelValues(f.Name, metrics.StageBudget).Inc()
		slog.Warn("photo time budget spent", "frame", f.Name, "budget", photoBudget)
	}
	if len(screens) == 0 && len(list) > 0 {
		slog.Warn("no photos screen", "frame", f.Name, "reason", "all photos the wrong orientation", "listed", len(list))
		return messageOutput(f, size, "No photos", "All photos skipped: wrong orientation for this frame", lowBattery), st
	}
	reason := "none listed"
	if len(screens) > 0 {
		reason = "every screen tried failed"
	}
	slog.Warn("no photos screen", "frame", f.Name, "reason", reason, "listed", len(list), "tried", len(screens), "budget_spent", ctx.Err() != nil,
		"took", ms(time.Since(start)), "list_took", ms(listTook))
	return messageOutput(f, size, "No photos", f.Photos.String(), lowBattery), st
}

// withBatteryBar returns out, a JPEG photo screen, with the low-battery bar
// drawn on it. It works on a copy: out.Body may be the cache's or the
// prefetch slot's, and must stay without the bar.
func withBatteryBar(out Output) (Output, error) {
	src, err := jpeg.Decode(bytes.NewReader(out.Body))
	if err != nil {
		return Output{}, fmt.Errorf("decoding: %w", err)
	}
	img := image.NewRGBA(src.Bounds())
	draw.Draw(img, img.Bounds(), src, src.Bounds().Min, draw.Src)
	render.BatteryBarRGBA(img)
	var buf bytes.Buffer
	if err := photos.EncodeJPEG(&buf, img); err != nil {
		return Output{}, fmt.Errorf("encoding: %w", err)
	}
	return Output{Body: buf.Bytes(), ContentType: "image/jpeg", Content: hashOf(buf.Bytes())}, nil
}

// messageOutput is a one-message screen: a title and a line under it, with
// the low-battery bar when lowBattery.
func messageOutput(f *Frame, size image.Point, title, text string, lowBattery bool) Output {
	msg := render.Message(size, f.Device.Palette, title, text)
	if lowBattery {
		(&render.Canvas{Img: msg, Pal: f.Device.Palette}).BatteryBar()
	}
	return bmpOutput(render.ToNative(msg), hashOf([]byte(fmt.Sprint("no photos:", text, size, lowBattery))))
}

// cursorOf is st's place in its pass.
func cursorOf(st mode.State) photos.Cursor {
	return photos.Cursor{Seed: st.Seed, Fit: st.Fit, Misfit: st.Misfit, LastMisfit: st.LastMisfit}
}

// withCursor is st at place c.
func withCursor(st mode.State, c photos.Cursor) mode.State {
	st.Seed, st.Fit, st.Misfit, st.LastMisfit = c.Seed, c.Fit, c.Misfit, c.LastMisfit
	return st
}

// passAttrs are log attributes placing screen s in its pass: the seed, how
// many of the pass's photos are shown once s is (shown=12/62), and the
// stream s came from.
func passAttrs(list []photos.Photo, s photos.Screen, size image.Point, m photos.Misfit) []any {
	shown, total := photos.Shown(list, s.After, size, m)
	stream := "fits"
	if s.After.LastMisfit {
		stream = "misfit"
	}
	return []any{"seed", hex32(s.After.Seed), "shown", fmt.Sprintf("%d/%d", shown, total), "stream", stream}
}

// hex32 formats v as eight hex digits, for logs.
func hex32(v uint32) string { return fmt.Sprintf("%08x", v) }

// screenNames lists the photos of s, for logs.
func screenNames(s photos.Screen) []string {
	var names []string
	for _, p := range s.Photos {
		names = append(names, p.Source.String()+"/"+p.Name)
	}
	return names
}

// renderVersion is part of every cache key. Bump it whenever a change alters
// how a photo is drawn, so images drawn the old way aren't reused.
const renderVersion = 3

// cacheKey names screen s drawn at size with the frame's render options (the
// per-frame settings that change the drawn image, from renderOptions). Frames
// with the same size and options share entries, and so does the same photo
// reached through two sources. Each field is written with its length in front,
// so no field's content can mimic a separator.
func cacheKey(s photos.Screen, size image.Point, options string) string {
	h := sha256.New()
	fields := []string{strconv.Itoa(renderVersion), s.Layout.String()}
	for _, p := range s.Photos {
		fields = append(fields, p.Fingerprint)
	}
	fields = append(fields, fmt.Sprintf("%dx%d", size.X, size.Y), options)
	for _, field := range fields {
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
	cacheHitPrefetch cacheResult = metrics.CacheHitPrefetch // the frame's prefetched screen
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

// timing is where a screen's time went, for logs. Both are zero for a
// screen found ready.
type timing struct {
	fetch time.Duration // opening its photos from their sources
	draw  time.Duration // decoding, resizing, the chyron and encoding
}

// observe records a screen's fetch and draw times in h, by frame and stage,
// when the screen was drawn (res is a miss); draw only if it succeeded.
func (tm timing) observe(h *prometheus.HistogramVec, frame string, res cacheResult, err error) {
	if res != cacheMiss {
		return
	}
	h.WithLabelValues(frame, metrics.TimingFetch).Observe(tm.fetch.Seconds())
	if err == nil {
		h.WithLabelValues(frame, metrics.TimingDraw).Observe(tm.draw.Seconds())
	}
}

// ms rounds d for logs.
func ms(d time.Duration) time.Duration { return d.Round(time.Millisecond) }

// photoOutput is screen s drawn at size, ready to send: from the frame's
// prefetch slot or the disk cache, or opened, prepared and encoded, then
// stored in the disk cache. It counts no metrics, so a request and a prefetch
// can each count their own; the result says where the image came from and
// where the time went, and errorStage(err) at which stage it failed.
func (f *Frame) photoOutput(ctx context.Context, s photos.Screen, size image.Point) (Output, cacheResult, timing, error) {
	var tm timing
	key := cacheKey(s, size, f.renderOptions())
	if out, ok := f.prefetch.get(key); ok {
		return out, cacheHitPrefetch, tm, nil
	}
	if f.Cache != nil {
		if body, ct, ok := f.Cache.Get(key); ok {
			return Output{Body: body, ContentType: ct, Content: hashOf(body)}, cacheHitDisk, tm, nil
		}
	}
	res := cacheMiss // the slot lookup always runs, so finding nothing is a miss
	start := time.Now()
	img, err := f.prepareScreen(ctx, s, size, &tm)
	if err != nil {
		return Output{}, res, tm, err
	}
	var buf bytes.Buffer
	if err := photos.EncodeJPEG(&buf, img); err != nil {
		return Output{}, res, tm, fmt.Errorf("encoding: %w", err)
	}
	f.Cache.Put(key, buf.Bytes(), "image/jpeg")
	tm.draw = time.Since(start) - tm.fetch
	return Output{Body: buf.Bytes(), ContentType: "image/jpeg", Content: hashOf(buf.Bytes())}, res, tm, nil
}

// prepareScreen draws s at size, adding the time spent opening photos to
// tm.fetch. Its errors are *stageError. When the frame has the chyron on, it
// is drawn on each photo.
func (f *Frame) prepareScreen(ctx context.Context, s photos.Screen, size image.Point, tm *timing) (image.Image, error) {
	if s.Layout != photos.Pair {
		prep := photos.Prepare
		if s.Layout == photos.Contain {
			prep = photos.PrepareContain
		}
		img, label, err := f.preparePhoto(ctx, s.Photos[0], size, prep, tm)
		if err != nil {
			return nil, err
		}
		if f.Chyron {
			chyron.Draw(img, label)
		}
		return img, nil
	}
	// Two halves side by side on a landscape screen, stacked on a portrait
	// one, with a white gutter between.
	gutter := int(math.Round(6 * float64(min(size.X, size.Y)) / 480))
	half, step := image.Pt(size.X, (size.Y-gutter)/2), image.Pt(0, 0)
	if size.X >= size.Y {
		half = image.Pt((size.X-gutter)/2, size.Y)
		step = image.Pt(half.X+gutter, 0)
	} else {
		step = image.Pt(0, half.Y+gutter)
	}
	canvas := image.NewRGBA(image.Rectangle{Max: size})
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	var labels [2]chyron.Label
	var rects [2]image.Rectangle
	for i, p := range s.Photos {
		img, label, err := f.preparePhoto(ctx, p, half, photos.Prepare, tm)
		if err != nil {
			return nil, err
		}
		at := image.Pt(step.X*i, step.Y*i)
		rects[i] = image.Rectangle{Min: at, Max: at.Add(half)}
		draw.Draw(canvas, rects[i], img, img.Bounds().Min, draw.Src)
		labels[i] = label
	}
	if f.Chyron {
		for i := range rects {
			sub, _ := canvas.SubImage(rects[i]).(*image.RGBA) // an RGBA's sub-image is one
			chyron.DrawScaled(sub, labels[i], min(size.X, size.Y))
		}
	}
	return canvas, nil
}

// preparePhoto opens p from its source and prepares it at size with prep,
// closing it before returning, and returns the label its chyron would show.
// The time Open took is added to tm.fetch. Its errors are *stageError.
func (f *Frame) preparePhoto(ctx context.Context, p photos.Photo, size image.Point, prep func(io.Reader, image.Point) (*image.RGBA, photos.Meta, error), tm *timing) (*image.RGBA, chyron.Label, error) {
	ctx, cancel := context.WithTimeout(ctx, openLimit)
	defer cancel()
	start := time.Now()
	r, err := p.Source.Open(ctx, p)
	tm.fetch += time.Since(start)
	if err != nil {
		return nil, chyron.Label{}, &stageError{metrics.StageRead, err}
	}
	defer r.Close()
	metrics.Activity(metrics.PhotoFetch)
	img, meta, err := prep(r, size)
	if err != nil {
		return nil, chyron.Label{}, &stageError{metrics.StageDecode, err}
	}
	if !f.Chyron {
		return img, chyron.Label{}, nil // nothing is parsed or looked up
	}
	taken := meta.Taken
	if taken.IsZero() {
		taken = p.Taken
	}
	return img, newLabel(taken, meta.GPS, f.Country), nil
}

func renderCalendar(ctx context.Context, f *Frame, st mode.State, now time.Time, size image.Point, portrait, lowBattery bool) Output {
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
	if lowBattery {
		(&render.Canvas{Img: img, Pal: f.Device.Palette}).BatteryBar()
	}
	return bmpOutput(render.ToNative(img), calendarContent(st, portrait, now, evs, note, lowBattery))
}

func bmpOutput(img image.Image, content [4]byte) Output {
	var buf bytes.Buffer
	_ = render.EncodeBMP24(&buf, img) // writing to a buffer cannot fail
	return Output{Body: buf.Bytes(), ContentType: "image/bmp", Content: content}
}

// calendarContent identifies a calendar screen by what it shows: mode,
// orientation, date, note, and each event with whether it is soon enough to
// highlight, has started and has ended, and whether the low-battery bar is
// drawn. The clock itself is left out, so an unchanged calendar can be a 304;
// the battery is in, so a battery that drops still gets its bar.
func calendarContent(st mode.State, portrait bool, now time.Time, evs []calendar.Event, note string, lowBattery bool) [4]byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%d|%v|%s|%s|%v\n", st.Mode, portrait, now.Format("2006-01-02"), note, lowBattery)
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
