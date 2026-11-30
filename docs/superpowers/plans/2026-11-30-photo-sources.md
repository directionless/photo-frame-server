# Photo Sources Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let each frame shuffle photos from any number of folders and public iCloud shared albums, with an optional shared disk cache of finished images and a prefetch of each frame's next photo.

**Architecture:** A small `photos.Source` interface (`String`, `List`, `Open`) with two implementations, `Folder` and `ICloudAlbum`. A `photos.Pool` merges a frame's sources. `screens` runs the photo pipeline (lookup → open → prepare → encode → store) through one function that both the request path and a background prefetch use. `Prepare` takes an `io.Reader` and peeks the header instead of re-reading the file.

**Tech Stack:** Go standard library (`net/http`, `encoding/json`, `bufio`, `image`), the existing `golang.org/x/image`, Prometheus client already in `pkg/metrics`. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-11-30-photo-sources-design.md`. Read it with this plan; it holds the reasoning and Apple's API details.

## Global Constraints

- No new module dependencies; no cgo.
- The iCloud album token never appears in logs, errors, metric labels, cache file names or the emulator page.
- Nothing is written to disk unless `photo_cache_dir` is set.
- Owner and contributor names never appear in test fixtures.
- No test talks to the real iCloud.
- Metrics: a `frame` label is allowed; sources, albums and photos are never labels.
- Commit messages follow the repo's style: an imperative sentence, no `feat:` prefix, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Tests run as `make test` does: `go test -race`.

## Review Focus

1. **An album that's empty, or has only videos.** The frame shows its other sources; if it's the only source, the existing "No photos" screen. Never a panic or an error page. (Task 5 test.)
2. **Apple returns 200 with something unexpected** (HTML, other JSON, an empty body): treated as a failed refresh; the last good listing is kept. (Task 4 test.)
3. **A photo removed from the album between listing and download**, so `webasseturls` has no item for its checksum: `Open` fails, and the frame moves on to the next photo in the shuffle. (Task 4 test.)
4. **The cache dir can't be created or written at start-up** (read-only filesystem): the server starts, logs a warning, and runs with no cache. (Task 7 test.)
5. **Two frames share an album but have different screen sizes or orientations**: one `Source`, separate cache entries, no cross-contamination. (Task 7 test.)

---

### Task 1: `Prepare` takes a reader

**Files:**
- Modify: `pkg/photos/prepare.go`
- Modify: `pkg/screens/screens.go` (caller opens the file for now)
- Test: `pkg/photos/photos_test.go`

**Interfaces:**
- Produces: `func Prepare(r io.Reader, size image.Point) (image.Image, error)`; `const headerPeek = 256 << 10`.

- [ ] **Step 1: Update the existing `Prepare` tests** to pass `bytes.NewReader(...)` instead of a path, and add:
  - `TestPrepareFromPlainReader`: wraps the JPEG in a struct that exposes only `Read` (hides `Seek`/`ReadAt`); `Prepare` succeeds and returns the requested size.
  - `TestPrepareHeaderTooFar`: a JPEG with a 300 KB `COM` (0xFFFE) segment inserted after SOI; `Prepare` returns an error containing `"256 KB"`.
- [ ] **Step 2: Run** `go test -race ./pkg/photos -run 'Prepare'` and see the build fail.
- [ ] **Step 3: Implement.** Wrap `r` in `bufio.NewReaderSize(r, headerPeek)`, `Peek(headerPeek)` (an `io.EOF`/`bufio.ErrBufferFull` short read is fine), run `image.DecodeConfig` and `Orientation` on the peeked bytes, then `image.Decode` from the bufio reader. If `DecodeConfig` fails and the peek was full, return `fmt.Errorf("image size header not within the first 256 KB")`. Error messages no longer contain a path; callers add the photo's name. Everything else (64 MP limit, render slot, two-step resize, orientation) is unchanged.
- [ ] **Step 4: Update `screens.renderPhoto`** to `os.Open(f.Photos.Path(name))`, defer close, and pass the file.
- [ ] **Step 5: Run** `go test -race ./...`. Expect PASS.
- [ ] **Step 6: Commit** "Prepare photos from a reader".

### Task 2: `Source`, `Photo`, `Folder` as a source, and `Pool`

**Files:**
- Create: `pkg/photos/source.go` (`Photo`, `Source`), `pkg/photos/pool.go`
- Modify: `pkg/photos/folder.go`, `pkg/screens/screens.go`, `cmd/photo-frame-server/main.go`, `pkg/metrics/metrics.go`
- Test: `pkg/photos/photos_test.go`, `pkg/photos/pool_test.go`, `pkg/screens/screens_test.go`, `pkg/frontend/*/..._test.go` (constructor change)

**Interfaces:**
- Consumes: `Prepare(io.Reader, image.Point)` from Task 1.
- Produces:
  ```go
  type Photo struct {
      Source      Source
      Name        string
      Fingerprint string
  }
  type Source interface {
      String() string
      List(ctx context.Context) ([]Photo, error)
      Open(ctx context.Context, p Photo) (io.ReadCloser, error)
  }
  func NewFolder(root string) *Folder                     // unchanged
  func NewPool(sources ...Source) *Pool
  func (p *Pool) List(ctx context.Context) (photos []Photo, hash uint32, failed bool) // failed: some source errored
  func (p *Pool) String() string                          // e.g. "/photos/a, iCloud album …", for the "No photos" screen
  func Pick(photos []Photo, seed, pos uint32) []Photo     // replaces the []string version
  ```
  `metrics.PhotoFetch = "photo_fetch"` added to the activity list.
  `screens.Frame.Photos` becomes `*photos.Pool`.

- [ ] **Step 1: Write failing tests.**
  - Folder: `List` returns `Photo`s with `Name` = relative path (existing junk-skipping tests adapted), `Source` = the folder, `Fingerprint` = `"file:" + abs path + ":" + size + ":" + mtime.UnixNano()`; `Open` returns the file's contents; `String()` = the root path. Touching a file (new mtime) changes its fingerprint.
  - Pool (`pool_test.go`, with a fake `Source` in the test): photos come back in source order, each source's photos sorted by name; a source whose `List` errors with nothing contributes nothing and the others still list; two photos with equal `Fingerprint` from different sources keep only the first; the hash changes when any source gains a photo and is the same for the same set; the hash differs when the same `Name` comes from a different source position; `failed` is true exactly when some source's `List` returned an error.
  - `Pick` tests adapted to `[]Photo` (stable, differs by seed, fallback order unchanged).
- [ ] **Step 2: Run** `go test -race ./pkg/photos` and see it fail.
- [ ] **Step 3: Implement.**
  - `Folder` gains `List(ctx) ([]Photo, error)`, `Open(ctx, Photo) (io.ReadCloser, error)`, `String()`. Listing behaviour is unchanged (1-minute reuse, last-good fallback, skips). Size and mtime come from `DirEntry.Info()`.
  - `Pool.List` calls each source, logs a warning naming `source.String()` on error, drops later duplicates by `Fingerprint`, and hashes each photo as `<source index>\x00<Name>` (fnv-32a, like the old `ListHash`). Remove `ListHash`.
- [ ] **Step 4: Switch `screens` and `main` over.** `renderPhoto` uses `f.Photos.List(ctx)` for the photos and the hash (replacing `ListHash`), `Pick`, then `p.Source.Open(ctx, p)`. On a successful open record `metrics.Activity(metrics.PhotoFetch)`. Log the skipped photo as `p.Source.String()` plus `p.Name`. The "No photos" detail line becomes `f.Photos.String()`. `main` still reads the old `photos:` string for now and builds `photos.NewPool(photos.NewFolder(path))`, sharing folders by path as today. Update test helpers (`newFrame` etc.) to build a pool.
- [ ] **Step 5: Run** `go test -race ./...`. Expect PASS.
- [ ] **Step 6: Commit** "Put photo folders behind a Source interface and pool them".

### Task 3: `photos:` becomes a list of typed entries

**Files:**
- Modify: `pkg/config/config.go`, `cmd/photo-frame-server/main.go`, `config.example.yaml`, `example/config.yaml`, `README.md`
- Test: `pkg/config/config_test.go`, `cmd/photo-frame-server/main_test.go`

**Interfaces:**
- Produces:
  ```go
  type PhotoSource struct {
      Directory string `yaml:"directory"`
      ICloud    string `yaml:"icloud"`
      token     string // set by validation
  }
  func (p PhotoSource) ICloudToken() string
  // Frame.Photos is now []PhotoSource
  // Config gains:
  PhotoCacheDir   string `yaml:"photo_cache_dir"`
  PhotoCacheMaxMB int    `yaml:"photo_cache_max_mb"` // 0 → 500 after Load
  ```

- [ ] **Step 1: Write failing tests** in `config_test.go`: the list form with two directories and one iCloud link loads, and `ICloudToken()` returns the part after `#`; `photo_cache_max_mb` defaults to 500. Errors, each containing `photos[<i>]`: empty list (`photos` required), an entry with neither key, an entry with both keys, an iCloud URL with the wrong host, with no `#`, and with a `/` in the token. For the bad-token case assert the token text is **not** in the error. An unknown key in an entry is rejected (by `KnownFields`). Update `good` and the example-config test to the new form.
- [ ] **Step 2: Run** `go test -race ./pkg/config` and see it fail.
- [ ] **Step 3: Implement validation.** Token pattern `^[A-Za-z0-9_-]+$`; required prefix `https://www.icloud.com/sharedalbum/#`.
- [ ] **Step 4: Wire `main`.** Build one `Source` per distinct entry across all frames (key: type + value), each frame's `Pool` from its entries in order. For an `icloud` entry, return an error `"frames.<name>.photos[<i>]: icloud sources are not supported yet"` until Task 5. Add a `main_test` case: two frames sharing a directory get the same `*Folder`.
- [ ] **Step 5: Update `config.example.yaml`, `example/config.yaml` and the README** to the list form, documenting `directory`, `icloud` (public shared-album link; it's a secret like the calendar URLs), `photo_cache_dir` and `photo_cache_max_mb`. Mention that iPhone HEIC photos in an iCloud album arrive as JPEG.
- [ ] **Step 6: Run** `go test -race ./...`. Expect PASS.
- [ ] **Step 7: Commit** "Configure photo sources as a list".

### Task 4: iCloud shared-album client

**Files:**
- Create: `pkg/photos/icloud.go`, `pkg/photos/icloud_test.go`, `pkg/photos/testdata/icloud/webstream.json`, `pkg/photos/testdata/icloud/webasseturls.json`

**Interfaces:**
- Produces:
  ```go
  func NewICloudAlbum(token, label string, client *http.Client) *ICloudAlbum
  // label is the config location, e.g. "frames.living-room.photos[2]"
  func (a *ICloudAlbum) String() string   // `iCloud album "<streamName>" (<label>)`, or `iCloud album (<label>)` before the first listing
  func (a *ICloudAlbum) List(ctx context.Context) ([]Photo, error)
  func (a *ICloudAlbum) Open(ctx context.Context, p Photo) (io.ReadCloser, error)
  ```
  Unexported, for tests: `baseURL` (default `https://p23-sharedstreams.icloud.com`; tests point it at `httptest`), `now func() time.Time`.

Constants: `albumFresh = 5 * time.Minute`, `albumOld = time.Hour`, `albumWait = 5 * time.Second`, `albumFetchTimeout = 15 * time.Second`, `openTimeout = 15 * time.Second`, `maxPhotoBytes = 50 << 20`, `albumRetry = time.Minute` (after a failed refresh, don't try again sooner).

- [ ] **Step 1: Write fixtures.** `webstream.json`: the shape in the spec, `streamName` "Test Album", fake owner names ("Ada", "Example"), four photos: two normal; one with `"mediaAssetType": "video"`; one with an empty `derivatives`. One normal photo's big derivative is keyed `"2304"` but is 6192×4128, and its small one is keyed `"385"`. `webasseturls.json`: items for the big derivatives' checksums with `url_location` set to the test server's host (template it in the test) and `url_path` `/S/<id>/IMG_1.JPG?...`.
- [ ] **Step 2: Write failing tests** with an `httptest.Server` playing every Apple host and a fake clock:
  - the first `webstream` POST answers 330 with `X-Apple-MMe-Host`; the client repeats on that host and remembers it (the second listing goes straight there);
  - `List` returns two photos (video and derivative-less dropped), `Name` = `photoGuid`, `Fingerprint` = `"icloud:" + checksum` of the largest derivative by width × height (not by key);
  - `String()` before and after the first listing;
  - `Open` POSTs `{"photoGuids":["<guid>"]}` to `webasseturls` and returns the downloaded bytes; a body over `maxPhotoBytes` (shrink the limit in the test) is an error;
  - **Review focus 3:** `webasseturls` with no item for the photo's checksum → `Open` returns an error;
  - **Review focus 2:** a refresh answered with 200 + `<html>` or `{}` keeps the last good listing and logs a warning;
  - freshness with the fake clock: at 4 min, no request; at 10 min, `List` returns at once and one background refresh happens; at 2 h, `List` waits for the refresh; when the server stalls past `albumWait` (shrink it in the test), `List` returns the old listing and the refresh still completes later; concurrent first `List` calls make one request;
  - a failed refresh isn't retried within `albumRetry`;
  - **token secrecy:** capture `slog` output and every error from all the above; none contains the token.
- [ ] **Step 3: Run** `go test -race ./pkg/photos -run ICloud` and see it fail.
- [ ] **Step 4: Implement** following `pkg/calendar/ics.go`'s structure (mutex, `refreshing` flag, background refresh on `context.Background()` + `albumFetchTimeout`, `apply` records the result and logs failures with `String()` only, `metrics.Activity(metrics.PhotoList)` on success). The waiting tiers use a per-refresh `done` channel: `List` waits on `done`, `time.After(albumWait)` or `ctx.Done()`, whichever comes first. Requests: `POST`, `Content-Type: text/plain`, `User-Agent: photo-frame-server/<version>` (from `pkg/buildinfo` or `prometheus/common/version`), bodies capped with `io.LimitReader`. On 330, read the host from the header (fall back to the JSON body field); follow at most one. If the remembered host fails, reset to `baseURL`. `Open` reads the whole download into memory (to keep the network out of the render slot) and returns `io.NopCloser(bytes.NewReader(b))`. Errors that wrap `net/http` errors pass through a `redact` like the calendar's, replacing the token with `<token>`.
- [ ] **Step 5: Run** `go test -race ./pkg/photos`. Expect PASS.
- [ ] **Step 6: Commit** "Read photos from public iCloud shared albums".

### Task 5: Turn on iCloud sources

**Files:**
- Modify: `cmd/photo-frame-server/main.go`
- Test: `cmd/photo-frame-server/main_test.go`, `pkg/screens/screens_test.go`

**Interfaces:**
- Consumes: `NewICloudAlbum(token, label, client)` (Task 4), `PhotoSource.ICloudToken()` (Task 3).

- [ ] **Step 1: Write failing tests.** `main_test`: a config with an `icloud` entry builds; two frames listing the same link share one `*ICloudAlbum`, whose label is the first frame's entry (frames are processed in sorted order). `screens_test` **(review focus 1):** a pool whose only source lists zero photos renders the "No photos" screen; a pool of an empty fake album plus a folder shows a folder photo.
- [ ] **Step 2: Run** and see them fail.
- [ ] **Step 3: Implement**: remove the "not supported yet" error; build `NewICloudAlbum(entry.ICloudToken(), fmt.Sprintf("frames.%s.photos[%d]", name, i), client)`.
- [ ] **Step 4: Run** `go test -race ./...`. Expect PASS.
- [ ] **Step 5: Commit** "Allow iCloud albums as photo sources".

### Task 6: Photo time budget and error metrics

**Files:**
- Modify: `pkg/screens/screens.go`, `pkg/metrics/metrics.go`
- Test: `pkg/screens/screens_test.go`, `pkg/metrics/metrics_test.go`

**Interfaces:**
- Produces: in `screens`, `var photoBudget = 20 * time.Second`, `var openLimit = 15 * time.Second` (vars so tests can shrink them). In `metrics`: `PhotoErrors *prometheus.CounterVec` named `photo_frame_server_photo_errors_total`, labels `frame`, `stage`; stages `"list"`, `"read"`, `"decode"`, `"budget"`. `InitFrame` initialises all four stages for the frame.

- [ ] **Step 1: Write failing tests.** A fake source whose `Open` blocks until its context is done: `Render` returns the "No photos" screen within `photoBudget` (set to 200 ms) plus a margin, and `budget` was counted for the frame. A source whose `Open` errors counts `read`; a corrupt JPEG counts `decode`; a `List` error counts `list`. `metrics_test`: `InitFrame` creates the four zero series.
- [ ] **Step 2: Run** and see them fail.
- [ ] **Step 3: Implement.** `renderPhoto` derives `ctx, cancel := context.WithTimeout(ctx, photoBudget)`; each open uses `context.WithTimeout(ctx, openLimit)`; the try-up-to-5 loop stops when `ctx.Err() != nil` and counts `budget` once. `list` is counted when `Pool.List` reports `failed` (`photos` stays free of frame labels; `screens` knows the frame).
- [ ] **Step 4: Run** `go test -race ./...`. Expect PASS.
- [ ] **Step 5: Commit** "Bound how long a frame waits for a photo".

### Task 7: Disk cache of finished images

**Files:**
- Create: `pkg/photos/cache.go`, `pkg/photos/cache_test.go`
- Modify: `pkg/screens/screens.go`, `cmd/photo-frame-server/main.go`, `pkg/metrics/metrics.go`
- Test: `pkg/screens/screens_test.go`, `cmd/photo-frame-server/main_test.go`

**Interfaces:**
- Produces:
  ```go
  func OpenCache(dir string, maxBytes int64) (*Cache, error)  // creates dir, walks it once to build the index
  func (c *Cache) Get(key string) (body []byte, contentType string, ok bool)  // nil *Cache: always miss
  func (c *Cache) Put(key string, body []byte, contentType string)            // nil *Cache: no-op; errors logged
  ```
  In `screens`: `const renderVersion = 1`; `Frame.Cache *photos.Cache` (nil = none); `func cacheKey(p photos.Photo, size image.Point, options string) string` = hex SHA-256 of `renderVersion|Fingerprint|WxH|options`, with `options` `""` in this plan (the chyron plan fills it). `metrics.PhotoCache` counter `photo_frame_server_photo_cache_total{frame, result}`, results `"hit_prefetch"`, `"hit_disk"`, `"miss"`, initialised by `InitFrame`.

File format: path `<dir>/<key[:2]>/<key>`; contents are the content type, `\n`, then the body. Writes go to a temp file in the same subfolder, then `os.Rename`.

- [ ] **Step 1: Write failing tests** (`cache_test.go`): put then get round-trips body and type; the file lands at `<dir>/<key[:2]>/<key>`; a new `OpenCache` on the same dir finds earlier entries; with `maxBytes` of 3 entries' worth, writing a 4th evicts the least recently used (a `Get` refreshes recency) down to under 90%; a corrupt file (no newline) is a miss and is removed; a file deleted behind the cache's back is a miss and leaves the index consistent; nil `*Cache` is safe.
- [ ] **Step 2: Write failing `screens` tests**: with a cache, a second render of the same photo doesn't call `Open` (fake source counting calls) and counts `hit_disk`; a changed fingerprint misses. **Review focus 5:** two frames with different device sizes (or portrait vs. landscape) sharing one source and one cache produce two entries, each the right size.
- [ ] **Step 3: Write failing `main_test`** **(review focus 4):** `photo_cache_dir` pointing at an unwritable path starts the server, logs a warning, and runs with `Frame.Cache == nil`.
- [ ] **Step 4: Run** and see them fail.
- [ ] **Step 5: Implement.** The index is `map[key]entry{size int64; used time.Time}` plus a running total, guarded by a mutex; start-up walk takes `used` from file mtime; `Get` updates `used` and best-effort `os.Chtimes`; eviction sorts by `used` only when over the cap. In `screens`, factor the pipeline into `func (f *Frame) photoOutput(ctx context.Context, p photos.Photo, size image.Point) (Output, cacheResult, error)` (lookup → open → prepare → encode → put), used by `renderPhoto` (and by prefetch in Task 8). `main` opens one cache for all frames when `photo_cache_dir` is set, with `PhotoCacheMaxMB << 20` bytes.
- [ ] **Step 6: Run** `go test -race ./...`. Expect PASS.
- [ ] **Step 7: Commit** "Cache finished photos on disk when configured".

### Task 8: Prefetch the next photo

**Files:**
- Create: `pkg/screens/prefetch.go`
- Modify: `pkg/screens/screens.go`
- Test: `pkg/screens/prefetch_test.go`

**Interfaces:**
- Consumes: `photoOutput` and `cacheKey` (Task 7), `Pool.List`, `Pick`.
- Produces: unexported per-frame slot on `Frame` (`prefetch prefetchSlot`: mutex, key, `Output`, running flag); `var prefetchLimit = 60 * time.Second`; test hook `func (f *Frame) waitPrefetch()` that blocks until no prefetch is running.

- [ ] **Step 1: Write failing tests** with a fake source counting `Open` calls and no disk cache:
  - after rendering position 0, `waitPrefetch()`, then rendering position 1 makes no new `Open` call and counts `hit_prefetch`;
  - if a photo is added to the source between the two renders (so the pool hash changes and the shuffle re-seeds), position 1 is fetched in the request and the new set is used;
  - a prefetch whose `Open` fails leaves the slot empty and the next request still renders;
  - a second render while a prefetch is running doesn't start another (at most one per frame);
  - with a disk cache, the prefetched image is also in the cache.
- [ ] **Step 2: Run** and see them fail.
- [ ] **Step 3: Implement.** After `renderPhoto` succeeds, start a goroutine (unless one is running) that computes `Pick(photos, st.Seed, st.Pos+1)[0]` from the same listing, skips if the slot already holds that key, and runs `photoOutput` with `context.WithTimeout(context.Background(), prefetchLimit)`, storing the result in the slot. Failures log at debug level. The request path checks the slot (key match) before the disk cache. Never delay the response.
- [ ] **Step 4: Run** `go test -race ./...`. Expect PASS.
- [ ] **Step 5: Try it by hand** with the emulator (`emulator: true`) and a real shared album of your own in a local `config.yaml` (never committed): the first photo arrives, later wakes are fast, and the logs show the album title and no token.
- [ ] **Step 6: Commit** "Prefetch each frame's next photo".
