# Scheduled calendar slots

Status: draft, 2026-11-30, revised after the owner's review. Implement after
the photo-sources work lands; that work is editing `pkg/photos` and
`pkg/screens` now.

## Why

Frames show photos until someone presses the button. The calendar matters most
at predictable times: weekday mornings, while the household gets ready. Pressing
the button every morning to see the calendar is friction. Each frame should
switch to the calendar by itself during configured slots and go back to photos
afterward.

## Goals

- Per frame, a list of slots: days of the week, a start and end time, and which
  calendar view to show (`today` or `week`).
- During a slot, the frame shows that view without a button press.
- During a `today` slot, the view stays current: the highlighted next event,
  grayed-out ended events and "Updated HH:MM" keep up with the clock.
- Someone can dismiss a slot with the button. A dismissed slot counts as over,
  as if its end time had arrived. It can't come back that day.
- The photos keep moving. A photo change that falls during a calendar screen
  happens off screen, so the photos come back on the new photo.
- No change for frames without slots, apart from the photo-advance fix above,
  which also applies to button-driven calendar screens.

## Non-goals

- Slots that cross midnight.
- A configurable refresh interval.
- Showing something other than a calendar view during a slot.
- Changing the week view's layout. It already shows the 7 days starting today,
  so it has no Sunday/Monday week start.
- ETag versioning. No frames are deployed yet, so the format just changes, and
  an old ETag fails to decode and resets the frame.

## Anti-goals

- The server must stay stateless. Everything per frame stays in the ETag.
- Slots must not take `rotate_cron` rules away from `photo_schedule`. It keeps
  up to 6 rules.

## Config

```yaml
frames:
  living-room:
    # ...existing fields...
    # Optional. When the frame shows the calendar without a button press.
    calendar_schedule:
      - days: "1-5"     # day of week, the photo_schedule syntax: 0 and 7 are Sunday
        from: "06:30"   # local time in the frame's timezone, HH:MM
        to: "08:30"     # exclusive; must be later than from on the same day
        view: today     # today | week
      - days: "0"
        from: "08:00"
        to: "09:00"
        view: week
```

Validation, at `Load` and in `-check-config`:

- `days` uses the cron day-of-week field grammar (`*`, `a`, `a-b`, `*/n`,
  `a-b/n`, comma lists, 0–7 with 7 = Sunday). Monday-first writing such as
  `"1-7"` works. Reuse the `pkg/cron` field parser and export what's needed.
- `from` and `to` are `HH:MM`, 00:00–23:59, with `from < to`.
- `view` is `today` or `week`.
- Two slots that overlap on any shared day are an error that names both.
  Back-to-back slots (one ends at 08:30, the next starts at 08:30) are allowed.
- There's no limit on the number of slots, since they use a single
  `rotate_cron` rule however many there are.

Update `config.example.yaml` and the README's Config section.

## The mode machine

`mode.Step` is already a state machine, written as one `switch`. Slots add a
third way onto a calendar screen, a dismissal that outlives the screen, and
several time-driven triggers that can coincide (08:30 can be a slot end, a
photo change and the next slot's start at once). That's enough that the
machine should be explicit. `Step` becomes three stages:

1. **Classify:** from the wake reason, `now`, the config and the previous
   state, work out which triggers are true at this fetch.
2. **Transition:** a `switch` on (screen, trigger), in a fixed priority order,
   gives the next screen.
3. **Schedule:** work out the next wake, then the `rotate_cron` push.

This is plain Go switches, not a state-machine library.

### Screens

| Screen | Meaning |
|---|---|
| `Photo` | photos |
| `Pressed(today\|week)` | a calendar screen reached with the button; `TimeoutAt` set |
| `Slot` | a slot's calendar screen; the view comes from the active slot in config |

The screen is stored in the ETag's mode byte, so the origin is explicit and
doesn't have to be inferred from `TimeoutAt`.

### Triggers

A slot is **active** at `now` if `now`'s local weekday is in `days` and
`from <= now < to`. It's **live** if it's active and not dismissed, meaning its
end is after `DismissedUntil`.

| Trigger | True when |
|---|---|
| `Button` | the wake reason is a press |
| `SlotLive` | a timer wake, and a slot is live |
| `TimeoutDue` | a timer wake on a `Pressed` screen, at or after `TimeoutAt` (allowing 30 s early) |
| `PhotoTick` | a timer wake, and a `photo_schedule` time has passed since the last one counted (see below) |

### Transitions

`PhotoTick` doesn't change the screen. On `Photo` it advances `Pos` by one,
even when several photo times have passed. On a calendar screen it sets a
**pending advance** flag instead, and the move to `Photo` applies it: `Pos`
goes up by one, and the flag clears. The `photo_schedule` rules keep waking the
frame during a slot, so an hourly schedule ticks twice in 06:30–08:30. The
flag makes that one advance, so no photo goes by unseen and the photos come
back on the new photo.

For the screen, the first matching row wins:

| From | Trigger | To | Also |
|---|---|---|---|
| any | `Button` | the next screen in today → week → photo (`Slot` counts as its view); a `Pressed` screen gets a new 5-minute timeout | if a slot is active, `DismissedUntil` = its end |
| any | `SlotLive` | `Slot` | clears `TimeoutAt` |
| `Pressed` | `TimeoutDue` | `Photo` | |
| `Slot` | (no slot live) | `Photo` | |
| any | otherwise | unchanged | a `Slot` screen is redrawn (the refresh) |

What this gives:
- **A press during a slot dismisses it.** From a `week` slot, one press reaches
  photos; from a `today` slot, two.
- **A press just before a slot doesn't dismiss it.** The slot takes over at its
  start.
- **Back-to-back slots:** dismissing one sets `DismissedUntil` to the shared
  boundary, so the next slot is still live.
- **A late wake mid-slot** lands on `Slot`.

### Counting photo ticks

The ETag gains `TicksThrough`: the minute up to which `photo_schedule` times
have been counted. On a timer wake, `PhotoTick` is true if any `photo_schedule`
time falls in `(TicksThrough, now + 30 s]`. Then `TicksThrough` becomes
`now + 30 s`, floored to the minute. Button wakes leave it alone. On a frame's
first fetch it's set to now, with no tick.

This replaces "any timer wake in photo mode advances `Pos`". The frame now
wakes for things other than photos (slot starts, ends, refreshes), and a late
or early photo wake is still counted exactly once.

## Waking the frame

The frame only wakes on `rotate_cron` rules. The 7th rule, which today is the
button-timeout rule, becomes the **server-chosen next wake**: the earliest of
whichever of these apply after the transition:

- `TimeoutAt`, on a `Pressed` screen
- the slot's end, on a `Slot` screen
- the next quarter hour (:00, :15, :30, :45) before that end, on a `today` slot
- the next start of any slot that isn't dismissed

It's pushed as an exact `M H DOW` rule (DOW = that day's weekday), like
`cron.TimeoutRule` today, so a start several days away works too. The
`photo_schedule` rules stay as they are and keep firing during calendar
screens, which is what produces `PhotoTick`. Example: photo schedule `0 4 *`
and a weekday 06:30–08:30 `today` slot give these wakes: 04:00 (photo),
06:30 (calendar), every 15 minutes until 08:15, then 08:30 (photos). A frame
without slots pushes exactly what it pushes today.

`Step` already pushes when the hash of the config changes, so a new
next-wake rule goes out on every wake that changes it. That's expected.

## State (ETag)

`mode.State` gains `DismissedUntil` and `TicksThrough`, both as Unix minutes
with 0 meaning none. The mode byte holds the screen and the pending-advance
flag. The payload grows from 25
to 33 bytes and keeps the `v1.` prefix. Show both fields in `LogValue`.

## Where the code changes

- `pkg/config`: `CalendarSlot` type, parsing, validation and overlap check.
- `pkg/cron`: export the day-of-week field parser, a rule for an exact time,
  and "any match in (a, b]" for counting photo ticks.
- `pkg/mode`: screens, `Step` split into classify / transition / schedule,
  `Want` gains the slots, and `State`/ETag gain the two fields.
- Wherever the frontends build `mode.Want` from config (esp32 and emulator),
  and whatever reads `Mode` to pick the view to render.
- The emulator needs no new controls. Its simulated clock and "Next scheduled
  wake" already exercise this path.

## Tests

Table-driven `mode.Step` tests with a fake clock, one per transition row plus:

- a timer wake at a slot's start
- a late wake mid-slot
- a refresh every quarter hour, and the slot ending
- a press in a `today` slot, then a second press, then the timeout returning to
  photos and staying there until the slot's end
- a press in a `week` slot
- a press just before a slot, then the slot starting
- a photo time during a slot: the photos come back advanced by exactly one
- two photo times during one slot: still advanced by one
- a photo time during a `Pressed` screen: advanced by one
- a photo wake arriving 29 s early, then the next wake: counted once
- a slot end that coincides with a photo time and with the next slot's start
- back-to-back slots, where dismissing one doesn't dismiss the next
- the next-wake rule landing on another weekday
- a DST transition day

Config tests: each validation error, Sunday as both 0 and 7, overlap
detection. ETag: a round trip with the new fields.

## Approaches considered

- **Chosen: the server decides on every wake, with dismissal stored in the
  ETag, and `Step` made an explicit classify / transition / schedule
  machine.** The server stays stateless, slots use one rule, late wakes are
  handled, and coinciding triggers have a defined priority.
- **Keep `Step` as one growing `switch`.** Rejected: the coinciding triggers
  are where bugs would hide.
- **Dismissals remembered on the server.** Rejected: it breaks the server's
  stateless design.
- **Every slot's start and end written into `rotate_cron` permanently.**
  Rejected: it takes rules from `photo_schedule`, and it still needs a
  per-wake decision.
- **Cron-style slot config** (`start: "30 6 1-5"`, `end: "30 8 1-5"`).
  Rejected in favor of `days`/`from`/`to`: start and end can disagree on the
  days, and there's nothing to check overlaps against.

## Calls made in this design (not discussed)

- `to` is exclusive, and back-to-back slots are allowed.
- Pressing just before a slot doesn't dismiss it. The slot takes over when it
  starts.
- The refresh is every 15 minutes on quarter hours, `today` slots only, and not
  configurable.
- Photo times passed during a calendar screen advance `Pos` by one in total,
  applied when the photos come back, so no photo goes by unseen.
- The photo advance during calendar screens also applies to button-driven
  screens. That's a small change to existing behavior.
- On a DST transition day, slot times are wall-clock times. A slot time that
  doesn't exist that day, during the spring-forward gap, moves forward by the
  gap (Go's `time.Date` behavior), so 02:30 becomes 03:30.

## Left to the builder

- Exact names, the internal shape of classify / transition / schedule, and
  whether the slot logic lives in its own file in `pkg/mode`.
- Whether to add a metrics label for slot-driven screens.
