# photo-frame-server

A small server for e-paper picture frames. It shows photos from a folder and
switches to a calendar when you press the frame's button:

- **Photos** change on a schedule (hourly, daily, or any cron rules), in a
  shuffled order that shows every photo before repeating.
- **Button**: photo → today's schedule → the week → back to photos.
- **Scheduled calendar**: frames can also show the calendar by themselves at
  set times, without a press (`calendar_schedule`, below).
- **After 5 minutes** without a press, the frame returns to the photo it was
  showing.

The server keeps no state. Each frame carries its own place in the cycle in the
ETag it sends back, and the server pushes the frame's timezone and wake
schedule to it, so the next fetch happens when the server expects.

Design: [docs/superpowers/specs/2026-11-29-frame-server-design.md](docs/superpowers/specs/2026-11-29-frame-server-design.md).

## Supported frames

- Seeed reTerminal E1002 (800×480, 6-color) running
  [esp32-photoframe](https://github.com/aitjcize/esp32-photoframe) with the
  `X-Rotation-Trigger` patch
  ([aitjcize/esp32-photoframe#171](https://github.com/aitjcize/esp32-photoframe/pull/171)).
  Stock firmware works for photos, but its button can't change modes.

## Setting up a frame

In the frame's web UI:

1. Rotation mode: **URL**.
2. Image URL: `https://<server>/frame/<name>`, where `<name>` is the frame's
   name in the config.
3. Access Token: the frame's `token` from the config. The frame sends it as
   `Authorization: Bearer <token>`. Leave the custom HTTP header empty.

That's all. On its first fetch the server sets the frame's timezone, turns on
auto-rotate and sets its schedule.

## Config

One YAML file, with secrets in it (calendar URLs, frame tokens), so keep the
real one out of git. See [config.example.yaml](config.example.yaml).

- `photo_schedule`: when the photo changes, in the firmware's cron syntax
  (`minute hour day-of-week`), up to 6 rules. `["0 * *"]` is hourly,
  `["0 7 *"]` daily at 7:00, `["0 7-22 *"]` hourly during the day.
- `photos`: a list of sources, pooled and shuffled together. Each entry has
  exactly one of:
  - `directory`: a folder of JPEG and PNG files, subfolders included. HEIC is
    not supported; convert when syncing.
  - `icloud`: a public iCloud shared-album link
    (`https://www.icloud.com/sharedalbum/#<token>`). Treat it as a secret,
    like the calendar URLs. iPhone HEIC photos in an iCloud album arrive as
    JPEG.

  Upgrading: `photos` used to be a single path and is now a list, so
  `photos: /path` becomes `photos:` followed by `- directory: /path`. Every
  frame starts a fresh shuffle once after upgrading.
- `photo_cache_dir` and `photo_cache_max_mb` (top level): a directory, shared
  by all frames, that keeps finished images so a repeat costs no download or
  resize, and the most space it may use in MB (default 500). Without
  `photo_cache_dir` nothing is cached on disk. If the directory can't be
  used, the server logs a warning and runs without it. The flags
  `-photo-cache-dir` and `-photo-cache-max-mb` override both settings; the
  Helm chart uses them.
- `chyron`: `true` draws each photo's date (month and year) and place on a
  bar along its bottom edge. The date comes from the photo's EXIF, or the
  source's own date; the place from its GPS position, matched offline to the
  nearest city in the built-in list (see Place names), worded for the
  frame's country. A missing date or place is left out, and a photo with
  neither gets no bar. Default `false`.
- `calendars`: Google Calendar "Secret address in iCal format" URLs (calendar
  settings → Integrate calendar).
- `calendar_schedule`: optional. A list of windows when the frame shows the
  calendar without a button press. Each has `days` (day of week, as in
  `photo_schedule`; 0 and 7 are Sunday), `from` and `to` (`HH:MM` in the
  frame's timezone; `to` is exclusive and must be later than `from`) and
  `view` (`today` or `week`). Windows on the same day can't overlap, though
  one may start when another ends. Pressing the button during a window
  dismisses it until it ends: the frame cycles as usual (today → week →
  photo) and won't return to the scheduled view.
  During a `today` window the server refreshes the calendar every 15 minutes.

Check a config without starting the server:

```bash
photo-frame-server -config config.yaml -check-config
```

## Place names

The city list in `pkg/chyron/places/data/` is derived from
[GeoNames](https://www.geonames.org) (cities with 5000+ people, region,
country and time zone names), licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). To refresh it from
the latest dump, run `make generate-placesdb` (needs the network) and commit
the result; a quarterly workflow does this and opens a pull request.

## Debugging

`-debug` logs every HTTP request and response with all their headers
(the token redacted), and each frame fetch's state before and after, decoded
from the ETag. It's for setting up a frame: leave it off in production.

```bash
photo-frame-server -config config.yaml -debug
```

In the Helm chart, set `debug: true`.

## Emulator

With `emulator: true`, `https://<server>/emulator/<name>` shows a frame in the
browser with its button, a simulated clock ("Next scheduled wake", "+5 min")
and a portrait switch. It runs the same code path as a real frame. It has no
login; keep the server on your LAN.

## Running it

Each release has static binaries for linux (amd64, arm64) and macOS (arm64),
their `SHA256SUMS`, build provenance, and a container image,
`ghcr.io/directionless/photo-frame-server:<version>`. Endpoints:
`/frame/<name>`, `/emulator/<name>`, `/healthz`, `/metrics` (Prometheus).

`photo-frame-server -version` prints the version, which `/metrics` also
reports as `service_build_info`.

### Helm

The chart is in [deploy/helm/photo-frame-server](deploy/helm/photo-frame-server).
Create a Secret with the config file, then point the chart at it and mount the
photo folders at the paths the config uses:

```bash
kubectl create secret generic photo-frame-config --from-file=config.yaml
```

```yaml
config:
  existingSecret: photo-frame-config
photoVolumes:
  - name: family
    mountPath: /photos/family
    volume:
      nfs:
        server: nas.lan
        path: /volume1/photos/family
```

The chart gives the server a photo cache on an `emptyDir` volume, so there is
no storage to provision: it lasts as long as the pod and starts empty after a
restart, which only costs a few extra downloads. It overrides any
`photo_cache_dir` in the config. Change its size, or set `dir` blank to run
without it:

```yaml
photoCache:
  dir: /var/cache/photo-frame-server
  sizeMB: 500
```

## Development

Needs Go and golangci-lint (`brew install golangci-lint`).

```bash
make hooks   # once per clone: run the checks on commit and push
make check   # lint, guard, tests, govulncheck: what CI runs
make build   # ./photo-frame-server, versioned from git describe
make dist    # every release binary and SHA256SUMS, in dist/
```

The commit hook runs `make lint guard`: golangci-lint (config in
`.golangci.yml`, including an allowlist of modules), `go mod tidy`, and
`scripts/guard`, which stops private calendar URLs, home directory paths and
files over 1 MB from being committed. The push hook runs `make test vuln`.

Calendar screens have golden images in `pkg/render/testdata/golden`;
regenerate them after an intended layout change with:

```bash
go test ./pkg/render/ -run TestGolden -update
```

## Releasing

```bash
make release-patch   # or release-minor, release-major
```

That tags the next version and pushes the tag. The push runs
`.github/workflows/release.yml`, which runs `make check` and `make dist`,
pushes the image, and publishes the GitHub release with every asset in place.
Turn on release immutability in the repository settings, so a published
release's tag and assets can't change.
