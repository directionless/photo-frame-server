# Photo sources — design

Date: 2026-11-30
Status: approved 2026-11-30

## Intent

Today a frame shows photos from a single folder on disk. The owner wants each
frame to show photos from one or more sources: folders and **iCloud shared
albums**, combined on one frame. More backends may come later, so the code
that finds photos should be a clean, swappable piece rather than a special
case.

Private iCloud albums are out of reach: Apple has no API for them, and the
open-source clients fake a browser login that needs a two-factor code every
month or two. A **public shared album** (one with a "public website" link) is
the compromise. Its link holds a long secret token, which is the same kind of
security as the Google Calendar secret iCal URLs the server already uses.

This spec also covers an optional **cache of finished images** and
**prefetching the next photo**, since an album photo has to be downloaded (up
to ~9 MB) and resized for every refresh otherwise.

The chyron (date and place drawn on the photo) is a separate spec,
`2026-11-30-chyron-design.md`, built after this one.

## The pipeline

A photo screen is made in these stages. This spec builds all but 6 and 7, and
leaves the seams for them.

1. **Sources** list their photos.
2. **Pick** chooses the photo from all of a frame's sources together, with the
   existing shuffle (`photos.Pick`). The shuffle is seeded per frame: the seed
   and position travel in the frame's ETag, and the seed is re-rolled whenever
   the set of photos changes (`ListHash` over every source's photos), so an
   added or removed photo starts a fresh shuffle. Every photo shows once
   before any repeats. Nothing about that changes; it now spans all sources.
3. **Cache lookup**: the prefetched image, then the disk cache. On a hit,
   send it and stop.
4. **Open** the photo from its source.
5. **Resize** to the screen (the existing `photos.Prepare`, changed to take
   a reader).
6. **Chyron** (other spec).
7. **Dither** (future; not built now). Only for frames whose firmware can't
   dither itself. It comes after the chyron, because the chyron's see-through
   bar must be blended in full colour first.
8. **Encode**, then **store** in the cache.
9. **Prefetch**: after answering, prepare the frame's *next* photo in the
   background (stages 3–8), so the next wake is a cache hit.

## Goals

- A frame's `photos` is a list of sources: any number of folders and iCloud
  albums, all shuffled together.
- An iCloud album works with no disk at all.
- A frame's next photo is usually ready before the frame asks for it.
- An optional cache directory, shared by all frames, holds finished images so
  a repeat costs no download and no resize.
- Adding a backend later means writing one type that satisfies a small
  interface and one config key; nothing in `screens` changes.

## Non-goals

- Private iCloud albums, or anything that needs an Apple ID login.
- Videos. Album entries that are videos are skipped. Live Photos show their
  still.
- Per-source options (weights, chyron on/off per source). Options live on the
  frame. The config shape leaves room for per-source options later.
- Server-side dithering. Only its place in the pipeline is fixed here.
- Downloading a smaller copy from Apple. The album offers only a ~340 px
  thumbnail, too small for an 800×480 panel, and the full-size copy.
- **Frames with no photos** (calendar only). Possible, but it changes the
  button cycle and the timeout in `pkg/mode`, so it's a separate change.
  `photos` stays required here.

## Anti-goals

- The album token anywhere but the config file: not in logs, error messages,
  metrics labels, cache file names or the emulator page.
- Requiring a disk. The cache is optional; the defaults need no volume, which
  keeps "no persistent volume" from the original design true.
- HEIC decoding, cgo or a new image library. Apple already serves iPhone HEIC
  uploads as JPEG (verified below).

## What Apple's shared-album API does (verified 2026-11-30)

This is unofficial and undocumented; the iCloud album web page uses it. It was
checked against a real album with photos from a Sony camera and from iPhones
(including HEIC originals).

The public link looks like
`https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn` (the part after `#` is the
**token**; real ones are longer and may contain letters, digits, `_` and `-`).

1. **Listing.** `POST https://p23-sharedstreams.icloud.com/<token>/sharedstreams/webstream`
   with `Content-Type: text/plain` and body `{"streamCtag":null}`.
   - The first answer is usually **HTTP 330** with an `X-Apple-MMe-Host`
     header (and the same field in a JSON body) naming the album's real host,
     e.g. `p105-sharedstreams.icloud.com`. Repeat the request there. The host
     doesn't change for an album, so remember it.
   - The real answer is JSON with `streamName` (the album's title), a
     `streamCtag` (changes when the album changes), owner names, and `photos`:
     an array with, per photo, `photoGuid`, `dateCreated` (capture time, UTC,
     e.g. `2025-12-29T12:47:16Z`), `caption`, `width`, `height`,
     `mediaAssetType` (absent for photos; `"video"` for videos, per community
     scripts; not yet seen), and `derivatives`: a map from a size label to
     `{checksum, fileSize, width, height}`.
   - Each photo has two derivatives: a ~340 px thumbnail and the big one. The
     map key is **not** reliable as a size (an original 6192×4128 file was
     keyed `"2304"`), so choose the derivative with the largest
     `width × height`.
2. **Download links.** `POST https://<host>/<token>/sharedstreams/webasseturls`
   with body `{"photoGuids":["<guid>", ...]}`.
   - Answers `{"items": {<checksum>: {url_location, url_path, url_expiry}},
     "locations": {...}}`. The download URL is
     `https://<url_location><url_path>`.
   - Links expire about 20 minutes after they're issued. Ask for them just
     before downloading; don't keep them.
3. **Download.** A plain `GET` of that URL. What came back:
   - Camera JPEGs: the **original file**, full size (6192×4128, 8.5 MB), EXIF
     intact.
   - iPhone photos, HEIC originals included: a **JPEG** with the long edge at
     2048 px, EXIF intact (capture date with time-zone offset, GPS, camera).

Not checked: whether the same photo in two albums has the same `checksum`.
The design assumes it does (it's a content hash), and works either way (see
"Duplicates").

## Approaches

**Where the album's photos live between refreshes.**

- *Sync the album into a local folder* and reuse the folder code unchanged.
  Simplest code, but needs disk for every original (GBs for a big album). The
  owner ruled this out: frames may not have the space.
- *Fetch on demand behind a small interface* (chosen). The listing is
  refreshed every few minutes and one photo is downloaded per new picture.
  Prefetching moves that download off the frame's request. The optional cache
  keeps only finished, screen-sized images (~50–150 KB each).

**When to prefetch.**

- *Right after answering a photo request* (chosen). The next photo is already
  known at that point (the frame's next timer wake shows position + 1), and
  this needs no knowledge of the schedule.
- *Shortly before the next scheduled wake*, using the frame's cron rules. The
  listing would be fresher, but it adds timing logic for little gain: an album
  change in between only means the prefetched image goes unused.

**Config shape.**

- *A key per backend* (`photo_directories: [...]`, `photo_icloud: [...]`).
  Readable, but every new backend is a new frame field, and per-source options
  later would need parallel keys.
- *One list of typed entries under `photos`* (chosen by the owner). Each entry
  names exactly one backend; repeat entries for several folders or albums.
- *Named sources at the top level, referenced by frames.* Puts each album
  secret in one place, but is more structure than a few frames need.

## Design

### Config

```yaml
# Optional. Finished images are cached here, shared by all frames; without
# it nothing is written to disk.
photo_cache_dir: /var/cache/photo-frame-server
photo_cache_max_mb: 500   # optional; default 500

frames:
  living-room:
    ...
    photos:
      - directory: /photos/family
      - directory: /photos/trips
      - icloud: "https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn"
      - icloud: "https://www.icloud.com/sharedalbum/#B0bXXXXXXXXXXX"
```

- `photos` is required and must have at least one entry.
- Each entry is a mapping with exactly one key, `directory` or `icloud`.
  Unknown keys, or two keys in one entry, are errors that name the entry
  (e.g. `frames.living-room.photos[2]`). Anything else that isn't this shape,
  the old `photos: /some/path` included, is an ordinary YAML decode error; no
  special message.
  An unknown key is reported by YAML with its line number (via strict
  decoding) rather than by entry index.
- `icloud` must be `https://www.icloud.com/sharedalbum/#<token>` with a token
  of `[A-Za-z0-9_-]+`. Validation errors must not echo the token.

`config.example.yaml`, `example/config.yaml` and the README change to match.

### Photos and sources (package `photos`)

```go
// A Photo is one picture from one source.
type Photo struct {
    Source      Source // where it comes from; set by the source
    Name        string // unique within Source; its place in the shuffle
    Fingerprint string // identifies these exact bytes, across all sources
}

// A Source supplies photos. Implementations are safe for concurrent use.
type Source interface {
    // String names the source for people: logs and errors. Never a secret.
    String() string
    // List returns the photos, sorted by Name. The listing may be up to a
    // few minutes old: sources cache it (folders 1 minute, albums 5). On a
    // failed refresh it returns the last good listing if it has one.
    List(ctx context.Context) ([]Photo, error)
    // Open returns the photo's contents. The caller closes it. Reading may
    // fail partway with an error for files over a size limit.
    Open(ctx context.Context, p Photo) (io.ReadCloser, error)
}
```

- **Identity lives in the struct**, not in prefixed names. A `Photo` carries
  its `Source`, so nothing needs a "source ID" string.
- **`Fingerprint` is derived, never stored or counted up.** It is whatever
  the source already knows that changes exactly when the bytes change:
  - iCloud: `icloud:` + the chosen derivative's `checksum`, which is Apple's
    hash of the file's content.
  - Folder: `file:` + absolute path + size + modification time. Not a
    content hash: hashing would mean reading every photo on every listing,
    which is slow on a NAS with thousands of files. Size plus modification
    time is what `make` and `rsync` rely on too.
- **`Folder`** becomes a `Source`. Name = the relative path it lists today.
  `String()` = the path. Its listing rules (hidden files, NAS folders,
  last-good fallback, one-minute reuse) don't change.
- **`ICloudAlbum`** (new). Name = `photoGuid`. `String()` =
  `iCloud album "<streamName>" (frames.living-room.photos[2])`: the album's
  title once it has been listed, and always the config entry where it was
  first declared, which is known at start-up and is never a secret.
- **`Pool`** combines a frame's sources. Its listing is every source's photos
  in config order (source 0's sorted photos, then source 1's, ...). `Pick`
  and `ListHash` change to take `[]Photo`; the shuffle key for each photo is
  its source's position in the frame's list plus its `Name`. A source that
  fails with no last-good listing contributes nothing and logs a warning; the
  others still show.
- **Duplicates:** if two sources on one frame yield photos with the same
  `Fingerprint`, the pool keeps the first. The same photo in two albums is
  assumed to share Apple's checksum; if it ever doesn't, it simply shows
  twice, which is harmless.
- Frames whose config lists the same source (same type and value) share one
  `Source` value, as frames sharing a folder path do today.

`screens.Frame.Photos` becomes a `*photos.Pool`. `renderPhoto` keeps its
try-up-to-5 fallback: a photo that fails to download, decode or resize is
skipped for the next in the shuffle.

### `ICloudAlbum` behaviour

- **Listing refresh mostly follows the calendar's pattern**
  (`pkg/calendar/ics.go`, commit 88efb9f), with one addition for frames that
  change photo rarely:
  - **Fresh** (under 5 minutes old): `List` returns it.
  - **Stale** (5 minutes to 1 hour): `List` returns it at once and starts a
    background refresh (one at a time per album).
  - **Old** (over 1 hour, or none yet): `List` refreshes **while the request
    waits**, for at most 5 s (within the photo budget). If that doesn't
    finish in time, it returns the old listing (or nothing, at first start)
    and the refresh carries on in the background.
  - The "old" rule is what makes a once-a-day frame see album changes at its
    next photo change, not a day later: without it, a daily wake would show
    a 24-hour-old listing and only refresh afterwards.
  - Refreshes use their own context (`context.Background()` plus a 15 s
    limit), not the frame's request, so a frame hanging up never counts as
    an album failure; the request merely stops waiting. A refresh that fails
    keeps the last good listing (logged as a warning).
- **Host:** start at `p23-sharedstreams.icloud.com`; on 330, switch to the
  host in `X-Apple-MMe-Host` and remember it. Follow at most one 330 per
  request. If the remembered host later fails, go back to `p23` next time.
- **Skipping:** entries with `mediaAssetType` of `"video"` are dropped, and so
  is any entry with no derivatives.
- **Open:** one `webasseturls` call for that photo's GUID, then one `GET`,
  read **fully into memory** before `Open` returns (capped at 50 MB; a larger
  photo is an error and skipped). It returns a reader over those bytes.
  Buffering here is deliberate: `Prepare` decodes while holding the single
  render slot, and streaming a slow download through it would make every
  other frame wait on the network. The existing 64 MP decode limit in
  `Prepare` still applies.
- **HTTP:** the shared `*http.Client` from `main` (its 30 s timeout is an
  outer bound; the limits here are shorter). A generic `User-Agent` such as
  `photo-frame-server/<version>`.
- **Errors and logs** name the album by `String()`, never by URL or token.
- **Album gone or unshared:** whatever Apple answers is treated as a failed
  refresh (last good listing kept). If the server starts with no listing, the
  album contributes nothing until it works.

### Time budget per frame request

The HTTP server's `WriteTimeout` is 30 s, so a photo request must finish well
inside it. `renderPhoto` gets a **20 s photo budget** (a context deadline
derived from the request). Each `Open` (link call plus download) is bounded by
that deadline and by its own 15 s limit, whichever comes first. The
try-up-to-5 fallback stops early when the budget is spent. An 8.5 MB original
in 15 s needs about 5 Mbit/s. If the budget runs out with nothing drawn, the
frame gets the existing "No photos" screen for this wake and tries again next
time. `List` and `Open` take the request's context and honour its deadline;
work meant to outlive the request (background refreshes, prefetch) detaches
from it internally. With prefetch working, the budget is rarely touched.

### Prefetch

- After a photo request is answered, the server works out the frame's next
  photo: `Pick` at position + 1 with the state it just sent. That is what the
  frame's next timer wake will ask for, unless the button changes mode (then
  the same photo comes back later anyway) or the photo set changes.
- **Album changes win over the prefetch.** The next request lists first (with
  the "old listing" rule above). If the set of photos changed, the shuffle
  re-seeds, the prefetched image goes unused, and the new pick is fetched in
  the request. So a prefetch can cost a wasted download, but never shows a
  removed photo or hides a new one for longer than one photo change.
- It runs stages 3–8 for that photo in the background, with its own 60 s
  limit (no frame is waiting), at most one at a time per frame.
- The result goes into a **per-frame in-memory slot** (one finished image,
  ~100 KB, keyed like the cache), and into the disk cache if there is one.
  So prefetch works without a disk.
- Lookup (stage 3) checks the slot first, then the disk cache.
- A failed prefetch is logged at debug level and otherwise ignored; the
  request path tries again normally.

### `Prepare`

`Prepare(path string, size)` becomes `Prepare(r io.Reader, size)`, and
sources hand out readers (`Open`) rather than byte slices: everything
downstream (Go's `image.Decode` and `image.DecodeConfig`, the EXIF reader)
takes a reader, and nothing needs a path.

`Prepare` looks at the start of the file twice before decoding it (the pixel
size check and the EXIF orientation), and a reader can only be read once. So
it wraps the reader in a `bufio.Reader` with a **256 KB buffer** and
`Peek`s the header: EXIF and the JPEG/PNG size both sit near the start (an
EXIF block is at most 64 KB). It runs `DecodeConfig` and the EXIF parse on
the peeked bytes, then decodes the image from the same buffered reader in
one pass. A file whose size header isn't within the first 256 KB is an error
and skipped (no photo seen so far comes close).

The win is that no source has to hold a whole file in memory just to hand it
over: a folder photo streams straight from disk. The iCloud source still
buffers, for the render-slot reason above. Memory is dominated by the
decoded image either way (~100 MB for a 6192×4128 original), so this is about
a clean interface more than about savings. The 64 MP limit, the single render
slot and the orientation handling stay as they are.

### Cache

- Enabled only when `photo_cache_dir` is set. One cache for all frames; the
  directory is created if missing.
- **Key:** SHA-256 over the photo's `Fingerprint`, the output size (which
  covers portrait vs. landscape), a **render version** constant in code, and
  the frame's **render options**. Render options are the per-frame settings
  that change the drawn image: none in this spec; the chyron spec adds its
  own. Frames with the same size and options share entries, and the same
  photo reached through two sources is one entry. Anything that changes how
  an image is drawn bumps the render version.
- **Layout:** `<dir>/<first 2 hex of key>/<key hex>`, so no folder holds more
  than a few hundred files and no path or secret appears in a file name.
- **Value:** the finished, encoded image exactly as sent (today a JPEG), plus
  its content type.
- **Writes** go to a temp file in the same directory and are renamed into
  place, so a crash never leaves half a file.
- **Size cap without rescanning:** at start-up, one walk of the directory
  builds an in-memory index (key → size, last used, taken from the file's
  modification time). After that the index is updated on every write and hit
  and the directory is never rescanned. When a write takes the total over
  `photo_cache_max_mb`, the least recently used entries are deleted until it
  is under 90% of the cap. A hit also touches the file's modification time
  (best effort), so the order survives a restart. No index is written to
  disk: rebuilding it from the files can't drift out of date.
- **Failures** (unwritable dir, full disk, corrupt file, a file deleted behind
  the index's back) are logged and treated as a miss. The cache never stops a
  photo from showing.

### Metrics

Follow the homelab service-metrics conventions already in `pkg/metrics`.
Frames are a small fixed set from config, so a `frame` label is fine (as
`photo_frame_server_wakes_total` already has); sources, albums and photos are
never labels.

- An iCloud listing that succeeds records the existing `photo_list` activity.
- A new `photo_fetch` activity is recorded when a photo is read from any
  source.
- `photo_frame_server_photo_cache_total{frame, result}`, where result is
  `hit_prefetch`, `hit_disk` or `miss`.
- `photo_frame_server_photo_errors_total{frame, stage}`, where stage is
  `list`, `read`, `decode` or `budget` (ran out of time). Counted on the
  request path and in prefetch.
- Both are initialised to zero per frame at start-up, as `InitFrame` does for
  wakes.

## Testing

- iCloud: an `httptest` server that plays Apple's role (330 redirect, listing,
  asset URLs, download), driven by fixture JSON trimmed from the real album.
  **Strip owner and contributor names from fixtures.** Cases: redirect
  followed and remembered; video and derivative-less entries skipped; the
  largest derivative chosen when the key lies; failed refresh keeps the last
  listing; background refresh doesn't block `List`; oversize body refused;
  token never appears in any log line or error (capture slog output in the
  test).
- Pool: config order kept; a failing source doesn't hide the others; equal
  fingerprints de-duplicated; `ListHash` changes when a photo is added to any
  source.
- Config: the list form parses; empty list, unknown key, two keys in one
  entry and a malformed iCloud URL are errors naming the entry; the token
  isn't in the error text.
- Prefetch: after a photo request, the next position's image is in the slot
  and the next request doesn't call `Open` (a fake source counts calls).
- Cache: hit skips `Open`; a fingerprint change misses; the index rebuilds
  from disk on start-up; eviction keeps under the cap; an unwritable dir
  still renders.
- Budget: a source whose `Open` hangs makes `renderPhoto` return within the
  budget.
- Listing freshness: with a fake clock, a 10-minute-old listing is returned
  at once and refreshed in the background; a 2-hour-old one is refreshed
  before `List` returns; a refresh that takes longer than 5 s returns the
  old listing.
- Prepare: a file whose size header is past 256 KB is skipped with an error;
  a folder photo is decoded without being read fully into memory first.
- Existing folder, screens and frontend tests keep passing with `Folder`
  behind `Source`.
- No test talks to the real iCloud.

## Left to the builder

- File layout inside `pkg/photos` (e.g. `source.go`, `icloud.go`,
  `pool.go`, `cache.go`, `prefetch.go`), or subpackages if that reads better.
- Where prefetch is triggered from (the esp32 handler after writing the
  response, or `screens`), as long as it never delays the response.
- Exact log wording.

## Calls made in writing this (owner to check)

- **Album listing refreshes in the background**, like the calendar.
- **20 s photo budget per frame request**, 15 s per download, 60 s for a
  prefetch; the 5-try fallback stops early when the budget is spent.
- **Prefetch right after answering**, not timed to the schedule, into an
  in-memory slot per frame plus the disk cache.
- **No internal refresh timer for now.** An album listing older than 1 hour
  is refreshed inline (up to 5 s) on the next request instead. An hourly
  background timer that re-lists and re-prefetches is a possible later step,
  if the prefetch keeps missing on daily frames.
- **Sources hand out readers**; `Prepare` peeks the first 256 KB for the
  size and EXIF, then decodes in one pass. iCloud buffers the download before
  returning its reader, to keep the network out of the render slot.
- **Listing reused for 5 minutes**; **cache cap 500 MB** by default;
  **50 MB** download limit.
- **No source IDs.** Photos carry their source; cache keys use the content
  fingerprint; logs use the folder path or the album title plus its config
  entry.
- **Folder fingerprint is path + size + modification time**, not a content
  hash.
- **Calendar-only frames are left for a separate change.**

## Risks

- **The API is private.** Apple can change it without notice. Keep all of it
  in one file, fail by skipping (the frame shows other sources or the last
  listing), and keep the fixtures so a breakage is easy to diagnose.
- **Rate limits** are unknown. One frame fetching hourly, plus one prefetch,
  is far below anything a browser viewing the album does.
