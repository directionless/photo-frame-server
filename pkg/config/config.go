// Package config loads the server's YAML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/directionless/photo-frame-server/pkg/cron"
	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/tz"
)

// FrameType values.
const TypeESP32PhotoFrame = "esp32-photoframe"

// MaxPhotoRules leaves one rotate_cron slot for the calendar timeout rule.
const MaxPhotoRules = cron.MaxRules - 1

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
}

// DefaultPhotoCacheMaxMB is the photo cache size when none is configured.
const DefaultPhotoCacheMaxMB = 500

const iCloudPrefix = "https://www.icloud.com/sharedalbum/#"

var iCloudToken = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// PhotoSource is one entry of a frame's photos list: exactly one of
// Directory or ICloud is set.
type PhotoSource struct {
	Directory string `yaml:"directory"`
	ICloud    string `yaml:"icloud"`

	token string // set by validation
}

// ICloudToken is the part of the iCloud link after "#". It is a secret.
func (p PhotoSource) ICloudToken() string { return p.token }

func (p *PhotoSource) validate() error {
	switch {
	case p.Directory == "" && p.ICloud == "":
		return errors.New("needs a directory or an icloud link")
	case p.Directory != "" && p.ICloud != "":
		return errors.New("has both directory and icloud; use one entry for each")
	case p.Directory != "":
		return nil
	}
	// Never put the link or its token in an error: it is a secret.
	tok, ok := strings.CutPrefix(p.ICloud, iCloudPrefix)
	if !ok {
		return fmt.Errorf("icloud must be a public shared-album link starting %s", iCloudPrefix)
	}
	if !iCloudToken.MatchString(tok) {
		return errors.New("icloud link has a malformed album token after #")
	}
	p.token = tok
	return nil
}

// Frame is one frame's configuration.
type Frame struct {
	Type          string        `yaml:"type"`
	Device        string        `yaml:"device"`
	Token         string        `yaml:"token"`
	Timezone      string        `yaml:"timezone"`
	PhotoSchedule []string      `yaml:"photo_schedule"`
	Photos        []PhotoSource `yaml:"photos"`
	Calendars     []string      `yaml:"calendars"`
	Chyron        bool          `yaml:"chyron"` // draw each photo's date and place on it

	loc   *time.Location
	posix string
}

// Location is the frame's time zone. Set by Load.
func (f Frame) Location() *time.Location { return f.loc }

// POSIXTimezone is the frame's time zone as a POSIX TZ rule. Set by Load.
func (f Frame) POSIXTimezone() string { return f.posix }

// Load reads, decodes and validates the config file at path.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Config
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
	if f.Token == "" {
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
	return nil
}
