# photo-frame-server

> [!NOTE]
> This project, code and documentation alike, was generated with an LLM.
> It has been tested only as far as the status note below says.
> Caveat emptor: check it yourself before you rely on it.

A small server for e-paper picture frames. It shows photos from a folder and
switches to a calendar when you press the frame's button:

- **Photos** change on a schedule (hourly, daily, or any cron rules), in a
  shuffled order that shows every photo once per pass before the next pass
  reshuffles. Editing an album doesn't restart the pass, and a photo added
  mid-pass shows later in this pass or in the next.
- **Button**: photo → today's schedule → the week → the next photo. With
  only one button, pressing all the way round is how you skip a photo.
- **Scheduled calendar**: frames can also show the calendar by themselves at
  set times, without a press (`calendar_schedule`, below). While it's up, the
  button switches between today and the week.
- **After 5 minutes** without a press, the frame returns to the photo it was
  showing.

The server keeps no state. Each frame carries its own place in the cycle in the
ETag it sends back, and the server pushes the frame's timezone and wake
schedule to it, so the next fetch happens when the server expects. The
schedule carries the wake after the next one too, as a spare: a frame that
crashes or drops the connection before it takes in an answer misses one wake,
not every wake until its next photo time.

Design: [docs/superpowers/specs/2026-11-29-frame-server-design.md](docs/superpowers/specs/2026-11-29-frame-server-design.md).

## Screens and the button

A frame is in one of two modes. In **photo mode** the button steps through
the calendar and on to the next photo, and the frame drifts back to its photo
5 minutes after the last press. **Calendar mode** is a scheduled window
(`calendar_schedule`): the button only switches between today and the week,
and the calendar stays up until the window ends.

Solid orange arrows are button presses; dashed teal arrows are time.

```mermaid
flowchart TB
  subgraph PR["Photo Mode"]
    direction TD
    PP["<b>Photo</b>"]
    PT["<b>Today</b>"]
    PW["<b>Week</b>"]
    PNP[New Photo]
  end

  subgraph SL["Calendar Mode · a scheduled window"]
    direction TD
    CT["<b>Today</b>"]
    CW["<b>Week</b>"]
  end

  PP ---> |press| PT
  PT ---> |press| PW
  PW ---> |press| PNP
  CT ---> |press| CW
  CW ---> |press| CT
  PNP --> PP

  CT -.-> |"15 min redraw"| CT
  PP -.-> |"photo schedule"| PNP
  PT -.-> |"5 min timeout*"| PP
  PW -.-> |"5 min timeout*"| PP
  PR -.-> |"window starts · today view"| CT
  PR -.-> |"window starts · week view"| CW
  SL -.-> |"window ends*"| PP

  linkStyle 0,1,2,3,4 stroke:#D85A30,stroke-width:2.5px
  linkStyle 5 stroke:#888780,stroke-width:1px
  linkStyle 6,7,8,9,10,11,12 stroke:#1D9E75,stroke-width:1.5px
  classDef gray fill:#F1EFE8,stroke:#5F5E5A,color:#2C2C2A
  classDef purple fill:#EEEDFE,stroke:#534AB7,color:#26215C
  classDef teal fill:#E1F5EE,stroke:#0F6E56,color:#04342C
  class PP,PNP gray
  class PT,PW purple
  class CT,CW teal
```

\* If a photo time passes while any calendar is up, the frame shows the new
photo when it returns, rather than the one from before. Pressing on to the
next photo counts as that change, so a photo is never skipped twice.

A few details the diagram leaves out:

- A switch between today and the week in calendar mode lasts until the frame
  next wakes on its own (a photo time, say); it then shows the window's own
  view again.
- When one window ends as the next begins, the frame goes straight to the
  next window's view.
- With esp32-photoframe's single button, pressing all the way round in photo
  mode is the only way to skip a photo.

## Supported frames

- Seeed reTerminal E1002 (800×480, 6-color) running
  [esp32-photoframe](https://github.com/aitjcize/esp32-photoframe) with the
  `X-Rotation-Trigger` patch
  ([aitjcize/esp32-photoframe#171](https://github.com/aitjcize/esp32-photoframe/pull/171)).
  Stock firmware works for photos, but its button can't change modes.

  Firmware that sends `X-Config-Format: 2` (v2.26.0 and later) refuses a
  pushed `rotate_cron`, so it gets its rules as `rotate_schedules`, under the
  schedule id it sends in `X-Rotation-Schedule`. That push replaces the
  frame's schedule list with that one schedule.

## Setting up a frame

In the frame's web UI:

1. Rotation mode: **URL**.
2. Image URL: `https://<server>/frame/<name>`, where `<name>` is the frame's
   name in the config.
3. Access Token: the frame's `token` from the config (or its secret file). The frame sends it as
   `Authorization: Bearer <token>`. Leave the custom HTTP header empty.

That's all. On its first fetch the server sets the frame's timezone, turns on
auto-rotate and sets its schedule.

## Config

One YAML file. See [config.example.yaml](config.example.yaml).

The secret fields (`token`, `icloud` and `calendars` entries) take either the
value itself or a ref, `{secret: NAME}`. A ref names a file in the directory
given by `-secrets-dir`, one file per secret, its contents the value
(surrounding whitespace is trimmed). With refs the config holds no secrets, so
it can live in git or a ConfigMap; see [secrets.example](secrets.example) for
the files the example refers to. A missing or empty secret file fails at
startup and with `-check-config`, naming the secret, never its value.

```yaml
token: {secret: LIVING_ROOM_TOKEN}   # read from <secrets-dir>/LIVING_ROOM_TOKEN
token: "a-plain-token"               # also fine, for a config you don't share
```

Secrets are read once, at startup. Every minute the server re-reads the ones
the config refers to, and if one has changed, it loads the config again with
the new values. If that works, it shuts down and exits with status 3, so
whatever runs it (Kubernetes, systemd with `Restart=always`) starts it again
with the new value. Each rotation shows as one container restart. If the new
values make an invalid config (a malformed album link, say), it logs the
error, sets `photo_frame_server_secrets_rejected` to 1, and keeps running
with the old values until the secret is fixed. Secret files the config
doesn't refer to are never read, so adding one doesn't restart anything.

- `photo_schedule`: when the photo changes, in the firmware's cron syntax
  (`minute hour day-of-week`), up to 5 rules. `["0 * *"]` is hourly,
  `["0 7 *"]` daily at 7:00, `["0 7-22 *"]` hourly during the day.
- `photos`: a list of sources, pooled and shuffled together. Each entry has
  exactly one of:
  - `directory`: a folder of JPEG and PNG files, subfolders included. HEIC is
    not supported; convert when syncing.
  - `icloud`: a public iCloud shared-album link, either the older style
    (`https://www.icloud.com/sharedalbum/#<token>`) or the newer
    (`https://photos.icloud.com/shared/album/<token>`). Treat it as a secret,
    like the calendar URLs. iPhone HEIC photos in an iCloud album arrive as
    JPEG; a newer-style album's photos come at 2048 pixels on the long side
    (Apple's medium size), and a HEIC photo without that size is skipped.
    The server lists each album at startup and every 20 minutes after, so a
    wake never waits on Apple for the listing.

  After each photo, the server prepares the frame's next screen in the
  background (and, with `photo_cache_dir` set, the one after it too), so the
  next wake is answered at once. The log's `photo screen` and `prefetched`
  lines say where each screen came from (`cache=`) and where the time went:
  `list_took`, `fetch_took` (downloading) and `draw_took` (decoding,
  resizing and encoding).

  Upgrading: `photos` used to be a single path and is now a list, so
  `photos: /path` becomes `photos:` followed by `- directory: /path`. The
  shuffle changed too (the frame's place in a pass is kept differently), so
  every frame starts one fresh shuffle once after upgrading to this version.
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
- `misfit`: what to do with a photo shaped for the frame turned the other
  way, such as a portrait on a landscape frame: `crop` centre-crops it to
  fill the screen, `skip` leaves it off this frame, `pair` shows two of them
  together, each cropped to half the screen (side by side on a landscape
  frame, stacked on a portrait one). With an odd number of such photos, one
  (a different one each pass) waits for the next pass, and a lone one never
  shows, so use `crop` for that. A photo within 25% of the frame's shape is always
  centre-cropped to fill the screen, and a photo that suits neither
  orientation, such as a square or a wide panorama, is shown whole on white
  bars. Default `crop`.
- `calendars`: Google Calendar "Secret address in iCal format" URLs (calendar
  settings → Integrate calendar).
- `calendar_schedule`: optional. A list of windows when the frame shows the
  calendar without a button press. Each has `days` (day of week, as in
  `photo_schedule`; 0 and 7 are Sunday), `from` and `to` (`HH:MM` in the
  frame's timezone; `to` is exclusive and must be later than `from`) and
  `view` (`today` or `week`). Windows on the same day can't overlap, though
  one may start when another ends. Pressing the button during a window
  switches between today and the week; the calendar stays up until the
  window ends (see [Screens and the button](#screens-and-the-button)).
  During a `today` window the server refreshes the calendar every 15 minutes.

Check a config without starting the server:

```bash
photo-frame-server -config config.yaml -secrets-dir secrets/ -check-config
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
and a portrait switch. A "Calendar window" switch, with a today/week choice,
acts as if a calendar window were scheduled all day, so you can try calendar
mode without one in the config. `/emulator/<name>/sequence?etag=<ETag>`
(the "Sequence" link, once the frame has an ETag) lays out the frame's whole
pass as thumbnails, with the screens already shown dimmed and the current one
outlined; `orientation=portrait|landscape` defaults to the ETag's. Without
`etag` it shows the real frame's pass, from the ETag of its last fetch (the
"Frame's sequence" link). The server keeps that only in memory, so after a
restart it waits for the frame's next fetch. Each `frame fetch` log line
also carries the answer's `etag`. It runs the same code path as a real frame. It has no
login; keep the server on your LAN.

## Running it

Each release has static binaries for linux (amd64, arm64) and macOS (arm64),
their `SHA256SUMS`, build provenance, a container image,
`ghcr.io/directionless/photo-frame-server:<version>`, and a Helm chart (see
Helm below). Endpoints:
`/frame/<name>`, `/emulator/<name>`, `/healthz` (liveness: the server is
up), `/readyz` (readiness: 503 until the startup iCloud album listings have
finished or failed, 60 s at most), `/metrics` (Prometheus).

`photo-frame-server -version` prints the version, which `/metrics` also
reports as `service_build_info`.

When a frame reports a battery below 10% (its `X-Battery-Percentage`
header), every screen it gets has a red "Battery Low" bar across the top,
until it reports 10% or more. No setting is needed. `/metrics` has each
frame's last reading as `photo_frame_server_battery_percent{frame}` and
`photo_frame_server_battery_low{frame}` (1 while the bar is shown); a frame
has neither until it first sends a reading.
`photo_frame_server_secrets_rejected` is 1 while changed secrets are being
rejected as invalid (see Config).

`photo_frame_server_lost_answers_total{frame}` counts answers a frame never
showed. The firmware keeps the ETag of the picture on its panel, so a fetch
that comes back with the ETag of an earlier answer means the ones since were
lost: it crashed before drawing them, the download dropped, or the display
failed. The fetch is logged at WARN with `lost_answers=`. The server keeps
the last 8 answers per frame in memory only, so the first fetch from each
frame after a restart isn't checked. It is counted when the frame next
fetches, so `increase(photo_frame_server_lost_answers_total[1h]) > 0` alerts
on it whatever the schedule.

Where the time goes, as histograms, in layers: `http_*` is every request
by route, `frame_request_*` is time a frame spends waiting for its answer,
and `background_*` is work no frame waits on.

- `photo_frame_server_http_request_duration_seconds{handler,method,code}`:
  every request, by route pattern (such as `GET /frame/{name}`, or `none`
  when no route matched), method and status. Its `_count` is the request
  count, so 401s from a frame with the wrong token show up there.
- `photo_frame_server_frame_request_seconds{frame,screen}`: answering a
  frame, by the screen it got (`photo`, `today` or `week`).
- `photo_frame_server_frame_request_photo_seconds{frame,stage}`: the photo
  screen's part of that, by stage: `list` (waiting for listings), `fetch`
  (downloading a screen's photos) and `draw` (decoding, resizing, encoding).
  The stages don't overlap; a screen found ready has no fetch or draw.
- `photo_frame_server_background_prefetch_seconds{frame,stage}`: preparing
  the next screens, `fetch` and `draw`.
- `photo_frame_server_background_album_list_seconds{album,api,result}`:
  listing an iCloud album. `album` is where it's configured (such as
  `frames.living-room.photos[1]`; an album shared by frames takes the first
  frame's, in name order), never its link; `api` is `sharedstreams` for an
  older-style link or `cloudkit` for a newer one; `result` is `ok` or
  `error`.

The disk cache reports `photo_frame_server_photo_cache_bytes`, `_entries`,
`_max_bytes` and `_evictions_total`; `photo_frame_server_photo_cache_total`
counts each lookup's result.

### Helm

Each release pushes the chart to GHCR as an OCI chart, versioned like the
release. The chart pins that release's image by digest, so pinning the
chart (by version, or by digest as Flux can) pins the image too; leave
`image.tag` and `image.digest` unset. Install it with a values file that
holds the config and names the Secret with its secrets:

```bash
helm install photo-frames oci://ghcr.io/directionless/charts/photo-frame-server --version X.Y.Z -f values.yaml
```

The same chart is attached to each GitHub release, if you'd rather install
from there:

```bash
helm install photo-frames https://github.com/directionless/photo-frame-server/releases/download/vX.Y.Z/photo-frame-server-X.Y.Z.tgz -f values.yaml
```

```yaml
# values.yaml
config:            # the config file, as YAML; rendered into a ConfigMap
  frames:
    living-room:
      type: esp32-photoframe
      device: reterminal-e1002
      token: {secret: LIVING_ROOM_TOKEN}
      timezone: America/New_York
      photo_schedule: ["0 * *"]
      photos:
        - directory: /photos/family
        - icloud: {secret: FAMILY_ALBUM_URL}
      calendars:
        - {secret: FAMILY_CALENDAR_URL}
secrets:
  existingSecret: photo-frame-secrets   # one key per {secret: NAME}
photoVolumes:      # mounted read-only at the paths the config uses
  - name: family
    mountPath: /photos/family
    volume:
      nfs:
        server: nas.lan
        path: /volume1/photos/family
```

Changing `config` rolls the pod. To manage the ConfigMap yourself instead,
set `existingConfigMap.name` (and `existingConfigMap.key`, default
`config.yaml`). The chart can't see changes to a ConfigMap it doesn't render,
so editing yours doesn't restart the pod: run `kubectl rollout restart`, or
set your own `checksum/config` in `podAnnotations`.

The chart mounts the whole Secret at `/etc/photo-frame-server/secrets` and
passes it as `-secrets-dir`. Create it however you like; with
[External Secrets](https://external-secrets.io), `dataFrom.extract` turns every
field of one store entry into a key, so adding a frame is a new field plus a
config change:

```yaml
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: photo-frame-secrets
spec:
  refreshInterval: 1h
  secretStoreRef:
    kind: ClusterSecretStore
    name: my-store
  target:
    name: photo-frame-secrets
  dataFrom:
    - extract:
        key: photo-frames    # an entry with LIVING_ROOM_TOKEN, FAMILY_CALENDAR_URL, ...
```

When ESO updates the Secret, kubelet updates the mounted files within a
minute or two, and the server exits to reload them (see Config): a rotation
takes effect within about three minutes, with no extra controller. A value
that makes an invalid config is rejected and the server keeps the old one.

Rollouts don't leave frames without a server: the chart starts the new pod
first (`maxSurge: 1`, `maxUnavailable: 0`), routes to it only once `/readyz`
passes, and gives a stopping pod `shutdownDelaySeconds` (default 5) of
continued serving before it shuts down, using the native `preStop` sleep
(Kubernetes 1.30+; set 0 to turn it off). An exit to reload secrets restarts
the same container, so a frame waking in those few seconds gets no answer and
tries again at its next wake.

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

The chart's source is in
[deploy/helm/photo-frame-server](deploy/helm/photo-frame-server).

## Development

Needs Go, and `brew install golangci-lint actionlint zizmor`.

```bash
make hooks   # once per clone: run the checks on commit and push
make check   # lint, workflows, guard, tests, govulncheck
make build   # ./photo-frame-server, versioned from git describe
make dist    # every release binary and SHA256SUMS, in dist/
```

The commit hook runs `make lint workflows guard`: golangci-lint (config in
`.golangci.yml`, including an allowlist of modules), `go mod tidy`,
actionlint and zizmor on the GitHub workflows, and `scripts/guard`, which stops private calendar URLs, home directory paths and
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
`.github/workflows/release.yml`, which runs the checks, then `make dist`,
pushes the image, and publishes the GitHub release with every asset in place.
Turn on release immutability in the repository settings, so a published
release's tag and assets can't change.
