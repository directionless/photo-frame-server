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
	got, _, failed := NewPool(a, b).List(context.Background())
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
	got, _, failed := NewPool(bad, good).List(context.Background())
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
	got, _, _ := NewPool(a, b).List(context.Background())
	if want := []string{"a/x.jpg", "b/w.jpg"}; !slices.Equal(sourced(got), want) {
		t.Errorf("List = %q, want %q", sourced(got), want)
	}
}

func TestPoolHash(t *testing.T) {
	ctx := context.Background()
	a := &fakeSource{name: "a", names: []string{"x.jpg"}}
	b := &fakeSource{name: "b", names: []string{"y.jpg"}}
	_, h1, _ := NewPool(a, b).List(ctx)
	_, h2, _ := NewPool(&fakeSource{name: "a", names: []string{"x.jpg"}}, &fakeSource{name: "b", names: []string{"y.jpg"}}).List(ctx)
	if h1 != h2 {
		t.Error("the same set hashed differently")
	}
	b.names = append(b.names, "z.jpg")
	if _, h3, _ := NewPool(a, b).List(ctx); h3 == h1 {
		t.Error("a source gaining a photo did not change the hash")
	}
	// The same name from the other source position.
	moved := NewPool(&fakeSource{name: "a"}, &fakeSource{name: "b", names: []string{"x.jpg"}})
	alone := NewPool(&fakeSource{name: "a", names: []string{"x.jpg"}}, &fakeSource{name: "b"})
	_, hm, _ := moved.List(ctx)
	_, ha, _ := alone.List(ctx)
	if hm == ha {
		t.Error("the same name from a different source hashed the same")
	}
}

func TestPoolString(t *testing.T) {
	p := NewPool(&fakeSource{name: "/photos/a"}, &fakeSource{name: "iCloud album x"})
	if got, want := p.String(), "/photos/a, iCloud album x"; got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
}

func TestPoolHashCoversSize(t *testing.T) {
	a := &fakeSource{name: "s", names: []string{"x", "y"}, sizes: map[string]image.Point{"x": image.Pt(40, 20)}}
	b := &fakeSource{name: "s", names: []string{"x", "y"}, sizes: map[string]image.Point{"x": image.Pt(20, 40)}}
	_, ha, _ := NewPool(a).List(context.Background())
	_, hb, _ := NewPool(b).List(context.Background())
	if ha == hb {
		t.Error("hash ignores photo sizes")
	}
	_, ha2, _ := NewPool(a).List(context.Background())
	if ha != ha2 {
		t.Error("hash not stable")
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
