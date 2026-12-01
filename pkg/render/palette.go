// Package render draws the frame's screens.
package render

import "image/color"

// Palette is the set of colors a panel can show. Index 0 is black and 1 is
// white in every palette.
type Palette struct {
	Name   string
	Colors color.Palette
	// Highlight is the index for what's happening now or soon, and today on
	// the week view: blue where the panel has it, black otherwise.
	Highlight uint8
	// Alert is the index for a problem, such as a calendar that couldn't be
	// fetched: red where the panel has it, black otherwise. Kept apart from
	// Highlight so that red only ever means something is wrong.
	Alert uint8
	// Weekend tints Saturday and Sunday on the week view.
	Weekend Tint
}

// inkOn is the text color that reads on a fill: black on the light colors,
// white on the dark ones.
func inkOn(fill uint8) uint8 {
	if fill == Green || fill == Yellow || fill == White {
		return Black
	}
	return White
}

// Tint is a light shade made of dots: one pixel of Color in every
// Every×Every block, the rest left as they are.
type Tint struct {
	Color uint8
	Every int
}

// Indexes into Spectra6.Colors.
const (
	Black uint8 = iota
	White
	Yellow
	Red
	Blue
	Green
)

// Spectra6 is the 6-color E Ink Spectra palette, in the exact RGB values the
// esp32-photoframe firmware maps BMP pixels from.
var Spectra6 = Palette{
	Name: "spectra6",
	Colors: color.Palette{
		color.RGBA{0, 0, 0, 255},
		color.RGBA{255, 255, 255, 255},
		color.RGBA{255, 255, 0, 255},
		color.RGBA{255, 0, 0, 255},
		color.RGBA{0, 0, 255, 255},
		color.RGBA{0, 255, 0, 255},
	},
	Highlight: Blue,
	Alert:     Red,
	Weekend:   Tint{Color: Green, Every: 3}, // light green
}

// Mono is black and white only.
var Mono = Palette{
	Name: "mono",
	Colors: color.Palette{
		color.RGBA{0, 0, 0, 255},
		color.RGBA{255, 255, 255, 255},
	},
	Highlight: Black,
	Alert:     Black,
	Weekend:   Tint{Color: Black, Every: 3}, // light grey, light enough for text
}
