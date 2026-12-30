package esp32

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/directionless/photo-frame-server/pkg/calendar"
	"github.com/directionless/photo-frame-server/pkg/cron"
	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/screens"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

var ny = func() *time.Location {
	l, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return l
}()

func at(h, m, s int) time.Time { return time.Date(2026, 11, 29, h, m, s, 0, ny) }

func writeJPEGs(t *testing.T, dir string, names ...string) {
	t.Helper()
	for i, n := range names {
		img := image.NewRGBA(image.Rect(0, 0, 60, 40))
		for p := range img.Pix {
			img.Pix[p] = uint8(40 * (i + 1))
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, nil); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func testFrame(t *testing.T) (*screens.Frame, string) {
	t.Helper()
	dir := t.TempDir()
	writeJPEGs(t, dir, "a.jpg", "b.jpg", "c.jpg")
	ics, err := os.ReadFile("../../calendar/testdata/work.ics")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(ics) }))
	t.Cleanup(srv.Close)
	d, _ := device.Lookup("reterminal-e1002")
	return &screens.Frame{
		Name:     "den",
		Device:   d,
		Want:     mode.Want{Timezone: "EST5EDT,M3.2.0,M11.1.0", PhotoSchedule: []string{"0 * *"}, Loc: ny},
		Photos:   photos.NewPool(photos.NewFolder(dir)),
		Calendar: calendar.NewSource([]string{srv.URL}, ny, srv.Client()),
		Loc:      ny,
	}, dir
}

func trigger(v string) http.Header {
	h := http.Header{}
	if v != "" {
		h.Set("X-Rotation-Trigger", v)
	}
	return h
}

func pushedCron(t *testing.T, payload string) []string {
	t.Helper()
	if payload == "" {
		return nil
	}
	var p struct {
		Config mode.Push `json:"config"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		t.Fatalf("bad payload %q: %v", payload, err)
	}
	return p.Config.RotateCron
}

func TestWakeFromHeader(t *testing.T) {
	cases := map[string]mode.Wake{
		"rotate_button": mode.Button,
		"api":           mode.Button,
		"schedule":      mode.Timer,
		"":              mode.Timer,
		"something_new": mode.Timer,
	}
	for v, want := range cases {
		if got := WakeFromHeader(trigger(v)); got != want {
			t.Errorf("%q → %v, want %v", v, got, want)
		}
	}
}

func TestFullCycle(t *testing.T) {
	f, _ := testFrame(t)
	s := &Server{}
	ctx := context.Background()

	r := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(14, 0, 2)})
	if r.Status != 200 || r.Screen != mode.Photo {
		t.Fatalf("first contact: %d %v", r.Status, r.Screen)
	}
	want := `{"config":{"auto_rotate":true,"timezone":"EST5EDT,M3.2.0,M11.1.0","rotate_cron":["0 * *"]}}`
	if r.ConfigPayload != want {
		t.Errorf("first payload\n got %s\nwant %s", r.ConfigPayload, want)
	}

	steps := []struct {
		now    time.Time
		screen mode.Mode
		cron   []string
	}{
		{at(14, 32, 10), mode.Today, []string{"0 * *", "38 14 0"}},
		{at(14, 33, 20), mode.Week, []string{"0 * *", "39 14 0"}},
		{at(14, 34, 0), mode.Photo, []string{"0 * *"}},
	}
	for _, st := range steps {
		r = s.Serve(ctx, f, Request{Header: trigger("rotate_button"), Now: st.now, IfNoneMatch: r.ETag})
		if r.Status != 200 || r.Screen != st.screen {
			t.Fatalf("at %v: %d %v, want 200 %v", st.now, r.Status, r.Screen, st.screen)
		}
		if got := pushedCron(t, r.ConfigPayload); !slices.Equal(got, st.cron) {
			t.Errorf("at %v: pushed %q, want %q", st.now, got, st.cron)
		}
	}
}

func TestTimeoutViaServe(t *testing.T) {
	f, _ := testFrame(t)
	s := &Server{}
	ctx := context.Background()
	photo := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(14, 0, 2)})
	cal := s.Serve(ctx, f, Request{Header: trigger("rotate_button"), Now: at(14, 32, 10), IfNoneMatch: photo.ETag})
	if cal.Screen != mode.Today {
		t.Fatalf("screen %v", cal.Screen)
	}
	if !cal.NextWake.Equal(at(14, 38, 0)) {
		t.Errorf("next wake %v, want 14:38", cal.NextWake)
	}
	back := s.Serve(ctx, f, Request{Header: trigger(""), Now: at(14, 38, 5), IfNoneMatch: cal.ETag})
	if back.Screen != mode.Photo {
		t.Fatalf("after timeout: %v", back.Screen)
	}
	if back.Output.Content != photo.Output.Content {
		t.Error("a different photo came back after the calendar")
	}
	if !back.NextWake.Equal(at(15, 0, 0)) {
		t.Errorf("next wake %v, want 15:00", back.NextWake)
	}
}

func Test304(t *testing.T) {
	f, _ := testFrame(t)
	s := &Server{}
	ctx := context.Background()
	p := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(14, 0, 2)})
	cal := s.Serve(ctx, f, Request{Header: trigger("rotate_button"), Now: at(14, 58, 10), IfNoneMatch: p.ETag})
	// A timer wake before the next photo time, before the 15:04 timeout:
	// nothing to count, nothing changed.
	slot := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(14, 59, 0), IfNoneMatch: cal.ETag})
	if slot.Status != http.StatusNotModified || len(slot.Output.Body) != 0 || slot.ConfigPayload != "" {
		t.Errorf("unchanged calendar: status %d, %d bytes, payload %q", slot.Status, len(slot.Output.Body), slot.ConfigPayload)
	}
	if slot.ETag != cal.ETag {
		t.Error("304 changed the ETag")
	}
	// The hourly photo time at 15:00: the calendar stays, but the tick is
	// recorded as a pending advance, so the ETag moves.
	tick := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(15, 0, 20), IfNoneMatch: cal.ETag})
	if tick.Status != 200 || tick.Screen != mode.Today || tick.ETag == cal.ETag {
		t.Errorf("tick on calendar: status %d, screen %v, etag changed %v", tick.Status, tick.Screen, tick.ETag != cal.ETag)
	}
	again := s.Serve(ctx, f, Request{Header: trigger("rotate_button"), Now: at(15, 1, 0), IfNoneMatch: cal.ETag})
	if again.Status != 200 {
		t.Errorf("button press got %d", again.Status)
	}
	next := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(16, 0, 2), IfNoneMatch: p.ETag})
	if next.Status != 200 || next.Output.Content == p.Output.Content {
		t.Errorf("timer in photo: %d, same photo %v", next.Status, next.Output.Content == p.Output.Content)
	}
}

func TestGarbageETag(t *testing.T) {
	f, _ := testFrame(t)
	r := (&Server{}).Serve(context.Background(), f, Request{Header: trigger("schedule"), Now: at(14, 0, 2), IfNoneMatch: `"junk"`})
	if r.Status != 200 || r.Screen != mode.Photo {
		t.Errorf("%d %v", r.Status, r.Screen)
	}
	if r.ConfigPayload == "" {
		t.Error("no config push after an unknown ETag")
	}
}

func TestFolderChangeKeepsPass(t *testing.T) {
	// Photos are told apart by name, not by image: writeJPEGs colours by
	// position in each call, so d.jpg looks the same as a.jpg. The order
	// within a pass also differs between runs (fingerprints hold the temp
	// path), so several seeds are tried.
	for seed := uint32(1); seed <= 10; seed++ {
		f, dir := testFrame(t)
		s := &Server{}
		ctx := context.Background()
		start := mode.EncodeETag(mode.State{Mode: mode.Photo, Seed: seed, Valid: true, TicksThrough: at(14, 0, 0)})
		first := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(14, 0, 2), IfNoneMatch: start})
		second := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(15, 0, 2), IfNoneMatch: first.ETag})
		writeJPEGs(t, dir, "d.jpg")
		f.Photos = photos.NewPool(photos.NewFolder(dir)) // skip the listing cache
		third := s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: at(16, 0, 2), IfNoneMatch: second.ETag})
		before, after := mode.DecodeETag(second.ETag), mode.DecodeETag(third.ETag)
		if after.Seed != seed || before.Seed != seed || after.Fit <= before.Fit {
			t.Errorf("seed %d: after adding a photo: seed %08x fit %08x, was seed %08x fit %08x; want the same pass, further on",
				seed, after.Seed, after.Fit, before.Seed, before.Fit)
		}
		list, _ := f.Photos.List(ctx)
		var shown []string
		for _, r := range []Response{first, second, third} {
			st := mode.DecodeETag(r.ETag)
			sc, ok := photos.Current(list, photos.Cursor{Seed: st.Seed, Fit: st.Fit, Misfit: st.Misfit, LastMisfit: st.LastMisfit},
				f.Device.Size, f.Misfit)
			if !ok {
				t.Fatalf("seed %d: no screen at %+v", seed, st)
			}
			shown = append(shown, sc.Photos[0].Name)
		}
		if shown[0] == shown[1] || shown[2] == shown[0] || shown[2] == shown[1] {
			t.Errorf("seed %d: showed %v, a photo came round again within the pass", seed, shown)
		}
	}
}

func TestHandlerAuth(t *testing.T) {
	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	do := func(path, header, value string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		if header != "" {
			req.Header.Set(header, value)
		}
		req.Header.Set("X-Rotation-Trigger", "schedule")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct{ name, header, value string }{
		{"wrong token", "Authorization", "Bearer wrong"},
		{"no token", "", ""},
		{"empty bearer", "Authorization", "Bearer "},
		{"bare token", "Authorization", "sekrit"},
		{"other scheme", "Authorization", "Basic sekrit"},
		{"old custom header", "X-Frame-Token", "sekrit"},
	} {
		if rec := do("/frame/den", c.header, c.value); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", c.name, rec.Code)
		}
	}
	if rec := do("/frame/attic", "Authorization", "Bearer sekrit"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown frame: %d", rec.Code)
	}
	// The scheme is case-insensitive (RFC 7235).
	if rec := do("/frame/den", "Authorization", "bearer sekrit"); rec.Code != http.StatusOK {
		t.Errorf("lowercase scheme: %d", rec.Code)
	}
	rec := do("/frame/den", "Authorization", "Bearer sekrit")
	if rec.Code != http.StatusOK {
		t.Fatalf("right token: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type %q", ct)
	}
	if rec.Header().Get("ETag") == "" || rec.Header().Get("X-Config-Payload") == "" {
		t.Errorf("headers: %v", rec.Header())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q", rec.Header().Get("Cache-Control"))
	}
}

func TestHandlerPortrait(t *testing.T) {
	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/frame/den", nil)
	req.Header.Set("Authorization", "Bearer sekrit")
	req.Header.Set("X-Display-Orientation", "portrait")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	img, err := jpeg.Decode(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 480 || b.Dy() != 800 {
		t.Errorf("portrait photo %v", b)
	}
}

func TestHandlerDebugLogsState(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	get := func(trigger, etag string) string {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/frame/den", nil)
		req.Header.Set("Authorization", "Bearer sekrit")
		req.Header.Set("X-Rotation-Trigger", trigger)
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Header().Get("ETag")
	}
	get("rotate_button", get("schedule", ""))
	out := buf.String()
	for _, want := range []string{"frame state", "prev.valid=false", "prev.mode=photo", "next.mode=today", "next.timeout_at="} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
}

func TestHandlerLogsTransition(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	get := func(trigger, etag string) string {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/frame/den", nil)
		req.Header.Set("Authorization", "Bearer sekrit")
		req.Header.Set("X-Rotation-Trigger", trigger)
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Header().Get("ETag")
	}
	srv := &Server{}
	h = Handler(srv, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	last := get("rotate_button", get("schedule", ""))
	if got := srv.LastETag("den"); got != last {
		t.Errorf("LastETag = %q, want the last answer's %q", got, last)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var fetches []string
	for _, l := range lines {
		if strings.Contains(l, `msg="frame fetch"`) {
			fetches = append(fetches, l)
		}
	}
	want := []string{"wake=timer from=none to=photo", "wake=button from=photo to=today"}
	for i, l := range fetches {
		if !strings.Contains(l, " took=") {
			t.Errorf("fetch %d: %q lacks took=", i, l)
		}
		if !strings.Contains(l, ` etag="\"v2.`) {
			t.Errorf("fetch %d: %q lacks etag=", i, l)
		}
	}
	if len(fetches) != len(want) {
		t.Fatalf("frame fetch lines = %q, want %d", fetches, len(want))
	}
	for i, w := range want {
		if !strings.Contains(fetches[i], w) {
			t.Errorf("fetch %d: %q lacks %q", i, fetches[i], w)
		}
	}
	if strings.Contains(buf.String(), "screen=") {
		t.Errorf("log still has screen=:\n%s", buf.String())
	}
}

// brokenWriter is a client that went away mid-response: the headers go out,
// the body doesn't.
type brokenWriter struct{ *httptest.ResponseRecorder }

func (w brokenWriter) Write(p []byte) (int, error) {
	return 0, errors.New("write: broken pipe")
}

func TestHandlerLogsSend(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	get := func(w http.ResponseWriter) string {
		buf.Reset()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/frame/den", nil)
		req.Header.Set("Authorization", "Bearer sekrit")
		req.Header.Set("X-Rotation-Trigger", "schedule")
		h.ServeHTTP(w, req)
		return buf.String()
	}

	rec := httptest.NewRecorder()
	out := get(rec)
	if want := fmt.Sprintf(" sent=%d ", rec.Body.Len()); !strings.Contains(out, want) {
		t.Errorf("sent fetch: log lacks %q:\n%s", want, out)
	}
	if !strings.Contains(out, "level=INFO") || strings.Contains(out, "err=") {
		t.Errorf("sent fetch: want INFO without err=:\n%s", out)
	}

	out = get(brokenWriter{httptest.NewRecorder()})
	for _, want := range []string{"level=WARN", `msg="frame fetch"`, " sent=0 ", `err="write: broken pipe"`} {
		if !strings.Contains(out, want) {
			t.Errorf("failed send: log lacks %q:\n%s", want, out)
		}
	}
}

func TestHandlerLogsFrameReport(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	get := func(headers map[string]string) string {
		buf.Reset()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/frame/den", nil)
		req.Header.Set("Authorization", "Bearer sekrit")
		req.Header.Set("X-Rotation-Trigger", "schedule")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		return buf.String()
	}

	out := get(map[string]string{"X-Battery-Percentage": "37", "X-Firmware-Version": "dev-c23bbed"})
	for _, want := range []string{" battery=37 ", " firmware=dev-c23bbed\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	// A frame that sends neither (or an unreadable battery) gets neither.
	out = get(map[string]string{"X-Battery-Percentage": "lots"})
	for _, unwanted := range []string{"battery=", "firmware="} {
		if strings.Contains(out, unwanted) {
			t.Errorf("log has %q:\n%s", unwanted, out)
		}
	}
}

func TestHandlerLogsRejected(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	get := func(path, auth string) string {
		buf.Reset()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		req.Header.Set("X-Firmware-Version", "v2.25.0")
		h.ServeHTTP(httptest.NewRecorder(), req)
		return buf.String()
	}
	for _, c := range []struct {
		name, path, auth string
		want             []string
	}{
		{"wrong token", "/frame/den", "Bearer wrong",
			[]string{"level=WARN", `msg="frame fetch rejected"`, "frame=den", "status=401", `reason="wrong token"`, "firmware=v2.25.0"}},
		{"no token", "/frame/den", "",
			[]string{"level=WARN", "frame=den", "status=401", `reason="no token"`}},
		{"unknown frame", "/frame/attic", "Bearer sekrit",
			[]string{"level=WARN", "frame=attic", "status=404", `reason="unknown frame"`}},
	} {
		out := get(c.path, c.auth)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: log lacks %q:\n%s", c.name, w, out)
			}
		}
		if strings.Contains(out, "Bearer") || strings.Contains(out, "sekrit") {
			t.Errorf("%s: log has the token:\n%s", c.name, out)
		}
	}
}

func TestSlotViaServe(t *testing.T) {
	f, _ := testFrame(t)
	f.Want.Slots = []mode.Slot{{
		Days: cron.Days(0b0111110), // Monday to Friday
		From: 6*60 + 30, To: 8*60 + 30, View: mode.Today,
	}}
	s := &Server{}
	ctx := context.Background()
	mon := func(h, m, sec int) time.Time { return time.Date(2026, 11, 30, h, m, sec, 0, ny) }
	serve := func(now time.Time, etag string) Response {
		t.Helper()
		return s.Serve(ctx, f, Request{Header: trigger("schedule"), Now: now, IfNoneMatch: etag})
	}

	photo := serve(mon(6, 0, 2), "")
	if photo.Status != 200 || photo.Screen != mode.Photo {
		t.Fatalf("first contact: %d %v", photo.Status, photo.Screen)
	}
	st0 := mode.DecodeETag(photo.ETag)

	start := serve(mon(6, 30, 1), photo.ETag)
	if start.Status != 200 || start.Screen != mode.Today || start.ConfigPayload == "" {
		t.Fatalf("slot start: %d %v, payload %q", start.Status, start.Screen, start.ConfigPayload)
	}
	// The 07:00 and 08:00 photo times fall inside the slot: they count once,
	// at the end, and the calendar stays up meanwhile.
	refresh := serve(mon(6, 45, 1), start.ETag)
	if refresh.Status != 200 || refresh.Screen != mode.Today || refresh.ConfigPayload == "" {
		t.Fatalf("refresh: %d %v, payload %q", refresh.Status, refresh.Screen, refresh.ConfigPayload)
	}
	next := serve(mon(8, 0, 1), refresh.ETag)
	if next.Screen != mode.Today {
		t.Fatalf("at 08:00: %v", next.Screen)
	}
	end := serve(mon(8, 30, 1), next.ETag)
	if end.Status != 200 || end.Screen != mode.Photo {
		t.Fatalf("slot end: %d %v", end.Status, end.Screen)
	}
	// One advance for the two photo times, applied at the end.
	list, _ := f.Photos.List(ctx)
	want := photos.Next(list, photos.Cursor{Seed: st0.Seed, Fit: st0.Fit, Misfit: st0.Misfit, LastMisfit: st0.LastMisfit},
		f.Device.Size, f.Misfit, 1)[0].After
	if got := mode.DecodeETag(end.ETag); got.Seed != want.Seed || got.Fit != want.Fit || got.Misfit != want.Misfit {
		t.Errorf("cursors after slot = %08x/%08x/%08x, want %+v", got.Seed, got.Fit, got.Misfit, want)
	}
}

func TestLowBattery(t *testing.T) {
	for v, want := range map[string]bool{
		"": false, "9": true, " 9 ": true, "0": true, "10": false,
		"100": false, "9.5": false, "-1": false, "abc": false,
	} {
		h := http.Header{}
		if v != "" {
			h.Set("X-Battery-Percentage", v)
		}
		if got := LowBattery(h); got != want {
			t.Errorf("LowBattery(%q) = %v, want %v", v, got, want)
		}
	}
	if LowBattery(http.Header{}) {
		t.Error("missing header is low")
	}
}

func batteryHeader(trig, pct string) http.Header {
	h := trigger(trig)
	h.Set("X-Battery-Percentage", pct)
	return h
}

// The calendar's content hash leaves the clock out so an unchanged calendar
// can be a 304; the battery flag must still get through.
func TestBatteryBarDefeats304(t *testing.T) {
	f, _ := testFrame(t)
	s := &Server{}
	ctx := context.Background()
	p := s.Serve(ctx, f, Request{Header: batteryHeader("schedule", "80"), Now: at(14, 0, 2)})
	cal := s.Serve(ctx, f, Request{Header: batteryHeader("rotate_button", "80"), Now: at(14, 58, 10), IfNoneMatch: p.ETag})
	fine := s.Serve(ctx, f, Request{Header: batteryHeader("schedule", "80"), Now: at(14, 59, 0), IfNoneMatch: cal.ETag})
	if fine.Status != http.StatusNotModified {
		t.Fatalf("unchanged calendar, battery fine: status %d, want 304", fine.Status)
	}
	low := s.Serve(ctx, f, Request{Header: batteryHeader("schedule", "5"), Now: at(14, 59, 0), IfNoneMatch: cal.ETag})
	if low.Status != http.StatusOK || low.ETag == cal.ETag {
		t.Fatalf("battery low: status %d, etag changed %v", low.Status, low.ETag != cal.ETag)
	}
	back := s.Serve(ctx, f, Request{Header: batteryHeader("schedule", "50"), Now: at(14, 59, 0), IfNoneMatch: low.ETag})
	if back.Status != http.StatusOK || back.Output.Content != cal.Output.Content {
		t.Errorf("charged: status %d, content back to the first %v", back.Status, back.Output.Content == cal.Output.Content)
	}
}

func TestHandlerBatteryMetrics(t *testing.T) {
	f, _ := testFrame(t)
	f.Name = "battery-metrics"
	h := Handler(&Server{}, map[string]*screens.Frame{f.Name: f}, map[string]string{f.Name: "sekrit"})
	fetch := func(pct string) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/frame/"+f.Name, nil)
		req.Header.Set("Authorization", "Bearer sekrit")
		req.Header.Set("X-Rotation-Trigger", "schedule")
		if pct != "" {
			req.Header.Set("X-Battery-Percentage", pct)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	low := func() float64 { return testutil.ToFloat64(metrics.BatteryLow.WithLabelValues(f.Name)) }
	pct := func() float64 { return testutil.ToFloat64(metrics.BatteryPercent.WithLabelValues(f.Name)) }

	fetch("7")
	if low() != 1 || pct() != 7 {
		t.Errorf("at 7%%: low %v, percent %v", low(), pct())
	}
	fetch("") // no reading: the last one stands
	if low() != 1 || pct() != 7 {
		t.Errorf("after a fetch without the header: low %v, percent %v", low(), pct())
	}
	fetch("abc")
	if low() != 1 || pct() != 7 {
		t.Errorf("after an unreadable header: low %v, percent %v", low(), pct())
	}
	fetch("80")
	if low() != 0 || pct() != 80 {
		t.Errorf("at 80%%: low %v, percent %v", low(), pct())
	}
}

// requestCount is how many requests photo_frame_server_frame_request_seconds
// holds for frame and screen.
func requestCount(frame, screen string) uint64 {
	return metrics.HistogramCount("photo_frame_server_frame_request_seconds", map[string]string{"frame": frame, "screen": screen})
}

func TestFrameRequestSeconds(t *testing.T) {
	f, _ := testFrame(t)
	s := &Server{}
	photo0, today0 := requestCount(f.Name, "photo"), requestCount(f.Name, "today")
	r := s.Serve(t.Context(), f, Request{Header: trigger("schedule"), Now: at(14, 0, 2)})
	s.Serve(t.Context(), f, Request{Header: trigger("rotate_button"), Now: at(14, 1, 2), IfNoneMatch: r.ETag})
	if d := requestCount(f.Name, "photo") - photo0; d != 1 {
		t.Errorf("photo requests rose by %d, want 1", d)
	}
	if d := requestCount(f.Name, "today") - today0; d != 1 {
		t.Errorf("today requests rose by %d, want 1", d)
	}
}

func TestHandlerCountsLostAnswers(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f, _ := testFrame(t)
	h := Handler(&Server{}, map[string]*screens.Frame{"den": f}, map[string]string{"den": "sekrit"})
	get := func(trigger, etag string) (string, string) {
		buf.Reset()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/frame/den", nil)
		req.Header.Set("Authorization", "Bearer sekrit")
		req.Header.Set("X-Rotation-Trigger", trigger)
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Header().Get("ETag"), buf.String()
	}
	counter := metrics.LostAnswers.WithLabelValues("den")
	before := testutil.ToFloat64(counter)

	first, out := get("schedule", "")
	if strings.Contains(out, "lost_answers") {
		t.Errorf("first contact logged lost answers:\n%s", out)
	}
	second, out := get("rotate_button", first)
	if strings.Contains(out, "lost_answers") || second == first {
		t.Fatalf("showed answer: want a new ETag and no lost answers, got %q:\n%s", second, out)
	}
	// The frame never showed the second answer: it comes back with the first.
	_, out = get("schedule", first)
	for _, want := range []string{"level=WARN", `msg="frame fetch"`, " lost_answers=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("lost answer: log lacks %q:\n%s", want, out)
		}
	}
	if got := testutil.ToFloat64(counter) - before; got != 1 {
		t.Errorf("lost answers counted = %v, want 1", got)
	}
}

func TestConfigPayloadFormat(t *testing.T) {
	p := &mode.Push{AutoRotate: true, Timezone: "EST5EDT", RotateCron: []string{"1 3,17 *", "45 6 2"}}
	h := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return h
	}
	cases := []struct {
		name   string
		header http.Header
		want   string
	}{
		{"older firmware", h(),
			`{"config":{"auto_rotate":true,"timezone":"EST5EDT","rotate_cron":["1 3,17 *","45 6 2"]}}`},
		{"format 2", h("X-Config-Format", "2", "X-Rotation-Schedule", "00000000"),
			`{"config":{"auto_rotate":true,"timezone":"EST5EDT","rotate_schedules":[{"id":"00000000","cron":["1 3,17 *","45 6 2"]}]}}`},
		{"a later format", h("X-Config-Format", "3", "X-Rotation-Schedule", "0a1b2c3d"),
			`{"config":{"auto_rotate":true,"timezone":"EST5EDT","rotate_schedules":[{"id":"0a1b2c3d","cron":["1 3,17 *","45 6 2"]}]}}`},
		// Without its id the frame would make a new schedule from defaults
		{"format 2, no schedule", h("X-Config-Format", "2"),
			`{"config":{"auto_rotate":true,"timezone":"EST5EDT"}}`},
		{"format 2, bad schedule", h("X-Config-Format", "2", "X-Rotation-Schedule", "XYZ"),
			`{"config":{"auto_rotate":true,"timezone":"EST5EDT"}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := configPayload(p, c.header); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
}
