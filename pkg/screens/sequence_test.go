package screens

import (
	"context"
	"slices"
	"testing"

	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
)

func TestSequenceCurrentMatchesRender(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg", "d.jpg", "e.jpg")
	f := cachedFrame(t, src, openCache(t, t.TempDir()))
	_, st := renderState(f, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	st.Advance = true
	_, st = renderState(f, st)
	f.waitPrefetch()
	seq := f.Sequence(context.Background(), st, false)
	if seq.Seed != 3 {
		t.Errorf("seed %d, want 3", seq.Seed)
	}
	if seq.Current != 1 {
		t.Fatalf("current %d, want 1 (second screen of %d)", seq.Current, len(seq.Screens))
	}
	want, ok := photos.Current(photoListing(t, src), cursorOf(st), landscape, f.Misfit)
	if !ok {
		t.Fatal("no current screen")
	}
	if got := seq.Screens[seq.Current]; !slices.Equal(screenNames(got), screenNames(want)) {
		t.Errorf("current screen %v, render showed %v", screenNames(got), screenNames(want))
	}
	if seq.Shown != 2 || seq.Total != 5 {
		t.Errorf("shown %d/%d, want 2/5", seq.Shown, seq.Total)
	}
}

func TestSequenceScreenLeavesPrefetchSlot(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg", "c.jpg", "d.jpg")
	cache := openCache(t, t.TempDir())
	a := cachedFrame(t, src, cache)
	b := cachedFrame(t, src, cache)
	b.Name = "other"
	_, st := renderState(a, mode.State{Mode: mode.Photo, Seed: 3, Valid: true})
	a.waitPrefetch()
	slot := func(f *Frame) string {
		f.prefetch.mu.Lock()
		defer f.prefetch.mu.Unlock()
		return f.prefetch.key
	}
	before := slot(a)
	if before == "" {
		t.Fatal("render did not fill the prefetch slot")
	}
	n := len(a.Sequence(context.Background(), st, false).Screens)
	for i := range n {
		for _, f := range []*Frame{b, a} {
			if _, err := f.SequenceScreen(context.Background(), st, false, i); err != nil {
				t.Fatalf("screen %d: %v", i, err)
			}
		}
	}
	a.waitPrefetch()
	if got := slot(a); got != before {
		t.Errorf("A's slot key changed")
	}
	if got := slot(b); got != "" {
		t.Errorf("B's slot filled: %q", got)
	}
}

func TestSequenceScreenOutOfRange(t *testing.T) {
	src := newPrefetchSource(t, "a.jpg", "b.jpg")
	f := cachedFrame(t, src, nil)
	st := mode.State{Mode: mode.Photo, Seed: 3, Valid: true}
	n := len(f.Sequence(context.Background(), st, false).Screens)
	if _, err := f.SequenceScreen(context.Background(), st, false, n); err == nil {
		t.Error("n = len: want an error")
	}
	if _, err := f.SequenceScreen(context.Background(), st, false, -1); err == nil {
		t.Error("n = -1: want an error")
	}
}
