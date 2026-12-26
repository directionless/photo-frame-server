package photos

import (
	"fmt"
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func named(prefix string, n int, size image.Point) []Photo {
	var out []Photo
	for i := range n {
		out = append(out, shaped(fmt.Sprintf("%s%02d", prefix, i), size))
	}
	return out
}

func TestRankNeverZero(t *testing.T) {
	for _, seed := range []uint32{0, 1, 2, 7, math.MaxUint32, 0x9e3779b9} {
		for i := range 2000 {
			if Rank(seed, shaped(fmt.Sprint("p", i), landscape)) == 0 {
				t.Fatalf("Rank(%d) was 0 for p%d", seed, i)
			}
		}
	}
}

func TestNextSeedNeverZero(t *testing.T) {
	s := uint32(0)
	for i := range 5000 {
		s = NextSeed(s)
		if s == 0 {
			t.Fatalf("NextSeed gave 0 at step %d", i)
		}
	}
	for seed := uint32(0); seed < 5000; seed++ {
		if NextSeed(seed) == 0 {
			t.Fatalf("NextSeed(%d) was 0", seed)
		}
	}
}

func TestNextVisitsEveryPhotoOncePerPass(t *testing.T) {
	list := named("l", 20, landscape)
	got := Next(list, Cursor{Seed: 7}, wideFrame, MisfitCrop, 20)
	if len(got) != 20 {
		t.Fatalf("got %d screens, want 20", len(got))
	}
	seen := map[string]int{}
	for _, s := range got {
		if s.Layout != Cover || len(s.Photos) != 1 {
			t.Fatalf("screen %+v, want one Cover photo", s)
		}
		seen[s.Photos[0].Name]++
		if s.After.Seed != 7 {
			t.Fatalf("After.Seed = %d inside the pass", s.After.Seed)
		}
	}
	if len(seen) != 20 {
		t.Errorf("saw %d distinct photos, want 20", len(seen))
	}
	more := Next(list, Cursor{Seed: 7}, wideFrame, MisfitCrop, 21)
	if len(more) != 21 || more[20].After.Seed != NextSeed(7) {
		t.Errorf("21st screen After.Seed = %d, want %d", more[20].After.Seed, NextSeed(7))
	}
}

func TestNextSurvivesEdits(t *testing.T) {
	for seed := uint32(1); seed <= 200; seed++ {
		rng := rand.New(rand.NewPCG(uint64(seed), 99))
		var list []Photo
		sizes := []image.Point{landscape, portrait, square}
		for i := range 30 {
			list = append(list, shaped(fmt.Sprintf("o%d", i), sizes[i%3]))
		}
		original := slices.Clone(list)
		always := map[string]bool{}
		for _, p := range list {
			always[p.Name] = true
		}
		removed := map[string]bool{}
		shown := map[string]int{}
		added := 0
		c := Cursor{Seed: seed}
		for {
			switch rng.IntN(3) {
			case 0:
				added++
				list = append(list, shaped(fmt.Sprintf("n%d", added), sizes[rng.IntN(3)]))
			case 1:
				i := rng.IntN(len(list))
				if shown[list[i].Name] == 0 {
					removed[list[i].Name] = true
					delete(always, list[i].Name)
					list = slices.Delete(slices.Clone(list), i, i+1)
				}
			}
			got := Next(list, c, wideFrame, MisfitPair, 1)
			if len(got) != 1 {
				t.Fatalf("seed %d: no screen", seed)
			}
			if got[0].After.Seed != seed {
				break
			}
			for _, p := range got[0].Photos {
				if removed[p.Name] {
					t.Fatalf("seed %d: removed %s shown", seed, p.Name)
				}
				shown[p.Name]++
				if shown[p.Name] > 1 {
					t.Fatalf("seed %d: %s shown twice", seed, p.Name)
				}
			}
			c = got[0].After
		}
		missing := 0
		for _, p := range original {
			if always[p.Name] && shown[p.Name] == 0 {
				missing++
				if Classify(p.Size, wideFrame) != OtherOrientation {
					t.Errorf("seed %d: fit %s was never shown, only an odd misfit may be skipped", seed, p.Name)
				}
			}
		}
		if missing > 1 {
			t.Errorf("seed %d: %d always-present photos never shown, want at most 1", seed, missing)
		}
	}
}

func TestNextPairsConsecutiveMisfits(t *testing.T) {
	list := named("p", 6, portrait)
	got := Next(list, Cursor{Seed: 3}, wideFrame, MisfitPair, 3)
	if len(got) != 3 {
		t.Fatalf("got %d screens, want 3", len(got))
	}
	order := slices.Clone(list)
	slices.SortFunc(order, func(a, b Photo) int {
		ra, rb := Rank(3, a), Rank(3, b)
		if ra != rb {
			return int(ra) - int(rb)
		}
		return 0
	})
	for i, s := range got {
		if s.Layout != Pair || len(s.Photos) != 2 {
			t.Fatalf("screen %d = %+v, want a Pair", i, s)
		}
		if s.Photos[0].Name != order[2*i].Name || s.Photos[1].Name != order[2*i+1].Name {
			t.Errorf("screen %d = %v, want %s %s", i, screenNames(s), order[2*i].Name, order[2*i+1].Name)
		}
		if s.After.Misfit != Rank(3, s.Photos[1]) || !s.After.LastMisfit {
			t.Errorf("screen %d After = %+v", i, s.After)
		}
	}
}

func TestNextSkipsOddMisfit(t *testing.T) {
	list := named("p", 5, portrait)
	got := Next(list, Cursor{Seed: 3}, wideFrame, MisfitPair, 3)
	if len(got) != 3 {
		t.Fatalf("got %d screens", len(got))
	}
	for i, s := range got[:2] {
		if s.Layout != Pair || s.After.Seed != 3 {
			t.Errorf("screen %d = %+v, want a Pair of seed 3", i, s)
		}
	}
	if got[2].After.Seed != NextSeed(3) {
		t.Errorf("third screen seed %d, want %d", got[2].After.Seed, NextSeed(3))
	}
}

func TestNextSkipModeExcludesMisfits(t *testing.T) {
	list := append(named("l", 4, landscape), named("p", 4, portrait)...)
	got := Next(list, Cursor{Seed: 5}, wideFrame, MisfitSkip, 4)
	if len(got) != 4 {
		t.Fatalf("got %d screens, want 4", len(got))
	}
	for _, s := range got {
		if s.After.Seed != 5 || s.Photos[0].Size != landscape {
			t.Errorf("screen %v seed %d, want a landscape in pass 5", screenNames(s), s.After.Seed)
		}
	}
}

func TestNextCropModeCoversMisfits(t *testing.T) {
	list := append(named("l", 4, landscape), named("p", 4, portrait)...)
	got := Next(list, Cursor{Seed: 5}, wideFrame, MisfitCrop, 8)
	portraits := 0
	for _, s := range got {
		if s.Layout != Cover || s.After.Seed != 5 || s.After.LastMisfit {
			t.Errorf("screen %+v, want a Cover from the fits stream", s)
		}
		if s.Photos[0].Size == portrait {
			portraits++
		}
	}
	if len(got) != 8 || portraits != 4 {
		t.Errorf("got %d screens with %d portraits", len(got), portraits)
	}
}

func TestNextNeitherIsContain(t *testing.T) {
	got := Next([]Photo{shaped("sq", square)}, Cursor{Seed: 1}, wideFrame, MisfitCrop, 1)
	if len(got) != 1 || got[0].Layout != Contain {
		t.Errorf("got %+v, want one Contain", got)
	}
}

func TestNextUnknownSizeFits(t *testing.T) {
	got := Next([]Photo{shaped("x", image.Point{})}, Cursor{Seed: 1}, wideFrame, MisfitPair, 1)
	if len(got) != 1 || got[0].Layout != Cover {
		t.Errorf("got %+v, want one Cover", got)
	}
}

func TestNextPortraitFrame(t *testing.T) {
	list := append(named("l", 4, landscape), named("p", 2, portrait)...)
	got := Next(list, Cursor{Seed: 2}, image.Pt(480, 800), MisfitPair, 5)
	pairs := 0
	for _, s := range got {
		if s.After.Seed != 2 {
			continue
		}
		if s.Layout == Pair {
			pairs++
			for _, p := range s.Photos {
				if p.Size != landscape {
					t.Errorf("pair holds %s, want landscapes", p.Name)
				}
			}
		} else if s.Photos[0].Size != portrait {
			t.Errorf("single screen shows %s, want a portrait (the frame's fits)", s.Photos[0].Name)
		}
	}
	if pairs != 2 {
		t.Errorf("pairs = %d, want 2", pairs)
	}
}

func TestNextFair(t *testing.T) {
	list := append(named("l", 44, landscape), named("p", 14, portrait)...)
	var land, port float64
	for seed := uint32(1); seed <= 20000; seed++ {
		for _, s := range Next(list, Cursor{Seed: seed}, wideFrame, MisfitPair, 6) {
			for _, p := range s.Photos {
				if p.Size == portrait {
					port++
				} else {
					land++
				}
			}
		}
	}
	ratio := (port / 14) / (land / 44)
	if ratio < 0.95 || ratio > 1.05 {
		t.Errorf("portrait/landscape show rate = %.3f, want within [0.95, 1.05]", ratio)
	}
}

func TestNextDeterministic(t *testing.T) {
	list := append(named("l", 9, landscape), named("p", 7, portrait)...)
	c := Cursor{Seed: 11}
	a := Next(list, c, wideFrame, MisfitPair, 12)
	b := Next(list, c, wideFrame, MisfitPair, 12)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("two calls differ:\n%v\n%v", a, b)
	}
}

func TestNextPastEnd(t *testing.T) {
	list := append(named("l", 5, landscape), named("p", 4, portrait)...)
	c := Cursor{Seed: 9, Fit: math.MaxUint32, Misfit: math.MaxUint32}
	got := Next(list, c, wideFrame, MisfitPair, 1)
	if len(got) != 1 || got[0].After.Seed != NextSeed(9) {
		t.Errorf("got %+v, want a screen of seed %d", got, NextSeed(9))
	}
}

func TestNextNothingShowable(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if got := Next(named("p", 3, portrait), Cursor{Seed: 1}, wideFrame, MisfitSkip, 5); got != nil {
			t.Errorf("skip-only list gave %v", got)
		}
		if got := Next(nil, Cursor{Seed: 1}, wideFrame, MisfitPair, 5); got != nil {
			t.Errorf("empty list gave %v", got)
		}
		// A cursor mid-pass of a list that has since lost everything.
		if got := Next(named("p", 3, portrait), Cursor{Seed: 1, Fit: 5}, wideFrame, MisfitSkip, 5); got != nil {
			t.Errorf("mid-pass skip-only list gave %v", got)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Next did not return")
	}
}

func TestCurrentFindsScreen(t *testing.T) {
	list := append(named("l", 6, landscape), named("p", 5, portrait)...)
	for _, s := range Next(list, Cursor{Seed: 4}, wideFrame, MisfitPair, 8) {
		if s.After.Seed != 4 {
			break
		}
		got, ok := Current(list, s.After, wideFrame, MisfitPair)
		if !ok || got.Layout != s.Layout || fmt.Sprint(screenNames(got)) != fmt.Sprint(screenNames(s)) {
			t.Errorf("Current(%+v) = %v %v, want %v", s.After, screenNames(got), ok, screenNames(s))
		}
		if ok && got.After != s.After {
			t.Errorf("Current After = %+v, want %+v", got.After, s.After)
		}
	}
	if _, ok := Current(list, Cursor{Seed: 4}, wideFrame, MisfitPair); ok {
		t.Error("Current with cursor 0 found a screen")
	}
	first := Next(list, Cursor{Seed: 4}, wideFrame, MisfitPair, 1)[0]
	var rest []Photo
	for _, p := range list {
		if p.Name != first.Photos[len(first.Photos)-1].Name {
			rest = append(rest, p)
		}
	}
	if _, ok := Current(rest, first.After, wideFrame, MisfitPair); ok {
		t.Error("Current found a screen whose photo was deleted")
	}
}

func TestPassMatchesNext(t *testing.T) {
	list := append(named("l", 6, landscape), named("p", 5, portrait)...)
	pass := Pass(list, 8, wideFrame, MisfitPair)
	if len(pass) == 0 {
		t.Fatal("empty pass")
	}
	got := Next(list, Cursor{Seed: 8}, wideFrame, MisfitPair, len(pass))
	if fmt.Sprint(pass) != fmt.Sprint(got) {
		t.Errorf("Pass and Next differ:\n%v\n%v", pass, got)
	}
	for _, s := range pass {
		if s.After.Seed != 8 {
			t.Errorf("Pass screen has seed %d", s.After.Seed)
		}
	}
}

func TestShown(t *testing.T) {
	list := named("l", 10, landscape)
	c := Cursor{Seed: 6}
	if s, n := Shown(list, c, wideFrame, MisfitCrop); s != 0 || n != 10 {
		t.Errorf("Shown at start = %d/%d", s, n)
	}
	for k, s := range Next(list, c, wideFrame, MisfitCrop, 10) {
		if got, total := Shown(list, s.After, wideFrame, MisfitCrop); got != k+1 || total != 10 {
			t.Errorf("after %d screens Shown = %d/%d", k+1, got, total)
		}
	}
}
