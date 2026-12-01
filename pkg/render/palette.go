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
}
