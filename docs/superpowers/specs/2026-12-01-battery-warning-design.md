# Battery warning — design

Date: 2026-12-01
Status: approved 2026-12-01

## Intent

The frames run on battery and refresh rarely, so a flat battery shows up as a
frame that has silently stopped changing. esp32-photoframe sends
`X-Battery-Percentage` on every fetch. When it reports a low battery, the
server should draw a red "Battery Low" bar across the top of whatever it
sends, mirroring the chyron at the bottom, so someone notices and charges it.

## Goals

- A bar on every screen (photo, pair, today, week, "No photos") while the
  frame reports a battery below 10%.
- It works with no config change.
- The bar is never cached: the photo cache and prefetch slot stay as they
  are, and the bar goes away on the first fetch after charging.

## Non-goals

- Charging state. Only the percentage counts; a frame on USB at 8% still
  shows the bar until it reports 10% or more.
- A config setting for the threshold. It is a constant; a per-frame setting
  can be added later if wanted.
- Showing the percentage. The text is just "Battery Low": the frame may not
  refresh for hours, so a number would go stale.

## Anti-goals

- A low-battery image ending up in the disk cache or prefetch slot, where it
  would be served after the frame is charged, or to another frame.
- A frame whose battery has just dropped getting a 304 and keeping an image
  without the bar.

## Approaches

- **A. Draw on the image, at each screen's last drawing step (chosen).**
  Photos: after `photoOutput` returns the finished JPEG (from prefetch, disk
  cache, or freshly made), decode it, draw the bar, re-encode, and recompute
  `Content` from the new bytes. Calendar and message screens are drawn fresh
  every time, so the bar goes on the paletted image before `ToNative` and
  encoding. One shared bar-drawing function, two call sites. The cost is a
  second JPEG generation on low-battery photos only.
- **B. Draw on the finished file in one place.** One hook, but calendar BMPs
  are already rotated to the panel's native orientation, so the bar would be
  drawn sideways on portrait frames, and BMPs would be decoded and
  re-encoded for nothing. Rejected.
- **Cache raw images instead of JPEGs.** Would let photos take the bar
  before encoding, but changes the cache for one rare overlay. Rejected.

## Design

- **Reading the header.** The esp32 frontend parses `X-Battery-Percentage`
  as an integer. Missing, empty or unparseable means "not low". Low means
  `0 <= pct < 10` (`LowBattery = 10`, a constant). The result is a `bool`
  passed down to `screens.Render` as a new parameter.
- **The bar.** Full width across the top of the screen as viewed (spanning
  both halves of a pair), the same height and scaling as the chyron bar
  (30px at a 480px short side), solid red with white "Battery Low" text,
  centred. On photos (RGBA) it's pure red; on calendar and message screens
  (paletted) it's the palette's `Alert` index, which is red on Spectra 6 and
  black on panels without red, with ink chosen to read on it.
- **Photos.** In `renderPhoto`, once a screen's `Output` is in hand and the
  battery is low: decode, draw, `photos.EncodeJPEG`, set `Body` and
  `Content = hashOf(body)`. Nothing is written back to the cache or slot.
  Because the ETag's content comes from the final bytes, the bar appearing or
  clearing changes the ETag.
- **Calendar.** `renderCalendar` draws the bar on the paletted image before
  `ToNative`. `calendarContent` gets the low-battery flag as an input, since
  it leaves the clock out on purpose so an unchanged calendar can be a 304;
  without the flag, a battery that drops while the calendar is unchanged
  would give a 304 and no bar.
- **"No photos".** `messageOutput` draws the bar the same way and mixes the
  flag into its content hash.

## Testing

- Header parsing: absent, garbage, `9` → low, `10` → not low, `100`.
- Photo screen with low battery: the top rows are red; the cached bytes for
  that key are the same as without the bar.
- Same photo, battery then fine: no bar, served from cache.
- Calendar: identical events, battery goes low on a timer wake → 200 with a
  new ETag, not 304; then back to fine → changes back.
- Portrait and landscape: the bar is at the top as viewed.
- A golden image for one photo and one calendar screen with the bar.

## Left to the builder

- Exact text size and placement within the bar (match the chyron's font).
- Whether the bar function lives in `render` (it already knows palettes and
  faces) or alongside the chyron.
