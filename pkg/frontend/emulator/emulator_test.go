package emulator

import (
	"bytes"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/frontend/esp32"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

func testHandler(t *testing.T) http.Handler {
	t.Helper()
	h, _ := testServer(t)
	return h
}

// testServer is testHandler and the esp32.Server behind it, to record a real
// frame's fetches on.
func testServer(t *testing.T) (http.Handler, *esp32.Server) {
	t.Helper()
	ny, _ := time.LoadLocation("America/New_York")
	dir := t.TempDir()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 30, 20)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	d, _ := device.Lookup("reterminal-e1002")
	f := &screens.Frame{
		Name:   "living-room",
		Device: d,
		Want:   mode.Want{Timezone: "EST5EDT,M3.2.0,M11.1.0", PhotoSchedule: []string{"0 * *"}, Loc: ny},
		Photos: photos.NewPool(photos.NewFolder(dir)),
		Loc:    ny,
	}
	s := &esp32.Server{}
	return Handler(s, map[string]*screens.Frame{"living-room": f}), s
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	return rec
}

func wakeURL(reason string, now time.Time, etag, orientation string) string {
	q := url.Values{}
	q.Set("reason", reason)
	q.Set("now", strconv.FormatInt(now.Unix(), 10))
	q.Set("orientation", orientation)
	if etag != "" {
		q.Set("etag", etag)
	}
	return "/emulator/living-room/wake?" + q.Encode()
}

func TestPage(t *testing.T) {
	rec := get(t, testHandler(t), "/emulator/living-room")
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="screen"`) {
		t.Error("page has no screen element")
	}
	if strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Error("page has absolute URLs")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type %q", ct)
	}
}

func TestWakeCycle(t *testing.T) {
	h := testHandler(t)
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	first := get(t, h, wakeURL("timer", now, "", "landscape"))
	if first.Code != 200 || first.Header().Get("X-Emulator-Screen") != "photo" {
		t.Fatalf("first: %d %q", first.Code, first.Header().Get("X-Emulator-Screen"))
	}
	if first.Header().Get("X-Config-Payload") == "" || first.Header().Get("ETag") == "" {
		t.Error("first wake lacks payload or ETag")
	}
	second := get(t, h, wakeURL("button", now.Add(time.Minute), first.Header().Get("ETag"), "landscape"))
	if got := second.Header().Get("X-Emulator-Screen"); got != "today" {
		t.Errorf("after button: %q", got)
	}
	if ct := second.Header().Get("Content-Type"); ct != "image/bmp" {
		t.Errorf("calendar Content-Type %q", ct)
	}
	next, err := strconv.ParseInt(second.Header().Get("X-Emulator-Next-Wake"), 10, 64)
	if err != nil || next <= now.Unix() {
		t.Errorf("next wake %q", second.Header().Get("X-Emulator-Next-Wake"))
	}
	if second.Header().Get("X-Emulator-Status") != "200" {
		t.Errorf("status header %q", second.Header().Get("X-Emulator-Status"))
	}
}

func TestErrors(t *testing.T) {
	h := testHandler(t)
	if rec := get(t, h, "/emulator/attic"); rec.Code != 404 {
		t.Errorf("unknown frame page: %d", rec.Code)
	}
	if rec := get(t, h, "/emulator/attic/wake?reason=timer&now=1"); rec.Code != 404 {
		t.Errorf("unknown frame wake: %d", rec.Code)
	}
	if rec := get(t, h, "/emulator/living-room/wake?reason=sneeze&now=1"); rec.Code != 400 {
		t.Errorf("bad reason: %d", rec.Code)
	}
	if rec := get(t, h, "/emulator/living-room/wake?reason=timer&now=soon"); rec.Code != 400 {
		t.Errorf("bad now: %d", rec.Code)
	}
}

func TestEmulatorLowBattery(t *testing.T) {
	h := testHandler(t)
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		battery string
		red     bool
	}{{"low", true}, {"", false}} {
		target := wakeURL("timer", now, "", "landscape")
		if c.battery != "" {
			target += "&battery=" + c.battery
		}
		rec := get(t, h, target)
		img, err := jpeg.Decode(rec.Body)
		if err != nil {
			t.Fatalf("battery=%q: %v", c.battery, err)
		}
		r, g, b, _ := img.At(2, 2).RGBA()
		if red := r>>8 > 200 && g>>8 < 60 && b>>8 < 60; red != c.red {
			t.Errorf("battery=%q: top-left red %v, want %v", c.battery, red, c.red)
		}
	}
}

func TestCalendarToggle(t *testing.T) {
	h := testHandler(t)
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	first := get(t, h, wakeURL("timer", now, "", "landscape"))

	on := get(t, h, wakeURL("timer", now.Add(time.Minute), first.Header().Get("ETag"), "landscape")+"&calendar=week")
	if got := on.Header().Get("X-Emulator-Screen"); got != "week" {
		t.Fatalf("toggle on: screen %q, want week", got)
	}
	pressed := get(t, h, wakeURL("button", now.Add(2*time.Minute), on.Header().Get("ETag"), "landscape")+"&calendar=week")
	if got := pressed.Header().Get("X-Emulator-Screen"); got != "today" {
		t.Fatalf("press in window: screen %q, want today", got)
	}
	off := get(t, h, wakeURL("timer", now.Add(3*time.Minute), pressed.Header().Get("ETag"), "landscape"))
	if got := off.Header().Get("X-Emulator-Screen"); got != "photo" {
		t.Errorf("toggle off: screen %q, want photo", got)
	}
}

func TestCalendarToggleRejects(t *testing.T) {
	rec := get(t, testHandler(t), "/emulator/living-room/wake?reason=timer&now=1&calendar=month")
	if rec.Code != 400 {
		t.Errorf("calendar=month: %d, want 400", rec.Code)
	}
}

func TestEmulatorSequencePage(t *testing.T) {
	h := testHandler(t)
	wake := get(t, h, wakeURL("timer", time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC), "", "landscape"))
	q := url.Values{"etag": {wake.Header().Get("ETag")}, "orientation": {"landscape"}}
	rec := get(t, h, "/emulator/living-room/sequence?"+q.Encode())
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type %q", ct)
	}
	if n := strings.Count(rec.Body.String(), `class="current"`); n != 1 {
		t.Errorf("%d current figures, want 1", n)
	}
	bad := get(t, h, "/emulator/living-room/sequence?etag=nonsense")
	if bad.Code != 400 {
		t.Errorf("bad ETag: %d, want 400", bad.Code)
	}
	if rec := get(t, h, "/emulator/attic/sequence?"+q.Encode()); rec.Code != 404 {
		t.Errorf("unknown frame: %d, want 404", rec.Code)
	}
}

func TestEmulatorSequenceDefaultsToFramesLastETag(t *testing.T) {
	h, s := testServer(t)
	if rec := get(t, h, "/emulator/living-room/sequence"); rec.Code != 404 {
		t.Errorf("no fetch yet: %d, want 404", rec.Code)
	}
	if strings.Contains(get(t, h, "/emulator/living-room").Body.String(), "Frame's sequence") {
		t.Error("page links the frame's sequence before the frame fetched")
	}
	// The emulator's own wakes are not the frame's.
	wake := get(t, h, wakeURL("timer", time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC), "", "landscape"))
	if got := s.LastETag("living-room"); got != "" {
		t.Errorf("emulator wake recorded %q", got)
	}
	s.RecordETag("living-room", wake.Header().Get("ETag"))
	rec := get(t, h, "/emulator/living-room/sequence")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if n := strings.Count(rec.Body.String(), `class="current"`); n != 1 {
		t.Errorf("%d current figures, want 1", n)
	}
	if !strings.Contains(get(t, h, "/emulator/living-room").Body.String(), `href="living-room/sequence"`) {
		t.Error("page lacks the frame's sequence link")
	}
}

func TestEmulatorSequenceScreen(t *testing.T) {
	h := testHandler(t)
	wake := get(t, h, wakeURL("timer", time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC), "", "landscape"))
	q := url.Values{"etag": {wake.Header().Get("ETag")}, "orientation": {"landscape"}, "n": {"0"}}
	rec := get(t, h, "/emulator/living-room/sequence/screen?"+q.Encode())
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	if !bytes.Equal(rec.Body.Bytes(), wake.Body.Bytes()) {
		t.Error("thumbnail differs from the wake's picture")
	}
	q.Set("n", "9")
	if rec := get(t, h, "/emulator/living-room/sequence/screen?"+q.Encode()); rec.Code != 404 {
		t.Errorf("n out of range: %d, want 404", rec.Code)
	}
	q.Set("n", "x")
	if rec := get(t, h, "/emulator/living-room/sequence/screen?"+q.Encode()); rec.Code != 400 {
		t.Errorf("bad n: %d, want 400", rec.Code)
	}
}

func TestPortraitOfDefaultsToTheETag(t *testing.T) {
	for _, portrait := range []bool{false, true} {
		st := mode.State{Portrait: portrait}
		if got := portraitOf(url.Values{}, st); got != portrait {
			t.Errorf("no orientation, state portrait=%v: got %v", portrait, got)
		}
		if portraitOf(url.Values{"orientation": {"portrait"}}, st) != true || portraitOf(url.Values{"orientation": {"landscape"}}, st) != false {
			t.Errorf("an orientation parameter must win (state portrait=%v)", portrait)
		}
	}
}
