// Package esp32 serves frames running the esp32-photoframe firmware in URL
// mode, with the X-Rotation-Trigger patch.
package esp32

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/directionless/photo-frame-server/pkg/cron"
	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

// Request is one image fetch from a frame.
type Request struct {
	Wake        *mode.Wake // nil ⇒ from X-Rotation-Trigger
	Want        *mode.Want // nil ⇒ the frame's own; the emulator's calendar toggle
	Header      http.Header
	Now         time.Time
	IfNoneMatch string
	Portrait    bool
}

// Response is what to send back.
type Response struct {
	Status        int // 200 or 304
	Output        screens.Output
	ETag          string
	ConfigPayload string // JSON for X-Config-Payload; "" if no push
	Screen        mode.Mode
	NextWake      time.Time // when the frame will wake next, on the pushed schedule
}

// Server answers frame fetches. It keeps no state: the frame carries it in
// its ETag.
type Server struct{}

// WakeFromHeader reads X-Rotation-Trigger: rotate_button and api (the web
// UI's rotate, or a script) are a press; schedule, a missing header and any
// other value are a timer wake.
func WakeFromHeader(h http.Header) mode.Wake {
	switch h.Get("X-Rotation-Trigger") {
	case "rotate_button", "api":
		return mode.Button
	}
	return mode.Timer
}

// LowBatteryPercent is the battery level, as the frame reports it, below which
// every screen gets the "Battery Low" bar.
const LowBatteryPercent = 10

// Battery reads X-Battery-Percentage: a whole number from 0 to 100. ok is
// false when it is missing or isn't one.
func Battery(h http.Header) (percent int, ok bool) {
	pct, err := strconv.Atoi(strings.TrimSpace(h.Get("X-Battery-Percentage")))
	if err != nil || pct < 0 || pct > 100 {
		return 0, false
	}
	return pct, true
}

// LowBattery reports whether the frame's battery reading is below
// LowBatteryPercent. A missing or unreadable reading is not low.
func LowBattery(h http.Header) bool {
	pct, ok := Battery(h)
	return ok && pct < LowBatteryPercent
}

// Serve runs one fetch through the mode machine and renders the result.
func (s *Server) Serve(ctx context.Context, f *screens.Frame, r Request) Response {
	start := time.Now()
	prev := mode.DecodeETag(r.IfNoneMatch)
	wake := WakeFromHeader(r.Header)
	if r.Wake != nil {
		wake = *r.Wake
	}
	want := f.Want
	if r.Want != nil {
		want = *r.Want
	}
	d := mode.Step(prev, wake, r.Now, want)
	out, st := screens.Render(ctx, f, d.State, r.Now, r.Portrait, LowBattery(r.Header))
	st.Content = out.Content
	resp := Response{
		Status: http.StatusOK,
		Output: out,
		ETag:   mode.EncodeETag(st),
		Screen: st.Mode,
	}
	desired := mode.Desired(st, want, r.Now)
	if sched, err := cron.Parse(desired.RotateCron); err == nil {
		resp.NextWake = sched.Next(r.Now.In(f.Loc))
	}
	if d.Push != nil {
		b, _ := json.Marshal(struct {
			Config *mode.Push `json:"config"`
		}{d.Push})
		resp.ConfigPayload = string(b)
	}
	if wake == mode.Timer && d.Push == nil && resp.ETag == r.IfNoneMatch {
		resp.Status = http.StatusNotModified
		resp.Output.Body = nil
	}
	metrics.FrameRequestSeconds.WithLabelValues(f.Name, resp.Screen.String()).Observe(time.Since(start).Seconds())
	return resp
}
