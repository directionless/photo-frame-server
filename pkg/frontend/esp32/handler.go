package esp32

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

// TokenHeader carries the frame's shared secret, set as the custom HTTP
// header in the frame's settings.
const TokenHeader = "X-Frame-Token"

// Handler serves GET /frame/{name}.
func Handler(s *Server, frames map[string]*screens.Frame, tokens map[string]string) http.Handler {
	var warned sync.Map // frame name → size mismatch already logged
	mux := http.NewServeMux()
	mux.HandleFunc("GET /frame/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		f, ok := frames[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(TokenHeader)), []byte(tokens[name])) != 1 {
			http.Error(w, "bad or missing "+TokenHeader, http.StatusUnauthorized)
			return
		}
		checkSize(r, f, &warned)
		wake := WakeFromHeader(r.Header)
		resp := s.Serve(r.Context(), f, Request{
			Wake:        &wake,
			Header:      r.Header,
			Now:         time.Now(),
			IfNoneMatch: r.Header.Get("If-None-Match"),
			Portrait:    r.Header.Get("X-Display-Orientation") == "portrait",
		})
		h := w.Header()
		h.Set("ETag", resp.ETag)
		h.Set("Cache-Control", "no-store")
		metrics.Wakes.WithLabelValues(name, wake.String()).Inc()
		metrics.Activity(metrics.Serve)
		slog.Info("frame fetch", "frame", name, "wake", wake, "screen", resp.Screen,
			"status", resp.Status, "push", resp.ConfigPayload != "", "next_wake", resp.NextWake)
		if resp.Status == http.StatusNotModified {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		h.Set("Content-Type", resp.Output.ContentType)
		h.Set("Content-Length", strconv.Itoa(len(resp.Output.Body)))
		if resp.ConfigPayload != "" {
			h.Set("X-Config-Payload", resp.ConfigPayload)
		}
		w.Write(resp.Output.Body)
	})
	return mux
}

// checkSize logs once per frame if the frame reports a panel size that is not
// its configured device's.
func checkSize(r *http.Request, f *screens.Frame, warned *sync.Map) {
	wStr, hStr := r.Header.Get("X-Display-Width"), r.Header.Get("X-Display-Height")
	if wStr == "" || hStr == "" {
		return
	}
	w, err1 := strconv.Atoi(wStr)
	h, err2 := strconv.Atoi(hStr)
	if err1 != nil || err2 != nil {
		return
	}
	sz := f.Device.Size
	if (w == sz.X && h == sz.Y) || (w == sz.Y && h == sz.X) {
		return
	}
	if _, done := warned.LoadOrStore(f.Name, true); !done {
		slog.Warn("frame reports a different panel size than its device", "frame", f.Name,
			"device", f.Device.Name, "reported", wStr+"x"+hStr)
	}
}
