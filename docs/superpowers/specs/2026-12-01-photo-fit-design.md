# Photo fit — design

Date: 2026-12-01
Status: approved 2026-12-01

## Intent

Every photo is currently filled to the screen and centre-cropped. That works
for photos close to the frame's shape, but a portrait photo on the landscape
800×480 frame keeps only its middle ~45%: heads and feet are cut off, and it
looks like the server failed to resize it. The inverse happens on a portrait
frame. Squares and panoramas lose a lot too.

The owner wants each photo handled by its shape:

- photos close to the frame's shape keep today's centre crop;
- near-squares (and anything else that fits neither way) are shown whole, on
  white bars; //seph: chyron should apply after the white bars
- photos in the other orientation are, per frame, either cropped as today,
  skipped, or paired two to a screen.

The owner expects albums of about 100 photos, mostly sized for the frame, and
may end up cropping photos to the frame by hand before adding them. Pairing
is an experiment: it may look serendipitous or it may look bad, and the
owner wants to be able to try it on a frame and turn it off.

## Goals

- Classify each photo against its frame's shape, and draw it accordingly.
- A per-frame setting for photos in the other orientation: crop, skip or
  pair.
- Know each photo's shape when the album is listed, without reading every
  file on every listing.
- Keep the frame's state model: the ETag still carries `Seed` and `Pos`, and
  a timer tick still advances `Pos` by one.

## Non-goals

- Smart cropping (faces, saliency) or a top-biased crop. Mockups compared a
  top-biased crop; the owner chose centre. Smart cropping is a possible
  later step: a saliency heuristic (edges, skin tones, saturation, as in
  smartcrop) on the already-shrunk image is cheap, and face detection is
  heavier; either would replace the centre crop in one place.
- Choosing pairs by content, date or colour. Partners are simply the next
  eligible photo in the shuffle.
- More than two photos on a screen.
- Blurred or coloured bars. Mockups compared a blurred fill; the owner chose
  plain white.

## Anti-goals

- A slow first screen. Listing a large folder for the first time must not
  regularly push a frame past its photo budget (see Risks).
- A photo showing twice in one pass of the shuffle because of pairing.
- Changing how any photo that fits is drawn today (beyond the render-version
  bump that invalidates cached images).

## Approaches

**What to do with a portrait photo on a landscape frame** (mockups of the
example photos and the owner's iCloud album, colour and roughly dithered):

- *Centre crop* (today). Simple; loses over half the photo.
- *Top-biased crop.* Keeps heads more often; still loses over half.
- *Black bars / blurred fill.* Keeps the whole photo but more than half the
  screen is filler; the blurred fill dithers to mush on six colours.
- *Pair two portraits side by side* (each in a 397×480 half). A 3:4 photo
  loses only ~9%.
- *Skip it.* Never shown on that frame.

Chosen: the owner picks per frame among crop, skip and pair.

**How pairing fits the frame's state:**

- *Pos counts screens.* Group the whole shuffle into screens and index them.
  Needs a generation's screen count to turn Pos into a generation, which
  varies with the shuffle in pair and skip modes.
- *Pos keeps counting photos, normalised* (chosen). The shuffle is
  unchanged. Grouping marks which positions start a screen; rendering at a
  position that doesn't start one (a partner already shown, or a skipped
  photo) moves on to the next position that does, and stores that position
  back in the state. A tick then advances from there. Pick's generation
  arithmetic is untouched.

**Where photo shapes come from:**

- *Read headers on every listing.* Simple, but a 5,000-photo folder re-reads
  5,000 headers every minute.
- *Cache shapes by fingerprint, in memory and in the photo cache on disk*
  (chosen). A folder's fingerprint is path + size + modification time, so an
  edited file is re-read; everything else is read once, ever.

## Design

### Classifying a photo

Let `a` be the photo's displayed aspect (width ÷ height, after EXIF
orientation) and `F` the frame's aspect for this render (800/480 = 1.667
landscape, 0.6 portrait). `loss(x, y) = 1 − min(x,y)/max(x,y)` is the share
of the photo a centre crop to aspect `y` throws away.

- **fits** if `loss(a, F) ≤ 0.25`;
- else **other orientation** if `loss(a, 1/F) ≤ 0.25` (it would fit the
  frame turned sideways);
- else **neither**.

On the 5:3 landscape frame that is: fits when `a ≥ 1.25` (4:3, 3:2, 16:9);
other orientation when `a ≤ 0.8` (3:4, 2:3, 4:5, phone screenshots); neither
between them (squares, 5:4) and for very wide panoramas (`a > 2.22`). The
portrait frame is the mirror image. The 25% threshold is a named constant.

A photo whose shape is unknown (see below) counts as **fits**: it's drawn as
today.

### Drawing

- **fits:** full screen, centre crop (today's `Prepare`).
- **neither:** the whole photo scaled to fit inside the screen, centred, on
  white.
- **other orientation:** by the frame's `misfit` setting:
  - `crop` (default): full screen, centre crop, as today.
  - `skip`: not shown on this frame.
  - `pair`: two other-orientation photos share the screen, each centre-cropped
    to its half. Landscape frame: side by side; portrait frame: stacked. A
    white gutter separates them: 6 px at 480 px short side, scaled like the
    chyron. A pair's left (or top) photo is the earlier one in the shuffle.

**Chyron:** on a single photo, drawn as today across the bottom of the whole
screen (over the white bars, if any; its light/dark choice already handles
that). On a pair, each half gets its own chyron from its own photo, sized
for the half. Scaling stays relative to the screen's short side; if the
half's text doesn't fit, the existing too-long steps apply.

### Config

```yaml
frames:
  living-room:
    ...
    misfit: pair   # crop (default) | skip | pair
```

Any other value is a config error naming the allowed values. The name
`misfit` is the builder's to change if a clearer one comes up; it must be
documented in `config.example.yaml` and the README.

### Grouping the shuffle into screens

`photos.Pick` is unchanged: position `pos` is in generation
`pos / n`, and each generation is one shuffle of all `n` photos. Grouping
works within one generation's shuffle, walking it in order:

- a **fits** or **neither** photo starts a screen of its own;
- with `misfit: crop`, an other-orientation photo starts a screen of its own;
- with `misfit: skip`, it starts nothing;
- with `misfit: pair`, an unused other-orientation photo starts a screen and
  takes the next unused other-orientation photo after it in the same
  generation as its partner, however far away. With none left in the
  generation, it is shown alone, centre-cropped. Pairs never cross a
  generation boundary.

Grouping is a pure function of the listing, the shapes, the seed, the
generation, the frame's aspect and `misfit`. It's one pass, so it can be
recomputed per request, or cached per (list hash, seed, generation, aspect,
misfit); the builder chooses.

**When to restart the shuffle.** Today the shuffle restarts (new seed,
`Pos` 0) when the pool's list hash changes, and that hash covers only each
photo's source and name. Grouping also depends on shapes and on the frame's
orientation, and a change to either mid-pass could regroup the current
generation, so a photo could show twice or be dropped. So:

- the pool's list hash also covers each photo's `Size` (a file re-cropped in
  place, or a header that failed to read and now succeeds, restarts the
  shuffle; both are rare);
- the hash compared against `ListHash` in `renderPhoto` also mixes in the
  render orientation (portrait or landscape), so a frame that is turned
  restarts its shuffle rather than regrouping mid-pass.

**Rendering position `pos`:** find the first position at or after `pos`, in
the same or later generations, that starts a screen. Render that screen and
return the state with `Pos` set to that position. If no position in a whole
generation starts a screen (every photo skipped), show the existing
"No photos" screen, with the message saying photos were skipped because of
their shape. A tick then does `Pos+1` as today; the next render normalises
again. Returning from the calendar keeps `Pos`, so the same screen comes
back.

**Failures:** today, if a photo fails to open or decode, the next photo in
the shuffle is tried (up to `maxTries`). With screens, the next *screen* is
tried instead; if either photo of a pair fails, the whole pair is skipped.

**Prefetch** prepares the screen at the next screen-starting position after
the one just shown.

### Cache keys

A screen's cache key covers the layout and every photo in it: the render
version, the layout (`full`, `bars`, `pair`), each photo's fingerprint in
order, the size, and the render options. The render version is bumped when
this ships. `misfit` needn't be in the key: it decides which screens exist,
not how one is drawn.

### Knowing each photo's shape

`photos.Photo` gains `Size image.Point`: displayed width and height, after
EXIF orientation; zero means unknown.

- **iCloud:** from the largest derivative's width and height in the
  listing, which the source already reads. Verified 2026-12-01 against the
  owner's album: Apple reports the *displayed* shape (after rotation). A
  photo stored 6192×4128 with EXIF orientation 6 was listed as 1536×2304;
  the other nine matched their stored shape to within a pixel. The listed
  size is of a smaller derivative, not the file downloaded, so only its
  aspect is meaningful, which is all classification needs. No header reads
  for iCloud.
- **Folders:** read at listing time from the file's header: image config
  (width, height) and EXIF orientation, using the same 256 KB peek `Prepare`
  uses. A file whose header can't be read gets size zero (and is still
  listed: `Prepare` will report the real error if it's chosen).

**Shape cache:** a store from fingerprint to displayed size, shared by all
sources in the process.

- In memory: a map, pruned to fingerprints in the latest listings.
- On disk: tiny entries in the existing photo cache (`photos.Cache`, under
  `photo_cache_dir`), keyed by a hash of a `shape|` prefix and the
  fingerprint, so a restart doesn't re-read every file. They take part in the
  cache's normal eviction; an evicted shape is simply re-read. With no
  photo cache configured, the in-memory map alone.
- Folder `List` consults the store before reading a header, and records what
  it reads.

### Metrics and logs

- Log at info how long a folder listing spent reading headers and how many
  it read, when it read any.
- A counter of photos by class (fits / other orientation / neither /
  unknown) per frame would help judge pairing; the builder decides whether
  it earns its place, following the service-metrics conventions.

## Risks

- **First listing of a big folder.** With nothing cached, a folder listing
  reads every header before grouping. On local disk that's quick; on a NAS a
  few thousand files may take long enough to eat the 20 s photo budget on
  the first request after a start with an empty cache. Accepted for now; the
  log above shows how long it took. The follow-up, if needed, is to read
  shapes in the background and treat unknown sizes as **fits** meanwhile.
- **Pairs may look bad.** That's why it's opt-in per frame, and `crop` is
  the default.
- **Pos jumps.** In skip and pair modes, `Pos` skips positions. The ETag
  carries it either way; nothing outside the photo path reads it.

## Testing

- Classification: aspects on both sides of each threshold for landscape and
  portrait frames (1.25, 0.8, 2.22 on 5:3), unknown size → fits.
- Grouping: crop/skip/pair on hand-built shuffles; pairing across a long gap;
  an odd leftover shown alone; no pair crosses a generation; every position
  normalises to a screen start; all-skipped → "No photos".
- State: ticking through a generation shows every screen once and no photo
  twice, in each mode; returning from the calendar shows the same screen.
- Drawing: golden images for bars (landscape and portrait), a pair each way,
  and a pair with chyrons.
- Reseed: a changed `Size` for the same name, and a flip of orientation,
  each restart the shuffle; an unchanged listing doesn't.
- Shapes: a folder listing reads headers once across relists; an edited file
  (new mtime) is re-read; shapes survive a restart via the disk cache; EXIF
  orientation 6 swaps the size.
- Cache keys: different layouts or partners give different keys.
- Config: `misfit` default, each valid value, an invalid value's error.

## Left to the builder

- Package layout for classification and grouping (`pkg/photos` or a new
  package), and whether grouping is cached.
- The disk format of shape entries.
- Whether the per-class counter is added.
- The config key's final name, if a clearer one than `misfit` comes up.

## Calls made in writing this (owner to check)

- **The "neither" class** covers squares and also very wide panoramas
  (wider than 2.22:1 on the landscape frame): both get white bars.
- **Pair partners** are any other-orientation photo, not only ones that fit
  a half within 25%. A 9:16 phone screenshot in a half loses ~32%.
- **Unknown size counts as fits**, so a photo whose header couldn't be read
  is drawn as today.
- **A failed photo in a pair skips the whole pair.**
- **No pair crosses a generation**, so an odd one out at the end of a
  shuffle is shown alone, cropped.
- **Chyrons on pairs** are per half.
- **Shapes share the photo cache** on disk rather than a separate file.
- **A change of shape or of frame orientation restarts the shuffle** (both
  folded into the hash that triggers a reseed), rather than freezing each
  pass's shapes in state.
