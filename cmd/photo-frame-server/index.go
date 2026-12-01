package main

import (
	_ "embed"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/directionless/photo-frame-server/pkg/buildinfo"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

//go:embed index.html
var indexHTML string

var indexPage = template.Must(template.New("index").Parse(indexHTML))

type indexFrame struct {
	Name, Device, URL string
}

// indexHandler serves GET / : what this server is, where its docs are, and
// each frame's image URL (and emulator link, when the emulator is on). It
// shows no tokens.
func indexHandler(frames map[string]*screens.Frame, emulator bool) http.HandlerFunc {
	names := make([]string, 0, len(frames))
	for n := range frames {
		names = append(names, n)
	}
	sort.Strings(names)
	return func(w http.ResponseWriter, r *http.Request) {
		base := requestBase(r)
		list := make([]indexFrame, 0, len(names))
		for _, n := range names {
			f := frames[n]
			list = append(list, indexFrame{Name: n, Device: f.Device.Name, URL: base + "/frame/" + url.PathEscape(n)})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := indexPage.Execute(w, struct {
			Version  string
			Frames   []indexFrame
			Emulator bool
		}{buildinfo.String("photo-frame-server"), list, emulator}); err != nil {
			slog.Warn("index page", "err", err)
		}
	}
}

// requestBase is the scheme and host the client used to reach us, honoring
// X-Forwarded-Proto from a TLS-terminating proxy.
func requestBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		p, _, _ = strings.Cut(p, ",")
		if p = strings.ToLower(strings.TrimSpace(p)); p == "http" || p == "https" {
			scheme = p
		}
	}
	return scheme + "://" + r.Host
}
