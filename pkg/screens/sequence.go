package screens

import (
	"context"
	"fmt"
	"image"

	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
)

// Sequence is a whole pass of a frame's album, for the emulator to show.
type Sequence struct {
	// Seed identifies the pass.
	Seed uint32
	// Screens are the pass's screens: the first Seen are those the frame has
	// shown, then the screen it is on (if Current >= 0), then the screens it
	// will get, in the order it will get them.
	Screens []photos.Screen
	// Seen is how many screens at the start of Screens the frame has shown,
	// not counting the current one.
	Seen int
	// Current is the index of the screen the frame is showing, or -1 if it is
	// at the start of the pass or that screen's photos have left the album.
	Current int
	// Start is whether both cursors are 0: the pass has not begun.
	Start bool
	// Shown and Total count the photos shown so far in the pass and the
	// photos it can show.
	Shown, Total int
	// Skipped are photos the pass can show that are in none of its screens:
	// the odd misfit.
	Skipped []photos.Photo
}

// screenSize is the size a frame draws at, which portrait turns on its side.
func (f *Frame) screenSize(portrait bool) image.Point {
	if portrait {
		return image.Pt(f.Device.Size.Y, f.Device.Size.X)
	}
	return f.Device.Size
}

// Sequence lays out the whole pass st is in, as a frame held portrait or
// landscape would see it. It does not replay the pass from its start: an
// album edit changes the coin's weights, so a replay can take another route
// than the frame did. Instead the screens the frame has shown are those of a
// replay made only of photos ranked at or below the cursors, the current
// screen is the one photos.Current finds, and the rest are what photos.Next
// will give the frame.
func (f *Frame) Sequence(ctx context.Context, st mode.State, portrait bool) Sequence {
	list, _ := f.Photos.List(ctx)
	size := f.screenSize(portrait)
	c := cursorOf(st)
	seq := Sequence{Seed: st.Seed, Current: -1, Start: c.Fit == 0 && c.Misfit == 0}
	seq.Shown, seq.Total = photos.Shown(list, c, size, f.Misfit)
	inScreen := map[string]bool{}
	use := func(s photos.Screen) {
		seq.Screens = append(seq.Screens, s)
		for _, p := range s.Photos {
			inScreen[p.Fingerprint] = true
		}
	}

	cur, haveCur := photos.Current(list, c, size, f.Misfit)
	if haveCur {
		for _, p := range cur.Photos {
			inScreen[p.Fingerprint] = true
		}
	}
	seenPhoto := map[string]bool{}
	for _, p := range photos.Seen(list, c, size, f.Misfit) {
		if !inScreen[p.Fingerprint] {
			seenPhoto[p.Fingerprint] = true
		}
	}
	clear(inScreen)

	// The screens shown so far, in the order of a replay of the pass, keeping
	// only photos still to be marked seen. A pair split by the edits leaves
	// one photo, which the loose ones below take up.
	var loose []photos.Photo
	for _, s := range photos.Pass(list, c.Seed, size, f.Misfit) {
		var keep []photos.Photo
		for _, p := range s.Photos {
			if seenPhoto[p.Fingerprint] {
				keep = append(keep, p)
			}
		}
		switch {
		case len(keep) == len(s.Photos):
			use(s)
		case len(keep) == 1:
			loose = append(loose, keep[0])
		}
	}
	for len(loose) > 0 {
		if len(loose) >= 2 {
			use(photos.Screen{Layout: photos.Pair, Photos: []photos.Photo{loose[0], loose[1]}})
			loose = loose[2:]
			continue
		}
		use(photos.Screen{Layout: photos.Cover, Photos: loose})
		loose = nil
	}
	seq.Seen = len(seq.Screens)

	if haveCur {
		seq.Current = len(seq.Screens)
		use(cur)
	}
	for _, s := range photos.Next(list, c, size, f.Misfit, len(list)) {
		if s.After.Seed != c.Seed {
			break
		}
		use(s)
	}
	for _, p := range list {
		leftOut := f.Misfit == photos.MisfitSkip && photos.Classify(p.Size, size) == photos.OtherOrientation
		if !leftOut && !inScreen[p.Fingerprint] {
			seq.Skipped = append(seq.Skipped, p)
		}
	}
	return seq
}

// SequenceScreen is screen n of the pass st is in, from the prefetch slot or
// the disk cache or drawn afresh. It writes only the disk cache, so looking
// at a sequence never disturbs the frame's own prefetching.
func (f *Frame) SequenceScreen(ctx context.Context, st mode.State, portrait bool, n int) (Output, error) {
	size := f.screenSize(portrait)
	pass := f.Sequence(ctx, st, portrait).Screens
	if n < 0 || n >= len(pass) {
		return Output{}, fmt.Errorf("screen %d is not in a pass of %d", n, len(pass))
	}
	out, _, _, err := f.photoOutput(ctx, pass[n], size)
	return out, err
}
