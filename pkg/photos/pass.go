package photos

import (
	"hash/fnv"
	"image"
	"slices"
	"sort"
	"strings"
)

// Cursor says how far into a pass a frame is. A pass is one shuffle of the
// album: each photo's place in it is its Rank, a hash of the seed and the
// photo alone, so adding or removing photos never moves the others.
type Cursor struct {
	// Seed identifies the pass. It is never 0.
	Seed uint32
	// Fit is the rank of the last photo shown from the fits stream in this
	// pass, 0 for none.
	Fit uint32
	// Misfit is the rank of the last photo shown from the misfit stream in
	// this pass, 0 for none.
	Misfit uint32
	// LastMisfit is whether the screen last shown came from the misfit stream.
	LastMisfit bool
}

// fold32 folds a 64-bit hash to 32 bits, mapping 0 to 1 so that 0 can mean
// "none" in a cursor.
func fold32(x uint64) uint32 {
	v := uint32(x ^ x>>32) //nolint:gosec // truncation is the fold
	if v == 0 {
		return 1
	}
	return v
}

// Rank is p's place in the pass of the given seed. It is never 0.
func Rank(seed uint32, p Photo) uint32 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(p.Fingerprint)) // a hash.Hash never fails to write
	return fold32(mix(h.Sum64() ^ mix(uint64(seed))))
}

// NextSeed is the seed of the pass after seed's. It is never 0.
func NextSeed(seed uint32) uint32 {
	return fold32(mix(uint64(seed) + 0x9e3779b97f4a7c15))
}

// coin is a repeatable pseudo-random number for the state (seed, fit, misfit).
func coin(seed, fit, misfit uint32) uint32 {
	return fold32(mix(mix(mix(uint64(seed))^uint64(fit)) ^ uint64(misfit)))
}

// ranked is a photo with its rank in a pass.
type ranked struct {
	rank uint32
	p    Photo
}

// stream is one stream of a pass, sorted by rank, ties by fingerprint.
type stream []ranked

// after is the index of the first photo ranked above rank.
func (s stream) after(rank uint32) int {
	return sort.Search(len(s), func(i int) bool { return s[i].rank > rank })
}

// at is the index of the first photo ranked at rank, or -1 if none is.
func (s stream) at(rank uint32) int {
	if rank == 0 {
		return -1
	}
	i := sort.Search(len(s), func(i int) bool { return s[i].rank >= rank })
	if i < len(s) && s[i].rank == rank {
		return i
	}
	return -1
}

// streams splits list into the fits and misfit streams of the pass of seed.
func streams(list []Photo, seed uint32, frame image.Point, m Misfit) (fits, misfits stream) {
	for _, p := range list {
		r := ranked{Rank(seed, p), p}
		switch Classify(p.Size, frame) {
		case Fits, Neither:
			fits = append(fits, r)
		case OtherOrientation:
			switch m {
			case MisfitCrop:
				fits = append(fits, r)
			case MisfitPair:
				misfits = append(misfits, r)
			case MisfitSkip:
				// Leave it out.
			}
		}
	}
	byRank := func(a, b ranked) int {
		if a.rank != b.rank {
			if a.rank < b.rank {
				return -1
			}
			return 1
		}
		return strings.Compare(a.p.Fingerprint, b.p.Fingerprint)
	}
	slices.SortFunc(fits, byRank)
	slices.SortFunc(misfits, byRank)
	return fits, misfits
}

// layoutOf is the layout of a single-photo screen.
func layoutOf(p Photo, frame image.Point) Layout {
	if Classify(p.Size, frame) == Neither {
		return Contain
	}
	return Cover
}

// step is the screen after c within c's own pass, or false if the pass is
// done. A single misfit left over is the odd one and ends the misfit stream.
func step(fits, misfits stream, c Cursor, frame image.Point) (Screen, bool) {
	fi, mi := fits.after(c.Fit), misfits.after(c.Misfit)
	fitsLeft := len(fits) - fi
	pairsLeft := (len(misfits) - mi) / 2
	var takePair bool
	switch {
	case fitsLeft == 0 && pairsLeft == 0:
		return Screen{}, false
	case fitsLeft == 0:
		takePair = true
	case pairsLeft == 0:
		takePair = false
	default:
		takePair = uint64(coin(c.Seed, c.Fit, c.Misfit))*uint64(fitsLeft+pairsLeft) < uint64(pairsLeft)<<32 //nolint:gosec // counts are non-negative
	}
	if takePair {
		a, b := misfits[mi], misfits[mi+1]
		c.Misfit, c.LastMisfit = b.rank, true
		return Screen{Layout: Pair, Photos: []Photo{a.p, b.p}, After: c}, true
	}
	f := fits[fi]
	c.Fit, c.LastMisfit = f.rank, false
	return Screen{Layout: layoutOf(f.p, frame), Photos: []Photo{f.p}, After: c}, true
}

// Next returns up to limit screens after c, in order. When a pass runs out it
// carries on into the pass of NextSeed with both cursors 0. It returns fewer
// than limit (or nil) only if a whole fresh pass has no screens.
func Next(list []Photo, c Cursor, frame image.Point, m Misfit, limit int) []Screen {
	var out []Screen
	fits, misfits := streams(list, c.Seed, frame, m)
	for len(out) < limit {
		s, ok := step(fits, misfits, c, frame)
		if ok {
			out = append(out, s)
			c = s.After
			continue
		}
		if c.Fit == 0 && c.Misfit == 0 {
			break // a fresh pass has nothing to show
		}
		c = Cursor{Seed: NextSeed(c.Seed)}
		fits, misfits = streams(list, c.Seed, frame, m)
	}
	return out
}

// Current is the screen that c points at: the pair ending at rank c.Misfit if
// c.LastMisfit, else the fit at rank c.Fit. It returns false if that rank is 0
// or the photos are no longer in that stream.
//
// If the pair's first photo was deleted after the pair was shown, or a misfit
// was added between the two, Current returns the pair made of the misfit now
// just below c.Misfit, and that photo may have been shown earlier in the
// pass. Re-showing the screen can then repeat one photo. This is rare and
// accepted.
func Current(list []Photo, c Cursor, frame image.Point, m Misfit) (Screen, bool) {
	fits, misfits := streams(list, c.Seed, frame, m)
	if c.LastMisfit {
		i := misfits.at(c.Misfit)
		if i < 1 {
			return Screen{}, false
		}
		return Screen{Layout: Pair, Photos: []Photo{misfits[i-1].p, misfits[i].p}, After: c}, true
	}
	i := fits.at(c.Fit)
	if i < 0 {
		return Screen{}, false
	}
	return Screen{Layout: layoutOf(fits[i].p, frame), Photos: []Photo{fits[i].p}, After: c}, true
}

// Pass returns every screen of the pass of seed, in order, without rolling
// into the next pass.
func Pass(list []Photo, seed uint32, frame image.Point, m Misfit) []Screen {
	fits, misfits := streams(list, seed, frame, m)
	var out []Screen
	c := Cursor{Seed: seed}
	for {
		s, ok := step(fits, misfits, c, frame)
		if !ok {
			return out
		}
		out = append(out, s)
		c = s.After
	}
}

// Shown counts the photos in either stream ranked at or below their cursor,
// out of all the photos the pass can show.
func Shown(list []Photo, c Cursor, frame image.Point, m Misfit) (shown, total int) {
	fits, misfits := streams(list, c.Seed, frame, m)
	return fits.after(c.Fit) + misfits.after(c.Misfit), len(fits) + len(misfits)
}

// Seen is the photos in either stream ranked at or below their cursor, fits
// first, each in rank order.
func Seen(list []Photo, c Cursor, frame image.Point, m Misfit) []Photo {
	fits, misfits := streams(list, c.Seed, frame, m)
	var out []Photo
	for _, r := range fits[:fits.after(c.Fit)] {
		out = append(out, r.p)
	}
	for _, r := range misfits[:misfits.after(c.Misfit)] {
		out = append(out, r.p)
	}
	return out
}
