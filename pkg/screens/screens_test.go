package screens

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"golang.org/x/image/bmp"

	"github.com/directionless/photo-frame-server/pkg/calendar"
	"github.com/directionless/photo-frame-server/pkg/chyron"
	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/render"
)

var ny = func() *time.Location {
	l, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return l
}()

func at(h, m int) time.Time { return time.Date(2026, 11, 29, h, m, 0, 0, ny) }

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 128
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func photoDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), jpegBytes(t, 120, 90), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newFrame(t *testing.T, dir string, cal *calendar.Source) *Frame {
	t.Helper()
	d, _ := device.Lookup("reterminal-e1002")
	f := &Frame{
		Name:     "den",
		Device:   d,
		Want:     mode.Want{Timezone: "EST5EDT,M3.2.0,M11.1.0", PhotoSchedule: []string{"0 * *"}, Loc: ny},
		Photos:   photos.NewPool(photos.NewFolder(dir)),
		Calendar: cal,
		Loc:      ny,
	}
	t.Cleanup(f.waitPrefetch) // before the test's temp dirs go
	return f
}

// listing returns a fresh pool's photos and hash for dir.
func listing(t *testing.T, dir string) ([]photos.Photo, uint32) {
	t.Helper()
	list, h, failed := photos.NewPool(photos.NewFolder(dir)).List(context.Background())
	if failed {
		t.Fatalf("listing %s failed", dir)
	}
	return list, h
}

func decodeJPEG(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func decodeBMP(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := bmp.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestRenderPhoto(t *testing.T) {
	dir := photoDir(t, "a.jpg", "b.jpg")
	f := newFrame(t, dir, nil)
	out, st := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true}, at(14, 0), false, false)
	if out.ContentType != "image/jpeg" {
		t.Fatalf("content type %q", out.ContentType)
	}
	if b := decodeJPEG(t, out.Body).Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Errorf("photo is %v", b)
	}
	if st.Fit == 0 || st.Seed != 3 || st.Advance {
		t.Errorf("state after the first screen = %+v, want the fits cursor on it", st)
	}
}

func TestRenderPhotoPortrait(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), true, false)
	if b := decodeJPEG(t, out.Body).Bounds(); b.Dx() != 480 || b.Dy() != 800 {
		t.Errorf("portrait photo is %v", b)
	}
}

func TestRenderEmptyFolder(t *testing.T) {
	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		f := newFrame(t, dir, nil)
		out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false, false)
		if out.ContentType != "image/bmp" {
			t.Fatalf("content type %q", out.ContentType)
		}
		if b := decodeBMP(t, out.Body).Bounds(); b.Dx() != 800 || b.Dy() != 480 {
			t.Errorf("message is %v", b)
		}
	}
}

// emptySource is a source (such as an empty iCloud album) that lists no photos.
type emptySource struct{}

func (emptySource) String() string { return "empty album" }
func (emptySource) List(context.Context) ([]photos.Photo, error) {
	return nil, nil
}
func (emptySource) Open(context.Context, photos.Photo) (io.ReadCloser, error) {
	return nil, os.ErrNotExist
}

func TestRenderEmptySourceOnly(t *testing.T) {
	f := newFrame(t, t.TempDir(), nil)
	f.Photos = photos.NewPool(emptySource{})
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false, false)
	if out.ContentType != "image/bmp" {
		t.Fatalf("content type %q", out.ContentType)
	}
	if b := decodeBMP(t, out.Body).Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Errorf("message is %v", b)
	}
}

func TestRenderEmptyAlbumWithFolder(t *testing.T) {
	f := newFrame(t, t.TempDir(), nil)
	f.Photos = photos.NewPool(emptySource{}, photos.NewFolder(photoDir(t, "a.jpg")))
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false, false)
	if out.ContentType != "image/jpeg" {
		t.Fatalf("content type %q, want the folder's photo", out.ContentType)
	}
}

func TestRenderSkipsBadPhoto(t *testing.T) {
	dir := photoDir(t, "good.jpg")
	good, err := os.ReadFile(filepath.Join(dir, "good.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.jpg"), good[:len(good)/3], 0o644); err != nil {
		t.Fatal(err)
	}
	f := newFrame(t, dir, nil)
	list, _ := listing(t, dir)
	// Find a seed whose first screen is the bad file.
	var st mode.State
	for seed := uint32(1); ; seed++ {
		if seed > 1000 {
			t.Fatal("no seed picks the bad file first")
		}
		if photos.Next(list, photos.Cursor{Seed: seed}, landscape, photos.MisfitCrop, 1)[0].Photos[0].Name == "bad.jpg" {
			st = mode.State{Mode: mode.Photo, Seed: seed, Valid: true}
			break
		}
	}
	out, _ := Render(context.Background(), f, st, at(14, 0), false, false)
	if out.ContentType != "image/jpeg" {
		t.Errorf("fell back to %q, want the good photo", out.ContentType)
	}
}

func TestRenderTodayNoCalendar(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	for _, m := range []mode.Mode{mode.Today, mode.Week} {
		out, _ := Render(context.Background(), f, mode.State{Mode: m, Valid: true}, at(14, 0), false, false)
		if out.ContentType != "image/bmp" {
			t.Fatalf("%v: content type %q", m, out.ContentType)
		}
		img := decodeBMP(t, out.Body)
		if b := img.Bounds(); b.Dx() != 800 || b.Dy() != 480 {
			t.Fatalf("%v: %v", m, b)
		}
		pal := map[color.RGBA]bool{}
		for _, c := range render.Spectra6.Colors {
			pal[c.(color.RGBA)] = true
		}
		for y := 0; y < 480; y++ {
			for x := 0; x < 800; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				if !pal[color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 255}] {
					t.Fatalf("%v: pixel (%d,%d) is not a panel color", m, x, y)
				}
			}
		}
	}
}

func TestRenderPortraitCalendarIsNative(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Week, Valid: true}, at(14, 0), true, false)
	if b := decodeBMP(t, out.Body).Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Errorf("portrait BMP is %v, want native 800×480", b)
	}
}

func TestCalendarContent(t *testing.T) {
	evs := []calendar.Event{{Title: "Tea", Start: at(15, 30), End: at(16, 0)}}
	st := mode.State{Mode: mode.Today, Valid: true}
	a := calendarContent(st, false, at(14, 58), evs, "", false)
	if b := calendarContent(st, false, at(15, 0), evs, "", false); a != b {
		t.Error("content changed with only the clock moving")
	}
	if b := calendarContent(st, false, at(16, 1), evs, "", false); a == b {
		t.Error("content unchanged after an event ended")
	}
	if b := calendarContent(st, false, at(14, 58), nil, "", false); a == b {
		t.Error("content unchanged with different events")
	}
	if b := calendarContent(st, false, at(14, 58), evs, "Calendar unavailable", false); a == b {
		t.Error("content unchanged with a note")
	}
	if early, soon := calendarContent(st, false, at(13, 29), evs, "", false), calendarContent(st, false, at(13, 30), evs, "", false); early == soon {
		t.Error("content unchanged when an event came within the highlight window")
	}
}

func TestRenderAlbumEditKeepsPass(t *testing.T) {
	dir := photoDir(t, "a.jpg", "b.jpg", "c.jpg")
	f := newFrame(t, dir, nil)
	out1, st1 := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 9, Valid: true}, at(14, 0), false, false)
	if err := os.WriteFile(filepath.Join(dir, "d.jpg"), jpegBytes(t, 120, 90), 0o644); err != nil {
		t.Fatal(err)
	}
	st1.Advance = true
	out2, st2 := Render(context.Background(), f, st1, at(15, 0), false, false)
	if st2.Seed != st1.Seed || st2.Fit <= st1.Fit {
		t.Errorf("after adding a photo: %+v, was %+v; want the same pass, further on", st2, st1)
	}
	list, _ := listing(t, dir)
	first, _ := photos.Current(list, cursorOf(st1), landscape, f.Misfit)
	second, _ := photos.Current(list, cursorOf(st2), landscape, f.Misfit)
	if first.Photos[0].Name == second.Photos[0].Name || out2.ContentType != "image/jpeg" {
		t.Errorf("showed %s (%s) then %s", screenNames(first), out1.ContentType, screenNames(second))
	}
}

func TestRenderReshowDeletedPhoto(t *testing.T) {
	dir := photoDir(t, "a.jpg", "b.jpg", "c.jpg")
	f := newFrame(t, dir, nil)
	_, st1 := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 9, Valid: true}, at(14, 0), false, false)
	list, _ := listing(t, dir)
	shown, ok := photos.Current(list, cursorOf(st1), landscape, f.Misfit)
	if !ok {
		t.Fatal("no current screen after the first render")
	}
	if err := os.Remove(filepath.Join(dir, shown.Photos[0].Name)); err != nil {
		t.Fatal(err)
	}
	out, st2 := Render(context.Background(), f, st1, at(14, 5), false, false)
	if out.ContentType != "image/jpeg" {
		t.Fatalf("content type %q, want a photo, not \"No photos\"", out.ContentType)
	}
	list, _ = listing(t, dir)
	now, ok := photos.Current(list, cursorOf(st2), landscape, f.Misfit)
	if !ok || now.Photos[0].Name == shown.Photos[0].Name || st2.Seed != st1.Seed {
		t.Errorf("after deleting %s: showing %v (seed %08x, was %08x)", shown.Photos[0].Name, screenNames(now), st2.Seed, st1.Seed)
	}
}

func TestNoteText(t *testing.T) {
	if got := calendarNote(false, false); got != "No calendars configured" {
		t.Errorf("no calendar: %q", got)
	}
	if got := calendarNote(true, false); got != "Calendar unavailable" {
		t.Errorf("feed down: %q", got)
	}
	if got := calendarNote(true, true); got != "" {
		t.Errorf("ok: %q", got)
	}
}

func TestRenderEmptyFolderPortraitIsNative(t *testing.T) {
	f := newFrame(t, t.TempDir(), nil)
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), true, false)
	if b := decodeBMP(t, out.Body).Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Errorf("portrait No-photos BMP is %v, want native 800×480", b)
	}
}

// fakeSource is a configurable photo source for the time-budget and error tests.
type fakeSource struct {
	list    []photos.Photo
	listErr error
	open    func(ctx context.Context) (io.ReadCloser, error)
}

func (fakeSource) String() string { return "fake" }
func (s fakeSource) List(context.Context) ([]photos.Photo, error) {
	return s.list, s.listErr
}
func (s fakeSource) Open(ctx context.Context, _ photos.Photo) (io.ReadCloser, error) {
	return s.open(ctx)
}

func oneFakePhoto(s *fakeSource) {
	s.list = []photos.Photo{{Name: "a.jpg", Fingerprint: "a"}}
}

func errCount(frame, stage string) float64 {
	return testutil.ToFloat64(metrics.PhotoErrors.WithLabelValues(frame, stage))
}

// renderFake renders a photo screen from src and returns the content type and
// how much each stage's error counter rose.
func renderFake(t *testing.T, src *fakeSource) (string, map[string]float64) {
	t.Helper()
	for i := range src.list {
		src.list[i].Source = src
	}
	f := newFrame(t, t.TempDir(), nil)
	f.Name = t.Name()
	f.Photos = photos.NewPool(src)
	stages := []string{"list", "read", "decode", "budget"}
	before := map[string]float64{}
	for _, s := range stages {
		before[s] = errCount(f.Name, s)
	}
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false, false)
	delta := map[string]float64{}
	for _, s := range stages {
		delta[s] = errCount(f.Name, s) - before[s]
	}
	return out.ContentType, delta
}

func TestRenderPhotoBudget(t *testing.T) {
	old := photoBudget
	photoBudget = 200 * time.Millisecond
	t.Cleanup(func() { photoBudget = old })
	src := &fakeSource{open: func(ctx context.Context) (io.ReadCloser, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	oneFakePhoto(src)
	start := time.Now()
	ct, d := renderFake(t, src)
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("render took %v, want about the 200ms budget", el)
	}
	if ct != "image/bmp" {
		t.Errorf("content type %q, want the No photos screen", ct)
	}
	if d["budget"] != 1 || d["read"] != 0 {
		t.Errorf("counts = %v, want budget 1 and read 0", d)
	}
}

func TestRenderPhotoOpenLimit(t *testing.T) {
	old := openLimit
	openLimit = 50 * time.Millisecond
	t.Cleanup(func() { openLimit = old })
	src := &fakeSource{open: func(ctx context.Context) (io.ReadCloser, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	oneFakePhoto(src)
	ct, d := renderFake(t, src)
	if ct != "image/bmp" {
		t.Errorf("content type %q", ct)
	}
	if d["read"] != 1 || d["budget"] != 0 {
		t.Errorf("counts = %v, want read 1 and budget 0", d)
	}
}

func TestRenderPhotoReadError(t *testing.T) {
	src := &fakeSource{open: func(context.Context) (io.ReadCloser, error) { return nil, os.ErrNotExist }}
	oneFakePhoto(src)
	_, d := renderFake(t, src)
	if d["read"] != 1 || d["decode"] != 0 || d["budget"] != 0 {
		t.Errorf("counts = %v, want read 1 only", d)
	}
}

func TestRenderPhotoDecodeError(t *testing.T) {
	src := &fakeSource{open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader([]byte("not a jpeg"))), nil
	}}
	oneFakePhoto(src)
	_, d := renderFake(t, src)
	if d["decode"] != 1 || d["read"] != 0 || d["budget"] != 0 {
		t.Errorf("counts = %v, want decode 1 only", d)
	}
}

func TestRenderPhotoListError(t *testing.T) {
	src := &fakeSource{listErr: os.ErrPermission}
	_, d := renderFake(t, src)
	if d["list"] != 1 {
		t.Errorf("counts = %v, want list 1", d)
	}
}

func cacheCount(frame, result string) float64 {
	return testutil.ToFloat64(metrics.PhotoCache.WithLabelValues(frame, result))
}

// countingSource serves one JPEG for every photo and counts its opens.
type countingSource struct {
	list  []photos.Photo
	body  []byte
	opens atomic.Int32
}

func (*countingSource) String() string { return "counting" }
func (s *countingSource) List(context.Context) ([]photos.Photo, error) {
	return s.list, nil
}
func (s *countingSource) Open(context.Context, photos.Photo) (io.ReadCloser, error) {
	s.opens.Add(1)
	return io.NopCloser(bytes.NewReader(s.body)), nil
}

func newCountingSource(t *testing.T, fingerprint string) *countingSource {
	s := &countingSource{body: jpegBytes(t, 120, 90)}
	s.list = []photos.Photo{{Source: s, Name: "a.jpg", Fingerprint: fingerprint}}
	return s
}

func cachedFrame(t *testing.T, src photos.Source, cache *photos.Cache) *Frame {
	t.Helper()
	f := newFrame(t, t.TempDir(), nil)
	f.Name = t.Name()
	f.Photos = photos.NewPool(src)
	f.Cache = cache
	return f
}

func openCache(t *testing.T, dir string) *photos.Cache {
	t.Helper()
	c, err := photos.OpenCache(dir, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func renderAt(f *Frame, portrait bool) Output {
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), portrait, false)
	return out
}

// A second frame sharing the cache, so the first frame's prefetch slot
// doesn't serve it.
func TestRenderPhotoCacheHit(t *testing.T) {
	src := newCountingSource(t, "a")
	cache := openCache(t, t.TempDir())
	f := cachedFrame(t, src, cache)
	misses, hits := cacheCount(f.Name, "miss"), cacheCount(f.Name, "hit_disk")
	first := renderAt(f, false)
	f.waitPrefetch()
	if d := cacheCount(f.Name, "miss") - misses; src.opens.Load() != 1 || d != 1 {
		t.Fatalf("first render: opens %d, misses rose by %v", src.opens.Load(), d)
	}
	second := renderAt(cachedFrame(t, src, cache), false)
	if src.opens.Load() != 1 {
		t.Errorf("second render opened the source (%d opens)", src.opens.Load())
	}
	if d := cacheCount(f.Name, "hit_disk") - hits; d != 1 {
		t.Errorf("hit_disk rose by %v, want 1", d)
	}
	if !bytes.Equal(first.Body, second.Body) || first.Content != second.Content || second.ContentType != "image/jpeg" {
		t.Error("cached output differs from the rendered one")
	}
}

func TestRenderPhotoCacheFingerprintChange(t *testing.T) {
	cache := openCache(t, t.TempDir())
	renderAt(cachedFrame(t, newCountingSource(t, "v1"), cache), false)
	src := newCountingSource(t, "v2")
	f := cachedFrame(t, src, cache)
	renderAt(f, false)
	if src.opens.Load() != 1 || cacheCount(f.Name, "hit_disk") != 0 {
		t.Errorf("changed fingerprint: opens %d, hits %v; want a miss", src.opens.Load(), cacheCount(f.Name, "hit_disk"))
	}
}

func TestRenderPhotoNoDiskCacheCountsMiss(t *testing.T) {
	f := cachedFrame(t, newCountingSource(t, "a"), nil)
	reasons := []string{"miss", "hit_disk", "hit_prefetch"}
	before := map[string]float64{}
	for _, r := range reasons {
		before[r] = cacheCount(f.Name, r)
	}
	renderAt(f, false)
	want := map[string]float64{"miss": 1}
	for _, r := range reasons {
		if v := cacheCount(f.Name, r) - before[r]; v != want[r] {
			t.Errorf("%s rose by %v without a disk cache, want %v", r, v, want[r])
		}
	}
}

// Frames of different sizes, and one frame in both orientations, share a
// source and a cache but each get an entry of their own size.
func TestRenderPhotoCacheSizes(t *testing.T) {
	dir := t.TempDir()
	cache := openCache(t, dir)
	src := newCountingSource(t, "a")
	big := cachedFrame(t, src, cache)
	small := cachedFrame(t, src, cache)
	small.Device.Size = image.Pt(400, 300)
	cases := []struct {
		f        *Frame
		portrait bool
		w, h     int
	}{
		{big, false, 800, 480},
		{big, true, 480, 800},
		{small, false, 400, 300},
	}
	for round := range 2 {
		for _, c := range cases {
			out := renderAt(c.f, c.portrait)
			if b := decodeJPEG(t, out.Body).Bounds(); b.Dx() != c.w || b.Dy() != c.h {
				t.Errorf("round %d: %dx%d frame got %v", round, c.w, c.h, b)
			}
		}
	}
	if n := src.opens.Load(); n != 3 {
		t.Errorf("opens = %d, want one per size", n)
	}
	var entries int
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			entries++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if entries != 3 {
		t.Errorf("cache holds %d entries, want 3", entries)
	}
}

func TestCacheKey(t *testing.T) {
	size := image.Pt(800, 480)
	p := photos.Photo{Name: "a.jpg", Fingerprint: "fp"}
	k := cacheKey(single(p), size, "")
	if len(k) != 64 {
		t.Errorf("key %q is not hex SHA-256", k)
	}
	same := photos.Photo{Name: "elsewhere/a.jpg", Fingerprint: "fp"}
	if cacheKey(single(same), size, "") != k {
		t.Error("same fingerprint through another name gave another key")
	}
	a, b := photos.Photo{Fingerprint: "a"}, photos.Photo{Fingerprint: "b"}
	pair := func(x, y photos.Photo) photos.Screen {
		return photos.Screen{Layout: photos.Pair, Photos: []photos.Photo{x, y}}
	}
	for name, other := range map[string]string{
		"fingerprint": cacheKey(single(photos.Photo{Fingerprint: "fp2"}), size, ""),
		"orientation": cacheKey(single(p), image.Pt(480, 800), ""),
		"options":     cacheKey(single(p), size, "chyron"),
		"layout":      cacheKey(photos.Screen{Layout: photos.Contain, Photos: []photos.Photo{p}}, size, ""),
	} {
		if other == k {
			t.Errorf("%s change kept the key", name)
		}
	}
	if cacheKey(pair(a, b), size, "") == cacheKey(pair(b, a), size, "") {
		t.Error("pair order kept the key")
	}
}

func solidJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		copy(img.Pix[i:], []byte{c.R, c.G, c.B, 255})
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFiles(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// near reports whether img at (x, y) is within a JPEG's error of c.
func near(img image.Image, x, y int, c color.RGBA) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	d := func(a uint32, want uint8) bool { return int(a>>8)-int(want) < 24 && int(want)-int(a>>8) < 24 }
	return d(r, c.R) && d(g, c.G) && d(b, c.B)
}

var (
	red   = color.RGBA{R: 220, A: 255}
	blue  = color.RGBA{B: 220, A: 255}
	white = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

// pairFrame is a pair-mode frame over two solid photos of the given size, and
// the colour of the first (left or top) one on the screen the shuffle gives.
func pairFrame(t *testing.T, w, h int, portrait bool) (Output, color.RGBA, color.RGBA) {
	t.Helper()
	dir := writeFiles(t, map[string][]byte{
		"red.jpg":  solidJPEG(t, w, h, red),
		"blue.jpg": solidJPEG(t, w, h, blue),
	})
	f := newFrame(t, dir, nil)
	f.Misfit = photos.MisfitPair
	out, st := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 1, Valid: true}, at(14, 0), portrait, false)
	list, _ := listing(t, dir)
	size := image.Pt(800, 480)
	if portrait {
		size = image.Pt(480, 800)
	}
	s, ok := photos.Current(list, cursorOf(st), size, photos.MisfitPair)
	if !ok || s.Layout != photos.Pair {
		t.Fatalf("layout %v, want pair", s.Layout)
	}
	first, second := red, blue
	if s.Photos[0].Name == "blue.jpg" {
		first, second = blue, red
	}
	return out, first, second
}

func TestRenderPairSideBySide(t *testing.T) {
	out, left, right := pairFrame(t, 300, 400, false)
	img := decodeJPEG(t, out.Body)
	if b := img.Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Fatalf("pair is %v", b)
	}
	if !near(img, 100, 240, left) || !near(img, 700, 240, right) || !near(img, 400, 240, white) {
		t.Errorf("pair colours wrong: left %v, gutter %v, right %v", img.At(100, 240), img.At(400, 240), img.At(700, 240))
	}
}

func TestRenderPairStackedPortrait(t *testing.T) {
	out, top, bottom := pairFrame(t, 400, 300, true)
	img := decodeJPEG(t, out.Body)
	if b := img.Bounds(); b.Dx() != 480 || b.Dy() != 800 {
		t.Fatalf("pair is %v", b)
	}
	if !near(img, 240, 100, top) || !near(img, 240, 700, bottom) || !near(img, 240, 400, white) {
		t.Errorf("pair colours wrong: top %v, gutter %v, bottom %v", img.At(240, 100), img.At(240, 400), img.At(240, 700))
	}
}

func TestRenderContainSquare(t *testing.T) {
	dir := writeFiles(t, map[string][]byte{"sq.jpg": solidJPEG(t, 100, 100, red)})
	out, _ := Render(context.Background(), newFrame(t, dir, nil), mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false, false)
	img := decodeJPEG(t, out.Body)
	if !near(img, 50, 240, white) || !near(img, 400, 240, red) {
		t.Errorf("square not drawn whole on white: edge %v, middle %v", img.At(50, 240), img.At(400, 240))
	}
}

func TestRenderAllSkipped(t *testing.T) {
	dir := writeFiles(t, map[string][]byte{
		"a.jpg": solidJPEG(t, 300, 400, red),
		"b.jpg": solidJPEG(t, 300, 400, blue),
	})
	f := newFrame(t, dir, nil)
	f.Misfit = photos.MisfitSkip
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false, false)
	want := messageOutput(f, image.Pt(800, 480), "No photos", "All photos skipped: wrong orientation for this frame", false)
	if out.ContentType != "image/bmp" || out.Content != want.Content || !bytes.Equal(out.Body, want.Body) {
		t.Errorf("got %s %x, want the all-skipped message %x", out.ContentType, out.Content, want.Content)
	}
}

func TestRenderReshowsWithoutAdvance(t *testing.T) {
	files := map[string][]byte{}
	for _, n := range []string{"p1", "p2", "p3", "p4", "p5"} {
		files[n+".jpg"] = solidJPEG(t, 300, 400, red)
	}
	for _, n := range []string{"l1", "l2", "l3"} {
		files[n+".jpg"] = solidJPEG(t, 400, 300, blue)
	}
	dir := writeFiles(t, files)
	f := newFrame(t, dir, nil)
	f.Misfit = photos.MisfitPair
	list, _ := listing(t, dir)
	size := image.Pt(800, 480)
	// Re-show both kinds of screen: a pair (found from the misfit cursor and
	// the misfit below it) and a single photo.
	for _, pair := range []bool{true, false} {
		var st mode.State
		for seed := uint32(1); ; seed++ {
			if seed > 1000 {
				t.Fatalf("no seed starts with a pair = %v", pair)
			}
			if s := photos.Next(list, photos.Cursor{Seed: seed}, size, photos.MisfitPair, 1); (s[0].Layout == photos.Pair) == pair {
				st = mode.State{Mode: mode.Photo, Seed: seed, Valid: true}
				break
			}
		}
		out1, st1 := Render(context.Background(), f, st, at(14, 0), false, false)
		out2, st2 := Render(context.Background(), f, st1, at(14, 5), false, false)
		if st1.LastMisfit != pair || cursorOf(st1) == (photos.Cursor{Seed: st.Seed}) {
			t.Errorf("pair %v: first render left %+v", pair, st1)
		}
		if out1.Content != out2.Content || cursorOf(st1) != cursorOf(st2) {
			t.Errorf("pair %v: render then re-show: %+v then %+v, content %x then %x", pair, st1, st2, out1.Content, out2.Content)
		}
	}
}

func TestRenderReshowAfterMisfitChange(t *testing.T) {
	dir := writeFiles(t, map[string][]byte{
		"a.jpg": solidJPEG(t, 300, 400, red),
		"b.jpg": solidJPEG(t, 300, 400, blue),
		"c.jpg": solidJPEG(t, 300, 400, red),
	})
	f := newFrame(t, dir, nil)
	f.Misfit = photos.MisfitPair
	_, st := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 1, Valid: true}, at(14, 0), false, false)
	if !st.LastMisfit {
		t.Fatalf("first render in pair mode: %+v, want a pair", st)
	}
	f.Misfit = photos.MisfitCrop
	out, st2 := Render(context.Background(), f, st, at(14, 5), false, false)
	if out.ContentType != "image/jpeg" || st2.LastMisfit {
		t.Errorf("after switching to crop: %s, %+v; want a cropped photo", out.ContentType, st2)
	}
}

func TestRenderFirstContact(t *testing.T) {
	dir := photoDir(t, "a.jpg", "b.jpg", "c.jpg")
	f := newFrame(t, dir, nil)
	out, st := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 5, Valid: true}, at(14, 0), false, false)
	list, _ := listing(t, dir)
	want := photos.Next(list, photos.Cursor{Seed: 5}, landscape, photos.MisfitCrop, 1)[0]
	if out.ContentType != "image/jpeg" || cursorOf(st) != want.After {
		t.Errorf("first contact: %s, cursor %+v; want %v at %+v", out.ContentType, cursorOf(st), screenNames(want), want.After)
	}
}

func TestRenderChyronOffLooksUpNothing(t *testing.T) {
	lookups := 0
	defer func(old func(time.Time, *photos.GPS, string) chyron.Label) { newLabel = old }(newLabel)
	newLabel = func(t time.Time, g *photos.GPS, home string) chyron.Label {
		lookups++
		return chyron.NewLabel(t, g, home)
	}
	body := exifPhoto(t, "2025:12:29 13:47:16", true)
	renderChyron(t, newBytesSource(body, time.Time{}), false)
	if lookups != 0 {
		t.Errorf("chyron off built %d labels, want none", lookups)
	}
	renderChyron(t, newBytesSource(body, time.Time{}), true)
	if lookups == 0 {
		t.Error("chyron on built no label")
	}
}

func TestRenderPairFailedPhotoSkipsPair(t *testing.T) {
	good := solidJPEG(t, 300, 400, red)
	dir := writeFiles(t, map[string][]byte{
		"a.jpg": good, "b.jpg": good[:len(good)/3], "c.jpg": solidJPEG(t, 300, 400, blue), "d.jpg": solidJPEG(t, 300, 400, red),
	})
	f := newFrame(t, dir, nil)
	f.Misfit = photos.MisfitPair
	list, _ := listing(t, dir)
	size := image.Pt(800, 480)
	var st mode.State
	var screens []photos.Screen
	for seed := uint32(1); ; seed++ {
		if seed > 1000 {
			t.Fatal("no seed puts the bad photo first in a pair")
		}
		screens = photos.Next(list, photos.Cursor{Seed: seed}, size, photos.MisfitPair, 2)
		if len(screens) == 2 && slices.ContainsFunc(screens[0].Photos, func(p photos.Photo) bool { return p.Name == "b.jpg" }) {
			st = mode.State{Mode: mode.Photo, Seed: seed, Valid: true}
			break
		}
	}
	out, got := Render(context.Background(), f, st, at(14, 0), false, false)
	if out.ContentType != "image/jpeg" || cursorOf(got) != screens[1].After {
		t.Errorf("got %s at %+v, want the next screen at %+v", out.ContentType, cursorOf(got), screens[1].After)
	}
}

func TestRenderOrientationStartsNewPass(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg", "b.jpg", "c.jpg"), nil)
	_, land := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true}, at(14, 0), false, false)
	if land.Portrait || land.Seed != 3 {
		t.Fatalf("landscape: %+v", land)
	}
	_, port := Render(context.Background(), f, land, at(14, 5), true, false)
	if port.Seed != photos.NextSeed(land.Seed) || !port.Portrait {
		t.Errorf("after turning: %+v, want seed %08x, portrait", port, photos.NextSeed(land.Seed))
	}
	_, again := Render(context.Background(), f, port, at(14, 10), true, false)
	if again.Seed != port.Seed || cursorOf(again) != cursorOf(port) {
		t.Errorf("same orientation started a new pass: %+v then %+v", port, again)
	}
}

func TestPhotoTimingMetrics(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	f := cachedFrame(t, src, nil)
	type series struct{ name, stage string }
	all := []series{
		{"photo_frame_server_frame_request_photo_seconds", "list"},
		{"photo_frame_server_frame_request_photo_seconds", "fetch"},
		{"photo_frame_server_frame_request_photo_seconds", "draw"},
		{"photo_frame_server_background_prefetch_seconds", "fetch"},
		{"photo_frame_server_background_prefetch_seconds", "draw"},
	}
	count := func(s series) uint64 {
		return metrics.HistogramCount(s.name, map[string]string{"frame": f.Name, "stage": s.stage})
	}
	before := map[series]uint64{}
	for _, s := range all {
		before[s] = count(s)
	}
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	f.waitPrefetch()
	for _, s := range all {
		if d := count(s) - before[s]; d != 1 {
			t.Errorf("%s{stage=%q} rose by %d, want 1", s.name, s.stage, d)
		}
	}
	// The next request finds its screen prefetched: a list, no fetch or draw.
	st.Advance = true
	renderState(f, st)
	f.waitPrefetch()
	for _, s := range all[:3] {
		want := uint64(1)
		if s.stage == "list" {
			want = 2
		}
		if d := count(s) - before[s]; d != want {
			t.Errorf("after a prefetch hit, %s{stage=%q} rose by %d, want %d", s.name, s.stage, d, want)
		}
	}
}
