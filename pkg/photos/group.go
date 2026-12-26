package photos

import "fmt"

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
	// Layout says how Photos are laid out.
	Layout Layout
	// Photos is one photo, or two (left or top first) for a Pair.
	Photos []Photo
	// After is the cursor once this screen has been shown.
	After Cursor
}
