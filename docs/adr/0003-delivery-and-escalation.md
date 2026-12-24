# ADR 0003: Delivery and escalation

- **Status:** Accepted; implemented in `internal/store/queue.go`, `internal/store/incidents.go`, `internal/worker/worker.go`, `internal/notify/notify.go`
- **Date:** 2026-12-25
- **Deciders:** h6n maintainers
- **Related:** [ADR 0001](0001-stack-and-licensing.md), [ADR 0002](0002-schedules-and-time.md), [srs.md](../srs.md) ESC-, ING-, NOT-, ACK-, OPS- requirements

## Context

An on-call tool has one job it cannot fail: when an incident is open and nobody has acknowledged it, the next escalation step must fire and a notification must be attempted. Process crashes, deploys, duplicate webhooks, and acknowledgements racing with a worker are normal events.

h6n has no message broker. PostgreSQL is the queue. This ADR records how escalation jobs and notification deliveries are scheduled, claimed, retried, cancelled, and deduplicated in the current implementation, including the places where behavior is narrower than an earlier design draft expected.

## Decision

### 1. Two durable tables (`migrations/0001_init.up.sql`)

**`escalation_jobs`**: one row per step to fire:

| Column | Meaning |
| --- | --- |
| `id` | UUID primary key |
| `workspace_id`, `incident_id` | Tenant and incident scope |
| `step_position`, `round` | Step position (`0..19`) and round (always `0` in v0.1) |
| `run_at` | Instant at which the step becomes due |
| `status` | `pending`, `done`, or `cancelled` |
| `created_at`, `updated_at` | Bookkeeping |

`UNIQUE (incident_id, step_position, round)` and index `(status, run_at)`. There is no `claimed` status and no claim columns: firing a job is one transaction that ends with the job `done`, so a crash rolls back to `pending`.

**`notification_deliveries`**: one row per incident step and channel:

| Column | Meaning |
| --- | --- |
| `id` | UUID primary key |
| `workspace_id`, `incident_id`, `channel_id` | Scope. Deleting a channel or incident cascades and deletes its deliveries |
| `step_position`, `round` | Mirrors the step |
| `idempotency_key` | Unique deterministic key |
| `status` | `pending`, `sending`, `sent`, `failed`, `cancelled`, `suppressed` |
| `attempts`, `max_attempts` | Attempts started; per-row cap copied from `H6N_DELIVERY_MAX_ATTEMPTS` at creation |
| `next_attempt_at` | For `pending`: earliest retry time. For `sending`: lease expiry |
| `last_error` | Last error (truncated to 1,000 characters) or `suppressed: <reason>` |
| `payload` | JSON metadata (`step_position`, `round`, `target_name`, `target_email`, `suppressed`) |
| `created_at`, `sent_at`, `updated_at` | Bookkeeping |

Unique key and indexes on `(status, next_attempt_at)` and `(incident_id, created_at)`.

### 2. Trigger, dedupe, and the flapping window

`Store.TriggerIncident` runs in a transaction, retried up to three times on unique violations:

1. Look for a non-resolved incident with the same `(workspace_id, service_id, dedupe_key)` and lock it (`FOR UPDATE`). If found, update `summary`, `severity`, `payload`, and `last_seen_at`, append a `repeated` event, and return; no new escalation.
2. Otherwise look for a resolved incident with the same scope whose `resolved_at` is within the last 300 seconds (`store.FlapWindowSeconds = 300`, fixed). If found, update `last_seen_at` and append a `repeated` event with `absorbed: true` and `flap_window_seconds: 300`; the incident stays resolved and is not re-escalated.
3. Otherwise create the incident (`open`), append a `triggered` event, create the capability token (7-day expiry), and, if the service has an escalation policy with at least one step, insert the first job at `triggered_at + firstStep.delay_seconds`.

A partial unique index (`incidents_active_dedupe_uidx`) enforces one active incident per `(workspace_id, service_id, dedupe_key)`. Dedupe does not include the ingest source ID: two sources feeding the same service with the same dedupe key share incidents, and an ingest `acknowledge`/`resolve` matches the active incident by `(workspace, service, dedupe_key)`.

### 3. Firing an escalation step

`ProcessNextEscalation` claims and advances at most one due job per transaction. The worker calls it up to 200 times per tick.

```
BEGIN
  SELECT id, workspace_id, incident_id, step_position, round, run_at
    FROM escalation_jobs
   WHERE status = 'pending' AND run_at <= $now
   ORDER BY run_at ASC, created_at ASC
   FOR UPDATE SKIP LOCKED LIMIT 1;

  SELECT status, severity, service_id FROM incidents
   WHERE workspace_id = $ws AND id = $incident FOR UPDATE;

  if incident.status <> 'open':
      UPDATE escalation_jobs SET status = 'cancelled' WHERE id = $job; COMMIT
  if service has no escalation_policy_id:
      job -> done; insert event 'escalation_skipped' {reason:'no_policy'}; COMMIT
  SELECT step FROM escalation_steps WHERE policy_id = $policy AND position = $job.step_position;
  if no such step:
      job -> done; insert event 'escalation_skipped' {reason:'step_missing'}; COMMIT

  resolve target at $now:
      user     -> that member's name and email
      schedule -> schedule.Resolve(schedule, $now)[0] (first entry), or "unassigned" when empty
      missing  -> "unassigned"

  choose suppression:
      active workspace maintenance window (starts_at <= $now < ends_at) -> 'maintenance_window'
      else severity <> 'critical' and quiet hours active at $now          -> 'quiet_hours'
      else none

  for each enabled channel (ordered by created_at):
      INSERT notification_deliveries (status = 'suppressed' when suppressed else 'pending',
          attempts = 0, max_attempts = $max, next_attempt_at = $now,
          last_error = 'suppressed: <reason>' or '',
          idempotency_key = 'inc:<incident>:step:<position>:round:<round>:ch:<channel>',
          payload = ...)
      ON CONFLICT (idempotency_key) DO NOTHING;

  insert event 'escalation' {step_position, round, target_name, target_email, target_user_id?,
      deliveries: <rows inserted>, suppressed?};
  job -> done;

  SELECT next step: lowest position > current in the SAME policy;
  if found:
      INSERT escalation_jobs (..., run_at = $now + next.delay_seconds)
      ON CONFLICT (incident_id, step_position, round) DO NOTHING;
COMMIT
```

Properties and limits of this design:

- **Atomic step firing.** Job completion, delivery creation, timeline event, and next-step scheduling commit together. A crash before commit rolls back; the job stays due and is claimed again with no duplicate deliveries (unique keys).
- **Exactly-once-effective escalation.** `UNIQUE (incident_id, step_position, round)` plus the single firing transaction mean a step fires at most once. `FOR UPDATE SKIP LOCKED` lets several workers run without claiming the same job; the incident row lock serializes firing against acknowledge/resolve.
- **Live policy, not a snapshot.** Steps and delays are read from the current policy when the job fires. Removing a pending step yields `escalation_skipped`; changing a successor's `delay_seconds` changes when it fires. The successor's full `delay_seconds` is waited after the previous step fires (not counted from trigger).
- **No rounds.** `round` is always `0`. There are no repeat policies in v0.1.
- **Primary target only.** A schedule target names only the first entry from `schedule.Resolve` (override first, then layers by position). Other entries are not paged separately.
- **Missing targets still notify.** A deleted or empty target becomes `unassigned` and deliveries are still created for enabled channels.

**Why not trust in-memory timers.** A step exists only as a row. If no worker runs (`H6N_WORKER_ENABLED=false` with no second worker), jobs stay `pending` until one starts. Nothing is lost; nothing fires early either.

### 4. Suppression: quiet hours and maintenance windows

Suppression is decided when the step fires and is recorded as delivery rows; suppressed rows are never claimed or sent.

- **Maintenance window** (workspace-wide; `starts_at <= now < ends_at`): all deliveries for the step, including `critical`, are created `suppressed` with `last_error = 'suppressed: maintenance_window'`.
- **Quiet hours** (`Settings.quiet_hours`, enabled, local time in its own IANA timezone, `start != end`): deliveries for incidents whose severity is not `critical` are created `suppressed` with `last_error = 'suppressed: quiet_hours'`. `critical` deliveries are `pending`. `start == end` means quiet hours never apply.
- Maintenance takes precedence over quiet hours. The `escalation` event includes `"suppressed": "quiet_hours" | "maintenance_window"` and `deliveries` counts all inserted rows (suppressed and pending).
- Quiet-hours windows that cross midnight (`start > end`) apply when local minutes are `>= start` or `< end`.
- Disabled channels (`is_enabled = false`) produce no rows.

### 5. Delivery leasing and at-least-once semantics

The worker drains up to 100 due deliveries per tick. Claiming is a short transaction:

```
SELECT id FROM notification_deliveries
 WHERE status IN ('pending', 'sending') AND next_attempt_at <= $now
 ORDER BY next_attempt_at ASC, created_at ASC
 FOR UPDATE SKIP LOCKED LIMIT 1;

UPDATE notification_deliveries
   SET status = 'sending', attempts = attempts + 1, next_attempt_at = $now + 2 minutes
 WHERE id = $id;
```

Because `sending` rows store their lease expiry in `next_attempt_at`, the same due query reclaims a delivery whose lease expired after a crash or hang. The delivery is then sent outside any transaction with a 15-second context; the dispatcher's HTTP client times out after 10 seconds and SMTP uses a 10-second dial timeout.

**Pre-send incident-status guard.** Immediately before sending, after decrypting the channel secret, the worker calls `Store.IncidentStatus` for the delivery's workspace and incident. If the status is anything other than `open`, it marks the leased row `cancelled` with `last_error = 'incident no longer open'` (`CancelSendingDelivery`), logs `delivery canceled; incident is no longer open`, increments `h6n_notification_deliveries_total{result="canceled"}`, and does not send. If the status lookup fails with a database error, the worker logs a warning and returns without sending; the row stays `sending` until its lease expires, then a later tick reclaims it and repeats the check (and sends only if the incident is still `open`).

Recording the result (`MarkDeliveryResult`):

- **Success:** `status='sent'`, `sent_at=$now`.
- **Failure:** if `attempts >= max_attempts`, `status='failed'` and a `delivery_failed` incident event is appended (`channel_id`, `step_position`, `attempts`, truncated error); otherwise `status='pending'` with `next_attempt_at = $now + backoff`, where `backoff = min(30s * 2^(attempts-1), 10m)` (attempt 1 -> 30s, 2 -> 60s, 3 -> 120s, and so on, capped at 10 minutes). There is no jitter and no permanent-versus-transient classification: every send error is retried.
- **Graceful shutdown:** if the worker context is cancelled during a send, the delivery is released (`status='pending'`, `next_attempt_at=$now`, `attempts` decremented) without counting a failure.

**At-least-once.** Once a non-suppressed delivery row commits, it is retried until sent, failed at max attempts, or cancelled before the provider accepts it (`pending` or `sending`). A request already handed to the provider when an acknowledgement commits cannot be recalled and can still arrive afterwards. A crash or lease expiry after the provider accepted a request but before `sent` was recorded sends it again if the incident is still `open`; if the incident was acknowledged or resolved meanwhile, the pre-send guard cancels the row instead. That is the deliberate trade-off: duplicates are preferable to dropped pages. The generic webhook payload carries no server-generated idempotency key or signature, so receivers must tolerate repeats.

**Idempotency key.** `inc:<incident_id>:step:<step_position>:round:<round>:ch:<channel_id>` is unique and deterministic; retries reuse the row and key. The key is internal (used for `ON CONFLICT DO NOTHING` and lease bookkeeping) and is not included in outbound webhook messages.

**Residual race (in-flight send at ack).** The cancellation guards close the previous gap where a leased delivery was reclaimed and sent after an acknowledgement or resolution. Two windows remain and cannot be closed with at-least-once delivery over these providers:

- a request already handed to the provider before the ack/resolve commits can still be delivered afterwards;
- if the provider accepted a request and the worker crashes before recording `sent`, a retry while the incident is still `open` sends it again, and no server idempotency key is sent to webhook receivers.

### 6. Acknowledge and resolve cancel pending work

`AcknowledgeIncident` and `ResolveIncident` run one transaction with the incident row locked `FOR UPDATE`:

- `open -> acked`: set `status='acked'`, `acknowledged_at`, `acknowledged_by` (`<actor_type>:<actor_id>`), append an `acknowledged` event and an `incident.ack` audit row, set `pending` escalation jobs for the incident to `cancelled`, and set deliveries with `status IN ('pending','sending')` to `cancelled`.
- `acked` on ack: return the incident unchanged (`200`, no event). `resolved` on ack: `ErrConflict` -> `409 INCIDENT_RESOLVED`.
- `open|acked -> resolved`: set `status='resolved'`, `resolved_at`, append `resolved` and an audit row, cancel `pending` jobs and deliveries with `status IN ('pending','sending')`. `resolved` on resolve is an idempotent no-op (`200`).
- `suppressed`, `sent`, and `failed` deliveries are untouched. A delivery already `cancelled` stays cancelled.

After an ack or resolve commits, a pending job cannot fire (the firing transaction sees `status <> 'open'` and cancels it), and a delivery that was `pending` or `sending` has been set to `cancelled`, so it is never claimed, reclaimed after its lease, or sent. A worker that had already claimed a row and is about to send re-checks incident status and cancels it with `incident no longer open` instead of sending. Only a request already in flight to the provider before the commit can still arrive.

### 7. Crash-point analysis

| Crash point | State after restart | Outcome |
| --- | --- | --- |
| During firing transaction, before commit | Rolled back; job `pending` and due | Re-claimed and fired once. |
| After firing commit, before deliveries are claimed | Jobs/deliveries committed | Deliveries claimed and sent; successor fires at `run_at`. |
| After delivery claim (`sending`), before the send, with incident still `open` and worker crashed | Row `sending`, `next_attempt_at = claim + 2m`, `attempts` incremented | Reclaimed after lease expiry; pre-send status check passes; sent (duplicate possible if an earlier attempt actually reached the provider). |
| After ack/resolve commit, with a row `pending` or leased (`sending`) | Rows set to `cancelled` by the ack/resolve transaction | Never claimed, reclaimed, or sent. |
| After ack/resolve commit, worker already claimed the row and is about to send | Row was `sending`; ack sets it `cancelled` | Worker's pre-send status check sees a non-`open` incident and does not send; logs `delivery canceled; incident is no longer open`. |
| Ack/resolve commits after the worker's pre-send check passed, while the request is in flight | Row is `cancelled` in the database | The provider may still accept and deliver the in-flight request (residual race, at-least-once). |
| After provider accepted, before `sent` commit, incident still `open` | Row `sending` | Reclaimed after lease; sent again (duplicate); nothing lost. |
| After provider accepted, before `sent` commit, incident acked/resolved meanwhile | Row `sending` or already `cancelled` | Reclaimed (or skipped if cancelled); pre-send check cancels it; not re-sent. |
| During ack/resolve transaction, before commit | Rolled back; incident unchanged | Pending work still valid; client may retry. |
| No worker running | Rows remain `pending` | Fires when a worker starts; next-step delays are measured from actual fire time. |

## Consequences

### Positive

- Escalations and deliveries survive process crashes without an external queue.
- Several worker processes are safe without leader election.
- Exactly-once-effective escalation is enforced by a unique constraint and one transaction per step.
- All scheduling decisions take the injected clock value as a parameter, so tests run full escalation sequences against a fixed clock with no sleeps.
- Suppression is recorded, visible, and never sent.

### Negative and risks

- **Duplicate notifications** are possible after a crash or lease expiry while the incident is still open; the webhook carries no idempotency key or signature.
- **In-flight sends cannot be recalled.** A request already handed to a provider when an ack or resolve commits can still arrive afterwards; this window is narrowed by the cancellation transaction and the pre-send status check, not eliminated.
- **Escalation follows the live policy**, so editing a policy mid-incident changes what happens next; removing a step produces `escalation_skipped`.
- **Only the primary on-call entry is paged** for a schedule target; secondary layers exist in `GET /oncall` but are not notified.
- **Polling latency:** steps and retries resolve at `H6N_WORKER_INTERVAL` (default 2s) granularity plus transaction time. Not yet measured.
- **Retry policy is blunt:** every error is retried, with no jitter; a bad chat ID or webhook URL takes the full attempts and backoff (30s + 60s + 120s + 240s with default 5 attempts) before `failed`.
- **Unbounded growth:** `incident_events`, `escalation_jobs`, `notification_deliveries`, and `audit_events` grow with use; only expired sessions are purged automatically. Deleting a channel removes its delivery history; deleting a service deletes its incidents.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| In-memory timers and goroutines | Lost on crash or deploy. |
| Redis, RabbitMQ, or Kafka | Extra stateful service and failure modes for throughput not needed at this scale. |
| `LISTEN`/`NOTIFY` for wakeups | Not durable; polling is simple and can be combined with notifications later. |
| Sending inside the claim transaction | Holds database locks during network I/O. |
| Snapshot the escalation plan at trigger time | Considered so policy edits do not affect open incidents; not implemented. The live-policy behavior is documented and tested (`step_missing`). |
| Exactly-once external delivery | Not achievable with these providers; at-least-once plus unique delivery rows is the honest guarantee. |
| Reopen resolved incidents inside the flapping window | Rejected: absorbing the trigger keeps metrics and escalation history stable. |
| Repeat rounds | Not in the contract (`EscalationPolicy` has no repeat field). `round` exists in the key for future use. |
| Retry with jitter and permanent-error classification | Simplification in v0.1; a v0.2 candidate. |
