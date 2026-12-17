package photos

import (
	"context"
	"hash/fnv"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Pool is a frame's photo sources, listed together.
type Pool struct {
	sources []Source
}

// NewPool returns a Pool of sources, in order.
func NewPool(sources ...Source) *Pool { return &Pool{sources: sources} }

// Warm lists, together, each source that lists slowly enough to have a Warm
// method (an iCloud album), and waits until they are done or ctx is.
func (p *Pool) Warm(ctx context.Context) {
	var wg sync.WaitGroup
	for _, s := range p.sources {
		if w, ok := s.(interface{ Warm(context.Context) }); ok {
			wg.Go(func() { w.Warm(ctx) })
		}
	}
	wg.Wait()
}

// String lists the sources' names, e.g. "/photos/a, iCloud album …".
func (p *Pool) String() string {
	names := make([]string, len(p.sources))
	for i, s := range p.sources {
		names[i] = s.String()
	}
	return strings.Join(names, ", ")
}

// List returns every source's photos, in source order and sorted by name
// within a source, with later photos of an already-listed fingerprint
// dropped. hash identifies the list: it changes when any source's photos do.
// failed is true when some source's listing errored; a source that errors
// still contributes whatever photos it returned.
func (p *Pool) List(ctx context.Context) (photos []Photo, hash uint32, failed bool) {
	seen := map[string]bool{}
	h := fnv.New32a()
	for i, s := range p.sources {
		list, err := s.List(ctx)
		if err != nil {
			slog.Warn("photo source unavailable", "source", s.String(), "err", err)
			failed = true
		}
		list = slices.SortedFunc(slices.Values(list), func(a, b Photo) int { return strings.Compare(a.Name, b.Name) })
		for _, ph := range list {
			if seen[ph.Fingerprint] {
				continue
			}
			seen[ph.Fingerprint] = true
			photos = append(photos, ph)
			h.Write([]byte(strconv.Itoa(i) + "\x00" + ph.Name + "\x00" + strconv.Itoa(ph.Size.X) + "x" + strconv.Itoa(ph.Size.Y) + "\n"))
		}
	}
	return photos, h.Sum32(), failed
}
