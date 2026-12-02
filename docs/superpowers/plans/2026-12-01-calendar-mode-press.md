# Presses in Calendar Mode Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A press during a scheduled slot flips Today ⇄ Week and stays in the slot, instead of dismissing it.

**Architecture:** All logic is in the pure state machine `pkg/mode`. A press on a slot's screen with its slot still active toggles the view and keeps `Slot` set; slot dismissal (`DismissedUntil`) is removed. Timer wakes already reset a live slot's view, so no new state is needed. The ETag keeps its layout, with the old dismissal bytes written as zero.

**Tech Stack:** Go, standard library tests.

**Spec:** `docs/superpowers/specs/2026-12-01-calendar-mode-press-design.md`

## Global Constraints

- Photo Mode is unchanged: photo → today → week → next photo (with `CycleAdvances`), 5-minute timeout back to the same photo.
- A press in a slot sets no timeout (`TimeoutAt` zero) and keeps `Slot` set.
- ETag size stays 33 bytes, prefix `v1.`; bytes 25–28 (formerly dismissed-until) are written as zero and ignored on decode.
- Run tests and lint outside the Seatbelt sandbox (Go build cache and local listeners are blocked): `go test ./...`, `golangci-lint run ./...`. The pre-commit hook runs `make lint guard`.

## Review Focus

- An ETag from the old build with non-zero dismissal bytes must still decode as valid, keeping Seed/Pos (no reshuffle at deploy). Test in Task 1 (`TestDecodeIgnoresOldDismissal`).
- A press after a slot ended but before the frame's end-of-slot wake follows the Photo Mode cycle, not a flip. Test in Task 1 (`TestPressAfterSlotEnded`).
- A press in the 30 s before a slot starts (screen not yet a slot's) follows the Photo Mode cycle; the slot still takes over at its start. Covered by existing `TestPressBeforeSlot` and `TestPressToPhotoJustBeforeSlot`, kept.
- Flipping changes the scheduled wakes: Today in a slot wakes for the 15-minute redraw, Week doesn't. Asserted in `TestSlotPressFlips`.
- A photo owed during a slot (`Pending`) survives flips and is applied once at slot end. Asserted in `TestSlotPressFlips`.

---

### Task 1: Flip Today ⇄ Week on a press in a slot; remove dismissal

**Files:**
- Modify: `pkg/mode/mode.go` (`State`, `Step` doc comment, `triggers`, `classify`, `transition`, `nextWake`)
- Modify: `pkg/mode/slots.go:41-60` (`nextSlotStart`)
- Modify: `pkg/mode/etag.go` (encode zeros at `p[25:29]`, drop decode and `LogValue` of dismissal)
- Test: `pkg/mode/slots_test.go`, `pkg/mode/etag_test.go`

**Interfaces:**
- Produces: `State` without `DismissedUntil`; `nextSlotStart(w Want, after time.Time) time.Time`; in `triggers`, `dismissTo time.Time` is replaced by `slotPress bool` (a press on a slot's screen with its slot still active).

- [ ] **Step 1: Rewrite the dismissal tests in `pkg/mode/slots_test.go`**

Replace `TestSlotPressDismisses` with:

```go
func TestSlotPressFlips(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, Pending: true, TicksThrough: mon(6, 30, 0)}, w, mon(6, 45, 0))
	d := Step(s, Button, mon(7, 0, 10), w)
	if d.State.Mode != Week || !d.State.Slot || !d.State.TimeoutAt.IsZero() || !d.State.Pending {
		t.Fatalf("after 1st press: %+v", d.State)
	}
	pushes(t, d, "0 4 *", "30 8 1") // week: no redraw, wake at the slot's end
	d = Step(d.State, Button, mon(7, 1, 0), w)
	if d.State.Mode != Today || !d.State.Slot || !d.State.TimeoutAt.IsZero() || !d.State.Pending {
		t.Fatalf("after 2nd press: %+v", d.State)
	}
	pushes(t, d, "0 4 *", "15 7 1") // today: next quarter-hour redraw
	d = Step(d.State, Timer, mon(8, 30, 0), w)
	if d.State.Mode != Photo || d.State.Slot || d.State.Pending || d.State.Pos != 1 {
		t.Errorf("at slot end: %+v", d.State)
	}
}

func TestSlotFlipRevertsOnTimer(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(6, 45, 0))
	d := Step(s, Button, mon(7, 0, 0), w)
	d = Step(d.State, Timer, mon(7, 30, 0), w)
	if d.State.Mode != Today || !d.State.Slot {
		t.Errorf("timer after flip: %+v", d.State)
	}
}
```

Replace `TestWeekSlotOnePress` with `TestWeekSlotPressFlips`: same setup; assert `d.State.Mode == Today && d.State.Slot && d.State.TimeoutAt.IsZero()`.

In `TestBackToBackSlots`, replace the dismissed block (press at 08:00 + the "dismissed, then next slot" check) with: press at `mon(8, 0, 0)` gives Week with `Slot` set; then, with a copy `w2` of `w` whose second slot has `View: Today`, `Step(flipped, Timer, mon(8, 30, 0), w2)` gives `Mode == Today && Slot` (the new slot's view replaces the flip). Keep the remaining two checks.

Delete `TestNextSlotStartSkipsDismissed`. In `TestPressBeforeSlot` and `TestPressToPhotoJustBeforeSlot`, drop the `DismissedUntil` assertions only.

Rename `TestPressAfterEarlySlotStartDismisses` → `TestPressAfterEarlySlotStartFlips`: after the press at `mon(6, 29, 58)`, assert `Mode == Week && Slot && TimeoutAt.IsZero()`, and the desired rotate_cron's last rule is `"30 8 1"`.

Rename `TestPressAfterEarlyBackToBackStartDismissesSecond` → `TestPressAfterEarlyBackToBackStartFlipsSecond`: after the press at `mon(8, 29, 58)` on the early-shown Week slot, assert `Mode == Today && Slot`.

Add:

```go
func TestPressAfterSlotEnded(t *testing.T) {
	w := slotWant()
	s := settled(State{Mode: Today, Slot: true, TicksThrough: mon(6, 30, 0)}, w, mon(8, 15, 0))
	d := Step(s, Button, mon(8, 30, 40), w)
	if d.State.Mode != Week || d.State.Slot || !d.State.TimeoutAt.Equal(mon(8, 36, 0)) {
		t.Errorf("press after slot end: %+v", d.State)
	}
}
```

- [ ] **Step 2: Update `pkg/mode/etag_test.go`**

Remove the `DismissedUntil` assignment and comparison from the round-trip test. Add (imports `bytes`, `encoding/binary`, `hash/crc32`, `strings` as needed):

```go
func TestDecodeIgnoresOldDismissal(t *testing.T) {
	s := State{Mode: Photo, Seed: 7, Pos: 3, Valid: true}
	etag := EncodeETag(s)
	body := strings.TrimPrefix(strings.Trim(etag, `"`), etagPrefix)
	ps, _, _ := strings.Cut(body, ".")
	p, _ := b64.DecodeString(ps)
	if !bytes.Equal(p[25:29], []byte{0, 0, 0, 0}) {
		t.Fatalf("reserved bytes = %x, want zero", p[25:29])
	}
	binary.BigEndian.PutUint32(p[25:], 29_000_000) // an old dismissed-until
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(p))
	old := `"` + etagPrefix + b64.EncodeToString(p) + "." + b64.EncodeToString(crc[:]) + `"`
	got := DecodeETag(old)
	if !got.Valid || got.Seed != 7 || got.Pos != 3 {
		t.Errorf("decoded = %+v", got)
	}
}
```

- [ ] **Step 3: Run the tests to see them fail**

Run: `go test ./pkg/mode/` (outside the sandbox)
Expected: FAIL in `TestSlotPressFlips`, `TestWeekSlotPressFlips`, `TestPressAfterEarlySlotStartFlips`, `TestPressAfterEarlyBackToBackStartFlipsSecond` and `TestBackToBackSlots`. `TestSlotFlipRevertsOnTimer`, `TestPressAfterSlotEnded` and `TestDecodeIgnoresOldDismissal` may already pass; they pin behaviour the change must keep.

- [ ] **Step 4: Implement in `pkg/mode`**

- `classify`, button branch: `t.slotPress` is true when `prev.Slot` and `activeSlot(w, eff)` is ok (keep the existing early allowance: check at `eff` because `prev.Slot`). Drop `dismissTo`.
- `classify`, timer branch: a slot is live whenever `activeSlot(w, eff)` is ok (drop the `DismissedUntil` comparison).
- `transition`, button case: if `t.slotPress`, set `s.Mode` to `Week` when it was `Today` and `Today` otherwise, leave `s.Slot` true and `s.TimeoutAt` zero. Otherwise the existing cycle, with `s.Slot = false`.
- `nextWake`: call `nextSlotStart(w, from)`.
- `slots.go`: `nextSlotStart(w Want, after time.Time) time.Time`, dropping the `end.After(dismissedUntil)` filter and updating its comment.
- `State`: remove `DismissedUntil`. `etag.go`: leave `p[25:29]` zero on encode (comment the slot as "reserved, was dismissed-until"), don't read it on decode, drop it from `LogValue`; update the `payloadSize` comment.
- Update the `Step` doc comment: the Button bullet says a press on a slot's screen with its slot active flips Today ⇄ Week and stays in the slot, otherwise the photo → today → week cycle; remove "live"/dismissal wording (a slot is live when active, allowing 30 s early). Update the `nextWake` and `classify` comments that mention dismissal, and the package comment if it mentions it.

- [ ] **Step 5: Run the tests and lint**

Run: `go test ./... && golangci-lint run ./...` (outside the sandbox)
Expected: all `ok`, `0 issues.` `grep -rn Dismiss pkg cmd` prints nothing.

- [ ] **Step 6: Commit**

```bash
git add pkg/mode
git commit -m "Presses in a calendar slot flip Today and Week instead of dismissing it"
```

### Task 2: Docs

**Files:**
- Modify: `README.md:109-113`
- Add: `docs/button-state-machine.md` (currently untracked; the owner's edited version)

- [ ] **Step 1: README**

Replace the sentence starting "Pressing the button during a window dismisses it until it ends" with: "Pressing the button during a window switches between today and week; the frame stays on the calendar until the window ends." Keep the 15-minute refresh sentence.

- [ ] **Step 2: State-machine doc**

In the mermaid block: replace `CT ---> |"press · slot dismissed"| PW` and `CW ---> |"press · slot dismissed"| PNP` with `CT ---> |press| CW` and `CW ---> |press| CT`, and change the entry label to `"slot starts"` on both `PR -.->` edges. Keep the `linkStyle` indices valid (presses are still links 0–4). In the prose, replace "Any press leaves Calendar Mode and dismisses the slot until its end, so the rest of the slot runs in Photo Mode." with "A press flips between Today and Week and stays in Calendar Mode; a timer wake during the slot shows the slot's own view again." Remove the "unless that slot was dismissed" note.

- [ ] **Step 3: Commit**

```bash
git add README.md docs/button-state-machine.md
git commit -m "Docs: presses in a calendar slot flip Today and Week"
```

### Task 3: Emulator calendar toggle

**Files:**
- Modify: `pkg/frontend/esp32/esp32.go` (`Request.Want *mode.Want`; `Serve` uses it when non-nil)
- Modify: `pkg/frontend/emulator/emulator.go` (parse `calendar`, build the override), `pkg/frontend/emulator/page.html` (checkbox + select), `README.md` (Emulator section)
- Test: `pkg/frontend/emulator/emulator_test.go`

- [ ] **Step 1:** `TestCalendarToggle`: wake `calendar=week` → `X-Emulator-Screen: week`; button with that ETag and `calendar=week` → `today`; timer wake without `calendar` → `photo`. `TestCalendarToggleRejects`: `calendar=month` → 400.
- [ ] **Step 2:** Run `go test ./pkg/frontend/emulator/`; expect both to FAIL (screen photo; status 200).
- [ ] **Step 3:** Implement. The override is a copy of `f.Want` with `Slots` = `[{Days: 0x7f, From: 0, To: 24*60, View: v}]` followed by a clone of the frame's slots.
- [ ] **Step 4:** `go test ./... && golangci-lint run ./...` green; check the page in the browser (toggle on → week; press → today; off → photo).
- [ ] **Step 5:** Commit.
