package screens

import (
	"bytes"
	"context"
	"image"
	"io"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
)

// prefetchSource serves one JPEG for every photo and records what it opens.
// hook, if set, runs on each Open with its 1-based number and can block or
// fail it.
type prefetchSource struct {
	mu     sync.Mutex
	list   []photos.Photo
	body   []byte
	size   image.Point // what the listing says each photo measures; zero for unknown
	opened []string
	hook   func(n int) error
}

func (*prefetchSource) String() string { return "prefetch" }
func (s *prefetchSource) List(context.Context) ([]photos.Photo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list, nil
}
func (s *prefetchSource) Open(_ context.Context, p photos.Photo) (io.ReadCloser, error) {
	s.mu.Lock()
	s.opened = append(s.opened, p.Name)
	n, hook := len(s.opened), s.hook
	s.mu.Unlock()
	if hook != nil {
		if err := hook(n); err != nil {
			return nil, err
		}
	}
	return io.NopCloser(bytes.NewReader(s.body)), nil
}

func (s *prefetchSource) add(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = append(s.list, photos.Photo{Source: s, Name: name, Fingerprint: name, Size: s.size})
}

func (s *prefetchSource) opens() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.opened...)
}

func newPrefetchSource(t *testing.T, names ...string) *prefetchSource {
	s := &prefetchSource{body: jpegBytes(t, 120, 90)}
	for _, n := range names {
		s.add(n)
	}
	return s
}

func renderState(f *Frame, st mode.State) (Output, mode.State) {
	return Render(context.Background(), f, st, at(14, 0), false, false)
}

var landscape = image.Pt(800, 480)

func TestPrefetchServesNextPhoto(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	f := cachedFrame(t, src, nil)
	hits := cacheCount(f.Name, "hit_prefetch")
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	f.waitPrefetch()
	if n := len(src.opens()); n != 2 {
		t.Fatalf("opens after first render and prefetch = %d, want 2", n)
	}
	st.Advance = true
	out, _ := renderState(f, st)
	f.waitPrefetch() // the prefetch of the third screen
	list, _ := photoListing(t, src)
	var want []string
	for _, sc := range photos.Next(list, photos.Cursor{Seed: st.Seed}, landscape, photos.MisfitCrop, 3) {
		want = append(want, sc.Photos[0].Name)
	}
	if got := src.opens(); !slices.Equal(got, want) {
		t.Errorf("opens = %v, want the first three screens once each: %v", got, want)
	}
	if out.ContentType != "image/jpeg" {
		t.Errorf("content type %q", out.ContentType)
	}
	if v := cacheCount(f.Name, "hit_prefetch") - hits; v != 1 {
		t.Errorf("hit_prefetch rose by %v, want 1", v)
	}
}

func TestPrefetchHitsWithChyronOn(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	f := cachedFrame(t, src, nil)
	f.Chyron, f.Country = true, "US"
	hits := cacheCount(f.Name, "hit_prefetch")
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	f.waitPrefetch()
	st.Advance = true
	renderState(f, st)
	f.waitPrefetch()
	if v := cacheCount(f.Name, "hit_prefetch") - hits; v != 1 {
		t.Errorf("hit_prefetch rose by %v, want 1", v)
	}
}

func TestPrefetchUnusedWhenAlbumEditChangesNext(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	// Find a seed where an added photo ranks between the first screen and
	// the prefetched one, so the added photo is next and using the prefetch
	// would show.
	l1, _ := photoListing(t, src)
	l2, _ := photoListing(t, newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg", "d.jpg"))
	var seed uint32
	for seed = 1; ; seed++ {
		if seed > 1000 {
			t.Fatal("no seed puts the added photo next")
		}
		first := photos.Next(l1, photos.Cursor{Seed: seed}, landscape, photos.MisfitCrop, 1)[0]
		if photos.Next(l2, first.After, landscape, photos.MisfitCrop, 1)[0].Photos[0].Name == "d.jpg" {
			break
		}
	}
	f := cachedFrame(t, src, nil)
	hits := cacheCount(f.Name, "hit_prefetch")
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: seed, Valid: true})
	f.waitPrefetch()
	src.add("d.jpg")
	st.Advance = true
	_, st2 := renderState(f, st)
	f.waitPrefetch()
	if st2.Seed != seed {
		t.Fatalf("state %+v, want the same pass", st2)
	}
	opened := src.opens()
	if len(opened) < 3 || opened[2] != "d.jpg" {
		t.Errorf("opens = %v, want the request to fetch d.jpg", opened)
	}
	if v := cacheCount(f.Name, "hit_prefetch") - hits; v != 0 {
		t.Errorf("hit_prefetch rose by %v, want 0", v)
	}
}

// photoListing is src's listing through a pool, as renderPhoto sees it.
func photoListing(t *testing.T, src photos.Source) ([]photos.Photo, uint32) {
	t.Helper()
	list, h, failed := photos.NewPool(src).List(context.Background())
	if failed {
		t.Fatal("listing failed")
	}
	return list, h
}

func TestPrefetchFailureLeavesSlotEmpty(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	src.hook = func(n int) error {
		if n == 2 {
			return os.ErrNotExist
		}
		return nil
	}
	f := cachedFrame(t, src, nil)
	readBefore, hits := errCount(f.Name, "read"), cacheCount(f.Name, "hit_prefetch")
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	f.waitPrefetch()
	f.prefetch.mu.Lock()
	key := f.prefetch.key
	f.prefetch.mu.Unlock()
	if key != "" {
		t.Error("failed prefetch filled the slot")
	}
	if d := errCount(f.Name, "read") - readBefore; d != 1 {
		t.Errorf("read errors rose by %v, want 1 for the prefetch", d)
	}
	st.Advance = true
	out, _ := renderState(f, st)
	f.waitPrefetch()
	if out.ContentType != "image/jpeg" {
		t.Errorf("content type %q, want the photo", out.ContentType)
	}
	if n := len(src.opens()); n != 4 {
		t.Errorf("opens = %v, want the request to fetch again, then a prefetch", src.opens())
	}
	if v := cacheCount(f.Name, "hit_prefetch") - hits; v != 0 {
		t.Errorf("hit_prefetch rose by %v, want 0", v)
	}
}

func TestPrefetchOneAtATime(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	started, release := make(chan struct{}), make(chan struct{})
	src.hook = func(n int) error {
		if n == 2 {
			close(started)
			<-release
		}
		return nil
	}
	f := cachedFrame(t, src, nil)
	st0 := mode.State{Mode: mode.Photo, Seed: 3, Valid: true}
	renderState(f, st0)
	<-started
	renderState(f, st0) // the same photo again, while the prefetch is blocked
	close(release)
	f.waitPrefetch()
	if n := len(src.opens()); n != 3 {
		t.Errorf("opens = %d (%v), want 3: two requests and one prefetch", n, src.opens())
	}
}

func TestPrefetchFillsDiskCache(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	cache := openCache(t, t.TempDir())
	f := cachedFrame(t, src, cache)
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	f.waitPrefetch()
	list, _ := photoListing(t, src)
	next := photos.Next(list, cursorOf(st), landscape, photos.MisfitCrop, 1)[0]
	if _, _, ok := cache.Get(cacheKey(next, landscape, "")); !ok {
		t.Errorf("prefetched %v is not in the disk cache", screenNames(next))
	}
}

func TestPrefetchAfterPair(t *testing.T) {
	src := &prefetchSource{body: jpegBytes(t, 90, 120), size: image.Pt(90, 120)}
	for _, n := range []string{"a.jpg", "b.jpg", "c.jpg", "d.jpg", "e.jpg", "f.jpg"} {
		src.add(n)
	}
	f := cachedFrame(t, src, nil)
	f.Misfit = photos.MisfitPair
	hits := cacheCount(f.Name, "hit_prefetch")
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	f.waitPrefetch()
	st.Advance = true
	renderState(f, st)
	f.waitPrefetch()
	if v := cacheCount(f.Name, "hit_prefetch") - hits; v != 1 {
		t.Errorf("hit_prefetch rose by %v, want 1", v)
	}
}

func TestRequestWaitsForItsPrefetch(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg")
	started, release := make(chan struct{}), make(chan struct{})
	src.hook = func(n int) error {
		if n == 2 { // the prefetch of the second screen
			close(started)
			<-release
		}
		return nil
	}
	f := cachedFrame(t, src, nil)
	hits := cacheCount(f.Name, "hit_prefetch")
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	<-started
	st.Advance = true
	got := make(chan Output)
	go func() {
		out, _ := renderState(f, st) // asks for the screen being prefetched
		got <- out
	}()
	time.Sleep(50 * time.Millisecond) // let the request reach the prefetch
	close(release)
	out := <-got
	f.waitPrefetch()
	if out.ContentType != "image/jpeg" {
		t.Errorf("content type %q, want the photo", out.ContentType)
	}
	list, _ := photoListing(t, src)
	want := photos.Next(list, photos.Cursor{Seed: st.Seed}, landscape, photos.MisfitCrop, 2)[1].Photos[0].Name
	n := 0
	for _, name := range src.opens() {
		if name == want {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the second screen (%s) opened %d times (%v), want once", want, n, src.opens())
	}
	if v := cacheCount(f.Name, "hit_prefetch") - hits; v != 1 {
		t.Errorf("hit_prefetch rose by %v, want 1", v)
	}
}

func TestPrefetchQueuedWhileBusy(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg", "d.jpg", "e.jpg", "f.jpg", "g.jpg", "h.jpg")
	started, release := make(chan struct{}), make(chan struct{})
	src.hook = func(n int) error {
		if n == 2 { // the prefetch of the second screen
			close(started)
			<-release
		}
		return nil
	}
	f := cachedFrame(t, src, nil)
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	<-started
	// A screen that isn't being prefetched, while one is.
	list, _ := photoListing(t, src)
	st = withCursor(st, photos.Next(list, cursorOf(st), landscape, photos.MisfitCrop, 4)[3].After)
	st.Advance = true
	_, st = renderState(f, st)
	close(release)
	f.waitPrefetch()
	next := photos.Next(list, cursorOf(st), landscape, photos.MisfitCrop, 1)[0]
	if _, ok := f.prefetch.get(cacheKey(next, landscape, "")); !ok {
		t.Errorf("slot doesn't hold %v, the screen after the second request", screenNames(next))
	}
}

func TestPrefetchTwoAheadWithDiskCache(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg", "d.jpg")
	cache := openCache(t, t.TempDir())
	f := cachedFrame(t, src, cache)
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	f.waitPrefetch()
	list, _ := photoListing(t, src)
	next := photos.Next(list, cursorOf(st), landscape, photos.MisfitCrop, prefetchAhead)
	if len(next) != prefetchAhead {
		t.Fatalf("%d screens ahead, want %d", len(next), prefetchAhead)
	}
	for _, sc := range next {
		if _, _, ok := cache.Get(cacheKey(sc, landscape, "")); !ok {
			t.Errorf("%v is not in the disk cache", screenNames(sc))
		}
	}
	if _, ok := f.prefetch.get(cacheKey(next[0], landscape, "")); !ok {
		t.Error("slot doesn't hold the next screen")
	}
	if n := len(src.opens()); n != 1+prefetchAhead {
		t.Errorf("opens = %v, want the request and %d prefetches", src.opens(), prefetchAhead)
	}
}
