# ADR 0002: Schedules and time (DST civil-date model)

- **Status:** Accepted; implemented in `internal/schedule/schedule.go`
- **Date:** 2026-12-25
- **Deciders:** h6n maintainers
- **Related:** [ADR 0003](0003-delivery-and-escalation.md), [srs.md](../srs.md) SCH-01 to SCH-06, [`api/openapi.yaml`](../../api/openapi.yaml)

## Context

On-call schedules fail in predictable ways: a weekly rotation drifts by an hour after a daylight saving transition, a handover lands in a skipped local hour, or an override overlaps a rotation and nobody can say who is on call.

The API and schema fix the shape:

- a schedule has a `name` (unique per workspace) and an IANA `timezone`;
- layers have `name`, `anchor_at`, `period_days` (1 to 366), `handover_time` (`HH:MM`), and ordered members; layers are appended at `MAX(position) + 1` (lowest priority);
- overrides have `user_id`, `starts_at`, `ends_at` (half-open, instant-based);
- `GET /api/v1/schedules/{scheduleId}/oncall?at=<RFC 3339>` resolves on-call entries at an instant.

This ADR records the resolution model exactly as implemented.

## Decision

### Time storage

- Instants are stored as `timestamptz` and compared as UTC instants. `anchor_at`, `starts_at`, `ends_at`, and `at` are all instants.
- The schedule timezone is validated with `time.LoadLocation`. The binary embeds the IANA database with `import _ "time/tzdata"` (`internal/schedule/schedule.go`), so resolution does not depend on host zoneinfo.

### Rotation model (civil dates with a local handover)

For a layer in zone `Z` with handover `H = HH:MM`, period `P = period_days`, anchor `A = anchor_at`, and members `M[0..K-1]` (ordered), resolution at instant `t` is:

```
loc          = LoadLocation(Z)
atLocal      = t.In(loc)
anchorLocal  = A.In(loc)
day0         = civil date of anchorLocal                 # only the local date of the anchor matters
effective    = civil date of atLocal
handover     = time.Date(effective, H, loc)              # Go normalization, see below
if atLocal.Before(handover):
    effective = effective - 1 day
days         = civilDays(effective) - civilDays(day0)    # whole civil days
slot         = floorDiv(days, P)
index        = ((slot mod K) + K) mod K                  # Euclidean modulo
member       = M[index]
```

`civilDays` converts a civil date to whole days (UTC midnight divided by 86,400 seconds). Negative `days` and negative `slot` values wrap with the Euclidean modulo, so instants before the anchor resolve deterministically.

Consequences:

- The rotation changes at the local handover instant of each civil date, then advances every `P` civil days. Spring-forward days count as one civil day and fall-back days count as one civil day, so slots do not drift across DST.
- The anchor may be any instant inside the first rotation period; only its local date matters.
- The epoch of the rotation is the anchor's local date. Before that date's handover, the previous civil date's member is used (for example `08:59` on anchor day returns the last member in the list).

### DST edge behavior and the role of Go's `time.Date`

`handover` is computed with Go's `time.Date` for the local civil date. Go documents that for nonexistent or ambiguous local times the choice of instant is not guaranteed. The behavior observed with Go 1.27.5 and embedded tzdata, which the current code inherits:

| Case | Example | `time.Date` result | Effect on resolution |
| --- | --- | --- | --- |
| Normal day | `2026-03-23 09:00` Europe/Berlin | `09:00 CET` | Handover at 09:00 local. |
| Nonexistent time (spring-forward gap) | `2026-03-29 02:30` Europe/Berlin (02:00 jumps to 03:00) | `03:30 CEST` (shifted forward by the 60-minute gap) | Handover at 03:30 local, not at the 03:00 transition instant. |
| Ambiguous time (fall-back overlap) | `2026-10-25 02:30` Europe/Berlin (02:30 occurs twice) | `02:30 CET` (the later occurrence, UTC 01:30) | The rotation changes at the second 02:30; between the two 02:30s the previous rotation still applies. |
| Midnight gap | `2026-09-06 00:00` America/Santiago | `2026-09-05 23:00 -04:00` (previous day) | The first instant of 2026-09-06 (01:00 local) is after the computed handover, so the new rotation starts at the first instant of the day. |
| Skipped civil date | `2011-12-30` Pacific/Apia (date did not exist) | No instant has that local date | `civilDays` counts the skipped date, so rotation slots still advance by civil days; no handover is computed for a date that never appears as `effective`. |

This is a known sharp edge (gap 12 in [docs/README.md](../README.md)). The current tests cover 09:00 handovers across the 2026-03-29 Europe/Berlin transition, not handovers inside a gap or repeated hour. Before v0.2, either pin the behavior with tests for the rows above or replace `time.Date` with an explicit rule (for example "first instant at or after H" or "earlier occurrence").

### Worked examples

**Weekly rotation across EU spring-forward** (`Z = Europe/Berlin`, `anchor_at = 2026-03-23T09:00:00+01:00`, `P = 7`, `H = 09:00`, members `[A, B, C]`; this is the unit test case):

- `2026-03-23 09:00 CET` (first instant of slot 0) -> A. `2026-03-23 08:59 CET` -> C (effective date March 22, slot -1, wraps to index 2).
- `2026-03-28 12:00 CET` and `2026-03-29 12:00 CEST` (after the clocks jump) -> A.
- Slot 0 runs from `2026-03-23 09:00 CET` (08:00 UTC) to `2026-03-30 09:00 CEST` (07:00 UTC): 167 hours.
- `2026-03-30 09:00 CEST` -> B; `2026-04-06 09:00 CEST` -> C; `2026-04-13 09:00 CEST` -> A.
- `2026-10-25 23:00 CET` (fall-back day) -> A.

**Handover at 02:30 on 2026-03-29 (Europe/Berlin):** `time.Date` returns 03:30 CEST (01:30 UTC). At 03:15 CEST the effective date is still March 28; at 03:30 CEST it becomes March 29.

**Handover at 02:30 on 2026-10-25 (Europe/Berlin):** `time.Date` returns 02:30 CET (01:30 UTC). At the first 02:30 CEST (00:30 UTC) the rotation does not change; it changes at the second 02:30 CET.

### On-call output

`GET /api/v1/schedules/{scheduleId}/oncall?at=<RFC 3339>` (default `now`) returns `{at, entries}`:

- active overrides first (`starts_at <= at < ends_at`, ordered by `starts_at`), each with `source: "override"`, no layer fields;
- then one entry per layer in ascending `position`, with `source: "layer"`, `layer_id`, and `layer_name`.

All entries are reported in priority order. The worker uses only the **first** entry when a schedule is an escalation target (see [ADR 0003](0003-delivery-and-escalation.md)). A schedule with no active entries returns `entries: []`; a schedule target then resolves to `unassigned`.

### Overrides and swaps

- An override assigns a member for `[starts_at, ends_at)` in UTC instants, independent of timezone and DST. `ends_at` must be after `starts_at`; the user must be a workspace member.
- `POST /api/v1/schedules/{scheduleId}/overrides` rejects an override that overlaps an existing override on the same schedule (`existing.starts_at < new.ends_at AND existing.ends_at > new.starts_at`) with `409`. Adjacent intervals are allowed.
- A swap is two overrides created in sequence. If the second fails with `409`, the first remains and must be removed manually; the UI does not wrap swaps in a transaction.
- Removing an override or editing layers takes effect immediately for resolution. Alerts already triggered keep the events already written; target names are resolved at step fire time.

### What this model cannot express

- Periods shorter than a day or more than one handover per day (for example 12-hour shifts).
- Partial-day coverage, per-weekday restrictions, or business-hours layers.
- Time-of-day conditions in escalation policies.

Importers approximate where needed: OnCall shifts with sub-day durations are rounded to whole days with a warning; Opsgenie rotation `length` is used as `period_days` (1 to 366) and rotation time restrictions are ignored.

## Consequences

### Positive

- Resolution is a pure function of `(timezone, anchor, period_days, handover_time, members, at)`; no occurrence rows to maintain.
- Weekly or multi-day rotations keep their local handover time across DST.
- Overrides are simple instant intervals with explicit overlap detection.
- Covered by unit tests: handover validation, DST rotation, timezone-independent instants, override/layer ordering, and 250 randomized cases across five zones.

### Negative and risks

- **DST gap and overlap behavior is implicit in Go's `time.Date`** and is therefore a sharp edge (described above). Tests do not cover it yet.
- **Sub-day and restricted rotations are unsupported.** OnCall sub-day shifts are approximated, which changes who is on call; Opsgenie time restrictions are ignored.
- **Imported member order is lost.** The importers deduplicate and sort member emails alphabetically before creating layers, so an imported rotation's member order can differ from the source.
- **Midnight and skipped-date handling depends on embedded tzdata** shipped with each build.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| Fixed 24-hour periods in UTC | Drifts relative to local time after DST; defeats the timezone field. |
| Elapsed-duration periods in local wall-clock arithmetic | Ambiguous around DST; more normalization rules than civil dates. |
| Store precomputed shifts | Edits and overrides require regenerating occurrences and can drift from the definition. |
| Explicit handover rule for gaps (transition instant) and overlaps (earlier occurrence) | Cleaner to specify, but the current implementation uses `time.Date` directly. Changing it is a v0.2 candidate and must come with tests. |
| Highest-priority layer hides lower layers | The API returns all layers with `layer_id` and orders them by priority; the worker uses the first entry. Hiding lower layers would change `GET /oncall` output. |
| Keep source member order in importers | Not implemented; a v0.2 improvement. |
