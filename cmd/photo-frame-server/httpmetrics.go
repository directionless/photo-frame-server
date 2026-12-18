package main

import (
	"net/http"
	"strconv"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

// instrument times every request mux answers in
// photo_frame_server_http_request_duration_seconds, by the route pattern that matched
// (never the path, which holds frame names), method and status code. A
// frontend's own mux sets the pattern again, so the innermost one counts:
// "GET /frame/{name}", not "/frame/". Requests no route matched count under
// handler "none".
func instrument(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		mux.ServeHTTP(rec, r) // sets r.Pattern on this same request
		handler := r.Pattern
		if handler == "" {
			handler = "none"
		}
		metrics.HTTPRequestDuration.WithLabelValues(handler, method(r.Method), strconv.Itoa(rec.code)).Observe(time.Since(start).Seconds())
	})
}

// method bounds the method label: a client can send any string.
func method(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost:
		return m
	}
	return "other"
}

// statusRecorder remembers the status code a handler wrote.
type statusRecorder struct {
	http.ResponseWriter
	code  int
	wrote bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wrote {
		s.code, s.wrote = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wrote = true
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
