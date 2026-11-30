# Scheduled Calendar Slots Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Each frame shows a configured calendar view during configured slots without a button press. The button dismisses a slot, and photos keep advancing off screen.

**Architecture:** `mode.Step` becomes an explicit classify / transition / schedule machine. Slot dismissal, a photo-tick watermark and a pending-advance flag ride in the ETag. The 7th `rotate_cron` rule becomes a server-chosen next wake: timeout, slot start, slot end or a quarter-hour refresh.

**Tech Stack:** Go, `go.yaml.in/yaml/v3`, the repo's `pkg/cron`.

**Spec:** `docs/superpowers/specs/2026-11-30-calendar-schedule-design.md`

**Start after** the other agent's photo-sources/chyron work is committed. Tasks 3–5 touch `pkg/frontend/esp32`, `pkg/config` and `cmd/photo-frame-server/main.go`, which that work also edits.

## Global Constraints

- The server stays stateless. Per-frame state lives only in the ETag.
- `photo_schedule` keeps up to 6 rules (`config.MaxPhotoRules = cron.MaxRules - 1`). Slots use the one remaining rule, however many slots there are.
- No ETag versioning. The prefix stays `v1.`, the payload grows from 25 to 33 bytes, and an old ETag fails to decode, which resets the frame.
- Early-wake tolerance is the existing `earlyWake = 30 * time.Second`. The button timeout is the existing `Timeout = 5 * time.Minute`. The refresh is every 15 minutes, on :00/:15/:30/:45, during `today` slots only.
- `days` uses the cron day-of-week grammar, 0–7, where both 0 and 7 are Sunday. `from`/`to` are `HH:MM`, `to` is exclusive, `from < to`, and slots don't cross midnight.
- Run `make` targets as the repo does (`make test`, `make lint`), and commit with the repo's git hooks on.

## Review Focus

1. **A config reload that removes a slot while a frame is showing it** → the next timer wake goes to photos and applies any pending advance. Test in Task 4.
2. **A frame that's offline through a whole slot and wakes after it ends** → photos, advanced by exactly one. Test in Task 4.
3. **A frame's first contact during a live slot** → the slot's view, not photos. Test in Task 4.
4. **`to: "24:00"`, written to mean the end of the day** → rejected, with an error that mentions `23:59`. Test in Task 5.
5. **Slots on `"0"` and `"7"` that overlap in time** → an overlap error, since both mean Sunday. Test in Task 5.

Known and accepted: the pending-advance flag and `TicksThrough` change the ETag on every timer wake. So a photo tick during a button-driven calendar screen returns 200 and redraws the same calendar once, where it used to return 304.

---

### Task 1: cron helpers

**Files:**
- Modify: `pkg/cron/cron.go`
- Test: `pkg/cron/cron_test.go`

**Interfaces:**
- Produces:
  - `type Days uint8`: bit i set means `time.Weekday(i)` matches. Sunday is bit 0, and bit 7 is never set.
  - `func ParseDays(field string) (Days, error)`: one day-of-week field, folding 7 into 0.
  - `func (d Days) Has(w time.Weekday) bool`
  - `func ExactRule(t time.Time) string`: `"M H DOW"` for t in t's location. Replaces `TimeoutRule`; delete `TimeoutRule` and its test.
  - `func (s Schedule) AnyIn(after, through time.Time) bool`: true if some matching minute m satisfies `trunc(after) < m <= through`.

- [ ] **Step 1: Write failing tests** `TestParseDays`, `TestExactRule` and `TestAnyIn`:
  ```go
  // TestParseDays
  d, _ := ParseDays("1-5"); d.Has(time.Monday) && d.Has(time.Friday) && !d.Has(time.Saturday) && !d.Has(time.Sunday)
  d, _ = ParseDays("1-7"); d.Has(time.Sunday) && d.Has(time.Monday)
  d, _ = ParseDays("7"); d == Days(1)
  _, err := ParseDays("8"); err != nil
  _, err = ParseDays("1 2"); err != nil   // more than one field
  // TestExactRule: 2026-11-29 14:38 America/New_York is a Sunday
  ExactRule(time.Date(2026, 11, 29, 14, 38, 0, 0, ny)) == "38 14 0"
  // TestAnyIn, schedule "0 * *", in ny
  s.AnyIn(at(14,0), at(15,0,30)) == true     // 15:00 is in (14:00, 15:00:30]
  s.AnyIn(at(15,0), at(15,40)) == false      // 15:00 itself is excluded
  s.AnyIn(at(14,59,31), at(15,0,0)) == true  // after truncates to 14:59
  s.AnyIn(at(15,1), at(15,59,59)) == false
  ```
- [ ] **Step 2:** `go test ./pkg/cron/` fails: the new functions are undefined.
- [ ] **Step 3: Implement.** `ParseDays` reuses `parseField(f, 0, 7)` and rejects input with more or fewer than one field. `AnyIn` is `n := s.Next(after); !n.IsZero() && !n.After(through)`.
- [ ] **Step 4:** `go test ./pkg/cron/` passes. `go build ./...` fails where `TimeoutRule` is used, in `pkg/mode`; Task 3 fixes that. To keep this commit building, change that one call in `mode.Desired` to `cron.ExactRule` now, and update the expectations in `pkg/mode` and `pkg/frontend/esp32` tests from `"38 14 *"` to `"38 14 0"` (every `"M H *"` timeout expectation gains the Sunday DOW `0`).
- [ ] **Step 5:** `make test` passes. Commit: `Add cron day sets, exact-time rules and AnyIn`.

### Task 2: mode state and ETag fields

**Files:**
- Modify: `pkg/mode/mode.go` (types only), `pkg/mode/etag.go`
- Test: `pkg/mode/etag_test.go`

**Interfaces:**
- Produces, in `pkg/mode`:
  - `State` gains `Slot bool` (the calendar is up because of a slot), `Pending bool` (a photo tick happened while a calendar was up), `DismissedUntil time.Time` and `TicksThrough time.Time` (both minute-aligned; zero = none).
  - `type Slot struct { Days cron.Days; From, To int; View Mode }`: `From` and `To` are minutes after local midnight, `To` is exclusive, and `View` is `Today` or `Week`.
  - `Want` gains `Slots []Slot`.
- ETag payload, 33 bytes: byte 0 = `Mode | 0x40 if Pending | 0x80 if Slot`, then the existing fields at their existing offsets, then `DismissedUntil` at 25 and `TicksThrough` at 29 (Unix minutes, uint32 big-endian, 0 = zero time). Decoding masks the flags off before checking `Mode < numModes`. `LogValue` adds `slot`, `pending`, `dismissed_until` and `ticks_through` (the times only when non-zero).

- [ ] **Step 1:** Extend `TestRoundTrip` with a state that sets all four new fields (`Slot: true, Pending: true`, both times at whole minutes) and asserts it decodes equal. Add a `TestDecodeRejects` case: a 25-byte payload with a valid CRC decodes as `Valid == false`.
- [ ] **Step 2:** `go test ./pkg/mode/` fails.
- [ ] **Step 3:** Implement the fields and encoding.
- [ ] **Step 4:** `make test` passes.
- [ ] **Step 5:** Commit: `Carry slot, pending-advance, dismissal and tick watermark in the ETag`.

### Task 3: Step as classify / transition / schedule, with photo-tick counting

This task makes no slot changes. It restructures `Step` and changes how photo advances are counted.

**Files:**
- Modify: `pkg/mode/mode.go`, `pkg/frontend/esp32/esp32.go:66`
- Test: `pkg/mode/mode_test.go`, `pkg/frontend/esp32/esp32_test.go`

**Interfaces:**
- Consumes: `cron.Schedule.AnyIn`, `cron.ExactRule` and the Task 2 fields.
- Produces: `func Desired(s State, w Want, now time.Time) Push`, which replaces `Desired(s, w)`. `esp32.Serve` passes `r.Now`. `Step(prev, wk, now, w)` keeps its signature.

Rules, with `eff := now.Add(earlyWake)` and `floorMin(eff)` meaning eff truncated to the minute:
- **First contact:** `Photo`, a new seed, `TicksThrough = floorMin(eff)`, no tick.
- **On a timer wake:** `tick := !prev.TicksThrough.IsZero() && photo.AnyIn(prev.TicksThrough, eff)`, then `TicksThrough = floorMin(eff)`. If `TicksThrough` was zero, it's set with no tick. `photo` is `cron.Parse(w.PhotoSchedule)`; on a parse error, there's no tick.
- **A tick on `Photo`** advances `Pos` by 1. **A tick on a calendar screen** sets `Pending`.
- **Any transition into `Photo`** (button or timeout) with `Pending` set advances `Pos` by 1 and clears `Pending`.
- **Button wakes** don't touch `TicksThrough`. Otherwise the transitions are unchanged.
- **Split into unexported functions:** `classify(prev, wk, now, w) triggers`, `transition(prev, t, now, w) State` and `nextWake(s, w, now) time.Time` (zero = none). `Desired` appends `cron.ExactRule(nextWake.In(w.Loc))` when it isn't zero. In this task, `nextWake` is only `TimeoutAt` on a calendar screen.

- [ ] **Step 1: Update and add tests.** Existing tests that build a `Photo` state and expect `Pos` to advance must set `TicksThrough` (e.g. `TestTimerInPhotoNoPush`: `TicksThrough: at(15,0,0)`, step at `at(16,0,2)`, so `Pos` goes from 3 to 4). Add:
  - `TestTickDuringCalendarPending`: Today with `TimeoutAt` 15:03 and `TicksThrough` 14:00, `Pos` 7, timer at 15:00:20 → `Mode == Today`, `Pending`, `Pos == 7`, no push. Then timer at 15:03:00 → `Photo`, `Pos == 8`, `!Pending`.
  - `TestTwoTicksOneAdvance`: Week with `TimeoutAt` 16:03, `TicksThrough` 14:00, `Pos` 7; timers at 15:00:20 and 16:00:20, then a button press at 16:01 to `Photo` → `Pos == 8`.
  - `TestEarlyTickCountedOnce`: `Photo`, `TicksThrough` 14:00, `Pos` 1, timer at 14:59:31 → `Pos 2`. Timer at 15:00:10 → still `Pos 2`.
  - `TestNoTicksNoAdvance`: `Photo`, `TicksThrough` 15:00, timer at 15:20 → `Pos` unchanged.
  - `TestOfflineManyTicks`: `Photo`, `TicksThrough` 09:00, timer at 15:00 → `Pos +1`.
- [ ] **Step 2:** `go test ./pkg/mode/` fails.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `make test` passes, including the unchanged esp32 and emulator tests.
- [ ] **Step 5:** Commit: `Restructure Step and count photo ticks across calendar screens`.

### Task 4: slots in the mode machine

**Files:**
- Modify: `pkg/mode/mode.go`, or a new `pkg/mode/slots.go` for the slot helpers
- Test: `pkg/mode/slots_test.go`

**Interfaces:**
- Consumes: `Slot` and `Want.Slots` (Task 2), and the stages from Task 3.
- Produces: no new exported API. `const Refresh = 15 * time.Minute` is exported for tests and docs.

Helpers: `activeSlot(w, t) (Slot, start, end time.Time, ok bool)` checks t's local weekday with `Days.Has` and `from <= t < to`. Bounds come from `time.Date(y, m, d, From/60, From%60, 0, 0, loc)`. `nextSlotStart(w, after, dismissedUntil) time.Time` is the earliest start strictly after `after` across the next 8 days, among slots whose end is after `dismissedUntil`.

Transitions, first match wins. "Live" means `activeSlot(w, eff)` is ok and `end.After(DismissedUntil)`.
1. **Button:** the cycle from the current `Mode`, with the existing timeout behavior. `Slot = false`. If `activeSlot(w, now)` is ok, `DismissedUntil = end`.
2. **A timer wake or first contact, with a slot live:** `Mode = slot.View`, `Slot = true`, `TimeoutAt` cleared.
3. **A timer wake on `Slot` with no slot live:** `Photo`.
4. **A timer wake on a pressed screen, timeout due:** `Photo`. This rule exists today.
5. **Otherwise:** no change.

All moves into `Photo` apply `Pending`, as in Task 3. `nextWake` is the earliest of:
- `TimeoutAt`, on a pressed screen
- the slot end, on `Slot`
- the first quarter hour strictly after `eff` and before the end, on a `Today` `Slot`
- `nextSlotStart(w, eff, DismissedUntil)`

Test fixture: `w` with `PhotoSchedule ["0 4 *"]` and the slot `{Days: 1-5, From: 6*60+30, To: 8*60+30, View: Today}`. Dates are in ny: 2026-11-30 is a Monday, 2026-12-04 a Friday.

- [ ] **Step 1: Write the failing tests.** Each asserts state and `rotate_cron`:
  - `TestSlotStarts`: Photo at Mon 06:29:58 → `Today`, `Slot`; pushes `["0 4 *", "45 6 1"]`.
  - `TestSlotLateWake`: Photo at Mon 07:10 → `Slot`; rule `"15 7 1"`.
  - `TestSlotRefreshThenEnd`: Slot at Mon 08:15 → rule `"30 8 1"`. At 08:30:00 → `Photo`, `!Slot`, rule `"30 6 2"`.
  - `TestSlotPressDismisses`: Slot Today, button at Mon 07:00:10 → `Week`, `!Slot`, `TimeoutAt` 07:06, `DismissedUntil` 08:30, rule `"6 7 1"`. Button at 07:01 → `Photo`, rule `"30 6 2"`. A separate path: timer at 07:06 → `Photo`. Timer at 07:30 → still `Photo`.
  - `TestWeekSlotOnePress`: a Week slot, button → `Photo`.
  - `TestPressBeforeSlot`: Photo, button at Mon 06:28:10 → `Today`, `TimeoutAt` 06:34, `DismissedUntil` zero, rule `"30 6 1"`. Timer at 06:30 → `Slot`, `TimeoutAt` zero.
  - `TestSlotTicksApplyOnce`: `PhotoSchedule ["0 * *"]`, Slot from 06:30 with `TicksThrough` 06:30 and `Pos` 3; timers at 07:00, 08:00 and 08:30 → `Photo`, `Pos == 4`.
  - `TestBackToBackSlots`: add `{1-5, 08:30–09:00, Week}`. Dismissing the first at 08:00 sets `DismissedUntil` 08:30, and a timer at 08:30 → `Week`, `Slot`. Without the press, a timer at 08:30 also goes to the Week slot, and with `PhotoSchedule ["30 8 *"]` it sets `Pending`.
  - `TestNextStartAcrossWeekend`: the Slot ends Fri 08:30 → `Photo`, rule `"30 6 1"`.
  - `TestSlotDST`: `{Days: 0, 06:30–07:00, Today}`. `nextSlotStart` from Sat 2026-03-07 23:00 ny == 2026-03-08 06:30 EDT.
  - `TestSlotRemovedByConfig` (Review Focus 1): Slot with `Pending`, `w.Slots` nil, timer → `Photo`, `Pos +1`.
  - `TestOfflineThroughSlot` (Review Focus 2): Slot from Mon 06:30 with `TicksThrough` 06:30 and `PhotoSchedule ["0 * *"]`, timer at Mon 10:00 → `Photo`, `Pos +1`.
  - `TestFirstContactInSlot` (Review Focus 3): `Step(State{}, Timer, Mon 07:00, w)` → `Today`, `Slot`.
  - `TestNoSlotsUnchanged`: with `Slots` nil, `Desired` for `Photo` is exactly `["0 4 *"]`.
- [ ] **Step 2:** `go test ./pkg/mode/` fails.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `make test` passes.
- [ ] **Step 5:** Commit: `Show the calendar during scheduled slots`.

### Task 5: config, wiring and docs

**Files:**
- Modify: `pkg/config/config.go`, `cmd/photo-frame-server/main.go:206`, `config.example.yaml`, `README.md`
- Test: `pkg/config/config_test.go`

**Interfaces:**
- Consumes: `cron.ParseDays` and `mode.Slot`.
- Produces: `Frame.CalendarSchedule []CalendarSlot` (yaml `calendar_schedule`), where `type CalendarSlot struct { Days, From, To, View string }` has yaml keys `days`, `from`, `to` and `view`. `func (f Frame) Slots() []mode.Slot` is set by `Load`. `main.go` passes `Slots: fc.Slots()` into `mode.Want`.

Validation errors name the slot as `calendar_schedule[i]`:
- `days` must parse with `ParseDays`.
- `from` and `to` match `^\d\d:\d\d$` with hours 00–23 and minutes 00–59. An out-of-range time's error mentions `23:59`.
- `from < to`.
- `view` is `today` or `week`.
- Overlap: for each pair i < j with `Days&Days != 0`, `from_i < to_j && from_j < to_i` gives an error naming both `calendar_schedule[i]` and `calendar_schedule[j]`.

Update the `MaxPhotoRules` comment to "leaves one rotate_cron rule for the server-chosen next wake".

- [ ] **Step 1: Write the failing tests.** `TestLoadErrors` cases, each appending a `calendar_schedule:` block to `good`:
  - `bad days` `"8"` → `calendar_schedule[0]`
  - `bad from` `"6:30"` → `from`
  - `24:00` `to: "24:00"` → `23:59` (Review Focus 4)
  - `from after to` → `calendar_schedule[0]`
  - `bad view` `month` → `view`
  - `overlap` (1-5 06:30–08:30 and 3 08:00–09:00) → mentions both indexes
  - `sunday 0 and 7` (`"0"` 08:00–09:00 and `"7"` 08:30–09:30) → overlap (Review Focus 5)

  Add `TestLoadCalendarSchedule`: two back-to-back slots load. `Slots()` returns `{Days: 0b0111110, From: 390, To: 510, View: mode.Today}` and `{..., From: 510, To: 540, View: mode.Week}`. Extend `TestLoadExample` to assert that the example's living-room frame has one slot.
- [ ] **Step 2:** `go test ./pkg/config/` fails.
- [ ] **Step 3:** Implement parsing, validation and `Slots()`, and wire up `main.go`. In `config.example.yaml`, add to `living-room` a commented weekday 06:30–08:30 `today` slot, using the spec's comments. In the README's Config section, add a `calendar_schedule` bullet: what it does, the button dismissing a slot until it ends, and the 15-minute refresh during `today` slots.
- [ ] **Step 4:** `make test` and `make lint` pass. `go run ./cmd/photo-frame-server -config config.example.yaml -check-config` succeeds.
- [ ] **Step 5:** Commit: `Add per-frame calendar_schedule config`.
