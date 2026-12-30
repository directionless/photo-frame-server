package esp32

import (
	"crypto/subtle"
	"fmt"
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
	sent := newAnswers()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /frame/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		f, ok := frames[name]
		if !ok {
			logRejected(r, name, http.StatusNotFound, "unknown frame")
			http.NotFound(w, r)
			return
		}
		if tok := bearerToken(r.Header); tok == "" {
			logRejected(r, name, http.StatusUnauthorized, "no token")
			http.Error(w, "bad or missing access token", http.StatusUnauthorized)
			return
		} else if subtle.ConstantTimeCompare([]byte(tok), []byte(tokens[name])) != 1 {
			logRejected(r, name, http.StatusUnauthorized, "wrong token")
			http.Error(w, "bad or missing access token", http.StatusUnauthorized)
			return
		}
		start := time.Now()
		checkSize(r, f, &warned)
		wake := WakeFromHeader(r.Header)
		ifNoneMatch := r.Header.Get("If-None-Match")
		lost, _ := sent.lost(name, ifNoneMatch)
		resp := s.Serve(r.Context(), f, Request{
			Wake:        &wake,
			Header:      r.Header,
			Now:         time.Now(),
			IfNoneMatch: ifNoneMatch,
			Portrait:    r.Header.Get("X-Display-Orientation") == "portrait",
		})
		h := w.Header()
		h.Set("ETag", resp.ETag)
		h.Set("Cache-Control", "no-store")
		s.RecordETag(name, resp.ETag)
		metrics.Wakes.WithLabelValues(name, wake.String()).Inc()
		if pct, ok := Battery(r.Header); ok {
			metrics.Battery(name, pct, pct < LowBatteryPercent)
		}
		metrics.Activity(metrics.Serve)
		if lost > 0 {
			metrics.LostAnswers.WithLabelValues(name).Add(float64(lost))
		}
		prev, next := mode.DecodeETag(ifNoneMatch), mode.DecodeETag(resp.ETag)
		if slog.Default().Enabled(r.Context(), slog.LevelDebug) {
			slog.Debug("frame state", "frame", name, "prev", prev,
				"next", next, "config_payload", resp.ConfigPayload)
		}
		// Logged once the answer is sent: sent is the body bytes the kernel
		// took, and err says the frame went away mid-send. A frame that drops
		// after the kernel has buffered the whole body still logs as sent.
		var n int
		var err error
		if resp.Status == http.StatusNotModified {
			w.WriteHeader(http.StatusNotModified)
		} else {
			// Remembered even if the send fails: the frame then comes back
			// with its older ETag, and the answer counts as lost.
			sent.sent(name, resp.ETag)
			h.Set("Content-Type", resp.Output.ContentType)
			h.Set("Content-Length", strconv.Itoa(len(resp.Output.Body)))
			if resp.ConfigPayload != "" {
				h.Set("X-Config-Payload", resp.ConfigPayload)
			}
			n, err = w.Write(resp.Output.Body)
		}
		// from is what the frame showed when it woke, to what it shows now;
		// seed is the shuffle pass it is in, so a change of pass shows; etag
		// is the answer's, for the emulator's sequence page.
		level := slog.LevelInfo
		attrs := []any{"frame", name, "wake", wake, "from", fromScreen(prev), "to", resp.Screen,
			"seed", fmt.Sprintf("%08x", next.Seed), "etag", resp.ETag,
			"status", resp.Status, "push", resp.ConfigPayload != "", "next_wake", resp.NextWake,
			"sent", n, "took", time.Since(start).Round(time.Millisecond)}
		attrs = append(attrs, frameReport(r.Header)...)
		if err != nil {
			level = slog.LevelWarn
			attrs = append(attrs, "err", err)
		}
		// The frame never showed the last lost answers: see answers.
		if lost > 0 {
			level = slog.LevelWarn
			attrs = append(attrs, "lost_answers", lost)
		}
		slog.Log(r.Context(), level, "frame fetch", attrs...)
	})
	return mux
}

// logRejected logs a fetch turned away before it reached the mode machine: a
// frame with a stale token after a secret rotation shows up here. The token
// itself is never logged.
func logRejected(r *http.Request, name string, status int, reason string) {
	attrs := append([]any{"frame", name, "status", status, "reason", reason}, frameReport(r.Header)...)
	slog.Warn("frame fetch rejected", attrs...)
}

// frameReport is what the frame says about itself, for its log lines: its
// battery and firmware version, each left out when the frame didn't send it.
func frameReport(h http.Header) []any {
	var attrs []any
	if pct, ok := Battery(h); ok {
		attrs = append(attrs, "battery", pct)
	}
	if v := h.Get("X-Firmware-Version"); v != "" {
		attrs = append(attrs, "firmware", v)
	}
	return attrs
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
