package photos

import (
	"bytes"
	"context"
	"image"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

// testToken stands in for an album's secret token. No log line or error may
// contain it.
const testToken = "B0aGWZuqDGy2Jn_s3cr3t-TOKEN"

const (
	guid1 = "A1A2C3D4-0001-4000-8000-000000000001"
	guid2 = "B1A2C3D4-0002-4000-8000-000000000002"
)

// fakeApple plays every Apple host: p23 answers 330 naming real, which
// answers listings, download links and downloads.
type fakeApple struct {
	t         *testing.T
	p23, real *httptest.Server

	mu     sync.Mutex
	hits   map[string]int // "p23 webstream", "real webstream", "real webasseturls", "real download"
	stream string         // real's webstream body
	status int            // real's webstream status
	gate   chan struct{}  // when set, real's webstream waits for it
	assets string         // real's webasseturls body; "{{HOST}}" is real's host
	photo  []byte         // the download
	hangUp bool           // the download's connection is dropped
}

func newFakeApple(t *testing.T) *fakeApple {
	t.Helper()
	f := &fakeApple{
		t:      t,
		hits:   map[string]int{},
		stream: readFixture(t, "webstream.json"),
		status: http.StatusOK,
		assets: readFixture(t, "webasseturls.json"),
		photo:  []byte("jpeg bytes"),
	}
	f.real = httptest.NewServer(http.HandlerFunc(f.serveReal))
	f.p23 = httptest.NewServer(http.HandlerFunc(f.serveP23))
	t.Cleanup(func() {
		f.release()
		f.p23.Close()
		f.real.Close()
	})
	return f
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/icloud/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *fakeApple) realHost() string {
	u, _ := url.Parse(f.real.URL)
	return u.Host
}

func (f *fakeApple) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[key]
}

func (f *fakeApple) set(fn func(f *fakeApple)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// hold makes real's webstream wait until release.
func (f *fakeApple) hold() { f.set(func(f *fakeApple) { f.gate = make(chan struct{}) }) }

func (f *fakeApple) release() {
	f.set(func(f *fakeApple) {
		if f.gate != nil {
			close(f.gate)
			f.gate = nil
		}
	})
}

// checkPost checks a request the album makes to an Apple API and returns
// which API it called.
func (f *fakeApple) checkPost(r *http.Request) (api, body string) {
	b, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodPost {
		f.t.Errorf("%s %s, want POST", r.Method, r.URL.Path)
	}
	if ct := r.Header.Get("Content-Type"); ct != "text/plain" {
		f.t.Errorf("Content-Type = %q, want text/plain", ct)
	}
	if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "photo-frame-server/") {
		f.t.Errorf("User-Agent = %q", ua)
	}
	prefix := "/" + testToken + "/sharedstreams/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		f.t.Errorf("path = %q, want %s...", r.URL.Path, prefix)
	}
	return strings.TrimPrefix(r.URL.Path, prefix), string(b)
}

func (f *fakeApple) serveP23(w http.ResponseWriter, r *http.Request) {
	api, _ := f.checkPost(r)
	f.mu.Lock()
	f.hits["p23 "+api]++
	f.mu.Unlock()
	w.Header().Set("X-Apple-MMe-Host", f.realHost())
	w.WriteHeader(330)
	_, _ = io.WriteString(w, `{"X-Apple-MMe-Host":"`+f.realHost()+`"}`)
}

func (f *fakeApple) serveReal(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/S/") {
		f.mu.Lock()
		f.hits["real download"]++
		photo, hangUp := f.photo, f.hangUp
		f.mu.Unlock()
		if hangUp {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				f.t.Errorf("hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		if r.Method != http.MethodGet {
			f.t.Errorf("download %s, want GET", r.Method)
		}
		_, _ = w.Write(photo)
		return
	}
	api, body := f.checkPost(r)
	f.mu.Lock()
	f.hits["real "+api]++
	gate, stream, status, assets := f.gate, f.stream, f.status, f.assets
	f.mu.Unlock()
	switch api {
	case "webstream":
		if body != `{"streamCtag":null}` {
			f.t.Errorf("webstream body = %q", body)
		}
		if gate != nil {
			<-gate
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, stream)
	case "webasseturls":
		if want := `{"photoGuids":["` + guid1 + `"]}`; body != want {
			f.t.Errorf("webasseturls body = %q, want %q", body, want)
		}
		_, _ = io.WriteString(w, strings.ReplaceAll(assets, "{{HOST}}", f.realHost()))
	default:
		f.t.Errorf("unexpected API %q", api)
		http.NotFound(w, r)
	}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// syncBuffer is a log destination for background goroutines too.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// albumTest is an album against a fakeApple, with a fake clock and captured
// logs. At the end of the test it checks that neither the logs nor any error
// passed to noToken contain the token.
type albumTest struct {
	t     *testing.T
	apple *fakeApple
	album *ICloudAlbum
	clock *fakeClock
	logs  *syncBuffer
}

func newAlbumTest(t *testing.T) *albumTest {
	t.Helper()
	logs := &syncBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	at := &albumTest{t: t, apple: newFakeApple(t), clock: &fakeClock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}, logs: logs}
	at.album = NewICloudAlbum(testToken, "frames.test.photos[2]", http.DefaultClient)
	at.album.baseURL = at.apple.p23.URL
	at.album.now = at.clock.now
	// Registered after the server's cleanup, so it runs first: background
	// refreshes have finished logging before the check.
	t.Cleanup(func() {
		at.apple.release()
		at.waitIdle()
		at.noToken("logs", at.logs.String())
		at.noToken("String()", at.album.String())
	})
	return at
}

func (at *albumTest) noToken(what, s string) {
	at.t.Helper()
	if strings.Contains(s, testToken) {
		at.t.Errorf("%s contains the token: %s", what, s)
	}
}

func (at *albumTest) noTokenErr(err error) {
	at.t.Helper()
	if err != nil {
		at.noToken("error", err.Error())
	}
}

// list calls List, checks its error is token-free, and returns the names.
func (at *albumTest) list() ([]string, error) {
	at.t.Helper()
	ps, err := at.album.List(context.Background())
	at.noTokenErr(err)
	names := []string{}
	for _, p := range ps {
		names = append(names, p.Name)
	}
	return names, err
}

func (at *albumTest) mustList() []string {
	at.t.Helper()
	names, err := at.list()
	if err != nil {
		at.t.Fatalf("List: %v", err)
	}
	return names
}

// waitIdle waits for a background refresh to finish.
func (at *albumTest) waitIdle() {
	at.t.Helper()
	at.album.mu.Lock()
	done := at.album.done
	at.album.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		at.t.Fatal("background refresh didn't finish")
	}
}

// waitFor polls until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestICloudList(t *testing.T) {
	at := newAlbumTest(t)
	if got, want := at.album.String(), `iCloud album (frames.test.photos[2])`; got != want {
		t.Errorf("String() before listing = %q, want %q", got, want)
	}
	ps, err := at.album.List(context.Background())
	at.noTokenErr(err)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []Photo{
		{Source: at.album, Name: guid1, Fingerprint: "icloud:big1checksum", Taken: time.Date(2025, 12, 29, 12, 47, 16, 0, time.UTC), Size: image.Pt(6192, 4128)},
		{Source: at.album, Name: guid2, Fingerprint: "icloud:big2checksum", Taken: time.Date(2025, 12, 30, 8, 1, 2, 0, time.UTC), Size: image.Pt(2048, 1536)},
	}
	if !slices.Equal(ps, want) {
		t.Errorf("List = %+v, want %+v", ps, want)
	}
	if got, want := at.album.String(), `iCloud album "Test Album" (frames.test.photos[2])`; got != want {
		t.Errorf("String() after listing = %q, want %q", got, want)
	}
	if n := at.apple.count("p23 webstream"); n != 1 {
		t.Errorf("p23 listings = %d, want 1", n)
	}
	if n := at.apple.count("real webstream"); n != 1 {
		t.Errorf("real listings = %d, want 1", n)
	}

	// The second listing goes straight to the remembered host.
	at.clock.add(2 * time.Hour)
	at.mustList()
	if n := at.apple.count("p23 webstream"); n != 1 {
		t.Errorf("p23 listings = %d after second listing, want 1", n)
	}
	if n := at.apple.count("real webstream"); n != 2 {
		t.Errorf("real listings = %d after second listing, want 2", n)
	}
}

func TestICloudRememberedHostFails(t *testing.T) {
	at := newAlbumTest(t)
	at.mustList()
	at.apple.set(func(f *fakeApple) { f.status = http.StatusServiceUnavailable })
	at.clock.add(2 * time.Hour)
	if got := at.mustList(); len(got) != 2 {
		t.Errorf("List after failed refresh = %q, want the last good listing", got)
	}
	// Back to p23 next time.
	at.apple.set(func(f *fakeApple) { f.status = http.StatusOK })
	at.clock.add(2 * time.Minute)
	at.mustList()
	if n := at.apple.count("p23 webstream"); n != 2 {
		t.Errorf("p23 listings = %d, want 2", n)
	}
}

func TestICloudOpen(t *testing.T) {
	at := newAlbumTest(t)
	ps, err := at.album.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rc, err := at.album.Open(context.Background(), ps[0])
	at.noTokenErr(err)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	b, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(b) != "jpeg bytes" {
		t.Errorf("Open read %q, %v; want the download", b, err)
	}
	if n := at.apple.count("real webasseturls"); n != 1 {
		t.Errorf("webasseturls calls = %d, want 1", n)
	}

	old := maxPhotoBytes
	maxPhotoBytes = 4
	t.Cleanup(func() { maxPhotoBytes = old })
	_, err = at.album.Open(context.Background(), ps[0])
	at.noTokenErr(err)
	if err == nil {
		t.Error("Open of a photo over the size limit succeeded")
	}
}

func TestICloudOpenNoLink(t *testing.T) {
	at := newAlbumTest(t)
	ps, err := at.album.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	at.apple.set(func(f *fakeApple) { f.assets = `{"items":{},"locations":{}}` })
	_, err = at.album.Open(context.Background(), ps[0])
	at.noTokenErr(err)
	if err == nil {
		t.Error("Open succeeded with no download link for the photo")
	}
	if n := at.apple.count("real download"); n != 0 {
		t.Errorf("downloads = %d, want 0", n)
	}
}

func TestICloudTakenMissingOrBad(t *testing.T) {
	for _, date := range []string{``, `"dateCreated": "not a date",`, `"dateCreated": "",`} {
		at := newAlbumTest(t)
		at.apple.set(func(f *fakeApple) {
			f.stream = strings.ReplaceAll(f.stream, `"dateCreated": "2025-12-29T12:47:16Z",`, date)
		})
		ps, err := at.album.List(context.Background())
		at.noTokenErr(err)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			if p.Name == guid1 && !p.Taken.IsZero() {
				t.Errorf("%q: Taken = %v, want zero", date, p.Taken)
			}
			if p.Name == guid2 && p.Taken.IsZero() {
				t.Errorf("%q: other photo lost its Taken", date)
			}
		}
	}
}

func TestICloudListingSizes(t *testing.T) {
	at := newAlbumTest(t)
	at.apple.set(func(f *fakeApple) {
		f.stream = `{"streamName": "S", "photos": [
{"photoGuid": "` + guid1 + `", "derivatives": {
 "342": {"checksum": "small", "width": "342", "height": "512"},
 "2304": {"checksum": "big", "width": "1536", "height": "2304"}}},
{"photoGuid": "` + guid2 + `", "derivatives": {
 "2304": {"checksum": "nowidth", "height": "2304"}}}]}`
	})
	ps, err := at.album.List(context.Background())
	at.noTokenErr(err)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]image.Point{}
	for _, p := range ps {
		got[p.Name] = p.Size
	}
	if want := image.Pt(1536, 2304); got[guid1] != want {
		t.Errorf("sized photo: Size = %v, want %v", got[guid1], want)
	}
	if got[guid2] != (image.Point{}) {
		t.Errorf("photo without width: Size = %v, want zero", got[guid2])
	}
}

func TestICloudBadRefreshKeepsListing(t *testing.T) {
	for _, body := range []string{"<html><body>Sorry</body></html>", "{}"} {
		t.Run(body, func(t *testing.T) {
			at := newAlbumTest(t)
			first := at.mustList()
			at.apple.set(func(f *fakeApple) { f.stream = body })
			at.clock.add(2 * time.Hour)
			if got := at.mustList(); !slices.Equal(got, first) {
				t.Errorf("List after bad refresh = %q, want %q", got, first)
			}
			if logs := at.logs.String(); !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "frames.test.photos[2]") {
				t.Errorf("no warning naming the album logged:\n%s", logs)
			}
		})
	}
}

func TestICloudFreshness(t *testing.T) {
	at := newAlbumTest(t)
	first := at.mustList()
	listings := func() int { return at.apple.count("real webstream") }

	// Fresh: no request.
	at.clock.add(4 * time.Minute)
	at.mustList()
	if n := listings(); n != 1 {
		t.Fatalf("listings at 4 min = %d, want 1", n)
	}

	// Stale: returns at once, one background refresh.
	at.clock.add(6 * time.Minute)
	at.apple.hold()
	if got := at.mustList(); !slices.Equal(got, first) { // would block if it waited
		t.Errorf("stale List = %q, want %q", got, first)
	}
	waitFor(t, "background refresh", func() bool { return listings() == 2 })
	at.mustList() // refresh still running: no second one
	at.apple.release()
	at.waitIdle()
	if n := listings(); n != 2 {
		t.Errorf("listings after stale refresh = %d, want 2", n)
	}

	// Old: List waits for the refresh and returns its result.
	at.apple.set(func(f *fakeApple) { f.stream = strings.Replace(f.stream, guid2, "E-NEW-GUID", 1) })
	at.clock.add(2 * time.Hour)
	if got, want := at.mustList(), []string{guid1, "E-NEW-GUID"}; !slices.Equal(got, want) {
		t.Errorf("old List = %q, want the refreshed %q", got, want)
	}
	if n := listings(); n != 3 {
		t.Errorf("listings after old refresh = %d, want 3", n)
	}

	// Old, server stalls past albumWait: the old listing, and the refresh
	// completes later.
	old := albumWait
	albumWait = 20 * time.Millisecond
	t.Cleanup(func() { albumWait = old })
	at.apple.set(func(f *fakeApple) { f.stream = strings.Replace(f.stream, "E-NEW-GUID", "F-NEWER-GUID", 1) })
	at.apple.hold()
	at.clock.add(2 * time.Hour)
	if got, want := at.mustList(), []string{guid1, "E-NEW-GUID"}; !slices.Equal(got, want) {
		t.Errorf("stalled List = %q, want the old %q", got, want)
	}
	at.apple.release()
	at.waitIdle()
	if got, want := at.mustList(), []string{guid1, "F-NEWER-GUID"}; !slices.Equal(got, want) {
		t.Errorf("List after stalled refresh = %q, want %q", got, want)
	}
	if n := listings(); n != 4 {
		t.Errorf("listings = %d, want 4", n)
	}
}

func TestICloudConcurrentFirstList(t *testing.T) {
	at := newAlbumTest(t)
	at.apple.hold()
	var wg sync.WaitGroup
	results := make([][]string, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ps, _ := at.album.List(context.Background())
			for _, p := range ps {
				results[i] = append(results[i], p.Name)
			}
		}()
	}
	waitFor(t, "the first listing", func() bool { return at.apple.count("real webstream") == 1 })
	at.apple.release()
	wg.Wait()
	for i, r := range results {
		if want := []string{guid1, guid2}; !slices.Equal(r, want) {
			t.Errorf("List %d = %q, want %q", i, r, want)
		}
	}
	if n := at.apple.count("real webstream"); n != 1 {
		t.Errorf("listings = %d, want 1", n)
	}
	if n := at.apple.count("p23 webstream"); n != 1 {
		t.Errorf("p23 listings = %d, want 1", n)
	}
}

func TestICloudRetryAfterFailure(t *testing.T) {
	at := newAlbumTest(t)
	at.apple.set(func(f *fakeApple) { f.status = http.StatusInternalServerError })
	if _, err := at.list(); err == nil {
		t.Fatal("List succeeded against a failing server")
	}
	at.apple.set(func(f *fakeApple) { f.status = http.StatusOK })
	at.clock.add(albumRetry / 2)
	if _, err := at.list(); err == nil {
		t.Error("List within albumRetry of a failure didn't return its error")
	}
	if n := at.apple.count("real webstream"); n != 1 {
		t.Errorf("listings within albumRetry = %d, want 1", n)
	}
	at.clock.add(albumRetry)
	if got := at.mustList(); len(got) != 2 {
		t.Errorf("List after albumRetry = %q", got)
	}
	if n := at.apple.count("real webstream"); n != 2 {
		t.Errorf("listings = %d, want 2", n)
	}
}

// TestICloudNetworkErrorRedacted checks errors from net/http, which quote the
// URL, don't carry the token.
func TestICloudNetworkErrorRedacted(t *testing.T) {
	at := newAlbumTest(t)
	at.apple.p23.Close()
	_, err := at.list() // checks the error
	if err == nil {
		t.Fatal("List succeeded against a closed server")
	}
	if !strings.Contains(at.logs.String(), "<token>") {
		t.Errorf("logs don't show the redacted URL:\n%s", at.logs.String())
	}
}

// TestICloudDownloadErrorHidesLink checks a failed download's error doesn't
// quote the signed download link.
func TestICloudDownloadErrorHidesLink(t *testing.T) {
	at := newAlbumTest(t)
	ps, err := at.album.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	at.apple.set(func(f *fakeApple) { f.hangUp = true })
	_, err = at.album.Open(context.Background(), ps[0])
	at.noTokenErr(err)
	if err == nil {
		t.Fatal("Open succeeded with the connection dropped")
	}
	if msg := err.Error(); strings.Contains(msg, "/S/") || strings.Contains(msg, "o=AbCdEf") {
		t.Errorf("error quotes the download link: %s", msg)
	}
}

func TestICloudWarm(t *testing.T) {
	at := newAlbumTest(t)
	at.album.Warm(t.Context()) // lists, and waits for it
	if n := at.apple.count("real webstream"); n != 1 {
		t.Fatalf("listings after Warm = %d, want 1", n)
	}
	if !strings.Contains(at.logs.String(), `msg="iCloud album listed"`) || !strings.Contains(at.logs.String(), "photos=2 took=") {
		t.Errorf("no listing line with photos and took:\n%s", at.logs.String())
	}
	// Fresh: neither Warm nor List asks Apple again.
	at.album.Warm(t.Context())
	at.waitIdle()
	if got := at.mustList(); !slices.Equal(got, []string{guid1, guid2}) {
		t.Errorf("List = %q", got)
	}
	if n := at.apple.count("real webstream"); n != 1 {
		t.Errorf("listings = %d, want still 1", n)
	}
	// Warm gives up waiting when ctx ends; the refresh carries on.
	at.clock.add(albumFresh)
	at.apple.hold()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	at.album.Warm(ctx)
	if ctx.Err() == nil {
		t.Error("Warm returned before ctx ended, with Apple held")
	}
	at.apple.release()
	at.waitIdle()
	// Stale: Warm refreshes.
	at.clock.add(albumFresh)
	at.album.Warm(t.Context())
	at.waitIdle()
	if n := at.apple.count("real webstream"); n != 3 {
		t.Errorf("listings after a stale Warm = %d, want 3", n)
	}
}

// TestICloudFirstListWaitsLonger: with no listing at all, List waits past
// albumWait (up to albumFirstWait) rather than answering with nothing.
func TestICloudFirstListWaitsLonger(t *testing.T) {
	oldWait, oldFirst := albumWait, albumFirstWait
	albumWait, albumFirstWait = 10*time.Millisecond, 10*time.Second
	t.Cleanup(func() { albumWait, albumFirstWait = oldWait, oldFirst })

	at := newAlbumTest(t)
	at.apple.hold()
	go func() {
		for at.apple.count("real webstream") == 0 {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond) // well past albumWait
		at.apple.release()
	}()
	if got := at.mustList(); !slices.Equal(got, []string{guid1, guid2}) {
		t.Errorf("List = %q, want both photos", got)
	}
}

// albumListCount is how many listings of album through api with result the
// album timing metric holds.
func albumListCount(album, api, result string) uint64 {
	return metrics.HistogramCount("photo_frame_server_background_album_list_seconds",
		map[string]string{"album": album, "api": api, "result": result})
}

func TestICloudListMetric(t *testing.T) {
	at := newAlbumTest(t)
	before := albumListCount("frames.test.photos[2]", "sharedstreams", "ok")
	at.mustList()
	if d := albumListCount("frames.test.photos[2]", "sharedstreams", "ok") - before; d != 1 {
		t.Errorf("ok listings rose by %d, want 1", d)
	}
}
