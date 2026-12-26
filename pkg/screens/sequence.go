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
	// Screens are the pass's screens in order.
	Screens []photos.Screen
	// Current is the index of the screen the frame is showing, or -1 if the
	// frame is at the start of the pass or its place is not in it.
	Current int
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
// landscape would see it.
func (f *Frame) Sequence(ctx context.Context, st mode.State, portrait bool) Sequence {
	list, _ := f.Photos.List(ctx)
	size := f.screenSize(portrait)
	c := cursorOf(st)
	seq := Sequence{Seed: st.Seed, Current: -1}
	seq.Screens = photos.Pass(list, st.Seed, size, f.Misfit)
	seq.Shown, seq.Total = photos.Shown(list, c, size, f.Misfit)
	if c.Fit != 0 || c.Misfit != 0 {
		for i, s := range seq.Screens {
			if s.After == c {
				seq.Current = i
				break
			}
		}
	}
	inScreen := map[string]bool{}
	for _, s := range seq.Screens {
		for _, p := range s.Photos {
			inScreen[p.Fingerprint] = true
		}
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
	list, _ := f.Photos.List(ctx)
	size := f.screenSize(portrait)
	pass := photos.Pass(list, st.Seed, size, f.Misfit)
	if n < 0 || n >= len(pass) {
		return Output{}, fmt.Errorf("screen %d is not in a pass of %d", n, len(pass))
	}
	out, _, _, err := f.photoOutput(ctx, pass[n], size)
	return out, err
}
