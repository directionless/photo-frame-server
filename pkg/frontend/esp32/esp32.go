// Package esp32 serves frames running the esp32-photoframe firmware in URL
// mode, with the X-Rotation-Trigger patch.
package esp32

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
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

// Server answers frame fetches. The frame carries its state in its ETag;
// the server only remembers, in memory, the ETag of each frame's last fetch,
// so the emulator can show a real frame's pass. A restart forgets them.
// The zero Server is ready to use.
type Server struct {
	last sync.Map // frame name → ETag of its last fetch's answer
}

// RecordETag remembers etag as the answer to frame's latest fetch.
func (s *Server) RecordETag(frame, etag string) { s.last.Store(frame, etag) }

// LastETag is the ETag of frame's latest fetch, or "" if it hasn't fetched
// since the server started.
func (s *Server) LastETag(frame string) string {
	if v, ok := s.last.Load(frame); ok {
		return v.(string)
	}
	return ""
}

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
		resp.ConfigPayload = configPayload(d.Push, r.Header)
	}
	if wake == mode.Timer && d.Push == nil && resp.ETag == r.IfNoneMatch {
		resp.Status = http.StatusNotModified
		resp.Output.Body = nil
	}
	metrics.FrameRequestSeconds.WithLabelValues(f.Name, resp.Screen.String()).Observe(time.Since(start).Seconds())
	return resp
}

// schedule is one entry of rotate_schedules. The frame matches it by ID and
// keeps every field a push leaves out (URL, token, manage_config).
type schedule struct {
	ID   string   `json:"id"`
	Cron []string `json:"cron"`
}

// configPayload is the X-Config-Payload for p, in the form the frame takes.
// A frame sending X-Config-Format 2 or later keeps its schedules in
// rotate_schedules and refuses a pushed rotate_cron, so it gets its rules as
// the schedule named by X-Rotation-Schedule, the one it fetched for. That
// replaces the frame's list with this one schedule. Without a valid id the
// rules are left out: an unknown id would make a new schedule from defaults.
// Older firmware gets rotate_cron.
func configPayload(p *mode.Push, h http.Header) string {
	type v2 struct {
		AutoRotate bool       `json:"auto_rotate"`
		Timezone   string     `json:"timezone"`
		Schedules  []schedule `json:"rotate_schedules,omitempty"`
	}
	var config any = p
	if f, err := strconv.Atoi(strings.TrimSpace(h.Get("X-Config-Format"))); err == nil && f >= 2 {
		c := v2{AutoRotate: p.AutoRotate, Timezone: p.Timezone}
		if id := h.Get("X-Rotation-Schedule"); scheduleID(id) {
			c.Schedules = []schedule{{ID: id, Cron: p.RotateCron}}
		}
		config = c
	}
	b, _ := json.Marshal(struct { // strings and bools: cannot fail
		Config any `json:"config"`
	}{config})
	return string(b)
}

// scheduleID reports whether id is a schedule id as the firmware makes them:
// 8 lowercase hex digits.
func scheduleID(id string) bool {
	if len(id) != 8 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
