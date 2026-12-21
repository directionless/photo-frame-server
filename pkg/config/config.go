// Package config loads the server's YAML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/directionless/photo-frame-server/pkg/cron"
	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/tz"
)

// FrameType values.
const TypeESP32PhotoFrame = "esp32-photoframe"

// MaxPhotoRules leaves two rotate_cron rules for the server-chosen next wake
// and the spare after it (see mode.Desired).
const MaxPhotoRules = cron.MaxRules - 2

var frameName = regexp.MustCompile(`^[a-z0-9-]+$`)

// Config is the whole configuration file.
type Config struct {
	Listen   string           `yaml:"listen"`
	Emulator bool             `yaml:"emulator"`
	Frames   map[string]Frame `yaml:"frames"`

	// PhotoCacheDir holds finished images, shared by all frames; empty
	// means no cache.
	PhotoCacheDir string `yaml:"photo_cache_dir"`
	// PhotoCacheMaxMB bounds that cache. 0 means 500 after Load.
	PhotoCacheMaxMB int `yaml:"photo_cache_max_mb"`

	secretsDir string            // where refs are read from
	refs       map[string]string // ref name -> value read at Load
}

// DefaultPhotoCacheMaxMB is the photo cache size when none is configured.
const DefaultPhotoCacheMaxMB = 500

// The two styles of public iCloud shared-album link. Albums shared before
// late 2026 have the first; newer ones the second, served by another API.
const (
	iCloudPrefix       = "https://www.icloud.com/sharedalbum/#"
	iCloudSharedPrefix = "https://photos.icloud.com/shared/album/"
)

var iCloudToken = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// PhotoSource is one entry of a frame's photos list: exactly one of
// Directory or ICloud is set.
type PhotoSource struct {
	Directory string `yaml:"directory"`
	ICloud    Secret `yaml:"icloud"`

	token  string // set by validation
	shared bool   // set by validation: the link is the newer style
}

// ICloudToken is the album's token in the iCloud link: the part after "#",
// or the last path element of a newer-style link. It is a secret.
func (p PhotoSource) ICloudToken() string { return p.token }

// ICloudShared reports whether the iCloud link is the newer style
// (https://photos.icloud.com/shared/album/<token>).
func (p PhotoSource) ICloudShared() bool { return p.shared }

func (p *PhotoSource) validate() error {
	switch {
	case p.Directory == "" && p.ICloud.Value == "":
		return errors.New("needs a directory or an icloud link")
	case p.Directory != "" && p.ICloud.Value != "":
		return errors.New("has both directory and icloud; use one entry for each")
	case p.Directory != "":
		return nil
	}
	// Never put the link or its token in an error: it is a secret.
	tok, ok := strings.CutPrefix(p.ICloud.Value, iCloudPrefix)
	shared := false
	if !ok {
		tok, ok = strings.CutPrefix(p.ICloud.Value, iCloudSharedPrefix)
		tok, shared = strings.TrimSuffix(tok, "/"), true
	}
	if !ok {
		return fmt.Errorf("icloud must be a public shared-album link starting %s or %s", iCloudPrefix, iCloudSharedPrefix)
	}
	if !iCloudToken.MatchString(tok) {
		return errors.New("icloud link has a malformed album token")
	}
	p.token, p.shared = tok, shared
	return nil
}

// CalendarSlot is one calendar_schedule entry: a time window on some days of
// the week when the frame shows the calendar without a button press.
type CalendarSlot struct {
	Days string `yaml:"days"` // cron day-of-week field; 0 and 7 are Sunday
	From string `yaml:"from"` // HH:MM local time
	To   string `yaml:"to"`   // HH:MM local time, exclusive
	View string `yaml:"view"` // today or week
}

var hhmm = regexp.MustCompile(`^\d\d:\d\d$`)

// minutes parses HH:MM, 00:00 to 23:59, as minutes after midnight.
func minutes(s string) (int, error) {
	var h, m int
	if hhmm.MatchString(s) {
		h, m = int(s[0]-'0')*10+int(s[1]-'0'), int(s[3]-'0')*10+int(s[4]-'0')
	}
	if !hhmm.MatchString(s) || h > 23 || m > 59 {
		return 0, fmt.Errorf("%q must be HH:MM between 00:00 and 23:59", s)
	}
	return h*60 + m, nil
}

func (c CalendarSlot) parse() (mode.Slot, error) {
	days, err := cron.ParseDays(c.Days)
	if err != nil {
		return mode.Slot{}, fmt.Errorf("days: %w", err)
	}
	from, err := minutes(c.From)
	if err != nil {
		return mode.Slot{}, fmt.Errorf("from %w", err)
	}
	to, err := minutes(c.To)
	if err != nil {
		return mode.Slot{}, fmt.Errorf("to %w", err)
	}
	if from >= to {
		return mode.Slot{}, fmt.Errorf("from %s must be earlier than to %s", c.From, c.To)
	}
	var view mode.Mode
	switch c.View {
	case "today":
		view = mode.Today
	case "week":
		view = mode.Week
	default:
		return mode.Slot{}, fmt.Errorf("view %q must be today or week", c.View)
	}
	return mode.Slot{Days: days, From: from, To: to, View: view}, nil
}

// Frame is one frame's configuration.
type Frame struct {
	Type          string        `yaml:"type"`
	Device        string        `yaml:"device"`
	Token         Secret        `yaml:"token"`
	Timezone      string        `yaml:"timezone"`
	PhotoSchedule []string      `yaml:"photo_schedule"`
	Photos        []PhotoSource `yaml:"photos"`
	Calendars     []Secret      `yaml:"calendars"`
	Chyron        bool          `yaml:"chyron"` // draw each photo's date and place on it
	Misfit        string        `yaml:"misfit"` // crop, skip or pair: what to do with photos shaped for the other orientation

	// CalendarSchedule is when the frame shows the calendar on its own.
	CalendarSchedule []CalendarSlot `yaml:"calendar_schedule"`

	loc        *time.Location
	posix      string
	slots      []mode.Slot
	misfitMode photos.Misfit
}

// CalendarURLs is Calendars' values, in order.
func (f Frame) CalendarURLs() []string {
	urls := make([]string, len(f.Calendars))
	for i, c := range f.Calendars {
		urls[i] = c.Value
	}
	return urls
}

// Slots is CalendarSchedule, parsed. Set by Load.
func (f Frame) Slots() []mode.Slot { return f.slots }

// MisfitMode is Misfit, parsed. Set by Load.
func (f Frame) MisfitMode() photos.Misfit { return f.misfitMode }

// CycleAdvances is whether pressing through the button cycle (week → photo)
// moves on to the next photo. It follows the firmware: esp32-photoframe has
// a single button, so that press is the only way to skip a photo.
func (f Frame) CycleAdvances() bool { return f.Type == TypeESP32PhotoFrame }

// Location is the frame's time zone. Set by Load.
func (f Frame) Location() *time.Location { return f.loc }

// POSIXTimezone is the frame's time zone as a POSIX TZ rule. Set by Load.
func (f Frame) POSIXTimezone() string { return f.posix }

// Load reads, decodes and validates the config file at path. Secret refs,
// {secret: NAME}, are read from files in secretsDir, which may be empty for a
// config without refs.
func Load(path, secretsDir string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	c := Config{secretsDir: secretsDir}
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	if c.Listen == "" {
		c.Listen = ":8080"
	}
	if c.PhotoCacheMaxMB < 0 {
		return nil, fmt.Errorf("config %s: photo_cache_max_mb must not be negative", path)
	}
	if c.PhotoCacheMaxMB == 0 {
		c.PhotoCacheMaxMB = DefaultPhotoCacheMaxMB
	}
	if len(c.Frames) == 0 {
		return nil, fmt.Errorf("config %s: no frames", path)
	}
	names := make([]string, 0, len(c.Frames))
	for n := range c.Frames {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f := c.Frames[n]
		if err := c.resolveFrame(n, &f); err != nil {
			return nil, fmt.Errorf("config %s: %w", path, err)
		}
		if err := f.validate(n); err != nil {
			return nil, fmt.Errorf("config %s: frames.%s: %w", path, n, err)
		}
		c.Frames[n] = f
	}
	return &c, nil
}

func (f *Frame) validate(name string) error {
	if !frameName.MatchString(name) {
		return fmt.Errorf("frame name %q must match %s", name, frameName)
	}
	if f.Type != TypeESP32PhotoFrame {
		return fmt.Errorf("type %q: only %q is supported", f.Type, TypeESP32PhotoFrame)
	}
	if _, ok := device.Lookup(f.Device); !ok {
		return fmt.Errorf("device %q is unknown", f.Device)
	}
	if f.Token.Value == "" {
		return errors.New("token is required")
	}
	if f.Timezone == "" {
		return errors.New("timezone is required")
	}
	loc, err := time.LoadLocation(f.Timezone)
	if err != nil {
		return fmt.Errorf("timezone %q: %w", f.Timezone, err)
	}
	posix, err := tz.POSIX(f.Timezone)
	if err != nil {
		return fmt.Errorf("timezone %q: %w", f.Timezone, err)
	}
	f.loc, f.posix = loc, posix
	if len(f.PhotoSchedule) == 0 {
		return errors.New("photo_schedule is required")
	}
	if len(f.PhotoSchedule) > MaxPhotoRules {
		return fmt.Errorf("photo_schedule has %d rules, at most %d allowed", len(f.PhotoSchedule), MaxPhotoRules)
	}
	if _, err := cron.Parse(f.PhotoSchedule); err != nil {
		return fmt.Errorf("photo_schedule: %w", err)
	}
	if len(f.Photos) == 0 {
		return errors.New("photos is required: a list of directory or icloud entries")
	}
	for i := range f.Photos {
		if err := f.Photos[i].validate(); err != nil {
			return fmt.Errorf("photos[%d]: %w", i, err)
		}
	}
	for i, c := range f.Calendars {
		if err := validateCalendarURL(c.Value); err != nil {
			return fmt.Errorf("calendars[%d]: %w", i, err)
		}
	}
	if f.misfitMode, err = photos.ParseMisfit(f.Misfit); err != nil {
		return err
	}
	return f.validateSlots()
}

// validateCalendarURL checks that a calendars entry is an http(s) URL and,
// for Google Calendar, the iCal address rather than a web page for people
// (an embed or calendar-view link), which the server can't read. Never put
// the URL in an error: it is a secret.
func validateCalendarURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http or https URL to an iCal (.ics) feed")
	}
	if u.Hostname() == "calendar.google.com" && !strings.HasPrefix(u.Path, "/calendar/ical/") {
		return errors.New("is a Google Calendar web page, not its iCal feed; " +
			"use the calendar's Settings > Integrate calendar > Secret address in iCal format")
	}
	return nil
}

func (f *Frame) validateSlots() error {
	slots := make([]mode.Slot, len(f.CalendarSchedule))
	for i, c := range f.CalendarSchedule {
		sl, err := c.parse()
		if err != nil {
			return fmt.Errorf("calendar_schedule[%d]: %w", i, err)
		}
		for j, o := range slots[:i] {
			if sl.Days&o.Days != 0 && sl.From < o.To && o.From < sl.To {
				return fmt.Errorf("calendar_schedule[%d] and calendar_schedule[%d] overlap", j, i)
			}
		}
		slots[i] = sl
	}
	f.slots = slots
	return nil
}
