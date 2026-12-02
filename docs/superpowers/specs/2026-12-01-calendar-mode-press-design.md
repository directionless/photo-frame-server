# Presses in Calendar Mode — design

Date: 2026-12-01
Status: approved 2026-12-01

## Intent

During a scheduled calendar slot ("Calendar Mode"), a press currently
dismisses the slot until its end and drops the frame into the Photo Mode
cycle. The owner wants a press in Calendar Mode to stay there and flip
between Today and Week. Skipping photos isn't needed in Calendar Mode. This
is a gut call and may be revisited, so it should stay easy to change.

See `docs/button-state-machine.md` for the two modes.

## Goals

- A press on a slot's screen, while that slot is active, flips Today ⇄ Week.
  The frame stays in Calendar Mode (`Slot` set), with no 5-minute timeout,
  and the slot is not dismissed.
- Photo Mode is unchanged: photo → today → week → next photo, 5-minute
  timeout back to the same photo.

## Non-goals

- A photo stop inside Calendar Mode (considered as option B; not chosen).
- Any way to dismiss a slot early.
- A per-frame or per-type setting for this.
- Keeping a flipped view across timer wakes: a timer wake during a slot
  shows the slot's own view again. The owner is fine with a flip reverting
  at the next photo time.

## Approaches

- **Chosen: toggle on press, let timer wakes reset.** No new state: a timer
  wake with a slot live already sets the slot's view, which also keeps
  back-to-back slots working.
- Remember the slot (by its end time, in the old dismissal bytes) so a flip
  survives timer wakes. Not needed, since reverting is fine.
- A "flipped" flag. Breaks back-to-back slots of different views.

## Design

- In `transition` (`pkg/mode/mode.go`), a press on a slot's screen with a
  slot still active (using the existing 30 s early allowance when
  `prev.Slot`) toggles the mode between Today and Week and keeps `Slot` set.
  `TimeoutAt` stays zero.
- Remove slot dismissal: `DismissedUntil`, the `dismissTo` trigger, and the
  dismissal checks in `classify` and `nextWake`.
- The ETag keeps its size and layout; the four dismissal bytes are always
  written as zero and ignored on decode.
- The 15-minute redraw continues only while Today is on screen (unchanged
  `nextWake` logic).
- Slot end returns to photo as now, applying a pending (owed) photo.

## Builder's calls

- A press that arrives after a slot has ended but before the frame's
  end-of-slot wake (`prev.Slot` set, no slot active) follows the Photo Mode
  cycle from the view on screen: Today → pressed Week, Week → next photo.
- A frame currently dismissed at deploy goes back into its slot at its next
  timer wake.

## Tests

- A Today slot: press → Week, press → Today, `Slot` stays set, no timeout.
- A Week slot: press → Today.
- A timer wake during the slot after a flip shows the slot's view.
- Back-to-back slots of different views still switch at the boundary.
- A press just after a slot ended follows the Photo Mode cycle.
- Remove or rewrite the existing dismissal tests.

## Docs

Update `docs/button-state-machine.md`, the README, and the comments in
`pkg/mode/mode.go`.

## Addendum: emulator calendar toggle (approved 2026-12-01)

The emulator page gets a "Calendar window" checkbox with a Today/Week
picker, so Calendar Mode can be tried on any frame without stepping the
simulated clock into a real window.

- Changing either control triggers a timer wake, like the Portrait switch.
- The wake endpoint takes `calendar=today|week` (absent = off; anything else
  is a 400). When set, that fetch runs with the frame's `Want` plus a window
  in front of its slots: every day, 00:00–24:00, the chosen view. First, so
  it wins over an overlapping real window. The frame's config is never
  changed.
- The override reaches the mode machine through a new optional
  `esp32.Request.Want *mode.Want` (nil means the frame's own), because
  `screens.Frame` holds a mutex and can't be copied.
- Turning the toggle off is the window ending: the next wake returns to
  photo. The all-day window never ends while on (its midnight end is met by
  the next day's start).
- Not doing: window times on the page; anything for real frames.
