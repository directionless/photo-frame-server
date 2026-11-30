# Frame Server Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A small Go server that gives esp32-photoframe frames a photo/today/week mode cycle driven by the frame's one button, plus a browser emulator of the same behavior.

**Architecture:** A pure mode machine (state, including the frame's place in the photo shuffle, carried in a checksummed ETag) sits between frontends (esp32-photoframe HTTP, emulator) and screens (photo JPEG, today/week BMP drawn natively in Go). Backends are a photo folder and ICS feeds, configured per frame in one YAML file. No database, no persistent state.

**Tech Stack:** Go 1.27, stdlib `net/http`, `golang.org/x/image` (opentype, gofont, draw), `go.yaml.in/yaml/v3`, `github.com/emersion/go-ical` (+ `github.com/teambition/rrule-go`), `github.com/prometheus/client_golang`. GoReleaser + GitHub Actions, Helm.

**Spec:** `docs/superpowers/specs/2026-11-29-frame-server-design.md`

## Global Constraints

- The repo is the server. Module `github.com/directionless/photo-frame-server` at the repo root; binary `cmd/photo-frame-server`; packages under `pkg/`. Image `ghcr.io/directionless/photo-frame-server`.
- Dependencies: only the five modules above (plus what they pull in). Anything else needs the owner's OK. Pin versions; never `go get -u ./...`. Commit `go.mod` and `go.sum`.
- `CGO_ENABLED=0`. No Node, no headless browser.
- Hardware comes from a device table in `pkg/device`, selected by `frames.<name>.device`. v1 has one entry: `reterminal-e1002` = native 800×480, Spectra6. Portrait = native size with width and height swapped.
- Spectra-6 palette, exact RGB: black (0,0,0), white (255,255,255), yellow (255,255,0), red (255,0,0), blue (0,0,255), green (0,255,0). Mono palette: black, white.
- Calendar screens: no anti-aliasing; every pixel is a palette color; served as 24-bit bottom-up BMP, `Content-Type: image/bmp`, always in native 800×480 orientation.
- Photos: JPEG out, `Content-Type: image/jpeg`; the frame dithers.
- Mode cycle on button: photo → today → week → photo. Timeout: 5 minutes after the last press.
- ETag ≤ 128 bytes, quoted, version prefix + CRC32 (not signed). Carries mode, timeout, pushed-config hash, shuffle seed, photo position, file-list hash and a content hash. Unknown/invalid ETag ⇒ start in photo mode.
- `rotate_cron`: 1–7 rules of `minute hour day-of-week`. Normal schedule ≤ 6 rules (room for the timeout rule).
- Wake detection: header `X-Rotation-Trigger` (owner's firmware patch, aitjcize/esp32-photoframe#171). `rotate_button` and `api` ⇒ Button; `schedule`, missing or any other value ⇒ Timer. No timing heuristics.
- Config push: `X-Config-Payload: {"config":{"auto_rotate":true,"timezone":"<POSIX>","rotate_cron":[…]}}`, only when it differs from what the ETag says was last pushed. `timezone` is the frame's IANA zone converted to POSIX from the TZif footer (e.g. `America/New_York` → `EST5EDT,M3.2.0,M11.1.0`).
- Frame auth header: `X-Frame-Token` (hardcoded name), constant-time compare against `frames.<name>.token`.
- Never rely on the URL scheme; build any absolute URL from the request (`X-Forwarded-Proto`, `Host`).
- Metrics always on (no config switch), per the service-metrics skill: `service_build_info`, `service_last_activity_timestamp_seconds{activity}` with activities `serve`, `calendar_fetch`, `photo_list`; default Go and process collectors. Service-specific metrics prefixed `photo_frame_server_`.
- Logging: `log/slog`. Never log ICS URLs, tokens or the ETag key.

## Review Focus

1. **Empty, missing or unreadable photo folder** → the frame gets a rendered "No photos in <source name>" BMP (200), not a 5xx (a 5xx arms the firmware's backoff). Tested in Task 8.
2. **Junk files in the folder** (`.DS_Store`, AppleDouble `._x.jpg`, `.heic`, a truncated JPEG) → skipped by listing, and a decode failure at serve time falls back to the next photo in the permutation. Tested in Task 7.
3. **ICS feed down or malformed** → stale cache if any; with no cache, the calendar screen still renders with a "Calendar unavailable" line and the mode cycle still advances. Tested in Tasks 6 and 8.
4. **ETag from elsewhere** (old format, corrupted, a string the firmware kept from a different server) → treated as no state: photo mode, normal schedule pushed, no error. Tested in Task 3.
5. **A day that doesn't fit** (more events than lines, very long titles, multi-day and all-day events crossing midnight, events on a DST changeover day) → titles truncated with "…", overflow shown as "+N more", multi-day events appear on every day they cover. Tested in Task 5.

---

## File Structure

```
.pre-commit-config.yaml               go hooks (go-projects skill)
go.mod, go.sum
config.example.yaml                   placeholder values only
cmd/photo-frame-server/main.go        flags, wiring, HTTP mux, metrics, healthz
pkg/config/config.go                  Config types, Load, validation
pkg/device/device.go                  device table: size + palette
pkg/cron/cron.go                      3-field cron: Parse, Next, TimeoutRule
pkg/tz/tz.go                          IANA zone → POSIX TZ string (TZif footer)
pkg/mode/mode.go                      Mode, Wake, State, Step
pkg/mode/etag.go                      ETag encode/decode (CRC32)
pkg/render/palette.go                 Palette, Spectra6, Mono
pkg/render/text.go                    non-AA text drawing, faces
pkg/render/bmp.go                     EncodeBMP24, ToNative
pkg/render/today.go, week.go          calendar screens
pkg/render/message.go                 single-message screen (errors, empty folder)
pkg/calendar/event.go, ics.go         Event type; ICS fetch, cache, expansion
pkg/photos/folder.go                  listing + shuffle pick
pkg/photos/image.go, exif.go          decode, EXIF orientation, fit, JPEG
pkg/screens/screens.go                mode screen → bytes (shared by frontends)
pkg/frontend/esp32/esp32.go, handler.go
pkg/frontend/emulator/emulator.go + page.html (embedded)
pkg/metrics/metrics.go
Dockerfile, .goreleaser.yaml
deploy/helm/photo-frame-server/       chart
.github/workflows/test.yml, release.yml
```

---

### Task 1: Module and cron rules

**Files:**
- Create: `go.mod`, `pkg/cron/cron.go`, `pkg/cron/cron_test.go`

**Interfaces:**
- Produces:
  ```go
  type Schedule struct{ /* parsed rules */ }
  func Parse(rules []string) (Schedule, error)            // 1–7 rules
  func (s Schedule) Next(t time.Time) time.Time           // first match strictly after t (minute resolution)
  func TimeoutRule(t time.Time) string                    // "M H *" for t's minute, in t's location
  ```
  Field syntax per firmware: `*`, `a`, `a-b`, `*/n`, `a-b/n`, comma lists; minute 0–59, hour 0–23, dow 0–7 (0 and 7 = Sunday). Times are evaluated in the `time.Location` of the argument.

- [ ] **Step 0: Init module** — `go mod init github.com/directionless/photo-frame-server`.
- [ ] **Step 1: Write failing tests:**
  - `TestParse`: accepts `"0 * *"`, `"*/30 8-22 1-5"`, `"0 10 0,6"`, `"0 7 5-7"`; rejects `"60 * *"`, `"* 24 *"`, `"* * 8"`, `"* *"`, `""`, and 8 rules.
  - `TestNext`: `"0 * *"` from 14:05 → 15:00; `"0 7 *"` from 07:00 → next day 07:00; `"0 10 0,6"` from Fri 12:00 → Sat 10:00; dow 7 == Sunday.
  - `TestDST`: in `America/New_York`, `"30 2 *"` on 2026-03-08 (spring forward) — `Next` from 2026-03-08 00:00 skips to 2026-03-09 02:30; hourly `Next` from 01:30 EDT on 2026-11-01 → 01:00 EST (the repeated hour).
  - `TestTimeoutRule`: 2026-11-29 14:37:12 → `"37 14 *"`.
- [ ] **Step 2: Run** `go test ./pkg/cron/` — FAIL.
- [ ] **Step 3: Implement.** Represent each field as a 64-bit mask. `Next` steps minute by minute in absolute time (`t.Truncate(time.Minute)` then +1 min), converting to the location for matching — this handles DST without special cases; bound the scan at 8 days.
- [ ] **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** — `git add go.mod pkg/cron && git commit -m "module, cron rule parsing"`.

### Task 2: Config and pre-commit

**Files:**
- Create: `pkg/tz/tz.go`, `pkg/tz/tz_test.go`, `pkg/render/palette.go`, `pkg/device/device.go`, `pkg/config/config.go`, `pkg/config/config_test.go`, `config.example.yaml`, `.pre-commit-config.yaml`

**Interfaces:**
- Consumes: `cron.Parse` (Task 1).
- Produces:
  ```go
  type Config struct {
      Listen   string           `yaml:"listen"`   // default ":8080"
      Emulator bool             `yaml:"emulator"`
      Frames   map[string]Frame `yaml:"frames"`
  }
  type Frame struct {
      Type      string   `yaml:"type"`      // only "esp32-photoframe"
      Device    string   `yaml:"device"`    // key into device table, e.g. "reterminal-e1002"
      Token     string   `yaml:"token"`
      Timezone  string   `yaml:"timezone"`  // IANA; must match the frame's own setting
      PhotoSchedule []string `yaml:"photo_schedule"` // 1–6 cron rules: when the photo changes
      Photos    string   `yaml:"photos"`    // folder path
      Calendars []string `yaml:"calendars"` // ICS URLs; may be empty
  }
  func (f Frame) Location() *time.Location // set by Load from Timezone; never nil after Load
  func (f Frame) POSIXTimezone() string     // set by Load via tz.POSIX
  func Load(path string) (*Config, error)

  // package device
  type Device struct { Name string; Size image.Point; Palette render.Palette } // Size = native landscape
  func Lookup(name string) (Device, bool) // v1: "reterminal-e1002" → 800×480, render.Spectra6

  // package tz
  // POSIX returns the POSIX TZ rule for an IANA zone: the footer line of its
  // TZif (v2+) file, searched in $ZONEINFO, /usr/share/zoneinfo, /usr/share/lib/zoneinfo, /etc/zoneinfo.
  func POSIX(name string) (string, error)
  ```
  `pkg/render/palette.go` (the `Palette` type, `Spectra6`, `Mono` from Task 4's Interfaces) is written in this task because `device` needs it.

- [ ] **Step 1: Add dependency** — `cd server && go get go.yaml.in/yaml/v3@v3.0.6`.
- [ ] **Step 2: Write `config.example.yaml`** following the spec's sketch (two frames, `device: reterminal-e1002`, different folders, one shared calendar URL), placeholder secrets like `"replace-me-…"`, comments explaining each field.
- [ ] **Step 3: Write failing tests** in `tz_test.go`: `TestPOSIX`: `America/New_York` → `EST5EDT,M3.2.0,M11.1.0`; `Europe/London` → `GMT0BST,M3.5.0/1,M10.5.0`; `UTC` → `UTC0`; `Not/AZone` → error. And in `config_test.go`:
  - `TestLoadExample`: `Load("../../config.example.yaml")` succeeds; `Frames["living-room"].PhotoSchedule == []string{"0 * *"}`, `POSIXTimezone() == "EST5EDT,M3.2.0,M11.1.0"`; `Frames["living-room"].Location().String() == "America/New_York"`; `Listen == ":8080"`.
  - `TestLoadErrors` (table, each writes a temp file): unknown frame type; unknown device; empty photos path; missing timezone; 7 `photo_schedule` rules; an unparseable rule `"61 * *"`; bad timezone; frame name `"Living Room"` (must match `^[a-z0-9-]+$`); unknown YAML field (strict decoding with `KnownFields(true)`). Each asserts a non-nil error whose message names the offending key.
- [ ] **Step 4: Run** `go test ./pkg/config/` — FAIL (no Load).
- [ ] **Step 5: Implement `Load`.** Strict YAML decode, defaults, validation; schedule rules checked with `cron.Parse` (Task 1) plus the ≤6-rule limit.
- [ ] **Step 6: Run** `go test ./pkg/config/` — PASS.
- [ ] **Step 7: Add `.pre-commit-config.yaml`** exactly as in the go-projects skill, with entries exactly as given there (module is at the repo root), govulncheck pinned to the version `go list -m golang.org/x/vuln@latest` reports.
- [ ] **Step 8: Commit** — `git add .pre-commit-config.yaml config.example.yaml go.mod go.sum pkg && git commit -m "config loading, device table"`.

### Task 3: Mode machine and ETag

**Files:**
- Create: `pkg/mode/mode.go`, `pkg/mode/etag.go`, `pkg/mode/mode_test.go`, `pkg/mode/etag_test.go`

**Interfaces:**
- Consumes: `cron.Schedule`, `cron.TimeoutRule`.
- Produces:
  ```go
  type Mode uint8
  const ( Photo Mode = iota; Today; Week )
  type Wake uint8
  const ( Timer Wake = iota; Button )
  const Timeout = 5 * time.Minute

  type State struct {
      Mode       Mode
      TimeoutAt  time.Time // zero in Photo; minute-aligned
      ConfigHash uint32    // fnv32a of the JSON of the last pushed Push
      Seed       uint32    // shuffle seed, random per frame
      Pos        uint32    // position in the photo sequence; see photos.Pick
      ListHash   uint32    // photos.ListHash of the folder when Seed was chosen
      Content    [4]byte   // hash of what's on screen; set by caller, used for 304
      Valid      bool      // false = no prior state
  }
  // Want is what the server wants the frame configured with, from config.
  type Want struct {
      Timezone      string   // POSIX
      PhotoSchedule []string
  }
  // Push is the X-Config-Payload "config" object.
  type Push struct {
      AutoRotate bool     `json:"auto_rotate"`
      Timezone   string   `json:"timezone"`
      RotateCron []string `json:"rotate_cron"`
  }
  // Desired is the config the frame should run in state s:
  // PhotoSchedule, plus TimeoutRule(TimeoutAt) when s.Mode != Photo.
  func Desired(s State, w Want) Push
  type Decision struct {
      State State
      Push  *Push // non-nil ⇒ send it
  }
  func Step(prev State, wk Wake, now time.Time, w Want) Decision

  func EncodeETag(s State) string // quoted, ≤128 bytes
  func DecodeETag(etag string) State // Valid=false on any problem
  ```

Step rules (copy into the doc comment):
- `!prev.Valid` → Photo, `Seed = fnv32a(now.UnixNano())`, `Pos = 0`.
- Button: Photo→Today, Today→Week, Week→Photo. Entering Today/Week sets `TimeoutAt = ceilMinute(now + Timeout)`; entering Photo clears it.
- Timer in Today/Week with `now >= TimeoutAt − 30 s` → Photo. Otherwise stay.
- Timer in Photo → stay Photo, `Pos++` (next photo).
- Returning to Photo (by timeout or Week+Button) keeps `Pos`, so the photo from before the calendar comes back. Button presses never change `Pos`.
- Then `d := Desired(new, w)`; `new.ConfigHash = hash(d)`; `Push = &d` iff `!prev.Valid` or `new.ConfigHash != prev.ConfigHash`. This covers timeout rules and config edits alike.
- ETag wire format: `"v1.` + base64url(payload) + `.` + base64url(CRC32-IEEE(payload), 4 bytes BE) + `"`; payload = mode(1) | TimeoutAt as uint32 Unix minutes (4) | ConfigHash (4) | Seed (4) | Pos (4) | ListHash (4) | Content (4) — 25 bytes, about 48 characters encoded.

- [ ] **Step 1: Write failing tests** (`mode_test.go`, fixed `now` in `America/New_York`, `w = Want{"EST5EDT,M3.2.0,M11.1.0", ["0 * *"]}`; "pushes X" means `Push.RotateCron == X`):
  - `TestFirstContact`: invalid prev, Timer → Photo; Push == `{AutoRotate: true, Timezone: "EST5EDT,M3.2.0,M11.1.0", RotateCron: ["0 * *"]}`; Seed non-zero; two different `now`s give different Seeds.
  - `TestButtonCycle`: Photo+Button at 14:32:10 → Today, TimeoutAt 14:38:00, pushes `["0 * *","38 14 *"]`; Today+Button at 14:33:20 → Week, TimeoutAt 14:39, pushes `["0 * *","39 14 *"]`; Week+Button → Photo, pushes `["0 * *"]`.
  - `TestTimeoutReturns`: Today with TimeoutAt 14:38, Timer at 14:38:04 → Photo, pushes `["0 * *"]`.
  - `TestHourlySlotDuringCalendar`: Today with TimeoutAt 15:03, Timer at 15:00:20 → stays Today, Push nil.
  - `TestTimerInPhotoNoPush`: valid Photo with matching ConfigHash, Timer → Photo, Push nil, `Pos` incremented by 1.
  - `TestCalendarKeepsPhoto`: Photo with Pos 7 → Button → Today → Button → Week → Button → Photo: Pos still 7; same via Today + timeout Timer.
  - `TestConfigChangePushes`: valid Photo whose ConfigHash was computed for `["0 7 *"]` → Push with `["0 * *"]`; same for a changed Timezone.
- [ ] **Step 2: Write failing tests** (`etag_test.go`):
  - `TestRoundTrip`: Encode→Decode returns equal State with Valid=true; `len(Encode(s)) <= 128`; result starts and ends with `"`.
  - `TestDecodeRejects` (Review Focus 4): empty string; `W/"…"`; `"v0.…"`; valid body with a wrong CRC; one flipped byte; arbitrary `"abc123"`; unquoted valid body → all return `Valid=false` and never panic.
  - `FuzzDecode`: `DecodeETag` never panics.
- [ ] **Step 3: Run** `go test ./pkg/mode/` — FAIL.
- [ ] **Step 4: Implement** `Desired`, `Step`, `EncodeETag`, `DecodeETag`.
- [ ] **Step 5: Run** `go test ./pkg/mode/` and `go test -fuzz=FuzzDecode -fuzztime=20s ./pkg/mode/` — PASS.
- [ ] **Step 6: Commit** — `git commit -m "mode machine and signed etag"`.

### Task 4: Render primitives

**Files:**
- Create: `pkg/render/text.go`, `bmp.go`, `message.go`, `render_test.go`, `testdata/` (`palette.go` already exists from Task 2)

**Interfaces:**
- Produces:
  ```go
  type Palette struct {
      Name   string
      Colors color.Palette // index 0 black, 1 white, then extras
      Accent uint8         // index for emphasis: red in Spectra6, black in Mono
  }
  var Spectra6, Mono Palette
  type Canvas struct { Img *image.Paletted; Pal Palette }
  func NewCanvas(size image.Point, pal Palette) *Canvas  // filled white
  func (c *Canvas) Text(face font.Face, x, y int, s string, colorIdx uint8) (width int)
  func (c *Canvas) TextFit(face font.Face, x, y, maxW int, s string, colorIdx uint8) // truncates with "…"
  func (c *Canvas) Rect(r image.Rectangle, colorIdx uint8)
  func Faces(sizePx float64, bold bool) font.Face   // gofont goregular/gobold, cached
  func Message(size image.Point, pal Palette, title, detail string) *image.Paletted
  func ToNative(img *image.Paletted) *image.Paletted // 480×800 → 800×480 by 90° clockwise; 800×480 unchanged
  func EncodeBMP24(w io.Writer, img image.Image) error
  ```
  Text: rasterize glyphs with `font.Drawer` into an `image.Alpha`, then set palette pixels where alpha ≥ 128. Hinting `font.HintingFull`.

- [ ] **Step 1: Add dependency** — `go get golang.org/x/image@v0.48.0`.
- [ ] **Step 2: Write failing tests:**
  - `TestTextNoAntialias`: draw "Hello 12:30" on Spectra6 canvas; every pixel index ∈ {0,1}; at least 100 black pixels.
  - `TestTextFitTruncates`: a 200-char title into maxW 300 ends in "…" and no pixel set beyond x+300.
  - `TestEncodeBMP24`: 3×2 image → bytes `[0:2]=="BM"`, biBitCount (offset 28, uint16 LE) == 24, biWidth==3, biHeight==2 (positive = bottom-up), file size == 54 + 2*12 (rows padded to 12 bytes); first pixel written is the bottom-left in BGR order.
  - `TestToNative`: 480×800 image with a black pixel at (0,0) → 800×480 with black at (799,0).
  - `TestMessage`: `Message(800×480, Mono, "No photos", "family")` → only indices {0,1}.
- [ ] **Step 3: Run** `go test ./pkg/render/` — FAIL.
- [ ] **Step 4: Implement.**
- [ ] **Step 5: Run** — PASS.
- [ ] **Step 6: Commit** — `git commit -m "palette, text and bmp primitives"`.

### Task 5: Today and week screens

**Files:**
- Create: `pkg/render/today.go`, `week.go`, `screens_test.go`, `testdata/golden/*.png`
- Create: `pkg/calendar/event.go` (only the type, so render does not depend on the fetcher)

**Interfaces:**
- Consumes: Task 4 primitives.
- Produces:
  ```go
  // package calendar
  type Event struct {
      Title  string
      Start  time.Time // in display location
      End    time.Time // exclusive; all-day events: midnight of the day after
      AllDay bool
  }
  // package render
  type CalendarView struct {
      Now    time.Time // in display location
      Events []calendar.Event
      Note   string    // e.g. "Calendar unavailable"; empty normally
  }
  func Today(v CalendarView, size image.Point, pal Palette) *image.Paletted
  func Week(v CalendarView, size image.Point, pal Palette) *image.Paletted
  ```
  Layout is the implementer's design within the spec: today = date header, all-day events first, then timed events sorted with start times, "+N more" when out of room, current/next event marked with `pal.Accent`; week = 7 columns (landscape) or 7 rows (portrait) starting today, today highlighted with `pal.Accent`. Note line rendered at the bottom when set.

- [ ] **Step 1: Write failing tests** with a fixture day (Sun 2026-11-29, New York):
  - `TestGolden` (table over Today/Week × Spectra6/Mono × 800×480/480×800): compare with `testdata/golden/<name>.png`; `-update` flag rewrites goldens. Fixture includes: an all-day event, a multi-day event Nov 28–Dec 1, 12 timed events today, a 150-char title, an event at 23:30–00:30.
  - `TestOnlyPaletteColors`: every output pixel's index < len(pal.Colors) and, for Mono, ∈ {0,1}.
  - `TestOverflow` (Review Focus 5): with 30 events today, `todayLines(v, maxLines) (lines []string, more int)` returns `maxLines` lines and `more == 30 - maxLines`, and `Today` draws a final "+N more" line.
  - `TestMultiDayOnEachDay`: the Nov 28–Dec 1 event appears in week columns for Nov 29, 30 and Dec 1 (assert through a `weekDays(v) [7][]calendar.Event` helper).
  - `TestDSTDay`: on 2026-03-08 an event 01:30–03:30 renders as one entry with start "1:30".
- [ ] **Step 2: Run** — FAIL.
- [ ] **Step 3: Implement**, keeping layout math in pure helpers (`todayLines`, `weekDays`) that the tests call.
- [ ] **Step 4: Generate goldens** with `go test ./pkg/render/ -run TestGolden -update`, open each PNG and check it looks right (both orientations, both palettes).
- [ ] **Step 5: Run** `go test ./pkg/render/` — PASS.
- [ ] **Step 6: Commit** — include goldens. `git commit -m "today and week screens"`.

### Task 6: ICS calendar backend

**Files:**
- Create: `pkg/calendar/ics.go`, `ics_test.go`, `testdata/*.ics`

**Interfaces:**
- Consumes: `calendar.Event` (Task 5).
- Produces:
  ```go
  type Source struct { /* urls, client, loc, ttl, cache */ }
  func NewSource(urls []string, loc *time.Location, client *http.Client) *Source // ttl 5 min
  // Events returns events overlapping [from, to), sorted by Start, merged across feeds.
  // On fetch failure it serves the last good copy of that feed; ok=false only if
  // some feed has never been fetched successfully.
  func (s *Source) Events(ctx context.Context, from, to time.Time) (events []Event, ok bool)
  ```
  Use `github.com/emersion/go-ical` for parsing and its recurrence support (`RecurrenceSet` / rrule-go) for expansion; honor `EXDATE` and `RECURRENCE-ID` overrides; `DTSTART;VALUE=DATE` ⇒ AllDay. Concurrent callers share one in-flight fetch per feed. Calls `metrics.Activity("calendar_fetch")` on each successful fetch (Task 10 provides; until then a no-op func var).

- [ ] **Step 1: Add dependency** — `go get github.com/emersion/go-ical@<pseudo-version from 2026-11-12>`; review `go.mod` diff (expect go-ical and rrule-go only).
- [ ] **Step 2: Write fixtures**: a Google-style export with a weekly recurring event with one EXDATE and one moved instance, an all-day event, an event with `TZID=Europe/London`, a cancelled instance.
- [ ] **Step 3: Write failing tests** using `httptest.Server`:
  - `TestExpandsRecurrence`: weekly event yields 4 instances in a 4-week window minus the EXDATE, moved instance at its new time.
  - `TestAllDayAndTZ`: all-day event has AllDay=true, Start at local midnight; London event shown at the right New York time.
  - `TestMergeSorted`: two feeds merged and sorted.
  - `TestCache`: second call within TTL makes no HTTP request.
  - `TestStaleOnError` (Review Focus 3): first fetch OK, server then returns 500 and the TTL expires → same events, ok=true. Fresh Source against a 500 server → ok=false, no panic. Malformed body → treated as failure.
- [ ] **Step 4: Run** — FAIL. **Step 5: Implement.** **Step 6: Run** — PASS.
- [ ] **Step 7: Commit** — `git commit -m "ics calendar backend"`.

### Task 7: Photo folder backend

**Files:**
- Create: `pkg/photos/folder.go`, `image.go`, `exif.go`, `photos_test.go`, `testdata/` (small JPEGs with EXIF orientations 1, 3, 6, 8; a PNG; junk files)

**Interfaces:**
- Consumes: nothing from earlier tasks.
- Produces:
  ```go
  type Folder struct { /* root, cached listing (re-listed if older than 1 min) */ }
  func NewFolder(root string) *Folder
  func (f *Folder) List() ([]string, error)   // sorted relative paths; .jpg/.jpeg/.png, case-insensitive; skips dotfiles and "._*"
  // Pick returns the candidates for this slot, in order: the chosen photo first,
  // then the rest of the week's permutation, so the caller can fall back on decode errors.
  func Pick(files []string, seed, pos uint32) []string
  func ListHash(files []string) uint32 // fnv32a of the sorted names joined by "\n"
  func Load(path string) (image.Image, error)         // decodes and applies EXIF orientation
  func Fit(img image.Image, size image.Point) image.Image // scale to cover, center-crop, x/image/draw.CatmullRom
  func EncodeJPEG(w io.Writer, img image.Image) error // quality 90
  func Orientation(r io.Reader) int                  // 1–8; 1 if absent or unparseable
  ```
  Pick: `n := len(files)`; `gen := uint64(pos) / uint64(n)`; `perm := rand.New(rand.NewPCG(uint64(seed), gen)).Perm(n)`; order = `perm` rotated to start at `pos % n`. So every photo shows once per generation before the next shuffle. Returns nil if `n == 0`.

- [ ] **Step 1: Write failing tests:**
  - `TestListSkipsJunk` (Review Focus 2): folder with `a.jpg`, `B.JPEG`, `c.png`, `.DS_Store`, `._a.jpg`, `d.heic`, `sub/e.jpg` → `["B.JPEG","a.jpg","c.png","sub/e.jpg"]`.
  - `TestListMissingDir`: error, no panic.
  - `TestPickStable`: same inputs → same first pick; positions 0–29 with 30 files → all 30 files, each once; position 30 starts a new order.
  - `TestPickDiffersBySeed`: two seeds, same pos → different first picks for at least 9 of 10 sampled positions.
  - `TestListHash`: same files in any input order → same hash; adding one file → different hash.
  - `TestPickFallbackOrder`: result is a permutation of all files.
  - `TestOrientation`: fixtures 1,3,6,8 → those values; non-JPEG → 1.
  - `TestLoadRotates`: orientation-6 fixture of 40×20 loads as 20×40.
  - `TestFitCovers`: 1000×1000 → Fit to 800×480 gives exactly 800×480.
  - `TestTruncatedJPEG`: `Load` returns an error, no panic.
- [ ] **Step 2: Run** — FAIL. **Step 3: Implement** (EXIF: find APP1 `Exif\0\0`, read TIFF header for byte order, scan IFD0 for tag 0x0112; stdlib only). **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** — `git commit -m "photo folder backend"`.

### Task 8: Screens glue and esp32-photoframe frontend

**Files:**
- Create: `pkg/screens/screens.go`, `screens_test.go`
- Create: `pkg/frontend/esp32/esp32.go`, `handler.go`, `esp32_test.go`

**Interfaces:**
- Consumes: everything above.
- Produces:
  ```go
  // package screens
  type Frame struct {
      Name     string
      Device   device.Device
      Want     mode.Want
      Photos   *photos.Folder   // shared between frames with the same path
      Calendar *calendar.Source // nil if no calendars; shared per identical URL list
      Loc      *time.Location
  }
  type Output struct {
      Body        []byte
      ContentType string   // image/jpeg or image/bmp
      Content     [4]byte  // first 4 bytes of sha256(Body)
  }
  // Render produces what st.Mode should show, at f.Device.Size and f.Device.Palette.
  // portrait swaps width and height; BMPs are always returned in native orientation via render.ToNative.
  // It returns st updated: when photos.ListHash of the folder differs from st.ListHash,
  // Seed = fnv32a(Seed, new ListHash), Pos = 0, ListHash = new.
  func Render(ctx context.Context, f *Frame, st mode.State, now time.Time, portrait bool) (Output, mode.State)

  // package esp32
  type Request struct {
      Wake        *mode.Wake // nil ⇒ from X-Rotation-Trigger
      Header      http.Header
      Now         time.Time
      IfNoneMatch string
      Portrait    bool
  }
  type Response struct {
      Status        int      // 200 or 304
      Output        screens.Output
      ETag          string
      ConfigPayload string   // JSON for X-Config-Payload; "" if no push
      Screen        mode.Mode
      NextWake      time.Time
  }
  type Server struct{}
  func (s *Server) Serve(ctx context.Context, f *screens.Frame, r Request) Response
  func WakeFromHeader(h http.Header) mode.Wake // rotate_button, api ⇒ Button; else Timer
  func Handler(s *Server, frames map[string]*screens.Frame, tokens map[string]string) http.Handler // GET /frame/{name}
  ```
  Render rules: photo → `photos.Pick(Folder.List(), st.Seed, st.Pos)`; try candidates in order until one `Load`s (cap 5 tries); empty/missing folder or all failing → `render.Message("No photos", <folder path>)` as BMP (Review Focus 1). today/week → `Calendar.Events` for the day/7 days; `ok=false` or nil Calendar ⇒ `Note: "Calendar unavailable"` (Review Focus 3).
  Serve: `DecodeETag` → wake = `r.Wake` or `WakeFromHeader(r.Header)` → `Step(prev, wake, now, f.Want)` → `Render` → `Content = Output.Content` → `EncodeETag`. Status 304 iff wake is Timer, `Push == nil`, and new ETag == `IfNoneMatch`. ConfigPayload = `{"config":<Push JSON>}` when `Push != nil`. NextWake = `cron.Parse(Desired(new, f.Want).RotateCron)` → `.Next(now.In(f.Loc))`.
  Handler: 404 for unknown frame; log a warning (once per frame) if `X-Display-Width/Height` disagree with `f.Device.Size`; 401 if `X-Frame-Token` mismatches (`subtle.ConstantTimeCompare`); `Portrait = Header.Get("X-Display-Orientation") == "portrait"`; sets `Content-Type`, `ETag`, `X-Config-Payload`, `Cache-Control: no-store`; increments `photo_frame_server_wakes_total{frame,reason}` and calls `metrics.Activity("serve")` on 200/304.

- [ ] **Step 1: Write failing tests** (`screens_test.go`): photo mode returns image/jpeg 800×480 (decode and check bounds); portrait photo returns 480×800 JPEG; empty folder returns image/bmp 800×480; today with nil Calendar returns BMP with only palette colors.
- [ ] **Step 2: Write failing tests** (`esp32_test.go`, temp photo folder, fake ICS server, fixed clock):
  - `TestWakeFromHeader`: `rotate_button` → Button; `api` → Button; `schedule` → Timer; missing → Timer; `something_new` → Timer.
  - `TestFullCycle`: drive `Serve` with real headers (`X-Rotation-Trigger`) through first contact (`schedule`) → `rotate_button` ×3, passing each ETag back; screens Photo, Today, Week, Photo. First ConfigPayload is exactly `{"config":{"auto_rotate":true,"timezone":"EST5EDT,M3.2.0,M11.1.0","rotate_cron":["0 * *"]}}`; Today and Week push `["0 * *","<M> <H> *"]`; the return pushes `["0 * *"]`.
  - `TestTimeoutViaServe`: Button → Today; request with no trigger header at TimeoutAt+5 s → Photo, and the same photo as before the press.
  - `Test304`: in Today, a Timer at an hourly slot before the timeout, with unchanged events and the previous ETag → 304 with empty body; a Button call never returns 304; a Timer in Photo returns 200 with the next photo.
  - `TestGarbageETag`: `IfNoneMatch: "\"junk\""` → 200 photo, full config push.
  - `TestFolderChangeReshuffles`: add a file between two Timer calls → second response's state has Pos 0 and a new Seed.
  - `TestHandlerAuth`: wrong token → 401; unknown frame → 404; right token → 200 with `Content-Type`, `ETag` set.
- [ ] **Step 3: Run** — FAIL. **Step 4: Implement.** **Step 5: Run** `go test ./...` — PASS.
- [ ] **Step 6: Commit** — `git commit -m "esp32-photoframe frontend"`.

### Task 9: Emulator

**Files:**
- Create: `pkg/frontend/emulator/emulator.go`, `page.html`, `emulator_test.go`

**Interfaces:**
- Consumes: `esp32.Server.Serve`, `screens.Frame`.
- Produces:
  ```go
  func Handler(s *esp32.Server, frames map[string]*screens.Frame) http.Handler
  // GET /emulator/{name}              → page.html (embedded via //go:embed)
  // GET /emulator/{name}/wake?reason=button|timer&now=<unix>&orientation=landscape|portrait
  //     If-None-Match passed through. Response body = image; headers ETag,
  //     X-Config-Payload, X-Emulator-Screen (photo|today|week),
  //     X-Emulator-Next-Wake (unix), X-Emulator-Status (200|304).
  ```
  Always responds 200 to the browser (a 304 to `fetch` would hide the headers); a frame-level 304 is reported via `X-Emulator-Status` and an empty body, and the page keeps the old image.
  Page (no external assets): image area sized to the frame's device (landscape, or swapped for portrait) (portrait shows the BMP rotated back with CSS `transform: rotate(-90deg)`), buttons **Button**, **Next scheduled wake** (sets fake clock to `X-Emulator-Next-Wake`, sends timer), **+5 min** (advances the clock 5 min, no request), orientation toggle; shows fake clock, current screen, last pushed schedule, last ETag. Holds the ETag in JS. All URLs relative (scheme-agnostic). First load sends a timer wake at real now.

- [ ] **Step 1: Write failing tests:** `GET /emulator/living-room` → 200 HTML containing `id="screen"`; `wake?reason=button&now=…` after a first timer wake → `X-Emulator-Screen: today`; unknown frame → 404; bad `reason` → 400; disabled emulator is not mounted (tested in Task 10).
- [ ] **Step 2: Run** — FAIL. **Step 3: Implement.** **Step 4: Run** — PASS.
- [ ] **Step 5: Manual check** — run the server against `config.example.yaml` with a local photo folder (Task 10 makes this runnable; if doing Task 9 first, defer this step), click through the cycle, timeout and portrait in a browser over the owner's local HTTPS.
- [ ] **Step 6: Commit** — `git commit -m "browser emulator"`.

### Task 10: main, metrics, health

**Files:**
- Create: `cmd/photo-frame-server/main.go`, `pkg/metrics/metrics.go`, `cmd/photo-frame-server/main_test.go`

**Interfaces:**
- Consumes: all packages.
- Produces:
  ```go
  // package metrics
  func Activity(name string)  // name ∈ {"serve","calendar_fetch","photo_list"}; panics otherwise
  var Wakes *prometheus.CounterVec // photo_frame_server_wakes_total{frame,reason}; label values pre-created per configured frame
  // package main
  func newMux(cfg *config.Config, client *http.Client) (http.Handler, error)
  ```
  Flags: `-config` (required); `-check-config` loads and validates the config (including every timezone's POSIX conversion), prints `config ok`, exits 0. Routes: `/frame/{name}`, `/emulator/…` only if `cfg.Emulator`, `/healthz` (200 "ok"), `/metrics`. `http.Server` with read/write timeouts (30 s), graceful shutdown on SIGTERM. Version via `github.com/prometheus/common/version` ldflags, `dev` fallback.

- [ ] **Step 1: Add dependency** — `go get github.com/prometheus/client_golang@v1.25.0`; review the go.sum diff.
- [ ] **Step 2: Write failing tests** (`main_test.go`, `httptest` against `newMux` with a temp config): `/healthz` 200; `-check-config` on the example config exits 0 and on a config with `timezone: Not/AZone` exits non-zero; `/metrics` contains `service_build_info` and `process_start_time_seconds`, and after one `/frame/x` request `service_last_activity_timestamp_seconds{activity="serve"}`; emulator route 404 when `emulator: false`.
- [ ] **Step 3: Run** — FAIL. **Step 4: Implement**; wire `metrics.Activity` into calendar and photos. **Step 5: Run** `go test ./...` — PASS.
- [ ] **Step 6: Smoke run** — `go run ./cmd/photo-frame-server -config config.example.yaml` (with a real photo path), then `curl -s localhost:8080/metrics | grep -E '^(service_|process_)' | cut -d' ' -f1` lists the required names, and `curl -sI -H 'X-Frame-Token: replace-me-…' localhost:8080/frame/living-room` shows `Content-Type` and `ETag`.
- [ ] **Step 7: Commit** — `git commit -m "main, metrics, health"`.

### Task 11: Releases and Helm chart

**Files:**
- Create: `Dockerfile`, `.goreleaser.yaml`, `.github/workflows/release.yml`, `.github/workflows/test.yml`, `deploy/helm/photo-frame-server/{Chart.yaml,values.yaml,templates/deployment.yaml,templates/service.yaml,templates/_helpers.tpl}`, `README.md` (modify)

- [ ] **Step 1: Dockerfile** — `FROM gcr.io/distroless/static-debian12:nonroot`, `COPY photo-frame-server /`, `ENTRYPOINT ["/photo-frame-server"]`, `EXPOSE 8080`. Used by GoReleaser's `dockers` with the prebuilt binary.
- [ ] **Step 2: `.goreleaser.yaml`** — builds `./cmd/photo-frame-server` for linux/amd64, linux/arm64, darwin/arm64 with `CGO_ENABLED=0` and the version/revision ldflags from the service-metrics skill; archives; multi-arch image `ghcr.io/directionless/photo-frame-server:{{.Version}}` and `:latest`.
- [ ] **Step 3: Workflows** — `test.yml` on push/PR: `go test ./...`, `go vet ./...`, `govulncheck ./...` (pinned) in ``. `release.yml` on `release: published`: GoReleaser (pinned action and GoReleaser versions), `packages: write` permission, login to GHCR with `GITHUB_TOKEN`.
- [ ] **Step 4: Helm chart** — values: `image.repository`, `image.tag`, `config.existingSecret` (Secret with key `config.yaml`, mounted at `/etc/photo-frame-server/config.yaml`, passed via `-config`), `photoVolumes` (list of `{name, mountPath, volume}` mounted read-only), `service.port` 8080, resources. One replica, default rolling update. Liveness/readiness on `/healthz`. Pod annotations or a values switch for Prometheus scraping per homelab convention. No secrets in values.
- [ ] **Step 5: Verify** — `helm lint deploy/helm/photo-frame-server` and `helm template deploy/helm/photo-frame-server --set config.existingSecret=x` render cleanly; `goreleaser check` and `goreleaser release --snapshot --clean` produce binaries and an image locally; `docker run --rm -v $PWD/config.example.yaml:/c.yaml <snapshot image> -config /c.yaml -check-config` prints `config ok` (proves the image has zoneinfo).
- [ ] **Step 6: README** — replace the wishlist with: what this is, frame setup (firmware with the `X-Rotation-Trigger` patch, URL mode, `image_url` = `https://<host>/frame/<name>`, custom header `X-Frame-Token`; timezone and schedule are pushed by the server), config example pointer, Helm usage, emulator URL.
- [ ] **Step 7: Commit** — `git commit -m "release workflow, container image, helm chart"`.

### Task 12: Hardware check (manual, with the owner)

- [ ] **Step 1:** Flash the patched build on one E1002; point it at the deployed server (URL mode, header token). After the first fetch, its web UI shows the timezone and schedule the server pushed.
- [ ] **Step 2:** Verify: scheduled photo change; left button → today → week → photo; 5-minute timeout returns to photo; calendar text is crisp (no dithering speckle); `photo_frame_server_wakes_total` shows the right reasons, including a press while the frame is awake.
- [ ] **Step 3:** If either frame is mounted portrait: confirm the calendar BMP appears upright. If upside down, flip `ToNative` to counter-clockwise (one constant + `TestToNative`), commit.
- [ ] **Step 4:** Record findings in `seeed-reTerminal-E1002/README.md`.
