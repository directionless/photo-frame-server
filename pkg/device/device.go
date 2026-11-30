// Package device describes the frame hardware the server draws for.
package device

import (
	"image"

	"github.com/directionless/photo-frame-server/pkg/render"
)

// Device is one kind of frame hardware.
type Device struct {
	Name    string
	Size    image.Point // native size, landscape
	Palette render.Palette
}

var table = map[string]Device{
	"reterminal-e1002": {Name: "reterminal-e1002", Size: image.Pt(800, 480), Palette: render.Spectra6},
}

// Lookup returns the device with the given name.
func Lookup(name string) (Device, bool) {
	d, ok := table[name]
	return d, ok
}
