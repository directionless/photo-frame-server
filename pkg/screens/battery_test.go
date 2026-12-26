package screens

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"testing"

	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
)

// isRed reports whether img is close to pure red at (x, y), allowing for
// JPEG error.
func isRed(img image.Image, x, y int) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	return r>>8 > 200 && g>>8 < 60 && b>>8 < 60
}

func renderLow(f *Frame, st mode.State, portrait, low bool) (Output, mode.State) {
	return Render(context.Background(), f, st, at(14, 0), portrait, low)
}

var photoState = mode.State{Mode: mode.Photo, Seed: 3, Valid: true}

func TestBatteryBarOnPhoto(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	out, _ := renderLow(f, photoState, false, true)
	img := decodeJPEG(t, out.Body)
	if !isRed(img, 2, 2) {
		t.Errorf("top-left is %v, want red", img.At(2, 2))
	}
	if isRed(img, 2, 40) {
		t.Error("red below the bar")
	}
}

func TestBatteryBarAbsent(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	out, _ := renderLow(f, photoState, false, false)
	if isRed(decodeJPEG(t, out.Body), 2, 2) {
		t.Error("bar drawn with the battery fine")
	}
}

func TestBatteryBarNotCached(t *testing.T) {
	src := newCountingSource(t, "a")
	cache := openCache(t, t.TempDir())
	f := cachedFrame(t, src, cache)
	low, _ := renderLow(f, photoState, false, true)
	f.waitPrefetch()
	// A second frame on the same cache, so the first's prefetch slot can't serve it.
	fine, _ := renderLow(cachedFrame(t, src, cache), photoState, false, false)
	if isRed(decodeJPEG(t, fine.Body), 2, 2) {
		t.Error("the bar came back from the cache")
	}
	if src.opens.Load() != 1 {
		t.Errorf("source opened %d times, want 1 (second render from cache)", src.opens.Load())
	}
	list, _ := photoListing(t, src)
	key := cacheKey(single(list[0]), landscape, f.renderOptions())
	body, _, ok := cache.Get(key)
	if !ok || !bytes.Equal(body, fine.Body) {
		t.Error("cache entry isn't the photo without the bar")
	}
	if low.Content == fine.Content {
		t.Error("low and fine outputs have the same content hash")
	}
}

func TestBatteryBarPrefetchUntouched(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	f := cachedFrame(t, src, nil)
	_, st := renderLow(f, photoState, false, true)
	f.waitPrefetch()
	hits := cacheCount(f.Name, "hit_prefetch")
	st.Advance = true
	out, _ := renderLow(f, st, false, false)
	if v := cacheCount(f.Name, "hit_prefetch") - hits; v != 1 {
		t.Fatalf("hit_prefetch rose by %v, want 1", v)
	}
	if isRed(decodeJPEG(t, out.Body), 2, 2) {
		t.Error("prefetched photo has the bar")
	}
	// And the other way: a low render served from the slot gets the bar,
	// without changing what the slot held.
	_, st = renderLow(f, st, false, false)
	f.waitPrefetch()
	st.Advance = true
	out, _ = renderLow(f, st, false, true)
	if !isRed(decodeJPEG(t, out.Body), 2, 2) {
		t.Error("photo from the prefetch slot has no bar")
	}
}

func TestBatteryBarPortraitPhoto(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	out, _ := renderLow(f, photoState, true, true)
	img := decodeJPEG(t, out.Body)
	if b := img.Bounds(); b.Dx() != 480 || b.Dy() != 800 {
		t.Fatalf("size %v, want 480x800", b.Size())
	}
	if !isRed(img, 2, 2) || !isRed(img, 477, 2) {
		t.Error("no bar along the portrait top")
	}
}

func TestBatteryBarPair(t *testing.T) {
	dir := writeFiles(t, map[string][]byte{
		"a.jpg": jpegBytes(t, 300, 400),
		"b.jpg": jpegBytes(t, 300, 400),
	})
	f := newFrame(t, dir, nil)
	f.Misfit = photos.MisfitPair
	out, _ := renderLow(f, mode.State{Mode: mode.Photo, Seed: 1, Valid: true}, false, true)
	img := decodeJPEG(t, out.Body)
	for _, x := range []int{2, 400, 797} {
		if !isRed(img, x, 2) {
			t.Errorf("(%d,2) is %v, want red", x, img.At(x, 2))
		}
	}
}

func TestBatteryBarPhotoGolden(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	out, _ := renderLow(f, photoState, false, true)
	img := decodeJPEG(t, out.Body)
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	golden(t, "battery-photo-landscape", rgba)
}

func calendarOut(t *testing.T, m mode.Mode, portrait, low bool) image.Image {
	t.Helper()
	f := newFrame(t, t.TempDir(), nil)
	out, _ := renderLow(f, mode.State{Mode: m, Valid: true}, portrait, low)
	if out.ContentType != "image/bmp" {
		t.Fatalf("content type %q", out.ContentType)
	}
	return decodeBMP(t, out.Body)
}

func TestBatteryBarOnCalendar(t *testing.T) {
	for _, m := range []mode.Mode{mode.Today, mode.Week} {
		img := calendarOut(t, m, false, true)
		if !isRed(img, 2, 2) || !isRed(img, 797, 2) {
			t.Errorf("%v: no bar along the top", m)
		}
		if isRed(calendarOut(t, m, false, false), 2, 2) {
			t.Errorf("%v: bar with the battery fine", m)
		}
	}
}

// A portrait BMP is sent in the panel's native landscape orientation,
// rotated 90° clockwise, so the viewer's top is the native right edge.
func TestBatteryBarCalendarPortrait(t *testing.T) {
	img := calendarOut(t, mode.Week, true, true)
	if b := img.Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Fatalf("size %v, want native 800x480", b.Size())
	}
	if !isRed(img, 797, 2) || !isRed(img, 797, 477) {
		t.Error("no bar along the native right edge")
	}
	if isRed(img, 2, 2) {
		t.Error("bar along the native top")
	}
}

func TestBatteryBarOnMessage(t *testing.T) {
	f := newFrame(t, t.TempDir(), nil) // empty folder → "No photos"
	low, _ := renderLow(f, photoState, false, true)
	fine, _ := renderLow(f, photoState, false, false)
	if !isRed(decodeBMP(t, low.Body), 2, 2) {
		t.Error("no bar on the message screen")
	}
	if low.Content == fine.Content {
		t.Error("message content hash ignores the battery")
	}
}

func TestCalendarContentBattery(t *testing.T) {
	st := mode.State{Mode: mode.Today, Valid: true}
	if calendarContent(st, false, at(14, 0), nil, "", true) == calendarContent(st, false, at(14, 0), nil, "", false) {
		t.Error("calendar content hash ignores the battery")
	}
}

func TestBatteryBarWeekGolden(t *testing.T) {
	img := calendarOut(t, mode.Week, false, true)
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	golden(t, "battery-week-spectra6-800x480", rgba)
}
