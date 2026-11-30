# Frame server — design

Date: 2026-11-29
Status: approved 2026-11-29

## Intent

Two Seeed reTerminal E1002 e-paper frames (800×480, 6-color Spectra panel)
should act as photo frames that can also show a calendar:

- Show photos from an album, changing hourly (or daily).
- A button press switches to the day's calendar, then the week's, then back
  to photos.
- After 5 minutes without a press, go back to photos.

The frames run the stock [esp32-photoframe](https://github.com/aitjcize/esp32-photoframe)
firmware in URL mode. That firmware fetches one URL on a schedule and on a
button press, and does its own (good) dithering. It has no notion of modes.
This server supplies the modes: every fetch hits the server, which decides what
the frame should show.

The owner is the only user. The source repo is public.

## Goals

- One small Go binary that runs in k8s. No database, no persistent volume.
- Pluggable on the inside: **backends** supply content (photos, calendar
  events); **frontends** are the ways a device talks to the server. Adding a
  frontend for a future custom firmware should not touch backends or the mode
  logic.
- A browser **emulator** to mock the screens and test the mode logic without
  the hardware.

## Non-goals (v1)

- Settings screen (the frame's own web UI covers that).
- Getting photos out of iCloud. Photos arrive in a folder by some other means
  (a sync job now, a Photos.app plugin later). The server only reads the folder.
- Server-side dithering for photos. esp32-photoframe dithers JPEG/PNG itself.
- A "next photo" button. esp32-photoframe exposes only one button to the server
  (see below), and that button means "change mode".
- Custom firmware, and its frontend.
- Generic plugin/registry machinery. Interfaces in Go, wired up in `main`.

## Anti-goals

- Secrets in the repo: no calendar URLs, tokens or hostnames in checked-in
  config.
- Heavy dependencies: no headless browser, no Node, no cgo.
- Configurability for its own sake. Hardcode what only the owner would ever set
  once (screen size, colors, button cycle, wake-reason rules).

## Constraints from esp32-photoframe (verified in source, commit 45c65a4)

- **Buttons.** Only the left ("rotate") button causes a fetch, asleep or awake.
  The right button clears the screen locally; the green one wakes the web UI.
  So the server sees exactly one button.
- **Fetch request.** `GET image_url` with headers including `X-Display-Width`,
  `X-Display-Height`, `X-Battery-Percentage`, `If-None-Match` (the last ETag
  it displayed), `Authorization: Bearer <access_token>` if set, and one custom
  header (`http_header_key`/`value`) if set. No device ID. (`docs/API.md`
  § URL Rotation Fetch; `main/utils.c`.)
- **Wake reason (owner's patch).** The owner's firmware patch
  ([aitjcize/esp32-photoframe#171](https://github.com/aitjcize/esp32-photoframe/pull/171))
  adds `X-Rotation-Trigger: schedule | rotate_button | api` to every fetch,
  covering presses both while asleep and while awake. Unknown values are to be
  treated like `schedule`. The frames run this patched build.
- **Config push applies directly.** `timezone`, `auto_rotate` and
  `rotate_cron` from `X-Config-Payload` go through the same code as a local
  config change (`apply_config_from_json`); only `http_password` is refused
  from a server.
- **ETag.** Persisted only after the image is on the panel; echoed back on the
  next fetch. Cleared if a later 200 has no ETag. Not saved if a config push in
  the same response changes `image_url`. `304` skips the refresh entirely.
  The firmware stores at most 128 bytes of ETag, so the encoded state must fit.
- **Config push.** A `200` may carry `X-Config-Payload: {"config": {...}}`,
  which the device merges, including `rotate_cron`.
- **Cron.** `rotate_cron` is 1–7 rules of `minute hour day-of-week`, in the
  device's timezone. The next wake is the earliest match of any rule.
- **Scheduled-wake timing.** A timer wake more than 5 s early goes back to
  sleep (`EARLY_WAKE_TOLERANCE_SEC`), so a scheduled fetch arrives a few
  seconds to roughly a minute after its slot. The timeout check allows for that.
- **Formats.** JPEG/PNG are decoded and dithered on the device. BMP is shown
  as-is, and the firmware maps pixels to panel colors by **exact** RGB match
  against the theoretical palette: black (0,0,0), white (255,255,255),
  yellow (255,255,0), red (255,0,0), blue (0,0,255), green (0,255,0).
  Bit depth the URL path accepts: check `components/epaper_src/GUI_BMPfile.c`
  and the URL fetch path; 24-bit is the likely answer.

## Approaches considered

**Drawing the calendar screens.**

- **A. Native Go drawing — chosen.** Embedded font, `golang.org/x/image`
  (or a thin helper). Static binary, millisecond renders, exact pixel control:
  text drawn in pure panel colors with no anti-aliasing, served as BMP so the
  frame doesn't dither it into speckles. Cost: hand layout (wrapping, truncation,
  week grid).
- B. HTML/CSS via headless Chromium. Easy design, but hundreds of MB, ~200 MB+
  RAM, 1–2 s renders, and anti-aliasing still has to be fought. Kept as the
  fallback if hand layout proves too painful; it would slot in behind the same
  renderer interface.
- C. SVG via resvg. Dropped: no text wrapping, so hand layout anyway, plus a
  non-Go renderer.

The owner picked A, with the option to re-evaluate.

**Calendar source.** Google Calendar's per-calendar "secret address in iCal
format" (ICS), chosen over the Calendar API with OAuth, which needs a GCP
project and refresh tokens and gives nothing extra for read-only display.

**Wake-reason detection.** Read from the patched firmware's
`X-Rotation-Trigger` header. An earlier draft guessed from request timing when
the header was missing; dropped once the patch existed, since the guessing was
the most fragile part of the design.

## Design

### Shape

```
            ┌──────────── frontends ─────────────┐
 frame ───▶ │ esp32photoframe   emulator   (later: custom fw)
            └───────┬───────────────┬───────────┘
                    ▼               ▼
              ┌──────────── mode machine ────────────┐
              │ photo → today → week → photo; timeout│
              └───────┬──────────────────────────────┘
                      ▼
              ┌──────── screens/renderers ────────┐
              │ photo (resize JPEG)  today  week  │
              └───────┬──────────────┬────────────┘
                      ▼              ▼
              ┌──── backends ────┐
              │ photos: folder   │  calendar: ICS feeds
              └──────────────────┘
```

### Mode machine (shared core)

Pure logic, no I/O, the main thing to unit-test.

- Modes: `photo`, `today`, `week`. Button advances `photo → today → week →
  photo`. A timer wake in `today`/`week` returns to `photo` once 5 minutes have
  passed since the last press. A timer wake in `photo` advances to the next
  photo. Returning to `photo` (by timeout or button) shows the photo that was
  up before the calendar, not a new one.
- Input: previous state (decoded from the ETag, or "none"), wake reason
  (`button` | `timer`), now. Output: new state, which screen to render, and the
  schedule the frame should be on.
- State fits in the ETag, which can carry whatever the server wants to
  remember (128 bytes max): mode, timeout time, which schedule was last pushed,
  **the frame's place in the photo shuffle**, and a content hash for `304`s.
  Encode compactly with a version prefix and a CRC32 checksum, so a garbled or
  foreign ETag decodes as "none" rather than as a bogus state. Not signed:
  forging one needs LAN access and the frame's token, and gains only cosmetic
  effects (wrong screen, skipped photos) that fix themselves. An unknown or missing ETag means "start
  in photo mode" at a shuffle position derived from the current time.

### Keeping the frame's config in step (esp32-photoframe)

The server decides what the frame's settings should be and pushes them in
`X-Config-Payload`, so the next fetch happens when the server expects it.

- **Pushed settings:** `auto_rotate: true`, `timezone` (the frame's IANA zone
  from config, converted to the POSIX rule the firmware wants, e.g.
  `EST5EDT,M3.2.0,M11.1.0`, read from the TZif file's footer), and
  `rotate_cron`.
- **`rotate_cron`:** the frame's `photo_schedule` from config, e.g. `0 * *`
  (hourly) or `0 7 *` (daily). In `today`/`week` it also gets one rule for the
  exact minute 5 minutes after the last press (`M H *`), so the frame wakes
  for the timeout. Each press re-pushes with a new minute. Returning to
  `photo` drops that rule.
- **Push only on change.** The ETag holds a hash of the settings last pushed;
  the server pushes when what it wants differs. A config edit (new schedule or
  timezone) reaches the frame on its next fetch.
- So setting up a frame is only: URL mode, the image URL, and the access token.
  Timezone and schedule come from the server.

### Wake-reason detection (esp32-photoframe)

`X-Rotation-Trigger`: `rotate_button` and `api` (the web UI's rotate, or a
script) are a press; `schedule`, a missing header and any unknown value are a
timer wake. A timer wake never changes the mode except for the timeout, so the
safe default is the timer.

### Frontends

Frames are defined in config. Each frame has a name, a **type** (which
frontend serves it) and the sources it uses (see Config). Routes are by frame
name, not by type: `GET /frame/{name}` dispatches to the frame's type. The
firmware's URL never has to change if a frame switches type.

- **esp32-photoframe** (type `esp32-photoframe`). Authenticates via the custom
  header (shared secret per frame), detects the wake reason, runs the mode
  machine, returns the image plus `ETag` and, when needed, `X-Config-Payload`.
  Returns `304` when state and content are unchanged. Never `304` on a button
  press.
- **emulator**: not a frame type. `GET /emulator/{name}` emulates the frame
  `{name}` as its configured type would behave, with that frame's sources. It
  serves one HTML page; JS calls an emulator endpoint that runs the same mode
  machine. The page holds the ETag
  like the frame does and shows the image at the frame's size. Controls: **Button**,
  **Next scheduled wake**, **+5 min**. The clock is simulated: the page sends
  its fake "now" and the wake reason explicitly. Calendar screens show the exact
  BMP the frame would get; photos show the undithered JPEG.
  Enabled by config/env; off unless enabled. (Builder's call on exact routes.)
- Future custom firmware: its own frontend over the same mode machine.

### Screens

**Orientation comes from the request.** The frame sends `X-Display-Width`,
`X-Display-Height` and `X-Display-Orientation` on every fetch. Renderers take
the target size as input (800×480 or 480×800) along with the palette, and every
screen needs a layout that works in both orientations. Photos are cropped to
whichever shape is asked for. The emulator has a landscape/portrait toggle.
Whether the firmware rotates a BMP the same way it rotates a JPEG in portrait
is something to confirm against the firmware source before building the
portrait layouts.

- **photo**: pick from the folder, decode, apply EXIF orientation, scale and
  crop to fill the requested size, encode JPEG. Let the frame dither.
- **today**: header with the date; all-day events at the top; timed events with
  start times, sorted; titles truncated to fit; maybe tomorrow's first event at
  the bottom if there's room. Pure panel colors, no anti-aliasing; BMP out.
- **week**: 7 days from today, compact. Layout is the builder's to design;
  iterate with the emulator.
- **Palette is an input to rendering.** Renderers take the palette of the
  frame's `device`: at minimum black/white (mono), and the 6-color Spectra set. Layouts
  must read correctly in mono; color is extra emphasis (e.g. red for "now" or
  the current day), mapped to black when the palette lacks it. The
  esp32-photoframe frontend picks 6-color for the E1002; a mono panel (e.g. an
  E1001, or a future firmware) just picks mono. Golden tests cover both.
  Exact styling: builder's call, refined with the owner via the emulator.

### Backends

- **Photos: folder.** A directory (NAS share mounted read-only into the pod).
  Recurse; accept JPEG and PNG. HEIC is not supported (needs cgo); the sync
  job must convert. Re-list periodically or on each request (it's small).
  Order: sort the file list and shuffle it with a seed of (frame's random seed,
  shuffle generation). The seed is picked at random the first time the server
  sees the frame and kept in the ETag. The ETag also carries a position; each
  scheduled wake moves it one step. Position `p` means generation `start + p / n`, index `p % n`, so the
  whole album is shown before anything repeats, then it reshuffles. Missed
  wakes or schedule changes don't skip photos. The ETag also holds a hash of
  the file list: when the folder's contents change, the frame gets a new seed
  and starts a fresh shuffle from position 0.
- **Calendar: ICS.** One or more feed URLs (secret). Fetch with a short
  in-memory cache (a few minutes); expand recurring events; handle time zones
  and all-day events. Merge all feeds. Use a maintained Go ICS library with
  recurrence support.
- **Per frame.** Each frame lists its own photo folder and calendar URLs.
  Frames that share a folder or a URL share the listing and the fetch cache
  internally (keyed by path or URL). Two frames sharing a folder still show
  different photos, since each has its own random seed.

### Config

**One file.** A single YAML file holds all configuration, secrets included
(ICS URLs, per-frame tokens). In k8s the whole file is one
Secret mounted into the pod; the path comes from a flag. The repo carries only
`config.example.yaml` with placeholder values. Everything about a frame lives
under that frame; the top level is only server settings.

```yaml
listen: ":8080"
emulator: true

frames:
  living-room:
    type: esp32-photoframe     # which frontend (firmware)
    device: reterminal-e1002   # which hardware: size and palette
    token: "…"                 # the frame's Access Token (sent as Authorization: Bearer)
    timezone: America/New_York # pushed to the frame; used for its schedule and the calendar
    photo_schedule: ["0 * *"]  # when the photo changes (firmware cron rules)
    photos: /photos/family
    calendars:
      - "https://calendar.google.com/calendar/ical/…/basic.ics"
  office:
    type: esp32-photoframe
    device: reterminal-e1002
    token: "…"
    timezone: America/New_York
    photo_schedule: ["0 7 *"]
    photos: /photos/art
    calendars:
      - "https://calendar.google.com/calendar/ical/…/basic.ics"
```

- `photo_schedule` is when the photo changes, per frame, in the firmware's
  cron syntax (`minute hour day-of-week`, up to 6 rules). It allows quiet
  hours, e.g. `0 7-22 *`.
- `timezone` is per frame. The server pushes it to the frame so the frame's
  cron runs in the same zone the server computes in, and the calendar (and
  any time drawn on it) uses it.
- `device` names an entry in a table in code: `reterminal-e1002` = 800×480,
  Spectra-6. A black-and-white panel (e.g. `reterminal-e1001`) is one more
  table entry. The frontend may check the size against `X-Display-Width/Height`.
- Metrics are always on at `/metrics`; no switch.

Not config: the mode cycle, the 5-minute timeout and the wake-reason rules are
constants in code.

### Deployment and releases

This repo holds code, releases and a Helm chart. The owner's homelab repo
holds the actual values and secrets, and pulls the chart.

- The repo is the server: `github.com/directionless/photo-frame-server`, Go
  module at the root, binary in `cmd/photo-frame-server`, packages in `pkg/`.
- Go binary, `CGO_ENABLED=0`, embedded fonts.
- When a release is cut, GitHub Actions builds prebuilt binaries (linux
  amd64/arm64, darwin) and a container image (distroless or scratch) and pushes
  the image to GHCR, e.g. with GoReleaser. The image is just the static binary,
  so building it costs little.
- **LAN only.** The server is never exposed publicly. The per-frame header
  token is there to keep frames from getting mixed up and to stop casual
  requests, not as real security. The emulator has no login.
- **HTTP or HTTPS.** Don't assume plain HTTP. The owner runs local HTTPS, and
  the emulator works better over it. The server itself speaks HTTP behind the
  homelab's TLS termination, and nothing in it depends on the scheme: no
  hardcoded `http://`, and any absolute URLs are built from the request
  (honoring `X-Forwarded-Proto`/`Host`). Frames can use an `https://` image
  URL; the firmware pins a private CA on first use.
- Helm chart in the repo: one replica, no PVC, the config Secret mounted as a
  file, the NAS share (one or more volumes) mounted read-only, health probe.
  Chart values point at the image, the existing Secret name and the volumes;
  they hold no secrets.
- `/healthz` plus a Prometheus `/metrics` endpoint following the owner's
  homelab conventions (the `service-metrics` skill).

### Testing

- Unit tests for the mode machine and wake detection with a fake clock: press
  sequences, timeouts, ETag round-trips, garbled ETags, config pushes.
- Golden-image tests for today/week renders from fixture events, and a check
  that rendered BMPs contain only the six palette colors.
- ICS parsing against fixture feeds with recurring and all-day events.
- The emulator is the manual end-to-end test; the real frame is the final one.

## Left to the builder

- Package layout, route names, ETag encoding format.
- Choice of ICS, YAML and drawing libraries (follow the go-projects skill for
  dependencies).
- Fonts (must be embeddable and freely licensed).
- Exact layouts of today/week, within the guidance above.
- Confirming BMP bit depth and the exact behavior of `X-Config-Payload` merges
  against the firmware source.

## Later

- Get the `X-Rotation-Trigger` patch merged upstream (aitjcize/esp32-photoframe#171).
- Server-side dither preview in the emulator (port of the esp32-photoframe
  algorithm, or `@aitjcize/epaper-image-convert` in a sidecar).
- Photos.app plugin that writes into the folder.
- Custom firmware and its frontend.
