package photos

import (
	"fmt"
	"image"
	"math"
)

// Layout says how a screen lays out its photos.
type Layout uint8

const (
	// Cover centre-crops one photo to the whole screen.
	Cover Layout = iota
	// Contain shows one whole photo on white, with bars where it falls short.
	Contain
	// Pair shows two photos together, each cropped to half the screen.
	Pair
)

// String names the layout, for use in cache keys.
func (l Layout) String() string {
	switch l {
	case Cover:
		return "cover"
	case Contain:
		return "contain"
	case Pair:
		return "pair"
	}
	return fmt.Sprintf("layout(%d)", int(l))
}

// Screen is what a frame shows at one time.
type Screen struct {
	// Pos is the position in the shuffle that starts the screen.
	Pos uint32
	// Layout says how Photos are laid out.
	Layout Layout
	// Photos is one photo, or two (left or top first) for a Pair.
	Photos []Photo
	// After is the cursor once this screen has been shown. The old Screens
	// leaves it zero.
	After Cursor
}

// Screens groups the shuffle into screens for a frame of the given size and
// returns up to limit of them in order, the first starting at the first
// position at or after pos that starts one. m says what to do with a photo
// that suits the frame's other orientation. A Pair's second photo sits at a
// later position of the same shuffle, which then starts nothing. It looks at
// most one full shuffle past the one pos is in for a start, and returns nil
// if there is none.
func Screens(list []Photo, seed, pos uint32, frame image.Point, m Misfit, limit int) []Screen {
	n := uint64(len(list))
	if n == 0 || limit <= 0 {
		return nil
	}
	var out []Screen
	for gen := uint64(pos) / n; len(out) < limit; gen++ {
		if (gen+1)*n-1 > math.MaxUint32 {
			break // positions would overflow
		}
		all := group(list, seed, gen, frame, m)
		if len(all) == 0 {
			break // every shuffle is as empty as this one
		}
		for _, s := range all {
			if s.Pos >= pos && len(out) < limit {
				out = append(out, s)
			}
		}
	}
	return out
}

// group is every screen of shuffle gen, in order. The caller has checked
// that its positions fit a uint32.
func group(list []Photo, seed uint32, gen uint64, frame image.Point, m Misfit) []Screen {
	n := len(list)
	base := gen * uint64(n)
	order := Pick(list, seed, uint32(base)) //nolint:gosec // checked by the caller
	used := make([]bool, n)
	var out []Screen
	add := func(i int, l Layout, ps ...Photo) {
		out = append(out, Screen{
			Pos:    uint32(base + uint64(i)), //nolint:gosec // checked by the caller
			Layout: l,
			Photos: ps,
		})
	}
	for i, p := range order {
		if used[i] {
			continue // a partner starts nothing
		}
		switch Classify(p.Size, frame) {
		case Fits:
			add(i, Cover, p)
		case Neither:
			add(i, Contain, p)
		case OtherOrientation:
			switch m {
			case MisfitCrop:
				add(i, Cover, p)
			case MisfitSkip:
				// Leave it out.
			case MisfitPair:
				j := i + 1
				for ; j < n; j++ {
					if !used[j] && Classify(order[j].Size, frame) == OtherOrientation {
						break
					}
				}
				if j < n {
					used[j] = true
					add(i, Pair, p, order[j])
				} else {
					add(i, Cover, p)
				}
			}
		}
	}
	return out
}
