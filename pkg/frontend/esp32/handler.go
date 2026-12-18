package esp32

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

// bearerToken returns the token from an "Authorization: Bearer <token>"
// header, which esp32-photoframe sends when its access token is set. The
// scheme is case-insensitive (RFC 7235).
func bearerToken(h http.Header) string {
	scheme, tok, ok := strings.Cut(h.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(tok)
}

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
		if tok := bearerToken(r.Header); tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(tokens[name])) != 1 {
			http.Error(w, "bad or missing access token", http.StatusUnauthorized)
			return
		}
		start := time.Now()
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
		metrics.WakeSeconds.WithLabelValues(name).Observe(time.Since(start).Seconds())
		if pct, ok := Battery(r.Header); ok {
			metrics.Battery(name, pct, pct < LowBatteryPercent)
		}
		metrics.Activity(metrics.Serve)
		prev := mode.DecodeETag(r.Header.Get("If-None-Match"))
		if slog.Default().Enabled(r.Context(), slog.LevelDebug) {
			slog.Debug("frame state", "frame", name, "prev", prev,
				"next", mode.DecodeETag(resp.ETag), "config_payload", resp.ConfigPayload)
		}
		// from is what the frame showed when it woke, to what it shows now.
		slog.Info("frame fetch", "frame", name, "wake", wake, "from", fromScreen(prev), "to", resp.Screen,
			"status", resp.Status, "push", resp.ConfigPayload != "", "next_wake", resp.NextWake,
			"took", time.Since(start).Round(time.Millisecond))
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

// fromScreen names the screen the frame showed before this fetch, from its
// ETag: "none" when it sent none, or one this server can't read.
func fromScreen(prev mode.State) string {
	if !prev.Valid {
		return "none"
	}
	return prev.Mode.String()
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
