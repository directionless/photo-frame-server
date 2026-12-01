package calendar

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var ny = func() *time.Location {
	l, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return l
}()

func nov(day, h, m int) time.Time { return time.Date(2026, 11, day, h, m, 0, 0, ny) }

// feed serves a file, or a status code if fail is set, and counts requests.
type testFeed struct {
	body  []byte
	fail  atomic.Int32 // non-zero: respond with this status
	count atomic.Int32
	delay atomic.Int64 // nanoseconds to wait before answering
}

func newFeed(t *testing.T, file string) (*testFeed, *httptest.Server) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	f := &testFeed{body: b}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.count.Add(1)
		if d := time.Duration(f.delay.Load()); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		if code := f.fail.Load(); code != 0 {
			http.Error(w, "nope", int(code))
			return
		}
		w.Header().Set("Content-Type", "text/calendar")
		w.Write(f.body)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func titles(evs []Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Title)
	}
	return out
}

func find(evs []Event, title string) (Event, bool) {
	for _, e := range evs {
		if e.Title == title {
			return e, true
		}
	}
	return Event{}, false
}

func TestExpandsRecurrence(t *testing.T) {
	_, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	evs, ok := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
	if !ok {
		t.Fatal("not ok")
	}
	var standups []Event
	for _, e := range evs {
		if e.Title == "Standup" || e.Title == "Standup (moved)" {
			standups = append(standups, e)
		}
	}
	// Mondays Nov 2, 9, 16, 23: the 9th is an EXDATE, the 16th moved to
	// 11:00, the 23rd cancelled.
	if len(standups) != 2 {
		t.Fatalf("standups = %+v", standups)
	}
	if !standups[0].Start.Equal(nov(2, 9, 0)) || !standups[0].End.Equal(nov(2, 9, 30)) {
		t.Errorf("first standup %v–%v", standups[0].Start, standups[0].End)
	}
	if standups[1].Title != "Standup (moved)" || !standups[1].Start.Equal(nov(16, 11, 0)) {
		t.Errorf("moved standup = %+v", standups[1])
	}
}

func TestAllDayAndTZ(t *testing.T) {
	_, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	evs, _ := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
	tg, ok := find(evs, "Thanksgiving")
	if !ok {
		t.Fatalf("no Thanksgiving in %q", titles(evs))
	}
	if !tg.AllDay || !tg.Start.Equal(nov(26, 0, 0)) || !tg.End.Equal(nov(27, 0, 0)) {
		t.Errorf("Thanksgiving = %+v", tg)
	}
	if tg.Start.Location() != ny {
		t.Errorf("all-day start in %v", tg.Start.Location())
	}
	london, ok := find(evs, "Call with London")
	if !ok {
		t.Fatal("no London call")
	}
	if !london.Start.Equal(nov(24, 10, 0)) {
		t.Errorf("London call at %v, want 10:00 New York", london.Start)
	}
	if london.Start.Location() != ny {
		t.Errorf("London call in %v, want display location", london.Start.Location())
	}
	if _, ok := find(evs, "Dentist"); !ok {
		t.Error("UTC event missing")
	}
}

func TestMergeSorted(t *testing.T) {
	_, a := newFeed(t, "testdata/family.ics")
	_, b := newFeed(t, "testdata/work.ics")
	s := NewSource([]string{a.URL, b.URL}, ny, a.Client())
	evs, ok := s.Events(context.Background(), nov(18, 0, 0), nov(19, 0, 0))
	if !ok {
		t.Fatal("not ok")
	}
	got := titles(evs)
	if len(got) != 2 || got[0] != "Review" || got[1] != "Dentist" {
		t.Errorf("Nov 18 = %q, want [Review Dentist]", got)
	}
	evs, _ = s.Events(context.Background(), nov(19, 0, 0), nov(20, 0, 0))
	if len(evs) != 0 {
		t.Errorf("cancelled event shown: %q", titles(evs))
	}
}

func TestWindowOverlap(t *testing.T) {
	_, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	// A window starting mid-event still includes it.
	evs, _ := s.Events(context.Background(), nov(2, 9, 15), nov(2, 10, 0))
	if len(evs) != 1 || evs[0].Title != "Standup" {
		t.Errorf("got %q", titles(evs))
	}
}

func TestCache(t *testing.T) {
	f, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	ctx := context.Background()
	s.Events(ctx, nov(1, 0, 0), nov(30, 0, 0))
	s.Events(ctx, nov(1, 0, 0), nov(30, 0, 0))
	if n := f.count.Load(); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

func TestConcurrentShareFetch(t *testing.T) {
	f, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
		}()
	}
	wg.Wait()
	if n := f.count.Load(); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

func TestStaleOnError(t *testing.T) {
	f, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	clock := time.Now()
	s.now = func() time.Time { return clock }
	ctx := context.Background()
	first, ok := s.Events(ctx, nov(1, 0, 0), nov(30, 0, 0))
	if !ok || len(first) == 0 {
		t.Fatal("first fetch failed")
	}
	f.fail.Store(500)
	clock = clock.Add(10 * time.Minute)
	again, ok := s.Events(ctx, nov(1, 0, 0), nov(30, 0, 0))
	if !ok || len(again) != len(first) {
		t.Errorf("after error: ok=%v, %d events, want stale copy of %d", ok, len(again), len(first))
	}
	waitFor(t, func() bool { return f.count.Load() == 2 }, "a refetch after the TTL")
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Errorf("timed out waiting for %s", what)
}

func TestStaleWhileRevalidate(t *testing.T) {
	f, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	clock := time.Now()
	s.now = func() time.Time { return clock }
	first, _ := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
	f.delay.Store(int64(2 * time.Second))
	clock = clock.Add(10 * time.Minute)
	start := time.Now()
	evs, ok := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("stale feed blocked the caller for %v", took)
	}
	if !ok || len(evs) != len(first) {
		t.Errorf("ok=%v, %d events, want the stale %d", ok, len(evs), len(first))
	}
	// While the refresh is still downloading, callers keep getting the stale copy.
	time.Sleep(50 * time.Millisecond)
	start = time.Now()
	s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("caller during a refresh blocked for %v", took)
	}
	waitFor(t, func() bool { return f.count.Load() == 2 }, "a background refresh")
}

func TestHangingFeedTimesOut(t *testing.T) {
	old := fetchTimeout
	fetchTimeout = 200 * time.Millisecond
	defer func() { fetchTimeout = old }()
	f, srv := newFeed(t, "testdata/family.ics")
	f.delay.Store(int64(5 * time.Second))
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	start := time.Now()
	_, ok := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
	if took := time.Since(start); took > time.Second {
		t.Errorf("hanging feed blocked for %v", took)
	}
	if ok {
		t.Error("ok from a feed that never answered")
	}
}

func TestFeedsFetchInParallel(t *testing.T) {
	a, as := newFeed(t, "testdata/family.ics")
	b, bs := newFeed(t, "testdata/work.ics")
	a.delay.Store(int64(400 * time.Millisecond))
	b.delay.Store(int64(400 * time.Millisecond))
	s := NewSource([]string{as.URL, bs.URL}, ny, as.Client())
	start := time.Now()
	if _, ok := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0)); !ok {
		t.Fatal("not ok")
	}
	if took := time.Since(start); took > 700*time.Millisecond {
		t.Errorf("two 400 ms feeds took %v: fetched one after the other", took)
	}
}

func TestCancelledRequestStillFetches(t *testing.T) {
	_, srv := newFeed(t, "testdata/family.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := s.Events(ctx, nov(1, 0, 0), nov(30, 0, 0)); !ok {
		t.Error("a cancelled frame request marked the feed failed")
	}
}

func TestNeverFetched(t *testing.T) {
	f, srv := newFeed(t, "testdata/family.ics")
	f.fail.Store(500)
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	evs, ok := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0))
	if ok || len(evs) != 0 {
		t.Errorf("ok=%v, %d events", ok, len(evs))
	}
}

func TestMalformedIsFailure(t *testing.T) {
	f, srv := newFeed(t, "testdata/family.ics")
	f.body = []byte("<html>not a calendar</html>")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	if _, ok := s.Events(context.Background(), nov(1, 0, 0), nov(30, 0, 0)); ok {
		t.Error("malformed body reported ok")
	}
}

func TestOneFeedDownOthersShown(t *testing.T) {
	bad, a := newFeed(t, "testdata/family.ics")
	bad.fail.Store(404)
	_, b := newFeed(t, "testdata/work.ics")
	s := NewSource([]string{a.URL, b.URL}, ny, a.Client())
	evs, ok := s.Events(context.Background(), nov(18, 0, 0), nov(19, 0, 0))
	if ok {
		t.Error("ok with a feed never fetched")
	}
	if len(evs) != 1 || evs[0].Title != "Review" {
		t.Errorf("got %q, want the working feed's events", titles(evs))
	}
}

func TestMultiValueEXDATE(t *testing.T) {
	_, srv := newFeed(t, "testdata/multi-exdate.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	evs, ok := s.Events(context.Background(), nov(2, 0, 0), nov(7, 0, 0))
	if !ok {
		t.Fatal("not ok")
	}
	var days []int
	for _, e := range evs {
		days = append(days, e.Start.Day())
	}
	if want := []int{2, 5, 6}; !slices.Equal(days, want) {
		t.Errorf("instances on days %v, want %v", days, want)
	}
}

func TestConcurrentExpandMultiValue(t *testing.T) {
	_, srv := newFeed(t, "testdata/multi-exdate.ics")
	s := NewSource([]string{srv.URL}, ny, srv.Client())
	s.Events(context.Background(), nov(2, 0, 0), nov(7, 0, 0))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Events(context.Background(), nov(2, 0, 0), nov(7, 0, 0))
		}()
	}
	wg.Wait()
}

func TestWebPageErrorSaysSo(t *testing.T) {
	for _, code := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusNotFound} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(code)
			w.Write([]byte("<!DOCTYPE html><html></html>"))
		}))
		s := NewSource([]string{srv.URL}, ny, srv.Client())
		_, err := s.fetch(context.Background(), srv.URL)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "web page") {
			t.Errorf("HTTP %d HTML: err %v, want it to say it got a web page", code, err)
		}
	}
}
