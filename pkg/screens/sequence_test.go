package screens

import (
	"context"
	"fmt"
	"image"
	"maps"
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

// TestSequenceAfterEditInPairMode checks that the sequence marks the screen
// the frame is on and dims exactly the photos it has shown, even when an album
// edit changes the coin's weights so that replaying the pass takes a different
// route than the frame did.
func TestSequenceAfterEditInPairMode(t *testing.T) {
	diverged := 0
	for seed := uint32(1); seed <= 300; seed++ {
		src := &prefetchSource{body: jpegBytes(t, 120, 90)}
		add := func(prefix string, n int, size image.Point) {
			src.mu.Lock()
			defer src.mu.Unlock()
			for i := range n {
				name := fmt.Sprintf("%s%02d", prefix, i)
				src.list = append(src.list, photos.Photo{Source: src, Name: name, Fingerprint: name, Size: size})
			}
		}
		add("l", 44, image.Pt(120, 90))
		add("p", 15, image.Pt(90, 120))
		f := cachedFrame(t, src, nil)
		f.Misfit = photos.MisfitPair
		advance := func(c photos.Cursor, n int) photos.Cursor {
			ss := photos.Next(photoListing(t, src), c, landscape, photos.MisfitPair, n)
			return ss[len(ss)-1].After
		}
		c := advance(photos.Cursor{Seed: seed}, 6)
		add("m", 3, image.Pt(120, 90))
		c = advance(c, 6)
		list := photoListing(t, src)
		if c.Seed != seed {
			t.Fatalf("seed %d: pass ended early", seed)
		}
		replayed := false
		for _, s := range photos.Pass(list, seed, landscape, photos.MisfitPair) {
			replayed = replayed || s.After == c
		}
		if !replayed {
			diverged++
		}

		seq := f.Sequence(context.Background(), withCursor(mode.State{Mode: mode.Photo, Valid: true}, c), false)
		want, ok := photos.Current(list, c, landscape, photos.MisfitPair)
		if !ok {
			t.Fatalf("seed %d: no current screen", seed)
		}
		if seq.Start {
			t.Errorf("seed %d: marked at the start of the pass", seed)
		}
		if seq.Current < 0 || seq.Current >= len(seq.Screens) {
			t.Fatalf("seed %d: current %d of %d screens", seed, seq.Current, len(seq.Screens))
		}
		if got := seq.Screens[seq.Current]; !slices.Equal(screenNames(got), screenNames(want)) {
			t.Errorf("seed %d: current %v, frame is on %v", seed, screenNames(got), screenNames(want))
		}
		dimmed := map[string]bool{}
		for _, s := range seq.Screens[:seq.Seen+1] {
			for _, p := range s.Photos {
				dimmed[p.Name] = true
			}
		}
		wantDim := map[string]bool{}
		for _, p := range list {
			cur := c.Fit
			if p.Size.Y > p.Size.X {
				cur = c.Misfit
			}
			if photos.Rank(seed, p) <= cur {
				wantDim[p.Name] = true
			}
		}
		if !maps.Equal(dimmed, wantDim) {
			t.Errorf("seed %d: dimmed %d photos, want the %d ranked at or below the cursors", seed, len(dimmed), len(wantDim))
		}
		seen := map[string]int{}
		for _, s := range seq.Screens {
			for _, p := range s.Photos {
				seen[p.Name]++
			}
		}
		for n, k := range seen {
			if k != 1 {
				t.Errorf("seed %d: %s is in %d screens", seed, n, k)
			}
		}
	}
	if diverged == 0 {
		t.Error("no seed made the replayed pass diverge from the frame's route; the test proves nothing")
	}
	t.Logf("%d of 300 seeds diverged", diverged)
}
