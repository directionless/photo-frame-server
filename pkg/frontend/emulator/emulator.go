// Package emulator serves a browser page that behaves like a frame: it runs
// the same mode machine as the esp32-photoframe frontend, with a button and a
// simulated clock. LAN use only; no login.
package emulator

import (
	_ "embed"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/directionless/photo-frame-server/pkg/cron"
	"github.com/directionless/photo-frame-server/pkg/frontend/esp32"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Parse(pageHTML))

// allDays is every day of the week, for the calendar toggle's window.
const allDays cron.Days = 0x7f

// Handler serves GET /emulator/{name} (the page) and
// GET /emulator/{name}/wake (one simulated fetch).
//
// The wake endpoint takes reason=button|timer, now=<unix seconds>,
// orientation=landscape|portrait, etag=<the last ETag>, and optionally
// calendar=today|week, which runs the fetch as if an all-day calendar window
// with that view were scheduled (the frame's config is unchanged). It always answers
// 200 so the page can read its headers; a frame-level 304 is reported in
// X-Emulator-Status with an empty body.
func Handler(s *esp32.Server, frames map[string]*screens.Frame) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /emulator/{name}", func(w http.ResponseWriter, r *http.Request) {
		f, ok := frames[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := page.Execute(w, struct {
			Name string
			W, H int
		}{f.Name, f.Device.Size.X, f.Device.Size.Y}); err != nil {
			slog.Warn("emulator page", "frame", f.Name, "err", err)
		}
	})
	mux.HandleFunc("GET /emulator/{name}/wake", func(w http.ResponseWriter, r *http.Request) {
		f, ok := frames[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		var wake mode.Wake
		switch q.Get("reason") {
		case "button":
			wake = mode.Button
		case "timer":
			wake = mode.Timer
		default:
			http.Error(w, "reason must be button or timer", http.StatusBadRequest)
			return
		}
		sec, err := strconv.ParseInt(q.Get("now"), 10, 64)
		if err != nil {
			http.Error(w, "now must be Unix seconds", http.StatusBadRequest)
			return
		}
		var want *mode.Want
		switch c := q.Get("calendar"); c {
		case "":
		case "today", "week":
			view := mode.Today
			if c == "week" {
				view = mode.Week
			}
			wt := f.Want
			// First, so it wins over an overlapping real window.
			wt.Slots = append([]mode.Slot{{Days: allDays, From: 0, To: 24 * 60, View: view}}, f.Want.Slots...)
			want = &wt
		default:
			http.Error(w, "calendar must be today or week", http.StatusBadRequest)
			return
		}
		hdr := http.Header{}
		if q.Get("battery") == "low" {
			hdr.Set("X-Battery-Percentage", "5")
		}
		resp := s.Serve(r.Context(), f, esp32.Request{
			Wake:        &wake,
			Want:        want,
			Header:      hdr,
			Now:         time.Unix(sec, 0).In(f.Loc),
			IfNoneMatch: q.Get("etag"),
			Portrait:    q.Get("orientation") == "portrait",
		})
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("ETag", resp.ETag)
		h.Set("X-Emulator-Screen", resp.Screen.String())
		h.Set("X-Emulator-Status", strconv.Itoa(resp.Status))
		if !resp.NextWake.IsZero() {
			h.Set("X-Emulator-Next-Wake", strconv.FormatInt(resp.NextWake.Unix(), 10))
		}
		if resp.ConfigPayload != "" {
			h.Set("X-Config-Payload", resp.ConfigPayload)
		}
		if resp.Status == http.StatusOK {
			h.Set("Content-Type", resp.Output.ContentType)
			w.Write(resp.Output.Body)
		}
	})
	return mux
}
