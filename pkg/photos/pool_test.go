package photos

import (
	"context"
	"errors"
	"image"
	"io"
	"slices"
	"strings"
	"testing"
)

// fakeSource lists fixed photos, named by name with fingerprint "fp:"+name
// unless fps overrides it.
type fakeSource struct {
	name  string
	names []string
	fps   map[string]string
	sizes map[string]image.Point
	err   error
}

func (s *fakeSource) String() string { return s.name }

func (s *fakeSource) List(context.Context) ([]Photo, error) {
	var out []Photo
	for _, n := range s.names {
		fp := "fp:" + s.name + ":" + n
		if v, ok := s.fps[n]; ok {
			fp = v
		}
		out = append(out, Photo{Source: s, Name: n, Fingerprint: fp, Size: s.sizes[n]})
	}
	return out, s.err
}

func (s *fakeSource) Open(context.Context, Photo) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

// sourced returns each photo as "source/name".
func sourced(ps []Photo) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Source.String()+"/"+p.Name)
	}
	return out
}

func TestPoolOrder(t *testing.T) {
	a := &fakeSource{name: "a", names: []string{"z.jpg", "m.jpg"}}
	b := &fakeSource{name: "b", names: []string{"c.jpg", "a.jpg"}}
	got, failed := NewPool(a, b).List(context.Background())
	if want := []string{"a/m.jpg", "a/z.jpg", "b/a.jpg", "b/c.jpg"}; !slices.Equal(sourced(got), want) {
		t.Errorf("List = %q, want %q", sourced(got), want)
	}
	if failed {
		t.Error("failed with no source erroring")
	}
}

func TestPoolSourceError(t *testing.T) {
	bad := &fakeSource{name: "bad", err: errors.New("down")}
	good := &fakeSource{name: "good", names: []string{"a.jpg"}}
	got, failed := NewPool(bad, good).List(context.Background())
	if want := []string{"good/a.jpg"}; !slices.Equal(sourced(got), want) {
		t.Errorf("List = %q, want %q", sourced(got), want)
	}
	if !failed {
		t.Error("failed is false with a source erroring")
	}
}

func TestPoolDropsDuplicates(t *testing.T) {
	a := &fakeSource{name: "a", names: []string{"x.jpg"}, fps: map[string]string{"x.jpg": "same"}}
	b := &fakeSource{name: "b", names: []string{"y.jpg", "w.jpg"}, fps: map[string]string{"y.jpg": "same"}}
	got, _ := NewPool(a, b).List(context.Background())
	if want := []string{"a/x.jpg", "b/w.jpg"}; !slices.Equal(sourced(got), want) {
		t.Errorf("List = %q, want %q", sourced(got), want)
	}
}

func TestPoolString(t *testing.T) {
	p := NewPool(&fakeSource{name: "/photos/a"}, &fakeSource{name: "iCloud album x"})
	if got, want := p.String(), "/photos/a, iCloud album x"; got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
}

// warmSource is a fakeSource with a Warm method.
type warmSource struct {
	fakeSource
	warmed int
}

func (s *warmSource) Warm(context.Context) { s.warmed++ }

func TestPoolWarm(t *testing.T) {
	w := &warmSource{fakeSource: fakeSource{name: "album"}}
	p := NewPool(&fakeSource{name: "folder"}, w)
	p.Warm(t.Context())
	if w.warmed != 1 {
		t.Errorf("warmed %d times, want 1", w.warmed)
	}
}
