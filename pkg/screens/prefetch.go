package screens

import (
	"context"
	"image"
	"log/slog"
	"sync"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/photos"
)

// prefetchLimit bounds one prefetch. No frame is waiting on it, so it is
// longer than photoBudget. A var so tests can shrink it.
var prefetchLimit = 60 * time.Second

// prefetchSlot holds a frame's prefetched screen: one finished image, keyed
// like the disk cache, and whether a prefetch is running.
type prefetchSlot struct {
	mu   sync.Mutex
	key  string
	out  Output
	done chan struct{} // non-nil while a prefetch runs; closed when it ends
}

// get returns the slot's image if it holds key (an empty slot holds none).
func (s *prefetchSlot) get(key string) (Output, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != key {
		return Output{}, false
	}
	return s.out, true
}

// startPrefetch prepares the screen the frame's next timer wake will show (the
// first at or after pos in list with seed) in the background, unless a
// prefetch is already running. It never waits on the work.
func (f *Frame) startPrefetch(list []photos.Photo, seed, pos uint32, size image.Point, m photos.Misfit) {
	next := photos.Screens(list, seed, pos, size, m, 1)
	if len(next) == 0 {
		return
	}
	p := next[0]
	s := &f.prefetch
	s.mu.Lock()
	if s.done != nil {
		s.mu.Unlock()
		return
	}
	done := make(chan struct{})
	s.done = done
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.done = nil
			s.mu.Unlock()
			close(done)
		}()
		f.prefetchPhoto(p, size)
	}()
}

func (f *Frame) prefetchPhoto(p photos.Screen, size image.Point) {
	key := cacheKey(p, size, f.renderOptions())
	if _, ok := f.prefetch.get(key); ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), prefetchLimit)
	defer cancel()
	out, _, err := f.photoOutput(ctx, p, size)
	if err != nil {
		// A budget overrun means a frame waited too long, so isn't counted here.
		if stage := errorStage(err); stage != "" {
			metrics.PhotoErrors.WithLabelValues(f.Name, stage).Inc()
		}
		// Warn: the frame's next wake will try this photo again, and may fail
		// the same way.
		slog.Warn("prefetch failed", "frame", f.Name, "photos", screenNames(p), "err", err)
		return
	}
	// Kept even when it came from the disk cache, so the next wake doesn't
	// depend on the shared cache not evicting it.
	s := &f.prefetch
	s.mu.Lock()
	s.key, s.out = key, out
	s.mu.Unlock()
}

// waitPrefetch blocks until no prefetch is running, for tests.
func (f *Frame) waitPrefetch() {
	f.prefetch.mu.Lock()
	done := f.prefetch.done
	f.prefetch.mu.Unlock()
	if done != nil {
		<-done
	}
}
