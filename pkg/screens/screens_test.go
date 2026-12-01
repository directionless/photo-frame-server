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
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"golang.org/x/image/bmp"

	"github.com/directionless/photo-frame-server/pkg/calendar"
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
	out, st := Render(context.Background(), f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true}, at(14, 0), false)
	if out.ContentType != "image/jpeg" {
		t.Fatalf("content type %q", out.ContentType)
	}
	if b := decodeJPEG(t, out.Body).Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Errorf("photo is %v", b)
	}
	if _, h := listing(t, dir); st.ListHash != h {
		t.Error("state ListHash not set")
	}
}

func TestRenderPhotoPortrait(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), true)
	if b := decodeJPEG(t, out.Body).Bounds(); b.Dx() != 480 || b.Dy() != 800 {
		t.Errorf("portrait photo is %v", b)
	}
}

func TestRenderEmptyFolder(t *testing.T) {
	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		f := newFrame(t, dir, nil)
		out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false)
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
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false)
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
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false)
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
	list, h := listing(t, dir)
	// Find a position whose first pick is the bad file.
	var st mode.State
	for seed := uint32(1); ; seed++ {
		if photos.Pick(list, seed, 0)[0].Name == "bad.jpg" {
			st = mode.State{Mode: mode.Photo, Seed: seed, ListHash: h, Valid: true}
			break
		}
	}
	out, _ := Render(context.Background(), f, st, at(14, 0), false)
	if out.ContentType != "image/jpeg" {
		t.Errorf("fell back to %q, want the good photo", out.ContentType)
	}
}

func TestRenderTodayNoCalendar(t *testing.T) {
	f := newFrame(t, photoDir(t, "a.jpg"), nil)
	for _, m := range []mode.Mode{mode.Today, mode.Week} {
		out, _ := Render(context.Background(), f, mode.State{Mode: m, Valid: true}, at(14, 0), false)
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
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Week, Valid: true}, at(14, 0), true)
	if b := decodeBMP(t, out.Body).Bounds(); b.Dx() != 800 || b.Dy() != 480 {
		t.Errorf("portrait BMP is %v, want native 800×480", b)
	}
}

func TestCalendarContent(t *testing.T) {
	evs := []calendar.Event{{Title: "Tea", Start: at(15, 30), End: at(16, 0)}}
	st := mode.State{Mode: mode.Today, Valid: true}
	a := calendarContent(st, false, at(14, 58), evs, "")
	if b := calendarContent(st, false, at(15, 0), evs, ""); a != b {
		t.Error("content changed with only the clock moving")
	}
	if b := calendarContent(st, false, at(16, 1), evs, ""); a == b {
		t.Error("content unchanged after an event ended")
	}
	if b := calendarContent(st, false, at(14, 58), nil, ""); a == b {
		t.Error("content unchanged with different events")
	}
	if b := calendarContent(st, false, at(14, 58), evs, "Calendar unavailable"); a == b {
		t.Error("content unchanged with a note")
	}
	if early, soon := calendarContent(st, false, at(13, 29), evs, ""), calendarContent(st, false, at(13, 30), evs, ""); early == soon {
		t.Error("content unchanged when an event came within the highlight window")
	}
}

func TestFolderChangeReseeds(t *testing.T) {
	dir := photoDir(t, "a.jpg", "b.jpg")
	f := newFrame(t, dir, nil)
	_, before := listing(t, photoDir(t, "a.jpg"))
	_, after := listing(t, dir)
	st := mode.State{Mode: mode.Photo, Seed: 9, Pos: 5, ListHash: before, Valid: true}
	_, got := Render(context.Background(), f, st, at(14, 0), false)
	if got.Pos != 0 || got.Seed == 9 || got.ListHash != after {
		t.Errorf("state after folder change = %+v", got)
	}
	_, same := Render(context.Background(), f, got, at(15, 0), false)
	if same.Seed != got.Seed || same.Pos != got.Pos {
		t.Errorf("unchanged folder reseeded: %+v", same)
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
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), true)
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
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), false)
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
	out, _ := Render(context.Background(), f, mode.State{Mode: mode.Photo, Valid: true}, at(14, 0), portrait)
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
	p := photos.Photo{Name: "a.jpg", Fingerprint: "fp"}
	k := cacheKey(p, image.Pt(800, 480), "")
	if len(k) != 64 {
		t.Errorf("key %q is not hex SHA-256", k)
	}
	same := photos.Photo{Name: "elsewhere/a.jpg", Fingerprint: "fp"}
	if cacheKey(same, image.Pt(800, 480), "") != k {
		t.Error("same fingerprint through another name gave another key")
	}
	for name, other := range map[string]string{
		"fingerprint": cacheKey(photos.Photo{Fingerprint: "fp2"}, image.Pt(800, 480), ""),
		"orientation": cacheKey(p, image.Pt(480, 800), ""),
		"options":     cacheKey(p, image.Pt(800, 480), "chyron"),
	} {
		if other == k {
			t.Errorf("%s change kept the key", name)
		}
	}
}
