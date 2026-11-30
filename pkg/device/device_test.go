package device

import (
	"image"
	"testing"
)

func TestLookup(t *testing.T) {
	d, ok := Lookup("reterminal-e1002")
	if !ok {
		t.Fatal("reterminal-e1002 not found")
	}
	if d.Size != image.Pt(800, 480) {
		t.Errorf("Size = %v", d.Size)
	}
	if d.Palette.Name != "spectra6" {
		t.Errorf("Palette = %q", d.Palette.Name)
	}
	if _, ok := Lookup("toaster"); ok {
		t.Error("toaster found")
	}
}
