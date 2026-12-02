# Battery Warning Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Draw a red "Battery Low" bar across the top of every screen while a frame reports a battery below 10%, without ever caching it.

**Architecture:** `pkg/render` gets the bar-drawing code (one for paletted canvases, one for RGBA). `screens.Render` takes a `lowBattery bool`: photos get the bar after `photoOutput` (decode → draw → re-encode, cache untouched); calendar and message screens get it before `ToNative`, with the flag mixed into their content hash so a 304 can't hide it. The esp32 frontend reads `X-Battery-Percentage` and passes the flag; the emulator gets a "Low battery" checkbox.

**Tech Stack:** Go, `image`, `golang.org/x/image/font`.

**Spec:** `docs/superpowers/specs/2026-12-01-battery-warning-design.md`

## Global Constraints

- Low means the header parses as an integer `pct` with `0 <= pct < 10`. Missing, empty, unparseable, negative or over-10 → not low.
- No config setting; the threshold is a constant.
- Bar text is exactly `Battery Low`. No percentage.
- Bar: full width, top of the screen as viewed, height `30px × min(w,h)/480` (rounded), bold font `18px × min(w,h)/480`, text centred.
- Photos: pure red `#FF0000` bar, white text. Paletted screens: `Pal.Alert` fill, `inkOn(Pal.Alert)` text.
- Nothing with the bar is ever written to `photos.Cache` or the prefetch slot.
- Commits run the pre-commit hook (golangci-lint, `go mod tidy -diff`, `scripts/guard`); it needs the Go module cache, so run commits outside the sandbox.

## Review Focus

- **Prefetch/cache pollution:** a low-battery render followed by a normal render of the same screen must show no bar (overlay must not mutate the cached/prefetched `Body`). Test in Task 2.
- **Calendar 304:** identical calendar, battery goes low on a timer wake → 200 with a new ETag; goes back → ETag changes back. Test in Task 3.
- **Portrait:** the bar is at the top as viewed on a portrait calendar (drawn before `ToNative`), and on a portrait photo. Tests in Tasks 3 and 2.
- **Pair layout:** the bar spans both halves, across the white gutter. Test in Task 2.
- **Odd header values:** `" 9 "`, `"9.5"`, `"-1"`, `"0"`, `"abc"`. Test in Task 3.

---

### Task 1: Bar drawing in `pkg/render`

**Files:**
- Create: `pkg/render/battery.go`
- Test: `pkg/render/battery_test.go`

**Interfaces:**
- Produces:
  - `const BatteryText = "Battery Low"`
  - `func BatteryBarRect(size image.Point) image.Rectangle` — `image.Rect(0, 0, size.X, h)`, `h = round(30 * min(size.X,size.Y)/480)`.
  - `func (c *Canvas) BatteryBar()` — fills `BatteryBarRect` with `c.Pal.Alert`, draws `BatteryText` centred in it in `inkOn(c.Pal.Alert)` with `Faces(18*k, true)`.
  - `func BatteryBarRGBA(img *image.RGBA)` — fills the rect (offset by `img.Bounds().Min`) with `color.RGBA{255,0,0,255}` (`draw.Src`), draws `BatteryText` centred in white with `font.Drawer`.
  - Both use one unexported helper for geometry (rect, face size, baseline) so they can't drift.

- [ ] **Step 1: Write failing tests**

```go
func TestBatteryBarRect(t *testing.T) {
	// 800x480 → 30 high; 480x800 → 30; 1600x960 → 60
}
func TestCanvasBatteryBarSpectra(t *testing.T) {
	c := NewCanvas(image.Pt(800, 480), Spectra6)
	c.BatteryBar()
	// pixel (2,2) and (797,27) are Red; (2,31) is still White;
	// some pixel inside the rect's centre third is White (the text)
}
func TestCanvasBatteryBarMono(t *testing.T) {
	// with `Mono`: (2,2) is Black, text pixels are White
}
func TestBatteryBarRGBA(t *testing.T) {
	img := grey 800x480 RGBA
	BatteryBarRGBA(img)
	// (2,2) == {255,0,0,255}; (2,31) still grey; a white pixel inside the bar
}
func TestBatteryBarRGBASubImage(t *testing.T) {
	// on a SubImage with Min=(0,100): red at (2,102), untouched at (2,2)
}
```

- [ ] **Step 2: Run `go test ./pkg/render -run Battery` — FAIL (undefined)**

- [ ] **Step 3: Implement `pkg/render/battery.go` per the Interfaces block**

Centre text with `textWidth` / `font.MeasureString`; baseline at `rect.Max.Y - round(9*k)` (the chyron's `baselineGap`). Use `c.Text`/`drawText` for the canvas version so it draws the way the rest of the calendar does.

- [ ] **Step 4: Run `go test ./pkg/render` — PASS**

- [ ] **Step 5: Commit** — `git add pkg/render/battery*.go && git commit -m "render: draw a Battery Low bar"`

---

### Task 2: `screens.Render` takes `lowBattery`; photos get the bar after the cache

**Files:**
- Modify: `pkg/screens/screens.go` (`Render`, `renderPhoto`; new `withBatteryBar`)
- Modify: every `Render(` call in `pkg/screens/*_test.go` and `pkg/frontend/esp32/esp32.go:58` (append `, false`; Task 3 replaces the esp32 one)
- Test: `pkg/screens/battery_test.go`, golden `pkg/screens/testdata/golden/battery-photo-landscape.png`

**Interfaces:**
- Consumes: `render.BatteryBarRGBA`, `render.BatteryBarRect` (Task 1).
- Produces: `func Render(ctx context.Context, f *Frame, st mode.State, now time.Time, portrait, lowBattery bool) (Output, mode.State)`.

- [ ] **Step 1: Write failing tests** (use `newFrame`, `photoDir`, `decodeJPEG`, `golden` helpers)

```go
func TestBatteryBarOnPhoto(t *testing.T)       // lowBattery=true: decoded (2,2) is ~red (R>200,G<60,B<60); (2,40) is not
func TestBatteryBarAbsent(t *testing.T)        // lowBattery=false: (2,2) is not red
func TestBatteryBarNotCached(t *testing.T) {
	// frame with f.Cache set; render low, then render the same state not low:
	// second output has no bar; the cache entry for the key equals the
	// not-low body; and the low Output.Content != not-low Output.Content
}
func TestBatteryBarPrefetchUntouched(t *testing.T) // render low at Pos 0, then render Pos 1 not low (prefetch hit) → no bar
func TestBatteryBarPortraitPhoto(t *testing.T)     // portrait=true: red at top-left of the 480x800 image
func TestBatteryBarPair(t *testing.T)              // pair screen: red at (2,2), (size.X/2,2) (the gutter) and (size.X-3,2)
func TestBatteryBarPhotoGolden(t *testing.T)       // golden "battery-photo-landscape"
```

- [ ] **Step 2: Run `go test ./pkg/screens -run Battery` — FAIL**

- [ ] **Step 3: Add the parameter and `func withBatteryBar(out Output) (Output, error)`**

`withBatteryBar` decodes `out.Body` as JPEG into a fresh `*image.RGBA`, calls `render.BatteryBarRGBA`, re-encodes with `photos.EncodeJPEG`, returns a new `Output` with `Content: hashOf(newBody)`. It never touches `out.Body`'s backing array. In `renderPhoto`, apply it to the successful `out` just before `return out, st`; on error log a warning and send the photo without the bar. Pass `lowBattery` through `Render` → `renderPhoto` only; calendar and message screens are Task 3.

- [ ] **Step 4: Run `go test ./pkg/screens -run Battery -update` once to write the golden, look at it, then `go test ./...` — PASS**

- [ ] **Step 5: Commit** — `git commit -m "screens: draw the battery bar on photos, after the cache"`

---

### Task 3: Calendar and message screens, the header, and the emulator

**Files:**
- Modify: `pkg/screens/screens.go` (`renderCalendar`, `calendarContent`, `messageOutput`)
- Modify: `pkg/screens/screens_test.go:240-253,685` (new `calendarContent`/`messageOutput` args)
- Modify: `pkg/frontend/esp32/esp32.go` (`LowBattery`, `Serve`)
- Modify: `pkg/frontend/emulator/emulator.go:70-76`, `pkg/frontend/emulator/page.html:32,65`
- Test: `pkg/screens/battery_test.go`, `pkg/frontend/esp32/esp32_test.go`, `pkg/frontend/emulator/emulator_test.go`; golden `battery-week-spectra6-480x800.png` in `pkg/screens/testdata/golden/`

**Interfaces:**
- Consumes: `(*render.Canvas).BatteryBar` (Task 1), `Render(..., portrait, lowBattery bool)` (Task 2).
- Produces:
  - `const LowBatteryPercent = 10` and `func LowBattery(h http.Header) bool` in `pkg/frontend/esp32/esp32.go` (`strconv.Atoi(strings.TrimSpace(...))`, low iff `err == nil && 0 <= pct && pct < LowBatteryPercent`).
  - `calendarContent(st mode.State, portrait bool, now time.Time, evs []calendar.Event, note string, lowBattery bool) [4]byte`
  - `messageOutput(f *Frame, size image.Point, title, text string, lowBattery bool) Output`

- [ ] **Step 1: Write failing tests**

```go
// screens
func TestBatteryBarOnCalendar(t *testing.T)  // Today and Week, landscape: decodeBMP (2,2) is red
func TestBatteryBarCalendarPortrait(t *testing.T) // portrait week: the BMP is native 800x480, rotated 90° clockwise by ToNative,
	// so the viewer's top is the native right edge: (797,2) and (797,477) are red, (2,2) is not
func TestBatteryBarOnMessage(t *testing.T)   // empty folder → "No photos" with red top rows
func TestCalendarContentBattery(t *testing.T) // calendarContent(..., true) != (..., false)
func TestBatteryBarWeekGolden(t *testing.T)   // golden "battery-week-spectra6-480x800" (viewer orientation)

// esp32
func TestLowBattery(t *testing.T) {
	// "" absent → false; "9" → true; " 9 " → true; "0" → true; "10" → false;
	// "100" → false; "9.5" → false; "-1" → false; "abc" → false
}
func TestBatteryBarDefeats304(t *testing.T) {
	// calendar screen; timer wake with same ETag and battery fine → 304;
	// same again with X-Battery-Percentage: 5 → 200 and a different ETag;
	// next timer wake with that ETag, battery 50 → 200, ETag back to the first
}

// emulator
func TestEmulatorLowBattery(t *testing.T) // ?battery=low → top-left of the image is red
```

- [ ] **Step 2: Run `go test ./pkg/screens ./pkg/frontend/... -run 'Battery|LowBattery'` — FAIL**

- [ ] **Step 3: Implement**

- `renderCalendar`: after `render.Today`/`render.Week` returns, if low, `(&render.Canvas{Img: img, Pal: f.Device.Palette}).BatteryBar()` before `render.ToNative`; pass `lowBattery` to `calendarContent`, which writes it into the first hashed line.
- `messageOutput`: same draw before `ToNative`; add `lowBattery` to the hashed string.
- `Server.Serve`: `screens.Render(ctx, f, d.State, r.Now, r.Portrait, LowBattery(r.Header))`.
- Emulator: when `q.Get("battery") == "low"`, set `X-Battery-Percentage: 5` on the `Header` it builds. Page: a `<label><input type="checkbox" id="lowbattery"> Low battery</label>` next to Portrait, adding `battery: "low"` to the query when ticked, and re-fetching when toggled (as Portrait does).

- [ ] **Step 4: Run with `-update` once for the new golden, look at it, then `go test ./...` and `make lint` — PASS**

- [ ] **Step 5: Commit** — `git commit -m "Battery bar on calendar and message screens, from X-Battery-Percentage"`
