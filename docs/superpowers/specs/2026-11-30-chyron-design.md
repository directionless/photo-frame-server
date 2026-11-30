# Chyron — design

Date: 2026-11-30
Status: approved 2026-11-30

## Intent

A frame showing a photo should be able to say, quietly, when and where it was
taken: a thin bar across the bottom reading, say,
**December 2025 · Lisbon, Portugal**. The owner calls this the **chyron**, and
that is its name in the code and the config.

It works for every photo source (folders and iCloud albums), because it reads
the photo's own EXIF. It is built after the photo-sources work
(`2026-11-30-photo-sources-design.md`), which changes `Prepare` to take a reader
and adds the cache this feature's settings join.

## Goals

- A per-frame switch, `chyron: true`, that draws the bar on photo screens.
- Month and year only for the date. The place is the nearest town or city.
- The bar is light or dark, chosen per photo so the text stays readable.
- Place names come from a city list embedded in the binary: no network call
  and no location data leaves the server.
- One make target refreshes the city list. A quarterly GitHub Action tries
  to do the same; if it can't open a pull request, its failure email is the
  reminder to run the target by hand.

## Non-goals

- Server-side dithering (see the photo-sources spec; it would come after the
  chyron).
- Captions, camera details, day or time of day.
- Street-level places, landmarks, or any online geocoder.
- Per-source chyron settings; it's a frame setting.
- Translated month or place names. English month names; place names as
  GeoNames gives them.

## Anti-goals

- Placeholder text. A missing date or place is left out; with neither, no bar
  is drawn at all.
- Sending coordinates to a third party.
- Changing the photo's framing. The bar overlays the photo; the photo isn't
  shrunk to make room.

## Approaches

**Bar placement** (mockups compared all four, dithered to the Spectra 6
palette):

- *A: full-width see-through bar, text on it* (chosen, right-aligned).
- *B: outlined text, no bar.* Least intrusive; slightly harder to read.
- *C: solid white box in the corner.* Crispest, but covers a block of photo.
- *D: shrink the photo and put a solid strip below.* Clean text, but loses
  30 px and crops more. The owner prefers overlays, which keep the photo's size.

**Place names:**

- *Online reverse geocoding* (e.g. Nominatim). Finer names, but sends every
  photo's location out, needs rate limiting, and adds a network dependency.
- *An embedded GeoNames city list, nearest match* (chosen). Private, fast,
  offline; names are towns and cities, not neighbourhoods.

## Design

### Config

```yaml
frames:
  living-room:
    ...
    chyron: true   # optional, default false
```

### What the text says

`<Month> <Year> · <Place>`, joined with a space, a middle dot `·` and a space.
If one part is missing, show only the other, with no separator.

**Date**
1. EXIF `DateTimeOriginal`, read as the wall-clock time it records, in the
   offset from `OffsetTimeOriginal` when present. Month and year are taken
   from that wall-clock time (no conversion to the frame's time zone: a photo
   taken in Lisbon at 00:30 on 1 January is "January").
2. If EXIF has no date, the source's own capture date, if it has one. iCloud's
   listing has `dateCreated` (UTC), which matched EXIF in every photo checked;
   folders supply none. (`photos.Photo` gains an optional `Taken time.Time`.)
3. Otherwise no date.

Folder photos don't fall back to file modification time: it's usually the
copy date, which would be confidently wrong.

**Place**
1. EXIF GPS latitude and longitude (with their N/S/E/W refs). Missing, zero
   or malformed GPS means no place.
2. Pick a town from the embedded list by great-circle distance, and go down
   this list until one applies:
   - **Within 50 km:** among the towns within 50 km, the one with the
     smallest *weighted* distance (formatted below):
     `(distance_km + 0.05) / population^0.3`, with population floored at
     1,000. Plain "nearest town" carves the map like a Voronoi diagram, so
     a big city's own centre can be "nearer" to a small neighbour (midtown
     Manhattan came out as Weehawken). Weighting by population lets big
     cities reach further, roughly like their real extent. Chosen
     2026-11-30 from 18 test points around Boston, New York/New Jersey,
     Lisbon, Vancouver and Chicago: it kept Cambridge, Somerville and Boston
     apart, put midtown in Manhattan (a GeoNames town) rather than Weehawken, and kept Weehawken and Hoboken. It
     still names central Lisbon "Baixa" (a real GeoNames town of 12,765, which
     the owner accepted), and a point on the Jersey City waterfront comes
     out as New York City because GeoNames puts Jersey City's point 3 km
     inland. The exponent and offset are named constants; retune them if
     real photos come out wrong. City boundaries would be exact but don't
     fit an embedded file; a separate geolookup service is a possible
     future step.
   - GeoNames lists neighbourhoods as "cities" too. The generator drops
     feature codes PPLX (section of a populated place), PPLH (historical),
     PPLQ (abandoned), PPLW (destroyed) and PPLCH (historical capital), and
     keeps each town's population (in thousands) for the weighting.
   - **Within 200 km** (wilderness, a national park, a small island): no city,
     just the wider area. That's the nearest city's region when it's in the
     frame's country ("Alaska"), otherwise its country ("Iceland").
   - **South of 60° S:** "Antarctica". There are no towns there to match,
     and 60° S is the Antarctic Treaty's boundary.
   - **Otherwise** (open ocean): no place.

   The 200 km tier can name the wrong country near a border or across a
   strait, because it guesses from the nearest town. Exact answers would need
   country boundary shapes (e.g. Natural Earth, a few hundred KB more data
   and point-in-polygon code). Not worth it for wilderness shots; revisit if
   it shows up wrong in practice.
3. Format:
   - **Same country as the frame:** `City, Region`, e.g.
     "Cambridge, Massachusetts". Region is GeoNames' first-level division
     (state, province).
   - **Another country:** `City, Country`, e.g. "Lisbon, Portugal".
   - The frame's country comes from its configured `timezone` via GeoNames'
     time-zone list (`America/New_York` → US). A zone that maps to no single
     country (e.g. `UTC`) means every place shows its country.
   - If the region is missing or equals the city name, show the country
     instead.

**Too long** (unlikely: the bar fits about 70 characters on an 800 px
landscape screen, about 40 in portrait). Try each until the text fits; the
date is never cut:
1. The full text.
2. The region or country abbreviated, where a short form exists: GeoNames'
   letter codes for regions and ISO codes for countries ("Lisbon, PT"). In
   practice only US states abbreviate ("Cambridge, MA"); GeoNames gives
   regions elsewhere, Canada and Australia included, numeric codes, which
   aren't abbreviated.
3. The city dropped, keeping the full region or country ("Massachusetts").
4. Whatever remains, shortened with the existing `fitText` ellipsis.

### How it looks

Measured on the 800×480 reTerminal; scale both from the screen's short side
(480) so other sizes stay in proportion.

- Bar: full width, 30 px tall, flush with the bottom edge of the finished,
  rotated image (so in portrait it's along the portrait image's bottom).
- Text: Go Bold (the existing `render.Faces`), 18 px, right-aligned with
  10 px of padding on the right, baseline 9 px above the bottom.
- **Dark** style: bar `color.NRGBA{0,0,0,150}`, white text.
- **Light** style: bar `color.NRGBA{255,255,255,170}`, black text.
  Use `NRGBA`: `color.RGBA` is premultiplied, and `{255,255,255,170}` there
  is not a valid colour (an early mockup broke on exactly this).
- **Choosing:** the mean Rec. 709 luma (0.2126 R + 0.7152 G + 0.0722 B on
  0–1 values, no gamma decoding) of the bottom 30 px strip of the resized
  photo, before the bar is drawn. **Above 0.58 → light; otherwise dark.**
  0.58 was set by the owner from mockups: 0.55 put the light bar on a busy
  photo at 0.556, which read worse. When unsure, dark is the safer mistake.

Mockup measurements, for checking the implementation: a black-and-white cat
on white fur, 0.68 → light; the Lisbon peacock, 0.556 → dark; cats behind a
white railing over a dark floor, 0.21 → dark.

### Where it runs

In `screens.renderPhoto`, after `Prepare` and before encoding. `Prepare`
already parses EXIF from the header it peeks (for orientation); it reads date
and GPS in the same parse and returns them alongside the image, so the photo
is never read twice. Then work out the text and draw on the prepared image. When the frame has `chyron: false`, nothing
is parsed or drawn.

The frame's render options in the photo-sources cache key gain: whether the
chyron is on, the frame's country (it changes the wording), and the city
data's version. The text itself needn't be in the key: it follows from the
photo's bytes, which the fingerprint already covers.
The render version is bumped when this ships.

### Packages

- `pkg/photos/exif.go` grows to return orientation, capture time (with
  offset) and GPS from one parse. It stays dependency-free; the existing
  hand-written TIFF walker extends to the Exif and GPS sub-IFDs.
- **`pkg/chyron`**: `Text(meta, source fallback, home country) string` and
  `Draw(img *image.RGBA, text string)`. It knows nothing about sources.
- **`pkg/chyron/places`** (or similar): the embedded city list, nearest
  lookup, and the time-zone → country table.

### City data

- **Source:** GeoNames (download.geonames.org/export/dump), CC BY 4.0:
  `cities5000.zip` (towns of 5,000+ people, about 60k entries),
  `admin1CodesASCII.txt` (region names), `countryInfo.txt` (country names)
  and `timeZones.txt` (zone → country).
- **Generated file:** a small Go program under the repo (e.g.
  `pkg/chyron/places/internal/gen`) downloads those and writes compact,
  gzipped data embedded with `go:embed`: city name, region, country, and
  latitude and longitude **to 2 decimals** (about 1 km, plenty for "nearest
  town"), rows sorted, regions and countries stored once and referenced.
- **Size limit:** every committed file must stay under the repo's 1 MB guard
  (`scripts/guard`, run by `make guard` and CI). No exception is added to the
  guard. Measured 2026-11-30: `cities5000` (70,143 rows) in a simple
  text form like this is 694 KB gzipped at 2 decimals (867 KB at 4), and
  the region names add about 50 KB. The generator **fails** if any output
  file is over 900 KB, so a growing GeoNames dump is noticed rather than
  blocking a commit later. If that ever trips, the fallbacks are splitting
  the file or moving to `cities15000`, decided then.
- **Data version:** the generator's output is deterministic (sorted, no
  timestamps inside), and the version used in the cache key is a hash of the
  embedded bytes. A quarterly run with no upstream change produces an
  identical file, so no pull request and no cache invalidation. The download
  date goes in the pull request text, not the data.
- The generated file is **committed**, so builds need no network.
- **`make generate-placesdb`** runs the generator. It is the only target
  that touches the network besides `make vuln`. This is the supported way to
  refresh the data.
- **`.github/workflows/placesdb.yml`**: quarterly (`cron`, and manual
  `workflow_dispatch`), runs `make generate-placesdb`, and if the data
  changed, runs `make check` and opens a pull request on a branch. It never
  pushes to `main`.
  - It uses the default `GITHUB_TOKEN` with `contents: write` and
    `pull-requests: write` for this workflow only; the other workflows keep
    their read-only permissions. No personal token or app secret.
  - Opening the PR needs the repository setting "Allow GitHub Actions to
    create and approve pull requests". The owner may leave it off: the
    workflow then fails at that step, and the failure email is the quarterly
    reminder to run `make generate-placesdb` locally. That failure is
    expected, not a bug to fix.
- **Attribution:** README credits GeoNames under CC BY 4.0.
- Lookup is a linear scan with a cheap bounding pre-check, or a simple grid;
  either is microseconds next to decoding a photo.

## Testing

- EXIF: date with and without offset, GPS in all four hemispheres, missing
  and malformed tags, big- and little-endian files. Use small fixture JPEGs
  (strip real photos of everything but the needed tags, or build them in
  the test).
- Text: both parts, either part alone, neither (no bar), home vs. abroad
  wording, region equal to city; the too-long steps in order (abbreviated,
  city dropped, ellipsis), with the date never cut.
- Places: known coordinates → expected city (Lisbon, Cambridge MA, West
  Vancouver); a point 100 km from the nearest town → region or country
  only; a point at 75° S → "Antarctica"; mid-Atlantic → no place;
  zone → country.
- Style choice: a synthetic image with a uniform bottom strip at luma 0.57
  and 0.59 picks dark and light.
- Drawing: a golden image for one landscape and one portrait case, alongside
  the existing render golden files.
- Cache: toggling `chyron` gives a different key.

## Left to the builder

- Exact package split and names under `pkg/chyron`.
- The compact data format and lookup structure.
- Whether `fitText` moves or is reused from `render`.

## Calls made in writing this (owner to check)

- **City list size:** towns of 5,000+ (`cities5000`). `cities15000` is
  smaller but misses many holiday towns; `cities1000` names villages people
  may not recognise.
- **Place tiers:** population-weighted town within 50 km; region or country within 200 km of the nearest town;
  "Antarctica" south of 60° S; otherwise nothing.
- **Too-long order:** abbreviate, then drop the city, then ellipsis.
- **Home vs. abroad wording**, with "home" taken from the frame's time zone.
- **Date from EXIF wall-clock time**, not converted to the frame's zone.
- **Coordinates stored to 2 decimals** (~1 km) to stay under the 1 MB file
  guard with room to spare.
- **The quarterly workflow stays**, uses the built-in token, and is allowed
  to fail when the repository setting is off.
