// Package emulator serves a browser page that behaves like a frame: it runs
// the same mode machine as the esp32-photoframe frontend, with a button and a
// simulated clock. LAN use only; no login.
package emulator

import (
	_ "embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"time"

	"github.com/directionless/photo-frame-server/pkg/cron"
	"github.com/directionless/photo-frame-server/pkg/frontend/esp32"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Parse(pageHTML))

//go:embed sequence.html
var sequenceHTML string

var sequencePage = template.Must(template.New("sequence").Parse(sequenceHTML))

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
//
// GET /emulator/{name}/sequence?etag=&orientation= shows the whole pass the
// ETag is in, one thumbnail per screen with the current one outlined (400 if
// the ETag does not decode). Without etag it uses the ETag of the real
// frame's last fetch, and answers 404 if it hasn't fetched since the server
// started. GET /emulator/{name}/sequence/screen takes the
// same plus n=<screen index> and serves that screen's image.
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
			Name      string
			W, H      int
			FrameETag bool
		}{f.Name, f.Device.Size.X, f.Device.Size.Y, s.LastETag(f.Name) != ""}); err != nil {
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
	mux.HandleFunc("GET /emulator/{name}/sequence", func(w http.ResponseWriter, r *http.Request) {
		f, ok := frames[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		etag := r.URL.Query().Get("etag")
		if etag == "" {
			if etag = s.LastETag(f.Name); etag == "" {
				http.Error(w, "no etag given, and the frame hasn't fetched since the server started", http.StatusNotFound)
				return
			}
		}
		st := mode.DecodeETag(etag)
		if !st.Valid {
			http.Error(w, "etag does not decode", http.StatusBadRequest)
			return
		}
		portrait := portraitOf(r.URL.Query(), st)
		orientation := "landscape"
		if portrait {
			orientation = "portrait"
		}
		seq := f.Sequence(r.Context(), st, portrait)
		data := sequenceView{Name: f.Name, Seed: fmt.Sprintf("%08x", seq.Seed), Shown: seq.Shown, Total: seq.Total,
			Current: seq.Current, Start: seq.Start, ETag: etag, Orientation: orientation}
		for i, s := range seq.Screens {
			// Relative to /emulator/{name}/sequence.
			fig := figure{N: i, Src: "sequence/screen?" + url.Values{"etag": {etag}, "orientation": {orientation}, "n": {strconv.Itoa(i)}}.Encode()}
			switch {
			case i < seq.Seen:
				fig.Class = "seen"
			case i == seq.Current:
				fig.Class = "current"
			}
			for _, p := range s.Photos {
				fig.Photos = append(fig.Photos, captionOf(seq.Seed, p))
			}
			data.Figures = append(data.Figures, fig)
		}
		for _, p := range seq.Skipped {
			data.Skipped = append(data.Skipped, captionOf(seq.Seed, p))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := sequencePage.Execute(w, data); err != nil {
			slog.Warn("emulator sequence page", "frame", f.Name, "err", err)
		}
	})
	mux.HandleFunc("GET /emulator/{name}/sequence/screen", func(w http.ResponseWriter, r *http.Request) {
		f, ok := frames[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		st := mode.DecodeETag(q.Get("etag"))
		if !st.Valid {
			http.Error(w, "etag does not decode", http.StatusBadRequest)
			return
		}
		n, err := strconv.Atoi(q.Get("n"))
		if err != nil {
			http.Error(w, "n must be a screen number", http.StatusBadRequest)
			return
		}
		out, err := f.SequenceScreen(r.Context(), st, portraitOf(q, st), n)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", out.ContentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Write(out.Body)
	})
	return mux
}

// sequenceView is what the sequence page shows.
type sequenceView struct {
	Name, Seed, ETag, Orientation string
	Shown, Total, Current         int
	Start                         bool
	Figures                       []figure
	Skipped                       []caption
}

// figure is one screen's thumbnail; Class is seen, current or empty.
type figure struct {
	N      int
	Class  string
	Src    string
	Photos []caption
}

// caption is a photo's name, shortened because names are UUIDs, and its rank.
type caption struct{ Name, Rank string }

func captionOf(seed uint32, p photos.Photo) caption {
	name := path.Base(p.Name)
	if len(name) > 8 {
		name = name[:8]
	}
	return caption{name, fmt.Sprintf("%08x", photos.Rank(seed, p))}
}

// portraitOf is the orientation a sequence request asks for: its orientation
// parameter, or else the one the ETag's pass was ranked for.
func portraitOf(q url.Values, st mode.State) bool {
	if o := q.Get("orientation"); o != "" {
		return o == "portrait"
	}
	return st.Portrait
}
