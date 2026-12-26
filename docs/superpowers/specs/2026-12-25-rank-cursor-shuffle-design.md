# Rank-cursor shuffle — design

Date: 2026-12-25
Status: draft

## Intent

The owner sees more repeats than a shuffle should give. Logs from 12-18 to
12-25 show the shuffle itself is sound (`photos.Pick` is a permutation per
pass), but a frame almost never finishes a pass:

- Any change to the album's listing changes the pool hash, and
  `renderPhoto` reseeds and sets `Pos` to 0. The Family album was edited on
  12-22 (46 → 59) and 12-24 (59 → 62); the Gideon album on 12-19
  (18 → 17 → 25).
- A frame that arrives with no state (`from=none`: reflash, crash) starts a
  new pass.
- A frame that never stores an answer's ETag (the firmware saves it only
  once the picture is drawn) carries on from an older state.

At one or two screens a day against 25–62 photos, every pass is cut short
after a handful of screens, and a new pass forgets what was shown. In effect
photos are drawn with replacement: photoframe1 showed 22 photos across about
six passes in a week, and every repeat in the logs crosses a reset
(008a63bd 12-20 → 12-22, 93FA53EB 12-21 → 12-25, 841C5E53 three times).

Short passes also over-show photos in the other orientation. A pair takes
the next misfit however far ahead it sits, pulling it forward; in a pass cut
after 6 screens a portrait on a landscape frame is 1.3× as likely to show as
a landscape photo (1.6× after 3 screens; simulated with `photos.Screens`, 59
photos, 15 portrait).

The owner likes that the server is stateless and that the order is random,
and wants album edits to stop resetting the pass.

## Goals

- Editing the album never resets a pass. Photos present throughout a pass
  show once in it.
- The order stays a uniform random permutation, chosen afresh each pass.
- No server-side state: the frame's ETag still carries everything.
- Pairs consume photos without skipping or repeating any, and a misfit is no
  more likely to show per screen than a photo that fits.
- The same ETag always yields the same next screen, so a frame that resends
  an older ETag (a lost answer) gets a consistent answer.
- The emulator can show a frame's whole pass from an ETag, as thumbnails of
  each screen, with the current screen marked. (Photo names are UUIDs, so a
  list of names says nothing.)
- The logs alone say which pass a screen belongs to and how far into it.

## Non-goals

- Surviving lost state. A frame with no ETag (`from=none`) still starts a
  new pass. Remembering frames' state on the server is a separate change.
- Showing newly added photos sooner. A photo added mid-pass lands at a
  random rank: ahead of the cursor it shows this pass, behind it the next.
- Changing the calendar return: returning to photo from a calendar screen
  still shows the photo from before, and a tick on a calendar screen still
  sets `Pending`.

## Anti-goals

- A photo showing twice in one pass, from pairing or from an album edit.
- An ETag longer than the firmware keeps (`HTTP_ETAG_MAX_LEN` 128, with the
  NUL: 127 characters).
- Reading or ranking anything but the listing on the request path: no extra
  photo fetches.

## Approaches

**What survives an album edit:**

- *Reseed on change* (today). Simple; every edit starts over.
- *Seen-set in the ETag* (bitfield, ID array or bloom filter). A bitfield
  over list indices breaks when indices shift; an ID array or bloom filter
  grows with the album, in a header the firmware stores. Bloom false
  positives quietly skip photos.
- *Rank and cursor* (chosen). Each photo's place in the pass is a hash of the
  pass seed and the photo alone, so no photo's place depends on another's.
  The cursor is the rank of the last photo shown, so "seen" is exactly
  "ranked at or below the cursor": a seen-set in 4 bytes that edits cannot
  disturb.

**Pairs under a cursor:**

- *Pair as a unit*, ranked by its first member. Adding a portrait shifts the
  pairings after it, which can repeat or skip a portrait once.
- *A second cursor for misfits* (chosen). A pair is the next two misfits
  above the misfit cursor, which then moves to the second. The two are
  consecutive, so nothing between them is skipped, and edits cannot disturb
  it.

**An odd misfit at the end of a pass:** borrow from the next pass (needs a
seed per stream), reuse the pass's first misfit (one photo twice; a sole
portrait pairs with itself), or skip it (chosen). With two or more misfits,
which one is skipped is random each pass. A sole misfit in the album never
shows in pair mode; the owner accepted that.

## Design

### Ranks and streams

A photo's rank in a pass is `rank(seed, p) = hash32(seed, p.Fingerprint)`, a
32-bit value (the splitmix64 finalizer over the seed and an FNV-1a 64 of the
fingerprint, folded to 32 bits, or similar; it needs to spread well, not to
be secret). Sorting a pass's photos by rank gives a uniform random order.

Ties are harmless and rare. If two photos share a rank, the cursor cannot
tell them apart and one is skipped for that pass. The chance of any tie in
a pass is about n²/2³³: 1 in 2 million at 62 photos, 1 in 8,000 at 1,000.
(16 bits would be about 3% a pass at 62 photos, too often.) Sorting breaks
ties by fingerprint so the order stays deterministic.

Photos split into two streams by `photos.Classify` against the frame:

| Class | Misfit setting | Stream | Screen |
|---|---|---|---|
| Fits | any | fits | Cover |
| Neither | any | fits | Contain |
| OtherOrientation | crop | fits | Cover |
| OtherOrientation | skip | none | never shown |
| OtherOrientation | pair | misfit | Pair |

### State

`mode.State` replaces `Pos` and `ListHash` with:

- `FitCur`, `MisfitCur uint32`: the rank of the last photo shown from each
  stream in this pass, 0 at the start of a pass.
- `LastMisfit bool`: the screen on the panel came from the misfit stream.
  Needed to find the current screen again (see Re-show).
- `Portrait bool`: the orientation the pass was ranked for.

`Seed uint32` stays.

### Next screen

From `(seed, FitCur, MisfitCur)` and the current listing:

1. `f` is the fits-stream photo with the smallest rank above `FitCur`, if
   any.
2. `m1` is the misfit with the smallest rank above `MisfitCur`, and `m2` the
   next above `m1`. A pair is possible only if both exist; a lone `m1` is
   the odd misfit, and the misfit stream counts as done for the pass.
3. If both a fit `f` and a pair exist, toss a weighted coin: take the pair
   with probability `pairsLeft / (pairsLeft + fitsLeft)`, where `fitsLeft`
   is the number of fits ranked above `FitCur` and `pairsLeft` is half the
   misfits ranked above `MisfitCur`, rounded down. The coin is
   `hash32(seed, FitCur, MisfitCur)`, so the same state always tosses the
   same way. Otherwise take whichever exists.
4. Taking `f` sets `FitCur = rank(f)`, `LastMisfit = false`. Taking a pair
   shows `(m1, m2)` and sets `MisfitCur = rank(m2)`, `LastMisfit = true`.
5. If neither exists, the pass is done: `Seed = nextSeed(Seed)`, both cursors
   0, and pick again. `nextSeed` is deterministic (e.g. splitmix of the
   seed), so a resent older ETag reaches the same new pass. If the new pass
   is empty too (no showable photos), the "No photos" screen as today.

The coin makes the order of screens a uniformly random merge of the fits
and the pairs, so per screen a misfit is as likely to show as a fit, however
early the pass is cut short. (Comparing ranks does not: simulated with 59
photos, 15 portrait, over the first 6 screens, taking the smaller of `f` and
`m1` shows a portrait 1.33× as often as a landscape, as today; `f` against
`m2` shows it 0.76× as often; the coin 0.93×, which is 14/15, the odd
portrait skipped.) Both streams run out at about the same time. An album
edit changes the counts and so the coin's weights from then on, but never
moves a cursor, so it cannot repeat a photo.

### Ticks and re-show

`mode.Step` does not know the listing, so it no longer moves the position.
Where it does `s.Pos++` today (a photo tick in photo mode; a pending advance
applied by `toPhoto`), it sets a transient `Advance` flag on the decision
instead. It is not encoded in the ETag.

`renderPhoto` then:

- with `Advance`, picks the next screen as above;
- without it, re-shows the current screen: if `LastMisfit`, the pair is the
  misfit with rank `MisfitCur` and the misfit just below it; otherwise the
  fit with rank `FitCur`. At the start of a pass (cursor 0), or if the
  current photo has since left the album, it picks the next screen instead.

Calendar behaviour is unchanged: a return to photo re-shows the same screen
unless `Pending` (or `CycleAdvances`) asks for an advance.

### Failures

As today, `renderPhoto` tries up to `maxTries` screens. A screen that fails
to open or decode is passed over: its photos count as seen (the cursors move
past them), and the next one is tried. `photos.Screens` becomes "the next n
screens after these cursors", and the prefetch asks it for the screens after
the one just shown.

### Orientation and misfit setting

The pass records `Portrait`. A fetch in the other orientation starts a new
pass (new seed from `nextSeed`, cursors 0), as `mixOrientation` does today:
the streams change meaning. A change to a frame's misfit setting does not
reset; photos move between streams, and at worst one shows twice or is
skipped in that pass.

### ETag

Format version `v2.`:

| Bytes | Field |
|---|---|
| 0 | mode, flags (`Pending` 0x40, `Slot` 0x80, `LastMisfit` 0x20, `Portrait` 0x10) |
| 1–4 | timeout (Unix minutes) |
| 5–8 | config hash |
| 9–12 | seed |
| 13–16 | fits cursor |
| 17–20 | misfit cursor |
| 21–24 | content |
| 25–28 | ticks through (Unix minutes) |

29 bytes, smaller than v1's 33 (the cursors take the `Pos` and `ListHash`
slots, and v1's reserved bytes go): 39 base64url characters, 51 with the
quotes, prefix and CRC.
A `v1.` ETag decodes as invalid, so each frame starts one new pass on its
first fetch after the deploy (`from=none`). Translating v1 would keep only
the seed, which comes to the same thing.

The pool's listing hash (`Pool.List`'s second result) and `reseed` lose
their callers and are removed.

### Logging

The `photo screen` line replaces `pos=` with the pass: `seed=` (hex),
`shown=` (photos of the current listing ranked at or below the cursors, out
of all showable: `shown=12/62`), and `stream=fits|misfit`. The prefetch lines
likewise. The `frame fetch` line gains `seed=`, so the logs alone show when
a frame changes pass and why (`from=none`, a new orientation, or the end of
a pass).

### Emulator sequence view

`GET /emulator/{name}/sequence?etag=<ETag>&orientation=landscape|portrait`
decodes the ETag and lays out the whole pass for the frame's current
listing, in order: one thumbnail per screen, seen screens dimmed, the
current one highlighted, the odd misfit and skipped misfits noted. Photo
names and ranks sit under each thumbnail, small, for matching against logs.
Without an ETag it shows the emulator's own state. It is built from the same
next-screen function, so it cannot disagree with what the frame is shown.

Each thumbnail is the screen as the frame draws it (crop, bars or pair,
chyron included), from
`GET /emulator/{name}/sequence/screen?etag=…&n=<index in pass>`. That goes
through `photoOutput` and the disk cache, so screens already shown or
prefetched come from the cache, and the rest are drawn on demand (a
second or two each, with the photo fetch) and cached, which warms them for
the frame too. The page loads them lazily (`<img loading="lazy">`) and the
browser scales them down. It must not touch a frame's prefetch slot. With
no disk cache configured, thumbnails are drawn every time.

It uses the album as it is now: photos added since the ETag was issued
appear at their ranks, deleted ones are missing. That is right for the
pass, not a record of what the frame saw.

## Testing

- **Edits never repeat:** property test over random albums and random
  add/remove sequences applied mid-pass: every photo present for the whole
  pass shows exactly once; an added photo at most once; a removed photo not
  after its removal.
- **Pairs:** in pair mode, no photo appears twice in a pass, partners are
  the next misfit by rank, and an odd misfit is skipped.
- **Fairness:** over many seeds, the chance a given misfit shows in the
  first k screens matches a fit's within tolerance (today's ratio is 1.3× at
  k=6).
- **Determinism:** the same ETag and listing give the same screen and ETag;
  a resent older ETag gives the answer it got before.
- **Pass end:** after the last screen the seed moves to `nextSeed` and the
  next pass is a fresh order.
- **Re-show:** a calendar return shows the same screen; if its photo was
  deleted, the next one.
- **Orientation:** a fetch in the other orientation starts a new pass.
- **ETag:** round trip of every field; `v1` decodes invalid; length ≤ 127.
- **Emulator:** the sequence view's current screen matches what a wake with
  that ETag renders; a thumbnail request leaves the frame's prefetch slot
  unchanged.

## Risks

- **The deploy resets every frame once** (`v1` ETags are invalid).
  Accepted.
- **A sole misfit never shows** in pair mode. Accepted.
- **Ranks are recomputed on every request**: a hash per photo per fetch.
  Trivial at a few hundred photos.
- **A first look at the sequence view fetches every photo** in the pass
  not yet cached: about 60 iCloud fetches for the Family album, spread
  over lazy loads. It is the emulator, not a frame, so no budget applies.
- **`from=none` still loses the pass.** Out of scope; a server-side fallback
  for frames' last state would close it.
