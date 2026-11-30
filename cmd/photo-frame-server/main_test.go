package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/directionless/photo-frame-server/pkg/config"
)

func writeConfig(t *testing.T, emulator bool, timezone string) string {
	t.Helper()
	dir := t.TempDir()
	photos := filepath.Join(dir, "photos")
	os.MkdirAll(photos, 0o755)
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 30)), nil)
	os.WriteFile(filepath.Join(photos, "a.jpg"), buf.Bytes(), 0o644)
	body := fmt.Sprintf(`
emulator: %v
frames:
  x:
    type: esp32-photoframe
    device: reterminal-e1002
    token: tok
    timezone: %s
    photo_schedule: ["0 * *"]
    photos: %s
`, emulator, timezone, photos)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func server(t *testing.T, emulator bool) *httptest.Server {
	t.Helper()
	cfg, err := config.Load(writeConfig(t, emulator, "America/New_York"))
	if err != nil {
		t.Fatal(err)
	}
	mux, err := newMux(cfg, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func fetch(t *testing.T, srv *httptest.Server, path string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestHealthz(t *testing.T) {
	resp, body := fetch(t, server(t, false), "/healthz", nil)
	if resp.StatusCode != 200 || strings.TrimSpace(body) != "ok" {
		t.Errorf("%d %q", resp.StatusCode, body)
	}
}

func TestMetrics(t *testing.T) {
	srv := server(t, false)
	if resp, _ := fetch(t, srv, "/frame/x", map[string]string{"Authorization": "Bearer tok"}); resp.StatusCode != 200 {
		t.Fatalf("frame fetch: %d", resp.StatusCode)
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

func TestEmulatorMount(t *testing.T) {
	if resp, _ := fetch(t, server(t, false), "/emulator/x", nil); resp.StatusCode != 404 {
		t.Errorf("emulator off: %d", resp.StatusCode)
	}
	if resp, _ := fetch(t, server(t, true), "/emulator/x", nil); resp.StatusCode != 200 {
		t.Errorf("emulator on: %d", resp.StatusCode)
	}
}

func TestCheckConfig(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"-config", "../../config.example.yaml", "-check-config"}, &out, &errOut); code != 0 {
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

func TestDebugLogging(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, false, "America/New_York"))
	if err != nil {
		t.Fatal(err)
	}
	for _, debug := range []bool{false, true} {
		var buf bytes.Buffer
		logger := newLogger(&buf, debug)
		h, err := handler(cfg, http.DefaultClient, logger, debug)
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
	if code := run([]string{"-debug", "-config", "../../config.example.yaml", "-check-config"}, &out, &errOut); code != 0 {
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
