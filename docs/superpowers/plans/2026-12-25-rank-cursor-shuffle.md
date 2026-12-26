# Rank-cursor shuffle Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the position-based shuffle with per-photo ranks and two cursors in the ETag, so album edits never reset a pass, and add an emulator view of the whole pass as thumbnails.

**Architecture:** A new `pkg/photos/pass.go` computes screens from `(seed, fits cursor, misfit cursor)` and the listing, with a weighted coin choosing between streams. `mode.State` carries the cursors (ETag `v2`) and a transient `Advance` flag set where `Pos++` was; `screens.renderPhoto` advances or re-shows. The old `Pick`/`Screens`/list-hash machinery is then deleted. The emulator gains a sequence page built on the same functions.

**Tech Stack:** Go (stdlib only), existing `pkg/photos`, `pkg/mode`, `pkg/screens`, `pkg/frontend/{esp32,emulator}`.

**Spec:** `docs/superpowers/specs/2026-12-25-rank-cursor-shuffle-design.md`

## Global Constraints

- Ranks, cursors, seed and coin are all `uint32`. A rank or seed is never 0 (0 means "none" for a cursor): map a hash of 0 to 1.
- ETag prefix `v2.`; payload 29 bytes in the spec's layout; flags `Pending` 0x40, `Slot` 0x80, `LastMisfit` 0x20, `Portrait` 0x10; whole ETag ≤ 127 characters. A `v1.` ETag decodes as invalid.
- Hashes need to spread, not be secret: splitmix64 finalizer (`mix` in `pkg/photos/folder.go`) over FNV-1a 64 of the fingerprint and the seed; no new dependencies.
- Sorting within a stream is by rank, ties broken by fingerprint.
- Calendar behaviour is unchanged: a return to photo re-shows the same screen unless `Pending`/`CycleAdvances` asks for an advance.
- Commit straight to `main`; hooks (`core.hooksPath=.githooks`) must pass. Go commands need the module cache, so run `make`/`go test`/commits outside the Claude sandbox.

## Review Focus

1. **A photo deleted while it's on the panel** — the next re-show (calendar return) shows the next screen, not "No photos" or a crash. Test in Task 3.
2. **An album that shrinks to zero showable photos mid-pass** (all deleted, or all misfits in skip mode) — "No photos" / "All photos skipped" as today, no infinite loop in `Next` across passes. Test in Task 1.
3. **An ETag whose cursors point past every photo** (pass finished, or a forged/old ETag) — the next advance starts the next pass with `NextSeed`, not an empty result. Test in Task 1.
4. **A misfit setting changed between fetches** (pair → crop) — no panic when `LastMisfit` is set but the misfit stream is now empty; the re-show falls through to the next screen. Test in Task 3.
5. **Two frames sharing one listing and disk cache** — the emulator's thumbnail requests and either frame's renders never overwrite another frame's prefetch slot. Test in Task 4.

---

### Task 1: The pass engine

**Files:**
- Create: `pkg/photos/pass.go`, `pkg/photos/pass_test.go`
- Modify: `pkg/photos/group.go` (add `After Cursor` to `Screen`; keep `Pos` for now, the old `Screens` still fills it)

**Interfaces:**
- Produces (all in package `photos`):
  - `type Cursor struct { Seed, Fit, Misfit uint32; LastMisfit bool }` — `Fit`/`Misfit` are the ranks of the last photo shown from each stream in this pass, 0 for none.
  - `Screen.After Cursor` — the cursor once this screen has been shown.
  - `func Rank(seed uint32, p Photo) uint32`
  - `func NextSeed(seed uint32) uint32`
  - `func Next(list []Photo, c Cursor, frame image.Point, m Misfit, limit int) []Screen` — up to `limit` screens after `c`, in order. Crossing the end of a pass continues into `NextSeed(c.Seed)` with cursors 0. Returns fewer (or nil) only if a whole fresh pass has no screens.
  - `func Current(list []Photo, c Cursor, frame image.Point, m Misfit) (Screen, bool)` — the screen `c` points at: if `c.LastMisfit`, the pair (misfit just below rank `c.Misfit`, misfit at rank `c.Misfit`); else the fit at rank `c.Fit`. False if that cursor is 0 or the photos are no longer in that stream.
  - `func Pass(list []Photo, seed uint32, frame image.Point, m Misfit) []Screen` — every screen of `seed`'s pass, in order (no rollover).
  - `func Shown(list []Photo, c Cursor, frame image.Point, m Misfit) (shown, total int)` — photos in either stream ranked at or below their cursor, out of all showable photos.

Streams (spec table): `Fits`→fits/Cover; `Neither`→fits/Contain; `OtherOrientation`: crop→fits/Cover, skip→excluded, pair→misfit stream.

Choosing the next screen, when both a fit and a pair are available:

```go
fitsLeft  := count of fits ranked above c.Fit
pairsLeft := (count of misfits ranked above c.Misfit) / 2
coin      := hash32(c.Seed, c.Fit, c.Misfit) // splitmix over the three
takePair  := uint64(coin)*uint64(fitsLeft+pairsLeft) < uint64(pairsLeft)<<32
```

A single misfit left above the cursor is the odd one: the misfit stream counts as done for the pass.

- [ ] **Step 1: Write the failing tests** in `pass_test.go` (reuse `shaped`, `landscape`, `portrait`, `square`, `wideFrame` from `group_test.go`):
  - `TestRankNeverZero` and `TestNextSeedNeverZero` (seed 0 and a spread of seeds).
  - `TestNextVisitsEveryPhotoOncePerPass`: 20 landscapes, `Next(list, Cursor{Seed: 7}, wideFrame, MisfitCrop, 20)` returns each name exactly once; the 21st screen (`limit` 21) has `After.Seed == NextSeed(7)`.
  - `TestNextSurvivesEdits`: property test over 200 seeds; 30 photos mixed shapes, `MisfitPair`; step one screen at a time with `Next(..., 1)`, and before each step randomly add a new photo or remove a not-yet-shown one (rand seeded from the test seed). Until `After.Seed` changes: no name appears twice; every photo present for the whole pass appears exactly once except at most one odd misfit; a removed photo never appears after removal.
  - `TestNextPairsConsecutiveMisfits`: 6 portraits on `wideFrame`, `MisfitPair` → 3 Pair screens, each pair's ranks consecutive in misfit rank order, `After.Misfit` = rank of the second photo, `After.LastMisfit` true.
  - `TestNextSkipsOddMisfit`: 5 portraits, pair mode → 2 Pair screens then the next pass.
  - `TestNextSkipModeExcludesMisfits` and `TestNextCropModeCoversMisfits` (Cover layout, fits stream).
  - `TestNextNeitherIsContain` (square on `wideFrame` → Contain) and `TestNextUnknownSizeFits` (zero Size → Cover).
  - `TestNextPortraitFrame`: on a 480×800 frame, landscapes are the misfits.
  - `TestNextFair`: 44 landscapes + 14 portraits, pair mode, 20000 seeds, first 6 screens: per-photo show rate of portraits ÷ landscapes within [0.95, 1.05].
  - `TestNextDeterministic`: same list and cursor → identical screens, twice.
  - `TestNextPastEnd` (Review Focus 3): cursor `{Seed: s, Fit: max, Misfit: max}` → first screen has `After.Seed == NextSeed(s)`.
  - `TestNextNothingShowable` (Review Focus 2): only portraits, `MisfitSkip` → nil, and returns promptly; empty list → nil.
  - `TestCurrentFindsScreen`: for each screen from `Next`, `Current(list, s.After, ...)` returns the same photos and layout; `Current` with cursor 0 → false; after deleting that photo → false.
  - `TestPassMatchesNext`: `Pass(list, seed, ...)` equals the first `len(Pass)` screens of `Next` from `Cursor{Seed: seed}`.
  - `TestShown`: after k screens of a 10-photo crop-mode pass, `Shown` returns (k, 10).

- [ ] **Step 2: Run them to verify they fail**

Run: `go test ./pkg/photos/ -run 'Rank|NextSeed|Next|Current|Pass|Shown'`
Expected: FAIL, undefined `Cursor`, `Rank`, `Next`, …

- [ ] **Step 3: Implement `pass.go`** with the signatures above. Build the two streams once per call (sort by rank, tie by fingerprint), then walk with binary search above each cursor. `Next` stops after it has rolled into a pass that yields no screen.

- [ ] **Step 4: Run them to verify they pass**

Run: `go test ./pkg/photos/`
Expected: PASS (old `Screens`/`Pick` tests still pass too)

- [ ] **Step 5: Commit** — `git add pkg/photos && git commit -m "Add a rank-cursor pass engine alongside the shuffle"`

### Task 2: State, ETag v2 and the Advance flag

**Files:**
- Modify: `pkg/mode/mode.go` (State; `transition`; `toPhoto`; the `Step` doc comment), `pkg/mode/etag.go`
- Test: `pkg/mode/etag_test.go`, `pkg/mode/mode_test.go`, `pkg/mode/slots_test.go`

**Interfaces:**
- Produces, on `mode.State`: remove `Pos`, `ListHash`; add `Fit, Misfit uint32`, `LastMisfit, Portrait bool`, and `Advance bool // set by Step, consumed by Render; not in the ETag`. `LogValue` shows `fit`, `misfit` (hex), `last_misfit`, `portrait` instead of `pos`, `list_hash`.
- `Step` sets `Advance = true` exactly where it did `s.Pos++` (photo tick in photo mode; `toPhoto` applying `Pending`).

This task leaves `pkg/screens` not compiling; Task 3 follows directly and the two may be committed together if hooks require a green build (they do: commit Tasks 2 and 3 as one commit at the end of Task 3).

- [ ] **Step 1: Update tests.** In `etag_test.go`: `TestRoundTrip` covers every new field and flag; `TestDecodeRejects` adds a valid-looking `v1.` ETag → `Valid` false; new `TestETagLength` asserts a State with all fields at max encodes to ≤ 127 characters. In `mode_test.go`/`slots_test.go`: every assertion on `Pos` (e.g. `got.Pos != 1`) becomes an assertion on `Advance`; add `TestCalendarReturnDoesNotAdvance` (photo → button through week → back to photo, no `CycleAdvances`, no ticks → `Advance` false) and `TestPendingReturnAdvancesOnce`.

- [ ] **Step 2: Run them to verify they fail**

Run: `go test ./pkg/mode/`
Expected: FAIL (unknown fields `Advance`, `Fit`, …)

- [ ] **Step 3: Implement** the State fields, `v2` encode/decode in the spec's byte layout (`payloadSize = 29`, `etagPrefix = "v2."`, mode mask clears all four flags), and `Advance` in `transition`/`toPhoto`.

- [ ] **Step 4: Run them to verify they pass**

Run: `go test ./pkg/mode/`
Expected: PASS

### Task 3: Render from the cursors

**Files:**
- Modify: `pkg/screens/screens.go` (`renderPhoto`), `pkg/screens/prefetch.go` (`startPrefetch`, its log lines), `pkg/frontend/esp32/handler.go` (`frame fetch` attrs)
- Test: `pkg/screens/screens_test.go`, `pkg/screens/prefetch_test.go`, `pkg/screens/battery_test.go`, `pkg/frontend/esp32/esp32_test.go`

**Interfaces:**
- Consumes: Task 1's `Cursor`, `Next`, `Current`, `Shown`, `NextSeed`; Task 2's State fields.
- Produces: `func cursorOf(st mode.State) photos.Cursor` and `func withCursor(st mode.State, c photos.Cursor) mode.State` in `screens.go`; `func (f *Frame) startPrefetch(list []photos.Photo, after photos.Cursor, size image.Point, m photos.Misfit)`.

`renderPhoto` order of work:
1. List (ignore the hash for now: `list, _, failed := ...`).
2. If `st.Portrait != (size.X < size.Y)`: `st.Seed = photos.NextSeed(st.Seed)`, cursors 0, `LastMisfit` false, `st.Portrait` updated.
3. Candidates: if `!st.Advance` and `Current` finds a screen, it goes first; then `Next(list, cursorOf(st), size, f.Misfit, maxTries-len(candidates))`.
4. On the first success: `st = withCursor(st, s.After)`, `st.Advance = false`, log, prefetch from `s.After`.
5. "No photos" branches unchanged.

Log fields on `photo screen` and `prefetched`/`prefetch failed`: drop `pos`; add `seed` (`%08x`), `shown` (`"12/62"` from `Shown` with the screen's `After`), `stream` (`misfit` if `After.LastMisfit` else `fits`). `frame fetch` in `handler.go` adds `seed` from the decoded response ETag.

- [ ] **Step 1: Update tests.** Replace `st.Pos++` with `st.Advance = true` in prefetch/battery/esp32 tests; expected opens come from `photos.Next(list, photos.Cursor{Seed: st.Seed}, …)` instead of `Pick`. Replace `TestRenderPhotoPosIsStable` with `TestRenderReshowsWithoutAdvance` (two renders without `Advance`: same `Content`, same cursors). Add:
  - `TestRenderAlbumEditKeepsPass`: render, add a file to the folder, render with `Advance` → `Seed` unchanged and the new screen is not the first screen shown.
  - `TestRenderReshowDeletedPhoto` (Review Focus 1): render, delete that file, render without `Advance` → a different photo, no "No photos".
  - `TestRenderReshowAfterMisfitChange` (Review Focus 4): render a Pair in pair mode, set `f.Misfit = MisfitCrop`, render without `Advance` → a photo is shown, no panic.
  - `TestRenderOrientationStartsNewPass`: landscape render then portrait render → `Seed == NextSeed(old)`, `Portrait` true.
  - `TestRenderFirstContact`: `State{Mode: Photo, Seed: 5, Valid: true}` → shows `Next(list, Cursor{Seed: 5}, …)[0]`.

- [ ] **Step 2: Run them to verify they fail**

Run: `go test ./pkg/screens/ ./pkg/frontend/...`
Expected: FAIL (compile errors from Task 2, then assertion failures)

- [ ] **Step 3: Implement** `renderPhoto`, `cursorOf`, `withCursor`, the new `startPrefetch`, and the log fields.

- [ ] **Step 4: Run the whole suite**

Run: `make` (outside the sandbox)
Expected: lint 0 issues, all tests PASS

- [ ] **Step 5: Commit Tasks 2 and 3 together** — `git add pkg/mode pkg/screens pkg/frontend && git commit -m "Keep the frame's place in a pass as rank cursors in a v2 ETag"`

### Task 4: Remove the old shuffle

**Files:**
- Modify: `pkg/photos/folder.go` (delete `Pick`; keep `mix`, now used by `pass.go`), `pkg/photos/group.go` (delete `Screens`, `group`, `Screen.Pos`; keep `Layout`, `Screen`), `pkg/photos/pool.go` (`List` returns `(photos []Photo, failed bool)`), `pkg/screens/screens.go` (delete `reseed`, `mixOrientation`, `portraitMix`)
- Test: delete `Pick` tests in `photos_test.go`, `Screens*` tests in `group_test.go` (keep `TestLayoutString*`), `TestPoolHash`, `TestPoolHashCoversSize`; fix `listing`/`photoListing` helpers and every `List` caller.

- [ ] **Step 1: Delete** the code and tests above; update callers of `Pool.List`.
- [ ] **Step 2: Run** `make`. Expected: lint 0 issues (no unused code), all tests PASS.
- [ ] **Step 3: Commit** — `git commit -am "Remove the position shuffle and the listing hash"`

### Task 5: Emulator sequence view

**Files:**
- Create: `pkg/screens/sequence.go`, `pkg/screens/sequence_test.go`, `pkg/frontend/emulator/sequence.html`
- Modify: `pkg/frontend/emulator/emulator.go` (two routes; doc comment), `pkg/frontend/emulator/page.html` (a "Sequence" link carrying the current ETag and orientation)
- Test: `pkg/frontend/emulator/emulator_test.go`

**Interfaces:**
- Consumes: Task 1's `Pass`, `Shown`; Task 3's `cursorOf`; `photoOutput`.
- Produces in `pkg/screens`:
  - `type Sequence struct { Seed uint32; Screens []photos.Screen; Current int; Shown, Total int; Skipped []photos.Photo }` — `Current` is the index whose `After` equals the state's cursor (-1 if none); `Skipped` are showable photos in no screen (the odd misfit).
  - `func (f *Frame) Sequence(ctx context.Context, st mode.State, portrait bool) Sequence`
  - `func (f *Frame) SequenceScreen(ctx context.Context, st mode.State, portrait bool, n int) (Output, error)` — screen `n` of the pass via `photoOutput` (reads the prefetch slot and disk cache, writes only the disk cache). Error if `n` is out of range.
- Routes: `GET /emulator/{name}/sequence?etag=&orientation=` (HTML; 400 if the ETag doesn't decode) and `GET /emulator/{name}/sequence/screen?etag=&orientation=&n=` (the image, `Cache-Control: no-store`).

The page: one `<figure>` per screen in order, `<img loading="lazy" src=".../sequence/screen?...&n=i">` scaled by CSS to ~200px wide; class `seen` (dimmed) for `i < Current`, `current` (outlined) for `i == Current`; caption with photo names (first 8 characters) and ranks in small type; a header line `seed 1a2b3c4d · shown 12/62`; skipped photos listed under the grid; a text box to paste another ETag.

- [ ] **Step 1: Write the failing tests.**
  - `TestSequenceCurrentMatchesRender` (screens): render twice with `Advance`, then `Sequence(st)`: `Screens[Current]` has the photos just rendered; `Shown` = 2 screens' photos.
  - `TestSequenceScreenLeavesPrefetchSlot` (Review Focus 5): two frames sharing one cache and source; render frame A (prefetch fills A's slot), call `B.SequenceScreen` and `A.SequenceScreen` for every n; A's slot key unchanged, B's slot empty.
  - `TestSequenceScreenOutOfRange`: n = len → error.
  - `TestEmulatorSequencePage` (emulator): wake once, take the ETag, GET the page → 200, `text/html`, contains exactly one `class="current"`; bad ETag → 400.
  - `TestEmulatorSequenceScreen`: GET `.../sequence/screen?n=<Current>` → 200 `image/jpeg`, body equal to the wake's body.

- [ ] **Step 2: Run them to verify they fail**

Run: `go test ./pkg/screens/ ./pkg/frontend/emulator/ -run Sequence`
Expected: FAIL, undefined `Sequence`

- [ ] **Step 3: Implement** `sequence.go`, the routes, `sequence.html` (embedded like `page.html`), and the link on the emulator page.

- [ ] **Step 4: Run** `make`. Expected: all PASS. Then run the server against `example/config.yaml` and open `/emulator/<frame>/sequence` from the emulator's link: thumbnails load, the current one is outlined.

- [ ] **Step 5: Commit** — `git add pkg && git commit -m "Show a frame's whole pass in the emulator"`
