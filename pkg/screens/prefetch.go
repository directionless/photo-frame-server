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

// prefetchLimit bounds one prefetched screen. No frame is waiting on it, so
// it is longer than photoBudget. A var so tests can shrink it.
var prefetchLimit = 60 * time.Second

// prefetchAhead is how many screens past the one just shown are prepared,
// when the frame has a disk cache: the first is kept in the frame's slot,
// the rest only in the cache. Two keeps a frame woken quickly (a button
// press, or the emulator) a screen ahead. Without a disk cache only the
// first is prepared, since there would be nowhere to keep the rest.
const prefetchAhead = 2

// prefetchSlot holds a frame's prefetched screen (one finished image, keyed
// like the disk cache) and the state of its prefetch worker.
type prefetchSlot struct {
	mu   sync.Mutex
	key  string
	out  Output
	done chan struct{} // non-nil while the worker runs; closed when it ends

	running  string        // key of the screen being prepared now; "" if none
	finished chan struct{} // closed when that screen is ready or has failed
	pending  *prefetchJob  // asked for while the worker was busy; the latest wins
}

// prefetchJob is the screens one prefetch prepares, nearest first.
type prefetchJob struct {
	list    []photos.Photo // the listing the screens came from, for logs
	screens []photos.Screen
	size    image.Point
	misfit  photos.Misfit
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

// wait blocks while the screen with key is being prefetched, until it is
// ready (or failed) or ctx is done. It returns at once if key isn't the
// screen being prepared.
func (s *prefetchSlot) wait(ctx context.Context, key string) {
	s.mu.Lock()
	ch := s.finished
	busy := s.running == key
	s.mu.Unlock()
	if !busy {
		return
	}
	select {
	case <-ch:
	case <-ctx.Done():
	}
}

// startPrefetch prepares the screens the frame's next timer wakes will show
// (the next in list after cursor after) in the background. If a prefetch is
// running, this one runs after it, replacing any other waiting. It never
// waits on the work.
func (f *Frame) startPrefetch(list []photos.Photo, after photos.Cursor, size image.Point, m photos.Misfit) {
	ahead := 1
	if f.Cache != nil {
		ahead = prefetchAhead
	}
	next := photos.Next(list, after, size, m, ahead)
	if len(next) == 0 {
		return
	}
	job := &prefetchJob{list: list, screens: next, size: size, misfit: m}
	s := &f.prefetch
	s.mu.Lock()
	if s.done != nil {
		s.pending = job
		s.mu.Unlock()
		return
	}
	done := make(chan struct{})
	s.done = done
	s.mu.Unlock()
	go f.runPrefetch(job, done)
}

// runPrefetch prepares job's screens, then any job asked for meanwhile, and
// closes done when there are none left.
func (f *Frame) runPrefetch(job *prefetchJob, done chan struct{}) {
	s := &f.prefetch
	for job != nil {
		for i, sc := range job.screens {
			f.prefetchPhoto(job, sc, i == 0)
		}
		s.mu.Lock()
		job, s.pending = s.pending, nil
		if job == nil {
			s.done = nil
			close(done)
		}
		s.mu.Unlock()
	}
}

// prefetchPhoto prepares screen p of job, through the disk cache, and keeps
// it in the frame's slot when keep is set.
func (f *Frame) prefetchPhoto(job *prefetchJob, p photos.Screen, keep bool) {
	size := job.size
	key := cacheKey(p, size, f.renderOptions())
	if _, ok := f.prefetch.get(key); ok {
		return
	}
	s := &f.prefetch
	finished := make(chan struct{})
	s.mu.Lock()
	s.running, s.finished = key, finished
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running, s.finished = "", nil
		s.mu.Unlock()
		close(finished)
	}()

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), prefetchLimit)
	defer cancel()
	out, res, tm, err := f.photoOutput(ctx, p, size)
	tm.observe(metrics.BackgroundPrefetchSeconds, f.Name, res, err)
	if err != nil {
		// A budget overrun means a frame waited too long, so isn't counted here.
		if stage := errorStage(err); stage != "" {
			metrics.PhotoErrors.WithLabelValues(f.Name, stage).Inc()
		}
		// Warn: the frame's next wake will try this photo again, and may fail
		// the same way.
		attrs := append([]any{"frame", f.Name, "photos", screenNames(p)}, passAttrs(job.list, p, size, job.misfit)...)
		slog.Warn("prefetch failed", append(attrs, "err", err, "took", ms(time.Since(start)))...)
		return
	}
	// Kept even when it came from the disk cache, so the next wake doesn't
	// depend on the shared cache not evicting it.
	if keep {
		s.mu.Lock()
		s.key, s.out = key, out
		s.mu.Unlock()
	}
	level := slog.LevelInfo
	if res != cacheMiss {
		level = slog.LevelDebug // nothing was done
	}
	attrs := append([]any{"frame", f.Name, "photos", screenNames(p)}, passAttrs(job.list, p, size, job.misfit)...)
	slog.Log(context.Background(), level, "prefetched", append(attrs, "cache", string(res),
		"took", ms(time.Since(start)), "fetch_took", ms(tm.fetch), "draw_took", ms(tm.draw))...)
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
