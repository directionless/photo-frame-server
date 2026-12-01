package photos

import (
	"image"
	"slices"
	"testing"
)

var (
	landscape = image.Pt(1600, 1000)
	portrait  = image.Pt(1000, 1600)
	square    = image.Pt(1000, 1000)
	wideFrame = image.Pt(800, 480)
)

func shaped(name string, size image.Point) Photo {
	return Photo{Name: name, Fingerprint: name, Size: size}
}

func screenNames(s Screen) []string {
	var out []string
	for _, p := range s.Photos {
		out = append(out, p.Name)
	}
	return out
}

func TestScreensCropModeIsOnePerPosition(t *testing.T) {
	list := []Photo{
		shaped("l1", landscape), shaped("l2", landscape), shaped("sq", square),
		shaped("p1", portrait), shaped("p2", portrait),
	}
	got := Screens(list, 3, 0, wideFrame, MisfitCrop, 5)
	if len(got) != 5 {
		t.Fatalf("got %d screens, want 5", len(got))
	}
	for i, s := range got {
		if s.Pos != uint32(i) {
			t.Errorf("screen %d at pos %d", i, s.Pos)
		}
		want := Cover
		if s.Photos[0].Name == "sq" {
			want = Contain
		}
		if len(s.Photos) != 1 || s.Layout != want {
			t.Errorf("screen %d = %v %v, want one photo, %v", i, s.Layout, screenNames(s), want)
		}
	}
}

func TestScreensSkip(t *testing.T) {
	list := []Photo{
		shaped("l1", landscape), shaped("l2", landscape),
		shaped("p1", portrait), shaped("p2", portrait),
	}
	got := Screens(list, 1, 0, wideFrame, MisfitSkip, 4)
	if len(got) != 4 {
		t.Fatalf("got %d screens, want 4 over two generations", len(got))
	}
	for _, s := range got {
		if s.Photos[0].Size == portrait {
			t.Errorf("portrait shown at %d", s.Pos)
		}
	}
	// From a skipped position, the next start.
	for i, p := range Pick(list, 1, 0) {
		if p.Size != portrait {
			continue
		}
		pos := uint32(i)
		s := Screens(list, 1, pos, wideFrame, MisfitSkip, 1)
		if len(s) != 1 || s[0].Pos <= pos {
			t.Fatalf("from skipped %d got %+v", i, s)
		}
		if s[0].Photos[0].Size == portrait {
			t.Errorf("portrait shown")
		}
	}
}

// seedWithPortraitsAtEnds finds a seed whose first generation puts portraits
// first and last.
func seedWithPortraitsAtEnds(t *testing.T, list []Photo) uint32 {
	t.Helper()
	n := len(list)
	for seed := range uint32(10000) {
		o := Pick(list, seed, 0)
		if o[0].Size == portrait && o[n-1].Size == portrait {
			return seed
		}
	}
	t.Fatal("no seed found")
	return 0
}

func TestScreensPairFarApart(t *testing.T) {
	list := []Photo{
		shaped("l1", landscape), shaped("l2", landscape), shaped("l3", landscape),
		shaped("p1", portrait), shaped("p2", portrait),
	}
	seed := seedWithPortraitsAtEnds(t, list)
	order := Pick(list, seed, 0)
	got := Screens(list, seed, 0, wideFrame, MisfitPair, 4)
	// Generation 0 has 4 screens: 3 landscapes and the pair.
	if len(got) != 4 {
		t.Fatalf("got %d screens", len(got))
	}
	if got[0].Layout != Pair || got[0].Pos != 0 {
		t.Fatalf("first = %+v, want a pair at 0", got[0])
	}
	if got[0].Photos[0].Name != order[0].Name || got[0].Photos[1].Name != order[4].Name {
		t.Errorf("pair = %v, want %s then %s", screenNames(got[0]), order[0].Name, order[4].Name)
	}
	for _, s := range got {
		if s.Pos == 4 {
			t.Errorf("the partner's position starts a screen")
		}
	}
	if got[3].Pos != 3 {
		t.Errorf("last screen of generation at %d, want 3", got[3].Pos)
	}
}

func TestScreensOddPortraitAlone(t *testing.T) {
	list := []Photo{shaped("p1", portrait), shaped("p2", portrait), shaped("p3", portrait)}
	got := Screens(list, 5, 0, wideFrame, MisfitPair, 2)
	if len(got) != 2 || got[0].Layout != Pair || got[1].Layout != Cover {
		t.Fatalf("got %+v, want a pair then a cover", got)
	}
}

func TestScreensNoCrossGeneration(t *testing.T) {
	list := []Photo{shaped("l1", landscape), shaped("l2", landscape), shaped("p", portrait)}
	got := Screens(list, 2, 0, wideFrame, MisfitPair, 9)
	if len(got) != 9 {
		t.Fatalf("got %d screens, want 9", len(got))
	}
	for _, s := range got {
		if s.Layout != Cover || len(s.Photos) != 1 {
			t.Errorf("screen at %d = %v %v, want a lone cover", s.Pos, s.Layout, screenNames(s))
		}
	}
}

func TestScreensCoverGeneration(t *testing.T) {
	var list []Photo
	sizes := []image.Point{landscape, portrait, square, landscape, portrait}
	for i := range 20 {
		list = append(list, shaped(string(rune('a'+i)), sizes[i%len(sizes)]))
	}
	for _, m := range []Misfit{MisfitCrop, MisfitSkip, MisfitPair} {
		counts := map[string]int{}
		pos := uint32(0)
		for pos < 40 {
			s := Screens(list, 9, pos, wideFrame, m, 1)
			if len(s) != 1 {
				t.Fatalf("mode %d pos %d: no screen", m, pos)
			}
			if s[0].Pos < pos {
				t.Fatalf("mode %d: screen at %d before %d", m, s[0].Pos, pos)
			}
			if s[0].Pos >= 40 {
				break
			}
			for _, p := range s[0].Photos {
				counts[p.Name]++
			}
			pos = s[0].Pos + 1
		}
		for _, p := range list {
			want := 2
			if m == MisfitSkip && p.Size == portrait {
				want = 0
			}
			if counts[p.Name] != want {
				t.Errorf("mode %d: %s shown %d times, want %d", m, p.Name, counts[p.Name], want)
			}
		}
	}
}

func TestScreensSinglePhoto(t *testing.T) {
	list := []Photo{shaped("p", portrait)}
	for pos := range uint32(4) {
		got := Screens(list, 1, pos, wideFrame, MisfitPair, 1)
		if len(got) != 1 || got[0].Layout != Cover || got[0].Pos != pos {
			t.Errorf("pos %d: %+v", pos, got)
		}
	}
	if got := Screens(list, 1, 0, wideFrame, MisfitSkip, 1); got != nil {
		t.Errorf("skip got %+v, want nil", got)
	}
	if got := Screens(nil, 1, 0, wideFrame, MisfitPair, 1); got != nil {
		t.Errorf("empty got %+v, want nil", got)
	}
}

func TestScreensPortraitFrame(t *testing.T) {
	list := []Photo{
		shaped("l1", landscape), shaped("l2", landscape), shaped("p1", portrait),
	}
	got := Screens(list, 4, 0, image.Pt(480, 800), MisfitPair, 2)
	if len(got) != 2 {
		t.Fatalf("got %d screens", len(got))
	}
	var pair, cover *Screen
	for i := range got {
		switch got[i].Layout {
		case Pair:
			pair = &got[i]
		case Cover:
			cover = &got[i]
		case Contain:
		}
	}
	if pair == nil || cover == nil || cover.Photos[0].Name != "p1" ||
		pair.Photos[0].Size != landscape || pair.Photos[1].Size != landscape {
		t.Fatalf("got %+v", got)
	}
}

func TestScreensUnknownSizeFits(t *testing.T) {
	list := []Photo{{Name: "x", Fingerprint: "x"}}
	got := Screens(list, 1, 0, wideFrame, MisfitSkip, 1)
	if len(got) != 1 || got[0].Layout != Cover {
		t.Fatalf("got %+v", got)
	}
}

func TestLayoutString(t *testing.T) {
	for l, want := range map[Layout]string{Cover: "cover", Contain: "contain", Pair: "pair"} {
		if l.String() != want {
			t.Errorf("%d = %q, want %q", l, l.String(), want)
		}
	}
}

func TestScreensFromPartnerPosition(t *testing.T) {
	list := []Photo{
		shaped("l1", landscape), shaped("l2", landscape), shaped("l3", landscape),
		shaped("p1", portrait), shaped("p2", portrait),
	}
	seed := seedWithPortraitsAtEnds(t, list)
	all := Screens(list, seed, 0, wideFrame, MisfitPair, 8)
	if len(all) != 8 || all[0].Layout != Pair {
		t.Fatalf("got %+v, want eight screens starting with a pair", all)
	}
	order := Pick(list, seed, 0)
	partner := slices.IndexFunc(order, func(p Photo) bool { return p.Name == all[0].Photos[1].Name })
	i := slices.IndexFunc(all, func(s Screen) bool { return s.Pos > uint32(partner) })
	got := Screens(list, seed, uint32(partner), wideFrame, MisfitPair, 1)
	if i < 0 || len(got) != 1 || got[0].Pos != all[i].Pos {
		t.Errorf("from partner at %d got %+v, want the next screen start (index %d of %+v)", partner, got, i, all)
	}
}

func TestLayoutStringUnknown(t *testing.T) {
	if got := Layout(9).String(); got != "layout(9)" {
		t.Errorf("unknown layout is %q", got)
	}
}
