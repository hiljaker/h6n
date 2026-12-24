# Software requirements specification (SRS)

- **Product:** h6n
- **Contract:** [`api/openapi.yaml`](../api/openapi.yaml) version 0.1.0, [`.env.example`](../.env.example), `migrations/0001_init.up.sql`, Go handlers and store code
- **Related:** [prd.md](prd.md), [ADR 0001](adr/0001-stack-and-licensing.md) to [ADR 0006](adr/0006-config-and-importers.md), [test-strategy.md](test-strategy.md), [threat-model.md](threat-model.md), [docs/README.md](README.md)

## 1. Purpose and conventions

This SRS states what h6n must do, with testable acceptance criteria and the verification level that proves each requirement. It describes the current implementation; known deviations that still need code changes are marked **Gap** inside the requirement and collected in [docs/README.md](README.md).

- **MUST / MUST NOT** are mandatory for the stated priority. **SHOULD** is noted explicitly.
- **Priority:** `Must (v0.1)` alpha, `Must (v0.2)` beta, `Must (v1.0)` stable.
- **Verification methods:** `unit`, `API integration` (real PostgreSQL 16, HTTP handlers), `RBAC/tenant`, `race` (concurrent store/worker tests), `E2E` (Playwright; a temporary harness outside the repo ran once, a committed suite is pending), `manual` (recorded smoke), `load` (`cmd/loadgen`), `CLI`, `review`.
- **Error envelope:** errors are `{"error": {"code": "...", "message": "...", "request_id": "..."}}` (`Error` schema). Request IDs come from a valid `X-Request-ID` header or a generated `req_<hex>` value.
- **Workspace scope:** objects belong to one workspace. Cross-workspace or unknown IDs return `404` unless stated otherwise.
- **Status:** v0.1 requirements are implemented and covered by Go unit or integration tests unless a requirement says otherwise. No Playwright/axe test files are committed and CI has no browser job (H6N-26). UX requirements are verified by manual smoke plus a temporary Playwright + axe-core harness against a mock API (kept outside this repository, not committed; axe-core reported 0 violations).

## 2. Schedules and time (SCH)

#### SCH-01 Schedule CRUD and timezone validation
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** `GET/POST /api/v1/schedules`, `GET/PATCH/DELETE /api/v1/schedules/{scheduleId}`. `name` is 1 to 120 characters and unique per workspace (`409` on duplicate); `timezone` is a valid IANA identifier. `DELETE` returns `409` while any escalation step targets the schedule.
- **Acceptance:** create with `Europe/Berlin` returns `201` with `timezone`, `layers`, `overrides`; invalid timezone or empty name returns `400`; duplicate name returns `409`; deleting a referenced schedule returns `409` and keeps the row; unknown or cross-workspace ID returns `404`.

#### SCH-02 Rotation layers
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** `POST /api/v1/schedules/{scheduleId}/layers` appends a layer at `MAX(position) + 1` (lowest priority). Required fields: `name` (1 to 120 chars), `anchor_at` (non-zero instant), `period_days` (1 to 366), `handover_time` (`HH:MM`, 00:00 to 23:59), `member_ids` (at least one, no duplicates, all workspace members). `PATCH` replaces the same fields; `DELETE` removes the layer and returns the updated schedule. Layer names are not unique.
- **Acceptance:** positions increment on append; `period_days` 0 or 367 returns `400`; `24:00`, `12:60`, `9:00` return `400`; duplicate member or non-member returns `400`; every mutation returns the full `Schedule` shape with members ordered by position.

#### SCH-03 On-call resolution output
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** `GET /api/v1/schedules/{scheduleId}/oncall?at=<RFC 3339>` defaults `at` to the current clock and returns `{at, entries}`. `entries` lists active overrides first (half-open `[starts_at, ends_at)`, ordered by `starts_at`), then one entry per layer in ascending `position`. Override entries have `source: "override"` and no layer fields; layer entries have `source: "layer"`, `layer_id`, and `layer_name`. A schedule with no layers or no active members returns `entries: []`.
- **Acceptance:** the unit tests cover override first, layers sorted by position, half-open override end, and a randomized determinism check across five zones; invalid `at` returns `400`.

#### SCH-04 DST-correct rotation resolution
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** resolution uses the civil-date model in [ADR 0002](adr/0002-schedules-and-time.md): rotation day 0 is the local date of `anchor_at` in the schedule timezone; `handover(date)` is `time.Date(date, handover_time, loc)`; if the instant's local time on that date is before its handover, the effective date is the previous civil date; `days = civilDays(effective) - civilDays(day0)`; `slot = floorDiv(days, period_days)`; member index is `slot mod len(members)` with Euclidean modulo. The binary embeds `time/tzdata`.
- **Acceptance:** the `internal/schedule` tests pass: weekly `Europe/Berlin` rotation anchored 2026-03-23 09:00 across the 2026-03-29 DST transition, the same instant expressed in different zones, override/layer ordering, and 250 randomized cases. **Gap:** handovers that fall in a nonexistent or repeated local hour, and skipped civil dates, have no tests; their behavior follows Go's `time.Date` normalization (see ADR 0002).

#### SCH-05 Overrides and swaps
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `POST /api/v1/schedules/{scheduleId}/overrides` takes `user_id`, `starts_at`, `ends_at` with `ends_at > starts_at`; the user must be a workspace member. An override overlapping an existing override on the same schedule returns `409` and inserts nothing; adjacent intervals are allowed. `DELETE /api/v1/schedules/{scheduleId}/overrides/{overrideId}` removes it and returns the updated schedule.
- **Acceptance:** overlapping create returns `409` with nothing inserted; adjacent override returns `201`; the override applies during `[starts_at, ends_at)` and not at `ends_at`; removal restores layer entries.

#### SCH-06 Live edits, history and rotation limits
- **Priority:** Must (v0.1) | **Verification:** API integration, review
- **Requirement:** edits to layers, members, anchors, handovers, and timezone affect future resolutions immediately (resolution is computed from the current layer definition; there is no stored occurrence table). Timeline events already written are never rewritten. Rotations support whole-day periods with one handover time; sub-day, partial-day, or weekday-restricted rotations are not representable. OnCall shifts with a sub-day duration are approximated to whole days with a warning; Opsgenie rotation time restrictions are ignored.
- **Acceptance:** after changing members, `/oncall` for future instants reflects the change while earlier timeline events still name the earlier target; importer tests assert the approximation warning. **Gap:** Opsgenie time restrictions are ignored without a warning.

## 3. Escalation (ESC)

#### ESC-01 Policies and step validation
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `GET/POST /api/v1/escalation-policies`, `PATCH` (rename), `DELETE` (`409` if referenced by a service), and `PUT /api/v1/escalation-policies/{policyId}/steps` replacing all steps atomically. Steps: unique `position` 0 to 19, `delay_seconds` 0 to 86400, `target_type` `user` or `schedule`, target existing in the same workspace. Invalid input leaves existing steps unchanged.
- **Acceptance:** out-of-range position or delay, duplicate position, invalid target type, or target outside the workspace returns `400` and keeps prior steps; deleting a policy used by a service returns `409`; success returns steps with `target_name`.

#### ESC-02 Escalation timing and live policy
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** triggering an incident creates the first job (lowest step position) at `triggered_at + delay_seconds` of the first step. When a job fires, the incident row is locked: if status is not `open`, the job becomes `cancelled`; if the service has no policy or the step no longer exists, the job becomes `done` with an `escalation_skipped` event (`no_policy` or `step_missing`). Otherwise deliveries are created, an `escalation` event is written, the job becomes `done`, and the next job is created at `now + delay_seconds` of the next higher step position in the current policy. There is exactly one round (`round = 0`) and no repeat.
- **Acceptance:** immediate steps fire on the next worker tick; a second step with `delay_seconds = 120` runs 120 seconds after the first fires; removing a pending step makes its job record `escalation_skipped`; no jobs remain after the highest step.

#### ESC-03 Once-per-step firing under concurrency and crashes
- **Priority:** Must (v0.1) | **Verification:** API integration, race
- **Requirement:** due jobs are claimed inside a transaction with `FOR UPDATE SKIP LOCKED`, incident row `FOR UPDATE`, and `UNIQUE (incident_id, step_position, round)` on `escalation_jobs`. Firing the step, inserting its delivery rows (`ON CONFLICT (idempotency_key) DO NOTHING`), and creating the next job commit together. A crash before commit rolls back and the job stays `pending`; a crash after commit leaves a complete state.
- **Acceptance:** two concurrent `ProcessNextEscalation` calls in the integration test produce exactly one `escalation` event and one delivery, and a second pass finds nothing due. **Gap:** a subprocess `kill -9` harness at each crash point does not exist yet; this is a v0.2 item.

#### ESC-04 Acknowledge and resolve cancel pending work
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** acknowledging (from `open`) and resolving (from `open` or `acked`) run in one transaction that updates status and timestamps, appends an event, writes an audit record, cancels all `pending` escalation jobs for the incident, and cancels all deliveries with `status IN ('pending','sending')`. Cancelled rows are never reclaimed or sent, even after their lease would have expired. Acknowledging an already-acked incident and resolving an already-resolved incident are idempotent no-ops returning `200` without a new event. Acknowledging a resolved incident returns `409 INCIDENT_RESOLVED`. `suppressed`, `sent`, and `failed` deliveries are not changed. A message already accepted by an external provider before the commit can still arrive.
- **Acceptance:** the integration test `TestAckCancelsPendingEscalationAndSecretsEncrypted` leases a delivery, acknowledges the incident, asserts the leased row becomes `cancelled`, and confirms no further escalation or delivery rows are created after the lease and step time pass; a pending second step is also cancelled and never fires.

#### ESC-05 Targets, missing targets and references
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** a `user` target resolves to that member's name and email; a `schedule` target resolves `schedule.Resolve` at fire time and uses the **first** entry (active override, otherwise the first layer by position). A schedule with no entries, or a target deleted after the job was created, yields target name `unassigned`, email empty, and deliveries are still created for enabled channels. Deleting a schedule referenced by a step returns `409`; deleting a policy used by a service returns `409`.
- **Acceptance:** trigger with a schedule target produces the primary on-call user's name and email in the `escalation` event; deleting the target after trigger leaves the worker running and records `unassigned`. **Gap:** referential integrity is not enforced with composite foreign keys; it relies on application checks and single-column FKs.

## 4. Ingest (ING)

#### ING-01 Ingest source management and keys
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `GET/POST /api/v1/ingest-sources`, `DELETE /api/v1/ingest-sources/{sourceId}`, `POST /api/v1/ingest-sources/{sourceId}/rotate`. Types: `pagerduty`, `alertmanager`, `uptime_kuma`; `service_id` and `name` (1 to 120) required. Keys are 32-character lowercase base32 from 20 random bytes (160 bits). Create and rotate return `key` and `endpoint` once (PagerDuty: `H6N_BASE_URL/v2/enqueue`; Alertmanager: `.../integrations/alertmanager/<key>`; Uptime Kuma: `.../integrations/uptime-kuma/<key>`). Lists return only `key_prefix` (first 8 characters). Only SHA-256 hashes are stored. Rotation invalidates the old key immediately.
- **Acceptance:** create returns `key` and `endpoint`; later list responses contain no key; the old key is rejected after rotation and the new one works; deleted source keys are rejected.

#### ING-02 PagerDuty Events API v2 compatible ingest
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** `POST /v2/enqueue` accepts `PDEvent` (`routing_key`, `event_action`, optional `dedup_key`, optional `payload` with `summary`, `source`, `severity`, `timestamp`, `component`, `group`, `class`, `custom_details`). Missing `routing_key` or malformed JSON returns `400 VALIDATION`. Unknown or non-`pagerduty` routing key returns `400 INVALID_ROUTING_KEY`. `trigger` requires `payload` and `payload.summary`; without `dedup_key` it generates `auto:<sha256(source, component, summary)>`; `dedup_key` over 255 characters returns `400`. Severity `critical`/`error`/`warning`/`info` is kept and anything else becomes `error`. `acknowledge` and `resolve` require `dedup_key` and act on the active incident for `(workspace, service, dedup_key)`; no match is a `202` no-op. Accepted requests return `202` with `{status:"success", message:"Event processed", dedup_key}`. Unknown `event_action` returns `400`.
- **Acceptance:** integration tests cover trigger, dedupe, ack, resolve, unknown routing key, and the generated dedup key; a rate-limited source returns `429` with `Retry-After: 60`.

#### ING-03 Prometheus Alertmanager v4 webhook
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** `POST /integrations/alertmanager/{key}` accepts webhook v4 JSON (`version` empty or `"4"`, `status`, `alerts[]` with `status`, `labels`, `annotations`, `startsAt`, `endsAt`, `fingerprint`). Unknown or non-`alertmanager` key returns `404 NOT_FOUND`; other versions return `400`; more than 100 alerts returns `400`; zero alerts returns `202` with `processed: 0`. Each alert uses dedupe key `am:<fingerprint>` or `am:<sha256(sorted labels)[:32]>`. `firing` creates/updates an incident with summary `annotations.summary`, else `labels.alertname`, else `Alertmanager alert firing`, and severity from `labels.severity` (default `error`); `resolved` resolves the matching active incident. Response: `202 {status:"ok", processed:N}`.
- **Acceptance:** integration test `TestIngestMappings` covers firing and resolved mappings, fingerprint fallback, severity default, invalid payload, and unknown key.

#### ING-04 Uptime Kuma webhook
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** `POST /integrations/uptime-kuma/{key}` accepts JSON with `monitor.name` and `heartbeat.status` (0 = down, 1 = up), optional top-level `msg`. Unknown or non-`uptime_kuma` key returns `404`; missing `monitor.name` returns `400`. Dedupe key is `kuma:<monitor.name>`. Status `0` triggers an incident with severity `error` and summary `<name> is down` (plus `: <msg>` when present); status `1` resolves it; any other status returns `202 {status:"ignored"}`. No match on up is a `202` no-op.
- **Acceptance:** integration test covers down, repeated down, up, missing monitor name, unknown key, and confirms severity `error`.

#### ING-05 Dedupe and flapping window
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** dedupe scope is `(workspace_id, service_id, dedupe_key)` backed by a partial unique index on active (non-resolved) incidents. A trigger matching an `open` or `acked` incident updates `summary`, `severity`, `payload`, and `last_seen_at` and appends a `repeated` event; no new incident or escalation. A trigger for a resolved incident whose `resolved_at` is less than 300 seconds before the trigger (`store.FlapWindowSeconds = 300`, fixed) updates `last_seen_at` and appends a `repeated` event with `absorbed: true` and `flap_window_seconds: 300`; the incident stays resolved. After 300 seconds a new incident is created.
- **Acceptance:** two triggers with one key create one incident with one `triggered` and one `repeated` event; a trigger 100 seconds after resolution is absorbed; a trigger after 300 seconds creates a new incident; the load test with `-same-dedupe` produced exactly one distinct incident and 4,999 `repeated` events.

#### ING-06 Ingest limits, retention and rejection
- **Priority:** Must (v0.1) | **Verification:** API integration, unit
- **Requirement:** ingest body limit is 256 KiB (`413 BODY_TOO_LARGE`); API and ack body limit is 1 MiB. Each ingest source is rate limited by an in-memory token bucket of `H6N_INGEST_RATE_PER_MINUTE` (default 120; 0 disables) returning `429 RATE_LIMITED` with `Retry-After: 60`. Summary is trimmed and truncated to 1,000 runes. The latest raw payload (PagerDuty `payload`, Alertmanager alert, or Uptime Kuma payload) is stored on the incident and returned as `raw_payload`. Stored payloads contain no h6n secrets.
- **Acceptance:** oversized bodies return `413`; exceeding the per-source limit returns `429`; unknown keys or malformed payloads create no incident; `raw_payload` round-trips in incident detail.

## 5. Notifications and channels (NOT)

#### NOT-01 Channel management, secrets and tests
- **Priority:** Must (v0.1) | **Verification:** API integration, unit
- **Requirement:** `GET/POST /api/v1/channels`, `PATCH/DELETE /api/v1/channels/{channelId}`, `POST /api/v1/channels/{channelId}/test`. Types: `telegram`, `smtp`, `slack`, `discord`, `webhook`, `log`; names are 1 to 120 characters and unique per workspace. Create requires: Telegram `config.chat_id` plus a `secret` bot token; SMTP `config.host`, `from`, `to`, optional numeric `port` 1 to 65535, `tls` in `""|starttls|tls|none`, and a `secret` password when `config.username` is set; Slack, Discord, and webhook a `secret` that starts with `http://` or `https://`; `log` nothing. `PATCH` with `secret` re-validates and re-encrypts; without `secret` the stored secret is kept. Responses never include the secret. Test sends synchronously (15-second context) and returns `200 {ok, detail}`; `detail` is `"test notification sent"` or the send error (which can include the provider's response text, never the channel secret).
- **Acceptance:** integration and unit tests cover required-secret validation, URL validation, secret omission from responses, test failures, Telegram inline button, and provider error sanitization.

#### NOT-02 Channel adapters
- **Priority:** Must (v0.1) | **Verification:** unit, contract tests with fake providers
- **Requirement:** `telegram` calls `POST https://api.telegram.org/bot<token>/sendMessage` with `chat_id`, text, `disable_web_page_preview: true`, and, when an ack URL exists, an inline keyboard URL button `"Acknowledge / view incident"`. `smtp` sends plain-text mail with From/To/Subject/Date headers (CR/LF stripped from the subject), comma-separated recipients, optional `AUTH PLAIN` when a username is set, and TLS modes: `tls` (implicit TLS, port 465 conventionally), `starttls` (STARTTLS required), `none`, or empty (STARTTLS if the server offers it). `slack` posts `{text, blocks}` with a section block and a URL button block when an ack URL exists. `discord` posts `{content}`. `webhook` posts JSON `{event:"incident.notification", workspace, service, summary, severity, status, triggered_at, target_name, target_email, ack_url, text}`. `log` writes one structured log line. HTTP client timeout is 10 seconds; the worker's send context is 15 seconds.
- **Acceptance:** notify unit tests assert the Telegram inline button, webhook JSON fields, Slack blocks, and that errors do not include secrets. **Gap:** the webhook carries no idempotency key or signature header; channel display names and summaries are sent without escaping.

#### NOT-03 Durable delivery creation and at-least-once behavior
- **Priority:** Must (v0.1) | **Verification:** API integration, race
- **Requirement:** firing a step inserts one `notification_deliveries` row per enabled channel with key `inc:<incident>:step:<position>:round:<round>:ch:<channel>` (`UNIQUE (idempotency_key)`, `ON CONFLICT DO NOTHING`). Rows survive restarts. Claiming a delivery sets `status='sending'`, increments `attempts`, and leases it by setting `next_attempt_at = now + 2 minutes`. The due query selects `pending` or `sending` rows with `next_attempt_at <= now`, so a crashed or stalled claim is retried after the lease expires. Before sending, the worker re-checks incident status via `Store.IncidentStatus`; if the incident is not `open`, it marks the leased row `cancelled` with `last_error='incident no longer open'` and does not send. A transient database error during the check leaves the lease to expire and retry. A request already accepted by the provider before an ack can still arrive, and no server idempotency key is sent to webhook receivers.
- **Acceptance:** the integration test claims a delivery, verifies a second claim before lease expiry fails, reclaims the same row after 2 minutes with `attempts = 2`, and sends it; it also leases a delivery, acks the incident, and asserts the leased row is `cancelled` with no further rows created. A `kill -9` test against a live worker does not exist yet.

#### NOT-04 Retry policy, failure recording and statuses
- **Priority:** Must (v0.1) | **Verification:** API integration, unit (fake clock)
- **Requirement:** delivery statuses are `pending`, `sending`, `sent`, `failed`, `cancelled`, `suppressed`. Every send error is retryable: if `attempts < max_attempts` (`H6N_DELIVERY_MAX_ATTEMPTS`, default 5, range 1 to 20, stored per row) the row returns to `pending` with `next_attempt_at = now + min(30s * 2^(attempts-1), 10m)`; otherwise it becomes `failed` and a `delivery_failed` incident event is written. `last_error` is truncated to 1,000 characters. Success sets `sent` and `sent_at`. On graceful shutdown, an interrupted send is released (`pending`, attempts decremented). There is no jitter and no permanent-versus-transient classification.
- **Acceptance:** unit/integration coverage asserts retry scheduling and final failure; acceptance also checks that `last_error` never contains a channel secret. **Gap:** permanent provider errors (for example invalid chat ID) are retried until max attempts instead of failing fast.

#### NOT-05 Acknowledge link in every incident notification
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** every incident notification carries the incident's capability link built as `H6N_BASE_URL` (trailing slash trimmed) plus `/ack/<token>`. Telegram and Slack include a URL button; SMTP, Discord, and webhook include the URL in text or `ack_url`. The log channel logs only channel, summary, severity, and service. Channel test messages include no incident data and no ack link.
- **Acceptance:** the end-to-end integration test with a local webhook receiver confirms the `ack_url`, and the Telegram unit test confirms the inline button URL; test messages contain no `ack_url`.

#### NOT-06 Quiet hours
- **Priority:** Must (v0.1) | **Verification:** API integration, unit
- **Requirement:** `GET/PUT /api/v1/settings` manages `quiet_hours` (`enabled`, `start`, `end` as `HH:MM`, `timezone` as IANA zone). Invalid format or timezone returns `400`. `start == end` is accepted and never counts as quiet hours. During quiet hours, when no maintenance window is active, deliveries for incidents whose severity is not `critical` are created with `status='suppressed'`, `attempts=0`, `last_error='suppressed: quiet_hours'`, and are never claimed. `critical` deliveries are created `pending`. The `escalation` event includes `"suppressed":"quiet_hours"`. Windows crossing midnight are supported.
- **Acceptance:** the integration test enables quiet hours around the test clock, triggers `warning` and `critical` incidents, and asserts one suppressed row for the warning and one pending row for the critical; the event data contains `quiet_hours`.

#### NOT-07 Disabled channels and maintenance windows
- **Priority:** Must (v0.1); dashboard UI for windows: Must (v0.2) | **Verification:** API integration
- **Requirement:** channels with `is_enabled=false` produce no delivery rows. `GET/POST /api/v1/maintenance-windows` and `DELETE /api/v1/maintenance-windows/{windowId}` manage workspace-wide windows (`starts_at < ends_at`, optional `note` up to 500 characters; list requires viewer, writes require admin). While any window satisfies `starts_at <= now < ends_at`, every delivery for the workspace (including `critical`) is created `suppressed` with `last_error='suppressed: maintenance_window'`, and the `escalation` event carries `"suppressed":"maintenance_window"`. Escalation steps still advance.
- **Acceptance:** the integration test creates a window and asserts a critical incident's delivery is suppressed with `maintenance_window`; opposite-window and expiry behavior follow the `starts_at <= now < ends_at` predicate. There is no dashboard UI for maintenance windows yet.

## 6. Acknowledge links (ACK)

#### ACK-01 Capability token lifecycle
- **Priority:** Must (v0.1) | **Verification:** API integration, unit
- **Requirement:** each incident gets one capability token at trigger: 24 random bytes (192 bits), base64url encoded. The database stores `SHA-256(token)` for lookup and an AES-256-GCM encrypted copy so the worker can rebuild the link. The token expires 7 days after trigger; there is no separate revocation on resolve. `GET /api/v1/ack/{token}` returns `200 AckInfo` while the token is valid and unexpired (even if the incident is already resolved; `expired` is `false` and `incident.status` is `resolved`), `404 NOT_FOUND` for unknown tokens, and `410 LINK_EXPIRED` for expired or revoked tokens. Access logs redact ack paths.
- **Acceptance:** the integration test covers a valid lookup, acknowledgement through the token, and 404 for an unknown token; unit tests cover encryption; expiry/410 behavior is implemented in `handleAckInfo` and covered by the same lookup path.

#### ACK-02 Public acknowledge page
- **Priority:** Must (v0.1) | **Verification:** manual, review
- **Requirement:** `GET /ack/{token}` is a Go-rendered HTML page (`html/template`, inline CSS, no JavaScript, no third-party requests) with a `viewport` meta tag, `noindex, nofollow`, workspace name, summary, severity, status, service, and triggered/acknowledged/resolved timestamps from `AckInfo`. While the token is valid and the incident is not resolved, the page shows an Acknowledge button (only when status is `open`) and a Resolve button in a form that posts to `POST /ack/{token}` with `action=ack|resolve`. Resolved incidents show a closed notice; invalid tokens show a "Link not found" page (`404`); expired or revoked tokens show `410` and an explanatory notice. Responses carry `Referrer-Policy: no-referrer`.
- **Acceptance:** manual browser smoke on 2026-12-25 passed login, overview, incident detail, and acknowledge via the page. The temporary frontend Playwright/axe harness did not cover this Go-rendered page. **Gap:** no committed test asserts viewport behavior at 320px or the resolved/expired page states, and axe is not run on the ack page (H6N-26).

#### ACK-03 Capability actions (HTML form and JSON)
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `POST /ack/{token}` (form, rate limit 60/min per IP, Origin check when `Origin` is present) performs `ack` or `resolve` and redirects `303` to `/ack/{token}?done=1`; an unknown action returns `400`. `POST /api/v1/ack/{token}` accepts `{"action":"ack"|"resolve"}` (rate limit 60/min per IP) and returns the updated `AckInfo`; invalid action returns `400`. For both: unknown token `404`, expired or revoked token `410`, ack on a resolved incident `409 INCIDENT_RESOLVED` (the HTML form treats this as a no-op and still redirects), ack on an already-acked incident and resolve on an already-resolved incident are idempotent. Actor recorded on events is `ack_link` with the token ID.
- **Acceptance:** the integration tests exercise the JSON ack action, unknown token, invalid action, and ack on resolved; HTML form redirect behavior is verified by manual smoke. **Gap:** no test covers the form POST path.

#### ACK-04 Concurrency and attribution
- **Priority:** Must (v0.1) | **Verification:** API integration, race
- **Requirement:** acknowledge and resolve lock the incident row (`FOR UPDATE`) inside one transaction, so concurrent requests through the link, dashboard, API, or ingest produce at most one state transition and one `acknowledged`/`resolved` event; later requests observe the new state and return idempotently or `409`. Events record the actor (`user:<uuid>`, `api_token:<uuid>`, `ack_link:<token-uuid>`, or `ingest:<source-type>`).
- **Acceptance:** the ack-cancels-pending test and worker race test pass; a dedicated N-parallel-acks test is a v0.2 addition.

## 7. Incidents and postmortems (INC)

#### INC-01 Incident list and detail
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `GET /api/v1/incidents?status=all|open|acked|resolved&limit=1..200` (default `all`, `50`) returns incidents ordered with `open` first, then `acked`, then `resolved`, and by `triggered_at` descending within each group. `GET /api/v1/incidents/{incidentId}` returns `IncidentDetail` with `events` (by ascending `id`), `deliveries` (by `created_at`), `postmortem`, `action_items`, `metrics`, and `raw_payload`. All roles may read; invalid `limit`/`status` returns `400`; cross-workspace IDs return `404`.
- **Acceptance:** integration tests cover filters, ordering, detail fields, `raw_payload`, and 404 for another workspace's incident.

#### INC-02 Timeline events
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `incident_events` is append-only with a monotonic `id`, `type`, JSON `data`, and `created_at`. Event types written: `triggered`, `repeated` (dedupe or absorbed flap), `escalation`, `escalation_skipped`, `acknowledged`, `resolved`, `note`, `postmortem_updated`, `delivery_failed`. Action-item changes are written to `audit_events`, not to the incident timeline. Event data contains no channel secrets, tokens, or passwords.
- **Acceptance:** integration tests observe `triggered`, `repeated`, `escalation`, `acknowledged`, `resolved`, `note`, and `delivery_failed` where exercised; no event payload contains a channel secret.

#### INC-03 Status transitions and ack/resolve API
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `POST /api/v1/incidents/{incidentId}/ack` (responder and above) moves `open` to `acked` and sets `acknowledged_at`; already `acked` returns `200` unchanged; `resolved` returns `409 INCIDENT_RESOLVED`. `POST /api/v1/incidents/{incidentId}/resolve` moves `open` or `acked` to `resolved` and sets `resolved_at`; already `resolved` returns `200` unchanged. Both cancel pending work per ESC-04.
- **Acceptance:** the incident lifecycle integration test covers ack, resolve, idempotent repeats, `409` on ack after resolve, `403` for viewers, and `401` without credentials.

#### INC-04 Notes
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `POST /api/v1/incidents/{incidentId}/notes` takes `body`, trims it, requires 1 to 4,000 characters, stores it as plain text in a `note` event with `{body, actor_type, actor_id}`, writes an audit record, and returns `201` with the `IncidentEvent`.
- **Acceptance:** the postmortem integration test covers adding a note, validation of empty or overlong bodies, and viewer `403`.

#### INC-05 Postmortem drafts and action items
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `PUT /api/v1/incidents/{incidentId}/postmortem` upserts `impact`, `root_cause`, `what_went_well`, `what_went_wrong` (each at most 10,000 characters; absent fields are stored as empty strings), sets `postmortem_updated_at`, and appends `postmortem_updated` and an audit record. The request body requires only those four fields; `updated_at` is optional, ignored if sent by a client, and set by the server (Postmortem schema). `POST /api/v1/incidents/{incidentId}/action-items` takes `title` (1 to 240), optional `owner` (up to 120), optional `due_date` (`YYYY-MM-DD`); `PATCH /api/v1/action-items/{actionItemId}` updates any of `title`, `owner`, `due_date`, `done` (empty string clears owner/due date); `DELETE` returns `204`. All require responder and above; action-item changes are written to `audit_events`.
- **Acceptance:** the postmortem integration test covers upsert, updated timestamp, action item create/update/complete/delete, validation errors, and viewer `403`.

#### INC-06 MTTA, MTTR and incident summary
- **Priority:** Must (v0.1) | **Verification:** API integration, unit
- **Requirement:** per-incident `metrics.mtta_seconds` is `acknowledged_at - triggered_at` (present once acknowledged) and `metrics.mttr_seconds` is `resolved_at - triggered_at` (present once resolved). `GET /api/v1/incidents/summary` returns `open` (current `open` count), `acknowledged` (current `acked` count), `resolved_24h` (resolved with `resolved_at >= now - 24h`), `total_30d` (triggered with `triggered_at >= now - 30d`), `mtta_seconds` (average of acknowledged_at - triggered_at over incidents triggered in the last 30 days with an acknowledgement, cast to bigint), and `mttr_seconds` (average of resolved_at - triggered_at over incidents triggered in the last 30 days with a resolution); averages are `null` when there are no samples.
- **Acceptance:** the postmortem/metrics integration test asserts per-incident and summary values against a fixed clock.

## 8. Security (SEC)

#### SEC-01 Password hashing and login verification
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** passwords are hashed with Argon2id (64 MiB memory, 3 iterations, 2 threads, 16-byte salt, 32-byte key) and stored as PHC strings. Account creation and password reset require 12 to 200 characters. `POST /api/v1/auth/login` normalizes the email, returns `401 INVALID_CREDENTIALS` for unknown email or wrong password, `403 NO_WORKSPACE` if the user has no membership, `400 WORKSPACE_REQUIRED` if the user belongs to several workspaces and no `workspace_slug` is given, and `200 Me` with a new session cookie on success. Passwords are never logged or returned.
- **Acceptance:** `internal/secure` tests cover hashing, verification, and short-password rejection; integration tests cover login, wrong password, multi-workspace selection, and logout. **Gap:** unknown emails skip Argon2id verification (no dummy hash), so login timing can reveal account existence; there is no rehash-on-login.

#### SEC-02 Sessions and the `h6n_session` cookie
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** session tokens are 32 random bytes (base64url) stored only as SHA-256 hashes in `sessions`, scoped to user and workspace. The cookie `h6n_session` is `HttpOnly`, `SameSite=Lax`, `Path=/`, with `MaxAge` 7 days and `Secure` when `H6N_ENV=production` or `H6N_BASE_URL` starts with `https://`. Sessions expire after 7 days; there is no idle timeout. Logout revokes the session (if a cookie is present) and clears the cookie, returning `204`. Removing a member or resetting their password revokes their sessions in that workspace. The role is read from `workspace_members` on every request. The worker purges expired sessions and revoked sessions older than one day every hour.
- **Acceptance:** auth integration tests verify cookie issuance, session authentication, logout, and role checks; the cookie flags follow the code condition above. **Gap:** the logout clear cookie sets `Secure` only when `H6N_ENV=production`.

#### SEC-03 CSRF protection
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** unsafe methods on `/api/v1` and on the public `/ack` routes pass through an Origin guard: if an `Origin` header is present it must equal the origin of `H6N_BASE_URL` or the request's own host origin (scheme `https` when the request is TLS or `H6N_BASE_URL` is https), otherwise the request is rejected with `403 ORIGIN_NOT_ALLOWED`. Requests without an `Origin` header (non-browser clients, curl) are allowed. The guard applies to bearer tokens as well when an `Origin` is present. `SameSite=Lax` is a second layer. No CORS headers are sent. State changes never happen on `GET`.
- **Acceptance:** the origin guard is exercised through browser use and covered by handler behavior; a dedicated mismatch-Origin test is a v0.2 addition. **Gap:** missing `Origin` on a cookie-authenticated unsafe request is allowed rather than rejected, so the control relies on browsers sending `Origin` (they do for cross-site POST) rather than on failing closed.

#### SEC-04 API tokens
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** tokens are `h6n_` plus 32 random bytes (base64url); only SHA-256 and a 12-character prefix are stored; the plaintext is returned once by `POST /api/v1/api-tokens`. Listing, creating, and revoking require admin or owner; only an owner can create an `owner` token (`403` otherwise). Authentication uses `Authorization: Bearer h6n_...`; lookup rejects revoked or unknown tokens and updates `last_used_at` (`omitempty` in JSON). `DELETE /api/v1/api-tokens/{tokenId}` sets `revoked_at`; already-revoked or unknown IDs return `404`.
- **Acceptance:** the auth integration test creates a token, uses it, and revokes it; unit tests cover token format and hashing. **Gap:** tokens are independent workspace credentials; removing the creator, demoting them, or resetting their password does not revoke tokens; `created_by` is informational only.

#### SEC-05 Role-based access control
- **Priority:** Must (v0.1) | **Verification:** RBAC/tenant
- **Requirement:** roles rank `viewer < responder < admin < owner`. Read routes require viewer; acknowledge, resolve, notes, postmortem, and action items require responder; all management routes (members, settings, maintenance windows, channels, schedules, policies, services, ingest sources, API tokens, config) require admin; `GET /api/v1/audit-events` requires admin/owner. Only an owner can create or change an `owner` role, remove an owner, or create an `owner` API token (`403` otherwise). Demoting or removing the last owner returns `409 LAST_OWNER`. Unauthenticated requests return `401 UNAUTHENTICATED` with `WWW-Authenticate: Bearer`; insufficient role returns `403 FORBIDDEN`.
- **Acceptance:** `TestAuthRBACAndTenantIsolation` covers viewer/responder/admin boundaries, owner-only owner changes, last-owner protection, and token checks. **Gap:** the route-by-route role matrix test is not exhaustive yet.

#### SEC-06 Tenant isolation
- **Priority:** Must (v0.1) | **Verification:** RBAC/tenant, review
- **Requirement:** every query against a tenant-owned table includes an explicit `workspace_id` predicate; the workspace for authorization comes only from the session or API token; cross-workspace IDs return `404`; writes validate that referenced users, services, policies, schedules, and steps belong to the workspace; background jobs carry `workspace_id` on jobs and deliveries; PostgreSQL RLS is not used.
- **Acceptance:** `TestAuthRBACAndTenantIsolation` and other integration tests attempt cross-workspace reads and writes and assert `404` with the other workspace unchanged. **Gap:** foreign keys are single-column and do not include `workspace_id`; there is no route registry enforcing that every route is covered by a cross-tenant test.

#### SEC-07 Secrets at rest
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** channel secrets, ack tokens (encrypted copy), are encrypted with AES-256-GCM using a fresh 96-bit nonce per value (`base64url(nonce || ciphertext)`). The key is `H6N_SECRET_KEY` (standard base64 of exactly 32 bytes) when set, otherwise HKDF-SHA256 over `H6N_SESSION_SECRET` with nil salt and info `"h6n channel secret encryption v1"`. Session tokens, API tokens, ingest keys, and ack tokens are stored as SHA-256 hashes for lookup. Channel secrets, tokens, and passwords are never returned by any endpoint or written to logs. A decryption failure produces the error `secret cannot be decrypted (was the key changed?)` and the channel must be re-saved.
- **Acceptance:** `TestAckCancelsPendingEscalationAndSecretsEncrypted` asserts the stored `secret_enc` differs from the plaintext; `internal/secure` tests cover round-trip, tamper detection, and nonce uniqueness; responses and config export omit secrets.

#### SEC-08 Input validation and output encoding
- **Priority:** Must (v0.1) | **Verification:** unit, API integration, manual
- **Requirement:** `/api/v1` JSON bodies are decoded strictly (unknown fields rejected, single object only) and validated (types, rune lengths, enums, UUIDs, RFC 3339, IANA zones, dates `YYYY-MM-DD`); invalid input returns `400 VALIDATION`, oversized bodies `413 BODY_TOO_LARGE`. SQL uses bound parameters only. The dashboard renders user text through React escaping with no raw HTML injection; the ack page uses `html/template` auto-escaping; SMTP subjects strip CR/LF. Error responses carry `code`, `message`, and `request_id`, never stack traces or SQL.
- **Acceptance:** unit and integration tests cover malformed JSON, unknown fields, length limits, and invalid IDs; the dashboard is manually smoke-tested with ordinary data. **Gap:** no stored-XSS or SQL-injection test suite, and ingest payload decoders are not strict about unknown fields.

#### SEC-09 Security headers, logging and redaction
- **Priority:** Must (v0.1) | **Verification:** API integration, review
- **Requirement:** every response carries `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Permissions-Policy: camera=(), microphone=(), geolocation=()`, and CSP `default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'`; HSTS is added when `H6N_BASE_URL` starts with `https://`. Structured JSON logs carry `request_id`, method, redacted path, route, status, duration, and client IP. Paths `/ack/...`, `/api/v1/ack/...`, `/integrations/alertmanager/...`, and `/integrations/uptime-kuma/...` are logged as `[redacted]`. Cookies, `Authorization` headers, passwords, and channel secrets are never logged. A panic returns `500 INTERNAL` with `request_id` and a log entry.
- **Acceptance:** headers and redaction are implemented in middleware; log review is a release checklist item. **Gap:** no automated test asserts log redaction or headers.

#### SEC-10 Rate limiting and proxy trust
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** per-process in-memory token buckets limit: login to 10 requests/minute per client IP; `POST /ack/{token}` and `POST /api/v1/ack/{token}` to 60/minute per IP; each ingest source to `H6N_INGEST_RATE_PER_MINUTE` (default 120/minute, 0 disables). Exceeding a limit returns `429 RATE_LIMITED` with `Retry-After: 60`. When `H6N_TRUST_PROXY=true` the server trusts `X-Forwarded-For` from all proxies (`0.0.0.0/0`, `::/0`); otherwise it uses the TCP peer address.
- **Acceptance:** handlers return `429` through `limiterMiddleware` and `sourceRateOK`; bucket keys and limits follow the code. **Gap:** no automated burst test yet; limits reset on restart and do not coordinate across replicas.

#### SEC-11 Startup configuration validation and bootstrap
- **Priority:** Must (v0.1) | **Verification:** unit, API integration
- **Requirement:** configuration is read from the environment (no `.env` loading). `DATABASE_URL` is required for every subcommand. `H6N_ENV` is `development`, `test`, or `production`. In production: `H6N_SESSION_SECRET` must be at least 32 characters and not contain `change-me`; `H6N_BASE_URL` must start with `https://`; if `H6N_BOOTSTRAP_EMAIL` is set, `H6N_BOOTSTRAP_PASSWORD` must be at least 12 characters and must not equal or contain `change-me`. `H6N_SECRET_KEY`, if set, must decode to exactly 32 bytes. `H6N_WORKER_INTERVAL` must be at least `100ms`; `H6N_DELIVERY_MAX_ATTEMPTS` 1 to 20; `H6N_INGEST_RATE_PER_MINUTE` 0 to 1,000,000; `H6N_LOG_LEVEL` one of debug/info/warn/error; `PORT` 1 to 65535. In development/test an empty `H6N_SESSION_SECRET` falls back to a fixed development secret. Bootstrap runs on `h6n serve` when both bootstrap variables are set and the `users` table is empty, creating the workspace, owner, and default settings in one transaction; it logs the workspace slug and email, never the password.
- **Acceptance:** config unit tests cover validation boundaries; bootstrap is exercised by the integration test harness and seed/demo flows. **Gap:** no advisory lock around bootstrap; concurrent first starts can collide on unique email or slug.

#### SEC-12 Credential lifecycle and revocation
- **Priority:** Must (v0.1) for API; dashboard UI Must (v0.2) | **Verification:** API integration
- **Requirement:** `PATCH /api/v1/members/{memberId}` accepts `role`, `password` (12 to 200 characters), or both. A password change updates the global `users.password_hash` and revokes that user's sessions in the calling workspace. Removing a member deletes the membership and revokes their sessions in that workspace. Neither action revokes API tokens. There is no self-service password change.
- **Acceptance:** member management is covered through handler paths and manual verification; an explicit integration test for password reset revocation is a v0.2 addition. **Gap:** password reset does not revoke API tokens, and the dashboard has no password-reset control.

## 9. Operations and tooling (OPS)

#### OPS-01 Single binary and process model
- **Priority:** Must (v0.1) | **Verification:** API integration, review
- **Requirement:** one binary with subcommands `serve`, `migrate`, `seed --demo`, `import oncall`, `import opsgenie`, `version`, `help`. `serve` runs the HTTP server (read header timeout 5s, read timeout 30s, write timeout 60s, idle timeout 90s), the embedded dashboard, and, unless `H6N_WORKER_ENABLED=false`, the worker. A dedicated worker is the same binary with the worker enabled (for example `H6N_WORKER_ENABLED=true h6n serve` alongside web instances with `false`). No Redis, broker, or other dependency.
- **Acceptance:** the Dockerfile builds a static binary into distroless with `ENTRYPOINT ["/h6n"]` and `CMD ["serve"]`; Compose defines only `db` and `h6n`; manual testing confirms worker-disabled web instances leave jobs pending until a worker runs.

#### OPS-02 Migrations and seed commands
- **Priority:** Must (v0.1) | **Verification:** API integration, CLI
- **Requirement:** migrations are embedded SQL applied with golang-migrate. `h6n serve` and `h6n seed --demo` call migrate before opening the pool; `h6n migrate` does the same and prints `migrations applied`. `MIGRATE_DATABASE_URL` overrides `DATABASE_URL` for DDL. `h6n seed --demo [--password P]` refuses `H6N_ENV=production`, uses `--password`, then `H6N_SEED_PASSWORD`, then `h6n-demo-password`, and creates the `demo` workspace (owner `demo@h6n.local`, responders `alice@h6n.local` and `bob@h6n.local`, log channel `Delivery log (demo)`, schedule `Primary on-call` Europe/Berlin anchored 2026-01-05 09:00 CET weekly, policy `Default escalation`, service `checkout-api`, PagerDuty source `Checkout monitoring`, one open synthetic incident) and prints the login, routing key, and endpoint. Re-running when the `demo` workspace exists prints "already exists" and changes nothing.
- **Acceptance:** migrations are exercised by the integration harness on every run; seed behavior is verified by code review and local run.

#### OPS-03 Health endpoints
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `GET /healthz` returns `200 {"status":"ok"}` whenever the process is serving. `GET /readyz` pings PostgreSQL with a 2-second timeout and returns `200 {"status":"ready","database":"ready"}` or `503 {"status":"unavailable","database":"error"}`. Both are unauthenticated and reveal no secrets.
- **Acceptance:** handlers match the requirement; readiness is used by Compose tooling and documented probes.

#### OPS-04 Prometheus metrics
- **Priority:** Must (v0.1) | **Verification:** API integration, review
- **Requirement:** `GET /metrics` (unauthenticated at the app) exposes: `h6n_http_requests_total{method,route,status}`, `h6n_http_request_duration_seconds{method,route}`, `h6n_incidents_triggered_total`, `h6n_notification_deliveries_total{channel_type,result}` (result `sent`, `failed`, or `canceled` per attempt outcome; `canceled` is a leased delivery stopped by the pre-send incident-status guard), `h6n_escalation_steps_total` (jobs processed, including cancelled and skipped), plus Go and process collectors. Labels exclude incident IDs, emails, tokens, and workspace names. `/metrics`, `/healthz`, and `/readyz` are excluded from access logs.
- **Acceptance:** metric definitions in `internal/metrics` match this list. **Gap:** no queue-depth, overdue-job, or delivery-latency metrics; restrict `/metrics` at the network or proxy layer.

#### OPS-05 Worker loop, crash recovery and graceful shutdown
- **Priority:** Must (v0.1) | **Verification:** API integration, race
- **Requirement:** each worker tick processes up to 200 due escalation jobs (one transaction each) and up to 100 due deliveries; a delivery is claimed by setting `sending` with `attempts+1` and a 2-minute lease (`next_attempt_at = now + 2m`), sent outside a transaction with a 15-second context, and recorded. On `SIGINT`/`SIGTERM` the HTTP server stops within 10 seconds and the worker stops claiming, releases an interrupted send (`pending`, attempts decremented), and exits; the process waits up to 5 seconds for the worker. The worker purges expired sessions hourly.
- **Acceptance:** integration tests cover two workers racing for one job, lease reclaim after 2 minutes, and a full delivery to a local webhook receiver. **Gap:** no `kill -9` subprocess test; graceful-shutdown release is not covered by a test.

#### OPS-06 Backup and restore
- **Priority:** Must (v0.1) | **Verification:** review, drill
- **Requirement:** [operations.md](operations.md) documents `pg_dump`/`pg_restore`, backing up `H6N_SECRET_KEY` and `H6N_SESSION_SECRET` separately, restoring into a fresh database owned by the migration role, and verifying the restore.
- **Acceptance:** the procedure is documented; the restore drill has not been run automatically or recorded in a release checklist yet.

#### OPS-07 Upgrade and schema compatibility
- **Priority:** Must (v0.1) | **Verification:** review, API integration
- **Requirement:** migrations are forward-only. Upgrading: read the CHANGELOG, back up, deploy the new binary (which migrates on `serve` or via `h6n migrate`), restart, verify health. Rollback is restoring the backup. Running an older binary against a newer schema is unsupported.
- **Acceptance:** documented in operations.md; no automated upgrade-from-previous-version test exists because there is only one migration version so far.

#### OPS-08 Storage growth and retention guidance
- **Priority:** Must (v0.1) | **Verification:** review
- **Requirement:** [operations.md](operations.md) explains growth of `incident_events`, `escalation_jobs`, `notification_deliveries`, `audit_events`, `sessions`, and `api_tokens`; documents that only expired/old revoked sessions are purged automatically; warns that deleting a service deletes its incidents and deleting a channel removes its delivery history; and provides read-only inspection queries. There is no incident retention or purge in v1.
- **Acceptance:** documentation matches the schema and cascade rules.

#### OPS-09 Reference load generator
- **Priority:** Must (v0.1) | **Verification:** load
- **Requirement:** `go run ./cmd/loadgen -url URL -key ROUTING_KEY [-n 5000] [-concurrency 20] [-same-dedupe] [-prefix load] [-timeout 30s]` sends PagerDuty-compatible `trigger` events (severity `warning`) and prints JSON with `events`, `concurrency`, `errors`, `elapsed_seconds`, `rps`, `p50_ms`, `p95_ms`, `p99_ms`, and `max_ms`; it exits `1` if any error occurred and `2` on invalid flags. `make load-test KEY=... [URL=...] [N=...] [CONCURRENCY=...]` wraps it (defaults: 2,000 events, concurrency 20, `http://localhost:8080/v2/enqueue`). It covers ingest and dedupe traffic only; it does not measure escalation timing, delivery, or reads.
- **Acceptance:** the tool exists and the 2026-12-25 baseline in [performance.md](performance.md) was produced with it.

#### OPS-10 Injectable clock and time handling
- **Priority:** Must (v0.1) | **Verification:** unit, API integration, review
- **Requirement:** schedule resolution, quiet hours, escalation firing, delivery leasing/backoff, ack token expiry, session validity, and incident summary windows use an injected `clock.Clock` passed as timestamps to the store. Due queries compare `run_at <= $1` or `next_attempt_at <= $1` with that clock value. Database `now()` is used only for row bookkeeping columns such as `updated_at`.
- **Acceptance:** integration tests run an entire escalation, dedupe, suppression, and lease-reclaim sequence against a fixed clock with no sleeps.

#### OPS-11 Config export and apply
- **Priority:** Must (v0.1) | **Verification:** API integration
- **Requirement:** `GET /api/v1/config` (admin/owner) exports `ConfigDocument` version 1 with schedules (layers, overrides), escalation policies (steps by `target_name`), services (policy name), and channels (config only, no secrets). `PUT /api/v1/config` requires `version: 1` and strict JSON; it upserts schedules by name, reconciles layers by name and overrides by `(email, starts_at, ends_at)` inside each listed schedule (deleting layers and overrides absent from the document), upserts policies by name (replacing steps), upserts services by name, ignores `channels` with a warning, counts upserts in `created`/`updated`, and returns warnings plus `applied: true`. Unknown member emails, schedule targets, or policy names return `400`; duplicate names surface as `409` from the database.
- **Acceptance:** `TestConfigExportApply` covers export, apply, round-trip, and reference errors. **Gap:** the handler is not wrapped in one transaction, so a `400` or database error can leave earlier writes committed; counters count upserts, not diffs.

#### OPS-12 Importers CLI
- **Priority:** Must (v0.1) | **Verification:** unit (fake source APIs), CLI
- **Requirement:** `h6n import oncall --url <base_url> --api-token <token> --workspace <slug> [--apply]` and `h6n import opsgenie --api-key <key> [--region us|eu] --workspace <slug> [--apply]` (region defaults to `us`). `DATABASE_URL` must be set for config loading; preview prints the JSON `Report` and does not connect to the database; `--apply` runs migrations, looks up the workspace by slug, recomputes the plan, writes non-conflicting schedules and policies, and prints the report with `applied: true`. Source requests are `GET` only; redirects to another host are refused (same-host redirects up to 3); pagination responses are capped at 8 MiB and Opsgenie pagination refuses cross-host next links; Opsgenie never contacts any host other than `api.opsgenie.com` or `api.eu.opsgenie.com`. The `--url` flag accepts `http` or `https`.
- **Acceptance:** `internal/importer` tests cover OnCall and Opsgenie planning against fake servers, bad tokens, and cross-host paging refusal. **Gaps:** no coverage for `--apply` in automated tests, no transaction around apply, no user creation, preview does not check conflicts against the database.

## 10. Dashboard and user experience (UX)

#### UX-01 Embedded dashboard and route precedence
- **Priority:** Must (v0.1) | **Verification:** API integration, manual
- **Requirement:** the Next.js static export is built with `output: 'export'` and `trailingSlash: true`, copied into `internal/webui/dist`, and embedded with `//go:embed all:dist`. Only `dist/.gitkeep` is committed; without a web build, non-API `GET` routes return `404 "dashboard not built"` while the API still works. `NoRoute` returns JSON `404` for `/api/*`, `/integrations/*`, `/v2/*`, and any non-GET request; other `GET` requests serve a matching file from `dist` or fall back to `index.html`. HTML is served `no-cache`; `_next/static/*` assets are `public, max-age=31536000, immutable`.
- **Acceptance:** route behavior matches `internal/api/server.go` and `internal/webui/webui.go`; the Makefile `web-build` and Docker/web CI builds copy `web/out` into `internal/webui/dist`.

#### UX-02 Dashboard workflows
- **Priority:** Must (v0.1) | **Verification:** manual; temporary Playwright harness (not committed); committed E2E pending
- **Requirement:** the single-page dashboard at `/` (Next.js 16.5.3 static export, React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, plain CSS, inline SVG icons, no external fonts or CDNs) provides React-state tabs and workflows: Overview (on-call now, open/acked/resolved counts, MTTA/MTTR, quick actions); Incidents (filter, single-page list of up to 100 items, detail drawer with timeline, deliveries, notes, acknowledge, resolve, postmortem draft, action items); On-call (schedules, layers, overrides, on-call preview); Escalation (policy and step editor); Services (services and ingest sources with one-time key, reveal, copy, and rotate); Channels (create, edit, test, enable/disable, delete); Settings (quiet hours, members add/role/remove, API tokens create/revoke, config export/apply with warnings). Controls the role cannot use are hidden or read-only. There is no polling or auto-refresh.
- **Acceptance:** a temporary Playwright harness against a mock API (kept outside the repository, not committed) passed all CRUD flows (login errors 401/429/500, logout, session expiry reset, overview quick actions, incident filters/drawer/notes/postmortem/action items, schedules/layers/overrides/on-call preview, escalation steps/rename/delete conflicts, services and ingest sources reveal/copy/rotate, channels create/edit/test/toggle/delete, quiet hours, members, tokens, config export/apply/warnings, empty-workspace onboarding) and role checks for owner, responder, and viewer (write actions hidden, read-only notices shown, viewer/responder sessions made no admin endpoint calls); the manual smoke test on 2026-12-25 passed login, overview, incident detail, acknowledge, and all navigation tabs. **Gap:** no committed E2E suite or CI browser job (H6N-26); no UI for maintenance windows, audit events, password reset, or importers.

#### UX-03 Accessibility and mobile use
- **Priority:** Must (v0.1) target | **Verification:** temporary Playwright + axe harness (not committed); manual; committed E2E pending
- **Requirement:** dashboard and ack page target WCAG 2.2 AA (verified with axe-core tags for WCAG 2.0/2.1/2.2 A + AA): keyboard operable, visible focus, labeled controls, status not conveyed by color alone; skip link, focus trap and restore, background inert while dialogs are open, nested confirm-over-drawer, and reduced-motion handling. At 360px the dashboard has no horizontal overflow, the incident drawer is a full-screen sheet, interactive controls are at least 44px tall, and the channel dialog fits the viewport. The ack page works at 320px width with large tap targets, uses a viewport meta tag, and renders Acknowledge and Resolve buttons at least 52px tall.
- **Acceptance:** the temporary Playwright + axe-core harness against a mock API (not committed) reported 0 violations at WCAG 2.0/2.1/2.2 A + AA across login, all views, incident drawer, dialogs, and settings, and passed the 360px mobile checks; it did not cover the Go-rendered ack page. Ack page CSS sets `min-height: 52px` and a max-width 600px layout. **Gap:** no committed Playwright/axe suite or CI job (H6N-26); an automated 320px ack-page check and axe run on the ack page are pending.

#### UX-04 Self-contained assets and privacy
- **Priority:** Must (v0.1) | **Verification:** manual, review
- **Requirement:** the dashboard and ack page load no third-party scripts, fonts, images, or analytics, and h6n sends no telemetry to maintainers. The dashboard uses plain CSS and inline SVG icons with no external fonts or CDNs and no form, schema, or UI component libraries. API tokens and session cookies are not stored in web storage (the session cookie is HttpOnly). User text is rendered through React escaping; the ack page uses `html/template` auto-escaping. HTML responses carry the CSP from SEC-09.
- **Acceptance:** code search finds no `dangerouslySetInnerHTML` and no external asset URLs in `web/`; CSP is applied to all responses. The built `web/out` measured about 972 KB total (JS chunks about 224 KB gzip, CSS 10.5 KB gzip, `index.html` 6.3 KB; see [performance.md](performance.md)). **Gap:** CSP allows `'unsafe-inline'` for scripts and styles because the Next.js static export needs it.

#### UX-05 States, errors and navigation limits
- **Priority:** Must (v0.1) | **Verification:** manual; temporary Playwright harness (not committed); committed E2E pending
- **Requirement:** data views show loading, empty, and error states; errors display the API error message; role-restricted actions show a read-only note. The app is a single route: navigation is React state (tabs) with no deep links or hash history, no polling or auto-refresh, and the incident list is a single page of up to 100 items; any unknown non-API `GET` path serves the app's `index.html`.
- **Acceptance:** the temporary harness (not committed) exercised empty-workspace onboarding, login error states (401/429/500), and config apply warnings; manual smoke confirms ordinary empty and error states. **Gap:** `request_id` is not displayed in the UI, deep links to an incident are not supported, and no committed E2E suite or CI browser job exists (H6N-26).

## 11. Open-source and project hygiene (OSS)

#### OSS-01 License and dependency compatibility
- **Priority:** Must (v0.1) | **Verification:** review
- **Requirement:** the repository is Apache-2.0 (`LICENSE`); `web/package.json` declares `Apache-2.0`. Runtime dependencies (Gin, pgx/v5, golang-migrate, prometheus client, x/crypto, google/uuid, React, Next.js, TanStack Query) are permissively licensed. AGPL, SSPL, Elastic License, or BSL dependencies must not be introduced without an ADR exception.
- **Acceptance:** dependency review at release; license inventory is not automated in CI yet.

#### OSS-02 API contract and documentation synchronization
- **Priority:** Must (v0.1) | **Verification:** review
- **Requirement:** `api/openapi.yaml` documents `/api/v1` and the ingest endpoints; docs use its names. Differences are recorded in [docs/README.md](README.md). Behavior changes update contract, docs, and `CHANGELOG.md` together. `GET /api/v1/audit-events`, the HTML `/ack/{token}` routes, `/healthz`, `/readyz`, and `/metrics` are implemented outside the current contract.
- **Acceptance:** CI validates the contract with Redocly (`pnpm --package=@redocly/cli dlx redocly lint api/openapi.yaml`, `make openapi-lint`), passing with 0 errors and 0 warnings; `redocly.yaml` disables only `operation-operationId`, `operation-4xx-response`, and `tag-description`. `web/lib/api-types.gen.ts` is generated from the contract with openapi-typescript (`make web-types`) and typechecks. No Markdown link check runs in CI yet. **Gap:** `audit-events` should be added to `api/openapi.yaml`.

#### OSS-03 Honest documentation and unvalidated claims
- **Priority:** Must (v0.1) | **Verification:** review
- **Requirement:** docs do not claim production readiness, users, stars, testimonials, or benchmarks that are not real. Product hypotheses are marked unvalidated. Measured numbers appear only in [performance.md](performance.md) with environment and method. Unreleased CHANGELOG sections carry no dates.
- **Acceptance:** release checklist review confirms no invented data and that status language matches the current state.

#### OSS-04 Contribution, security and conduct policies
- **Priority:** Must (v0.1) | **Verification:** review
- **Requirement:** `CONTRIBUTING.md`, `SECURITY.md` (private reporting through GitHub, scope, supported versions), and `CODE_OF_CONDUCT.md` (Contributor Covenant 2.1) exist and are linked from `README.md` and `docs/README.md`.
- **Acceptance:** links resolve; SECURITY.md needs no personal email.

#### OSS-05 No secrets or personal data in repository or fixtures
- **Priority:** Must (v0.1) | **Verification:** automated scan, review
- **Requirement:** `.env` and variants are ignored; only `.env.example` with placeholders is committed. Tests use fake local servers, synthetic identities (`example.test`, `h6n.local` for demo seed), and runtime-generated tokens. gitleaks runs in CI.
- **Acceptance:** gitleaks, gosec, and govulncheck were clean at the time of writing; gitleaks was re-run clean after the first commit (`4fa7742`) and on the working tree after the delivery fixes. Demo seed credentials are documented as local-only.

## 12. Traceability to releases

| Release | Requirement status |
| --- | --- |
| v0.1.0 alpha (implemented, untagged) | SCH-01 to SCH-06; ESC-01 to ESC-05; ING-01 to ING-06; NOT-01 to NOT-07 (maintenance windows API); ACK-01 to ACK-04; INC-01 to INC-06; SEC-01 to SEC-12 (API); OPS-01 to OPS-12; UX-01 to UX-05 (verified by manual smoke and a temporary external Playwright/axe harness; committed browser suite pending, H6N-26); OSS-01 to OSS-05. Gaps listed inline and in docs/README.md. |
| v0.2.0 beta | Close the gaps: transactional config apply, importer improvements, DST edge tests, composite FKs or RLS decision, dashboard UIs for maintenance windows/audit/password reset, committed Playwright + axe suite and CI job (H6N-26), crash/kill harness, clean-host dry run, remaining performance measurements, and a decision on webhook idempotency keys or signatures. |
| v1.0.0 stable | All Must requirements verified; measured results published; first tagged releases supported. |
