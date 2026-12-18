package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/directionless/photo-frame-server/pkg/config"
	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

func writeConfig(t *testing.T, emulator bool, timezone string) string {
	t.Helper()
	dir := t.TempDir()
	photos := filepath.Join(dir, "photos")
	if err := os.MkdirAll(photos, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 30)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(photos, "a.jpg"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`
emulator: %v
frames:
  x:
    type: esp32-photoframe
    device: reterminal-e1002
    token: tok
    timezone: %s
    photo_schedule: ["0 * *"]
    photos:
      - directory: %s
`, emulator, timezone, photos)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func server(t *testing.T, emulator bool) *httptest.Server {
	t.Helper()
	cfg, err := config.Load(writeConfig(t, emulator, "America/New_York"), "")
	if err != nil {
		t.Fatal(err)
	}
	mux, _, err := newMux(cfg, http.DefaultClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// fetch GETs path and returns the status code and body.
func fetch(t *testing.T, srv *httptest.Server, path string, hdr map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

func TestHealthz(t *testing.T) {
	code, body := fetch(t, server(t, false), "/healthz", nil)
	if code != 200 || strings.TrimSpace(body) != "ok" {
		t.Errorf("%d %q", code, body)
	}
}

func TestMetrics(t *testing.T) {
	srv := server(t, false)
	if code, _ := fetch(t, srv, "/frame/x", map[string]string{"Authorization": "Bearer tok"}); code != 200 {
		t.Fatalf("frame fetch: %d", code)
	}
	_, body := fetch(t, srv, "/metrics", nil)
	for _, want := range []string{
		"service_build_info{",
		`version="dev"`,
		"process_start_time_seconds",
		`service_last_activity_timestamp_seconds{activity="serve"}`,
		`service_last_activity_timestamp_seconds{activity="photo_list"}`,
		`photo_frame_server_wakes_total{frame="x",reason="timer"} 1`,
		`photo_frame_server_wakes_total{frame="x",reason="button"} 0`,
		"go_goroutines",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %s", want)
		}
	}
}

func TestIndex(t *testing.T) {
	for _, emu := range []bool{false, true} {
		srv := server(t, emu)
		code, body := fetch(t, srv, "/", nil)
		if code != 200 {
			t.Fatalf("emulator=%v: %d", emu, code)
		}
		for _, want := range []string{
			"https://github.com/directionless/photo-frame-server",
			"<code>" + srv.URL + "/frame/x</code>",
			"reterminal-e1002",
			"1Password",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("emulator=%v: index lacks %q", emu, want)
			}
		}
		if got := strings.Contains(body, `href="/emulator/x"`); got != emu {
			t.Errorf("emulator=%v: emulator link shown=%v", emu, got)
		}
		if strings.Contains(body, "tok<") || strings.Contains(body, ">tok") {
			t.Errorf("index shows the token")
		}
	}
	if code, _ := fetch(t, server(t, false), "/nope", nil); code != 404 {
		t.Errorf("/nope: %d", code)
	}
	code, body := fetch(t, server(t, false), "/", map[string]string{"X-Forwarded-Proto": "https"})
	if code != 200 || !strings.Contains(body, "<code>https://") {
		t.Errorf("X-Forwarded-Proto not honored: %d", code)
	}
}

func TestEmulatorMount(t *testing.T) {
	if code, _ := fetch(t, server(t, false), "/emulator/x", nil); code != 404 {
		t.Errorf("emulator off: %d", code)
	}
	if code, _ := fetch(t, server(t, true), "/emulator/x", nil); code != 200 {
		t.Errorf("emulator on: %d", code)
	}
}

func TestCheckConfig(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"-config", "../../config.example.yaml", "-secrets-dir", "../../secrets.example", "-check-config"}, &out, &errOut); code != 0 {
		t.Errorf("example config: exit %d, %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "config ok") {
		t.Errorf("stdout %q", out.String())
	}
	out.Reset()
	if code := run([]string{"-config", writeConfig(t, false, "Not/AZone"), "-check-config"}, &out, &errOut); code == 0 {
		t.Error("bad timezone: exit 0")
	}
	if code := run(nil, &out, &errOut); code == 0 {
		t.Error("no -config: exit 0")
	}
}

func TestOverrideCache(t *testing.T) {
	cfg := &config.Config{PhotoCacheDir: "/from/config", PhotoCacheMaxMB: 500}
	if err := overrideCache(cfg, "", 0); err != nil {
		t.Fatal(err)
	}
	if cfg.PhotoCacheDir != "/from/config" || cfg.PhotoCacheMaxMB != 500 {
		t.Errorf("unset flags changed the config: %q, %d", cfg.PhotoCacheDir, cfg.PhotoCacheMaxMB)
	}
	if err := overrideCache(cfg, "/scratch", 200); err != nil {
		t.Fatal(err)
	}
	if cfg.PhotoCacheDir != "/scratch" || cfg.PhotoCacheMaxMB != 200 {
		t.Errorf("flags didn't override: %q, %d", cfg.PhotoCacheDir, cfg.PhotoCacheMaxMB)
	}
	if err := overrideCache(cfg, "", -1); err == nil {
		t.Error("negative size accepted")
	}

	var out, errOut bytes.Buffer
	if code := run([]string{"-config", "../../config.example.yaml", "-secrets-dir", "../../secrets.example", "-check-config", "-photo-cache-max-mb", "-5"}, &out, &errOut); code != 2 {
		t.Errorf("negative -photo-cache-max-mb: exit %d, want 2", code)
	}
}

func TestDebugLogging(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, false, "America/New_York"), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, debug := range []bool{false, true} {
		var buf bytes.Buffer
		logger := newLogger(&buf, debug)
		h, _, err := handler(cfg, http.DefaultClient, logger, debug, nil)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		fetch(t, srv, "/frame/x", map[string]string{"Authorization": "Bearer tok"})
		srv.Close()
		if got := strings.Contains(buf.String(), "http request"); got != debug {
			t.Errorf("debug=%v: request logged %v:\n%s", debug, got, buf.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"-debug", "-config", "../../config.example.yaml", "-secrets-dir", "../../secrets.example", "-check-config"}, &out, &errOut); code != 0 {
		t.Errorf("-debug: exit %d, %s", code, errOut.String())
	}
}

func TestVersionFlag(t *testing.T) {
	for _, arg := range []string{"-version", "--version"} {
		var out, errOut bytes.Buffer
		if code := run([]string{arg}, &out, &errOut); code != 0 {
			t.Errorf("%s: exit %d, %s", arg, code, errOut.String())
		}
		if !strings.HasPrefix(out.String(), "photo-frame-server dev") {
			t.Errorf("%s: %q", arg, out.String())
		}
	}
	var out, errOut bytes.Buffer
	run([]string{"-h"}, &out, &errOut)
	if !strings.Contains(errOut.String(), "photo-frame-server dev") {
		t.Errorf("usage lacks the version:\n%s", errOut.String())
	}
}

func TestPhotoSourcesShared(t *testing.T) {
	var ps photoSources
	a := ps.source(config.PhotoSource{Directory: "/p"}, "x")
	b := ps.source(config.PhotoSource{Directory: "/p"}, "y")
	c := ps.source(config.PhotoSource{Directory: "/q"}, "z")
	if a != b {
		t.Error("same directory gave different sources")
	}
	if a == c {
		t.Error("different directories shared a source")
	}
}

// iCloudConfig loads a config whose frames b and a each list the albums
// ALBUM1 plus a folder; a also lists ALBUM2, ahead of ALBUM1, and b a
// newer-style link with ALBUM1's token.
func iCloudConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	body := fmt.Sprintf(`
frames:
  b:
    type: esp32-photoframe
    device: reterminal-e1002
    token: tb
    timezone: America/New_York
    photo_schedule: ["0 * *"]
    photos:
      - directory: %[1]s
      - icloud: "https://www.icloud.com/sharedalbum/#ALBUM1"
      - icloud: "https://photos.icloud.com/shared/album/ALBUM1"
  a:
    type: esp32-photoframe
    device: reterminal-e1002
    token: ta
    timezone: America/New_York
    photo_schedule: ["0 * *"]
    photos:
      - directory: %[1]s
      - icloud: "https://www.icloud.com/sharedalbum/#ALBUM2"
      - icloud: "https://www.icloud.com/sharedalbum/#ALBUM1"
`, dir)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestPhotoSourcesICloudShared(t *testing.T) {
	cfg := iCloudConfig(t)
	ps := photoSources{client: http.DefaultClient}
	a1 := ps.source(cfg.Frames["a"].Photos[2], "frames.a.photos[2]")
	b1 := ps.source(cfg.Frames["b"].Photos[1], "frames.b.photos[1]")
	a2 := ps.source(cfg.Frames["a"].Photos[1], "frames.a.photos[1]")
	if a1 != b1 {
		t.Error("same link gave different albums")
	}
	if a1 == a2 {
		t.Error("different links shared an album")
	}
	if b2 := ps.source(cfg.Frames["b"].Photos[2], "frames.b.photos[2]"); b2 == b1 {
		t.Error("old- and new-style links with one token shared an album")
	}
	got := b1.String()
	if !strings.Contains(got, "frames.a.photos[2]") || strings.Contains(got, "ALBUM1") {
		t.Errorf("album name = %q, want the first declaration's label and no token", got)
	}
}

func TestMuxICloudSources(t *testing.T) {
	if _, _, err := newMux(iCloudConfig(t), http.DefaultClient, nil); err != nil {
		t.Fatalf("icloud entries rejected: %v", err)
	}
}

func TestPhotoCacheShared(t *testing.T) {
	cfg := iCloudConfig(t)
	cfg.PhotoCacheDir = filepath.Join(t.TempDir(), "cache")
	frames, _, err := newFrames(cfg, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if frames["a"].Cache == nil || frames["a"].Cache != frames["b"].Cache {
		t.Errorf("caches a=%p b=%p, want one shared cache", frames["a"].Cache, frames["b"].Cache)
	}
	if _, err := os.Stat(cfg.PhotoCacheDir); err != nil {
		t.Errorf("cache dir not created: %v", err)
	}
}

func TestPhotoCacheUnusable(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, false, "America/New_York"), "")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.PhotoCacheDir = filepath.Join(file, "cache") // MkdirAll fails, even as root
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(newLogger(&logs, false))
	t.Cleanup(func() { slog.SetDefault(old) })

	frames, _, err := newFrames(cfg, http.DefaultClient)
	if err != nil {
		t.Fatalf("unusable cache dir stopped start-up: %v", err)
	}
	if frames["x"].Cache != nil {
		t.Error("frame has a cache despite the unusable dir")
	}
	if l := logs.String(); !strings.Contains(l, "level=WARN") || !strings.Contains(l, "photo cache") {
		t.Errorf("no warning logged:\n%s", l)
	}
	mux, _, err := newMux(cfg, http.DefaultClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	if code, _ := fetch(t, srv, "/frame/x", map[string]string{"Authorization": "Bearer tok"}); code != 200 {
		t.Errorf("frame fetch without a cache: %d", code)
	}
}

func TestFrameChyronAndCountry(t *testing.T) {
	dir := t.TempDir()
	frame := func(name, tz, extra string) string {
		return fmt.Sprintf(`  %s:
    type: esp32-photoframe
    device: reterminal-e1002
    token: t-%[1]s
    timezone: %s
    photo_schedule: ["0 * *"]
    photos:
      - directory: %s
%s`, name, tz, dir, extra)
	}
	body := "frames:\n" + frame("on", "America/New_York", "    chyron: true\n") + frame("off", "Europe/London", "")
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	frames, _, err := newFrames(cfg, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if on := frames["on"]; !on.Chyron || on.Country != "US" {
		t.Errorf("on: Chyron=%v Country=%q, want true, US", on.Chyron, on.Country)
	}
	if off := frames["off"]; off.Chyron || off.Country != "" {
		t.Errorf("off: Chyron=%v Country=%q, want false, empty", off.Chyron, off.Country)
	}
}

func TestFrameMisfit(t *testing.T) {
	dir := t.TempDir()
	body := fmt.Sprintf(`frames:
  pair:
    type: esp32-photoframe
    device: reterminal-e1002
    token: t
    timezone: UTC
    photo_schedule: ["0 * *"]
    misfit: pair
    photos:
      - directory: %s
`, dir)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	frames, _, err := newFrames(cfg, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if got := frames["pair"].Misfit; got != photos.MisfitPair {
		t.Errorf("Misfit = %v, want pair", got)
	}
}

func TestWatchSecrets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "TOK"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := writeConfig(t, false, "America/New_York")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	refP := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(refP, bytes.Replace(b, []byte("token: tok"), []byte("token: {secret: TOK}"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(refP, dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changed := watchSecrets(ctx, cfg, 10*time.Millisecond, func() (*config.Config, error) { return config.Load(refP, dir) })
	if err := os.WriteFile(filepath.Join(dir, "TOK"), []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case keys := <-changed:
		if !slices.Equal(keys, []string{"TOK"}) {
			t.Errorf("keys = %q", keys)
		}
	case <-time.After(time.Second):
		t.Fatal("no change reported")
	}

	plain, err := config.Load(p, "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case keys := <-watchSecrets(ctx, plain, 10*time.Millisecond, func() (*config.Config, error) { return plain, nil }):
		t.Errorf("no refs, but reported %q", keys)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestWatchSecretsRejectsInvalid: changed secrets that make an invalid config
// are not acted on. The server keeps its old values, the metric says so, and
// it reloads once the secrets are valid again.
func TestWatchSecretsRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	tok := filepath.Join(dir, "TOK")
	write := func(v string) {
		t.Helper()
		if err := os.WriteFile(tok, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	b, err := os.ReadFile(writeConfig(t, false, "America/New_York"))
	if err != nil {
		t.Fatal(err)
	}
	refP := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(refP, bytes.Replace(b, []byte("token: tok"), []byte("token: {secret: TOK}"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(refP, dir)
	if err != nil {
		t.Fatal(err)
	}
	rejected := func() float64 { return testutil.ToFloat64(metrics.SecretsRejected) }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	changed := watchSecrets(ctx, cfg, 5*time.Millisecond, func() (*config.Config, error) { return config.Load(refP, dir) })

	write("") // an empty secret is an invalid config
	waitUntil(t, "secrets_rejected = 1", func() bool { return rejected() == 1 })
	select {
	case keys := <-changed:
		t.Fatalf("invalid secrets reported as a change: %q", keys)
	case <-time.After(50 * time.Millisecond):
	}

	write("one") // back to the running value
	waitUntil(t, "secrets_rejected = 0", func() bool { return rejected() == 0 })

	write("three") // valid and new: reload
	select {
	case keys := <-changed:
		if !slices.Equal(keys, []string{"TOK"}) {
			t.Errorf("keys = %q", keys)
		}
	case <-time.After(time.Second):
		t.Fatal("valid change not reported")
	}
}

// waitUntil polls cond until it holds, for up to a second.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestReadyz(t *testing.T) {
	var ready atomic.Bool
	mux, _, err := newMux(iCloudConfig(t), http.DefaultClient, ready.Load)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) int {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		return rec.Code
	}
	if c := get("/readyz"); c != http.StatusServiceUnavailable {
		t.Errorf("/readyz before ready = %d, want 503", c)
	}
	if c := get("/healthz"); c != http.StatusOK {
		t.Errorf("/healthz before ready = %d, want 200 (liveness doesn't wait)", c)
	}
	ready.Store(true)
	if c := get("/readyz"); c != http.StatusOK {
		t.Errorf("/readyz when ready = %d, want 200", c)
	}
}

// countWarm is a photo source with a Warm method that counts its calls.
type countWarm struct{ n atomic.Int32 }

func (*countWarm) String() string                               { return "warm" }
func (*countWarm) List(context.Context) ([]photos.Photo, error) { return nil, nil }
func (*countWarm) Open(context.Context, photos.Photo) (io.ReadCloser, error) {
	return nil, os.ErrNotExist
}
func (c *countWarm) Warm(context.Context) { c.n.Add(1) }

func TestKeepWarm(t *testing.T) {
	src := &countWarm{}
	frames := map[string]*screens.Frame{"f": {Name: "f", Photos: photos.NewPool(src)}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		keepWarm(ctx, frames, 5*time.Millisecond)
		close(done)
	}()
	waitUntil(t, "two warms", func() bool { return src.n.Load() >= 2 })
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("keepWarm didn't stop when its context ended")
	}
}

func TestHTTPRequestsTimed(t *testing.T) {
	mux, _, err := newMux(iCloudConfig(t), http.DefaultClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	count := func(handler, code string) uint64 {
		return metrics.HistogramCount("photo_frame_server_http_request_duration_seconds",
			map[string]string{"handler": handler, "method": "GET", "code": code})
	}
	cases := []struct{ path, handler, code string }{
		{"/healthz", "GET /healthz", "200"},
		{"/frame/nope", "GET /frame/{name}", "404"}, // no such frame
		{"/nowhere", "none", "404"},
	}
	for _, c := range cases {
		before := count(c.handler, c.code)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, c.path, nil))
		if strconv.Itoa(rec.Code) != c.code {
			t.Errorf("%s answered %d, want %s", c.path, rec.Code, c.code)
		}
		if d := count(c.handler, c.code) - before; d != 1 {
			t.Errorf("%s: requests{handler=%q,code=%s} rose by %d, want 1", c.path, c.handler, c.code, d)
		}
	}
}
