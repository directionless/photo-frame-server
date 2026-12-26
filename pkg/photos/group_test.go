package photos

import (
	"image"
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

func TestLayoutString(t *testing.T) {
	for l, want := range map[Layout]string{Cover: "cover", Contain: "contain", Pair: "pair"} {
		if l.String() != want {
			t.Errorf("%d = %q, want %q", l, l.String(), want)
		}
	}
}

func TestLayoutStringUnknown(t *testing.T) {
	if got := Layout(9).String(); got != "layout(9)" {
		t.Errorf("unknown layout is %q", got)
	}
}
