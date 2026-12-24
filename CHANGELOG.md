# Changelog

All notable changes to h6n are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and h6n uses [Semantic Versioning](https://semver.org/) once versions are tagged.

**No version has been released yet.** There is no git tag. The `[0.1.0]` section below describes what is implemented in the repository snapshot of 2026-12-25 and intentionally has no release date; a version section gets a date only when its tag is created. `[0.2.0]` and `[1.0.0]` describe planned scope.

## [Unreleased]

Nothing beyond the v0.1.0 snapshot below.

## [0.1.0] - Unreleased (alpha, implemented in repository, not tagged; no date)

First implementation snapshot. Automated Go unit tests and PostgreSQL integration tests pass; a committed browser test suite (the frontend was verified with a temporary harness outside the repository), a clean-host deployment dry run, and real-team validation are still pending. Release criteria are in [docs/prd.md](docs/prd.md).

### Added

- **Binary and CLI (`cmd/h6n`):** `h6n serve` (applies embedded migrations, then serves API, dashboard, and worker), `h6n migrate`, `h6n seed --demo [--password P]` (demo workspace; refuses `H6N_ENV=production`; idempotent by slug), `h6n import oncall`, `h6n import opsgenie`, `h6n version`, `h6n help`. Configuration comes from environment variables only.
- **Database (`migrations/0001_init.up.sql`):** PostgreSQL 16+ schema with users, workspaces, workspace_members, sessions, api_tokens, workspace_settings, schedules, schedule_layers, rotation_members, schedule_overrides, escalation_policies, escalation_steps, services, ingest_sources, channels, incidents, incident_events, escalation_jobs, notification_deliveries, postmortem_action_items, ack_tokens, maintenance_windows, audit_events. Forward-only embedded migrations via golang-migrate.
- **Accounts and access:** local accounts with Argon2id (64 MiB, t=3, p=2); 7-day opaque `h6n_session` sessions stored as SHA-256 hashes (HttpOnly, SameSite=Lax, Secure in production or with an HTTPS base URL); logout; Origin-based CSRF guard on unsafe `/api/v1` and `/ack` requests; API tokens `h6n_...` (hashed at rest, shown once, 12-character prefix stored, revocable); roles `owner`/`admin`/`responder`/`viewer`; owner-only owner-role changes and owner-token creation; last-owner protection (`409 LAST_OWNER`); first-run bootstrap (`H6N_BOOTSTRAP_*`); password reset through `PATCH /api/v1/members/{memberId}` revoking the member's sessions in the workspace.
- **Audit:** `audit_events` written by management and incident actions, readable by admins/owners at `GET /api/v1/audit-events` (newest 100).
- **Schedules:** schedule CRUD; layers appended at `MAX(position)+1` with `anchor_at`, `period_days` 1 to 366, `handover_time`, ordered members; overrides as half-open UTC intervals with `409` on overlap; on-call resolution at any instant (overrides first, then layers by position) using a civil-date model with embedded tzdata.
- **Escalation and worker:** policies with up to 20 steps (`delay_seconds` 0 to 86400, targets `user` or `schedule`); due `escalation_jobs` claimed with `FOR UPDATE SKIP LOCKED` and fired one per transaction; successor scheduled at fire time plus its delay; live policy read at fire time with `escalation_skipped` events (`no_policy`, `step_missing`); schedule targets use the first on-call entry; missing targets resolve to `unassigned`; no repeat rounds (`round = 0`); pending jobs cancelled on acknowledge or resolve.
- **Delivery:** `notification_deliveries` with unique deterministic keys (`inc:<incident>:step:<n>:round:<r>:ch:<channel>`), 2-minute leases stored in `next_attempt_at`, `sending` rows reclaimed after lease expiry, at-least-once semantics, exponential retry backoff from 30 seconds doubling to a 10-minute cap, per-row `max_attempts` from `H6N_DELIVERY_MAX_ATTEMPTS` (default 5), `delivery_failed` timeline events, release of interrupted sends on graceful shutdown. Acknowledge and resolve cancel deliveries in `pending` or `sending` in the same transaction so cancelled leases are never reclaimed or sent. Before sending a claimed delivery, the worker re-checks incident status (`Store.IncidentStatus`); if the incident is not `open`, it marks the leased row `cancelled` with `last_error='incident no longer open'` and does not send (metric result `canceled`). A transient database error during the check leaves the lease to expire and retry. A message already accepted by an external provider before an acknowledgement can still arrive, and webhook payloads carry no server idempotency key or signature.
- **Ingest sources:** types `pagerduty`, `alertmanager`, `uptime_kuma`; 160-bit base32 keys shown once with prefix stored, hashed at rest, rotatable; endpoints `/v2/enqueue`, `/integrations/alertmanager/{key}`, `/integrations/uptime-kuma/{key}`; 256 KiB body limit; per-source token-bucket rate limit from `H6N_INGEST_RATE_PER_MINUTE` (default 120, 0 disables).
- **Ingest behavior:** PagerDuty Events API v2 compatible `trigger`/`acknowledge`/`resolve` with generated dedupe keys and severity defaults; Alertmanager v4 webhook mapping each alert, fingerprint or label-hash dedupe keys, up to 100 alerts per payload; Uptime Kuma webhook (`monitor.name`, `heartbeat.status`, severity `error` for down). Dedupe scope `(workspace, service, dedupe_key)`; repeated triggers merge and append `repeated`; a fixed 300-second flapping window absorbs triggers after resolution without reopening.
- **Notification channels:** `telegram` (Bot API `sendMessage` with inline URL button "Acknowledge / view incident"), `smtp` (STARTTLS/implicit TLS/none, optional AUTH PLAIN, comma-separated recipients, subject sanitization), `slack` (incoming webhook with text, code section block, URL button block), `discord` (incoming webhook `content`), `webhook` (JSON event payload including `ack_url`), and `log`. Channel secrets encrypted with AES-256-GCM; write-only; channel test endpoint returning `{ok, detail}`.
- **Suppression:** workspace quiet hours (`GET/PUT /api/v1/settings`) storing `error`/`warning`/`info` deliveries as `suppressed` with `last_error='suppressed: quiet_hours'` while `critical` delivers; workspace maintenance windows (`GET/POST /api/v1/maintenance-windows`, `DELETE /api/v1/maintenance-windows/{windowId}`) suppressing every delivery including `critical` while active; escalation steps still advance and record the suppression reason.
- **Acknowledge links:** 192-bit capability token per incident valid for 7 days, stored as SHA-256 hash plus AES-GCM encrypted copy; Go-rendered mobile-friendly HTML page `GET /ack/{token}` with Acknowledge (open incidents) and Resolve buttons posting to `POST /ack/{token}` (303 redirect); JSON `GET`/`POST /api/v1/ack/{token}` with `{"action":"ack"|"resolve"}`; 404 unknown, 410 expired/revoked, 409 `INCIDENT_RESOLVED` on ack after resolve; idempotent ack/resolve repeats; 60 requests/minute per IP on capability POSTs.
- **Incidents and postmortems:** incident list (open, acked, resolved ordering; filter; limit 1 to 200), detail with events, deliveries, raw payload, metrics, postmortem, and action items; timeline events `triggered`, `repeated`, `escalation`, `escalation_skipped`, `acknowledged`, `resolved`, `note`, `postmortem_updated`, `delivery_failed`; notes (1 to 4,000 characters); postmortem draft fields (10,000 characters each; the request body requires only `impact`, `root_cause`, `what_went_well`, and `what_went_wrong`, while `updated_at` is optional, server-set, and ignored if sent by a client); action items with title, owner, due date, done; MTTA/MTTR per incident and workspace summary (24-hour and 30-day windows).
- **Config export/apply:** `GET`/`PUT /api/v1/config` version 1 document for schedules (layers, overrides), escalation policies, services, and reference-only channels; strict JSON; create/update by name; layers and overrides inside listed schedules reconciled; channels ignored with a warning; counts and warnings returned.
- **Importers (`internal/importer`):** `h6n import oncall --url --api-token --workspace [--apply]` and `h6n import opsgenie --api-key [--region us|eu] --workspace [--apply]`; read-only `GET` requests; JSON report with `source`, `workspace`, `applied`, `matched_members`, `unmatched_emails`, `schedules`, `escalation_policies`, `conflicts`, `warnings`, `created_schedules`, `created_policies`; preview does not touch the database; `--apply` migrates, preserves same-name objects and reports conflicts; cross-host redirects and Opsgenie pagination links refused.
- **Frontend (`web/`):** Next.js 16.5.3 static export (`output: 'export'`, `trailingSlash: true`) with React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, ESLint 10, plain CSS, and inline SVG icons; no external fonts, CDNs, or UI/form/schema libraries. One client-rendered route `/` with React-state tabs Overview, Incidents, On-call, Escalation, Services, Channels, Settings (no deep links or hash history); controlled forms; no polling or auto-refresh; incident list is a single page of up to 100 items (the API supports up to 200); config export/apply with warnings; embedded via `embed.FS` (only `internal/webui/dist/.gitkeep` committed).
- **Operations:** `/healthz` (liveness), `/readyz` (PostgreSQL ping), `/metrics` with `h6n_http_requests_total`, `h6n_http_request_duration_seconds`, `h6n_incidents_triggered_total`, `h6n_notification_deliveries_total`, `h6n_escalation_steps_total`, plus Go/process collectors; structured JSON logs with `request_id`, path redaction, and panic recovery; security headers including CSP (`'unsafe-inline'` for scripts and styles required by the static export) and HSTS with an HTTPS base URL.
- **Build, CI, release:** multi-stage `Dockerfile` (Node 24 web build, Go build, distroless nonroot, `CMD ["serve"]`); `docker-compose.yml` (PostgreSQL 16 + h6n, no separate migrate step); `Makefile` (build, web-build, build-full, test, test-race, test-integration, lint, security, load-test, seed-demo, run, db-up/down); CI workflow (Go format/vet/golangci-lint/race unit/Postgres integration/build, web typecheck/build, Redocly OpenAPI lint, gitleaks/gosec/govulncheck); `make openapi-lint` (Redocly, 0 errors and 0 warnings; `redocly.yaml` disables only `operation-operationId`, `operation-4xx-response`, and `tag-description`); `make web-types` regenerating `web/lib/api-types.gen.ts` from the contract with openapi-typescript (generated file committed and typechecked); tag-triggered release workflow (GoReleaser archives + `checksums.txt`, GHCR image); `cmd/loadgen`; demo seed.
- **Documentation:** README, CONTRIBUTING, SECURITY, CODE_OF_CONDUCT, CHANGELOG, and `docs/` (positioning, PRD, SRS, ADRs 0001 to 0006, threat model, test strategy, operations guide, OnCall and Opsgenie migration guides, performance with measured ingest baseline, case-study plan).

### Security

- Argon2id password hashing; SHA-256 at-rest hashes for session, API, ingest, and acknowledge tokens; AES-256-GCM for channel secrets and encrypted acknowledge tokens with HKDF-SHA256 derivation (`info = "h6n channel secret encryption v1"`) when `H6N_SECRET_KEY` is unset.
- Production startup validation: `H6N_BASE_URL` must be `https://`, `H6N_SESSION_SECRET` at least 32 characters without `change-me`, `H6N_BOOTSTRAP_PASSWORD` at least 12 characters and without `change-me` when a bootstrap email is set, strict 32-byte `H6N_SECRET_KEY`.
- Explicit `workspace_id` scoping in every tenant query with application-level reference checks; PostgreSQL RLS intentionally not used.
- Rate limits on login (10/min/IP) and capability POSTs (60/min/IP), per-source ingest limit, request body limits, access-log redaction for `/ack`, `/api/v1/ack`, `/integrations/alertmanager`, and `/integrations/uptime-kuma` paths.

### Verification at this snapshot

- `go test ./...` and `go test -tags=integration ./...` pass (PostgreSQL 16). Integration coverage includes a lease followed by an acknowledgement: the leased delivery row becomes `cancelled` and no further escalation or delivery rows are created after the lease and step time pass.
- `make openapi-lint` passes with 0 errors and 0 warnings, and `web/lib/api-types.gen.ts` typechecks.
- `gosec`, `govulncheck`, and `gitleaks` clean at the time of writing. `gitleaks` was re-run clean after the first commit (`4fa7742`) and on the working tree after the delivery fixes; no secrets found.
- Frontend verified with a temporary Playwright harness against a mock API (harness kept outside the repository, not committed) and axe-core (WCAG 2.0/2.1/2.2 A + AA): all CRUD flows passed (login errors 401/429/500, logout, session expiry reset, overview quick actions, incident filters/drawer/notes/postmortem/action items, schedules/layers/overrides/on-call preview, escalation steps/rename/delete conflicts, services and ingest sources reveal/copy/rotate, channels create/edit/test/toggle/delete, quiet hours, members, tokens, config export/apply/warnings, empty-workspace onboarding); owner/responder/viewer role checks passed (write actions hidden, read-only notices shown, viewer and responder sessions made no admin endpoint calls); 360px mobile layout passed (no horizontal overflow, full-screen drawer sheet, controls at least 44px, channel dialog fits the viewport); axe-core reported 0 violations across login, all views, incident drawer, dialogs, and settings; focus trap/restore, background inert while dialogs are open, nested confirm-over-dialog, skip link, and reduced-motion handling were exercised. Built `web/out` measured about 972 KB total (JS chunks about 224 KB gzip total, CSS 10.5 KB gzip, `index.html` 6.3 KB). This harness is not a committed test suite or CI gate; the committed Playwright/axe suite and CI job remain pending (H6N-26).
- Manual browser smoke test on 2026-12-25: sign-in, Overview, incident detail, acknowledge via the ack page, and all navigation tabs.
- Measured ingest baseline on 2026-12-25 (Apple M1, 8 GB RAM, PostgreSQL 16.16 in Docker on the same host, worker idle): 1,205 to 1,417 rps for unique triggers (5,000 events, concurrency 20, three runs, 0 errors) and 651.9 rps for dedupe-heavy traffic (one incident, 4,999 `repeated` events, 0 errors). Details in `docs/performance.md` section 3. Everything else there is pending.

### Known limitations and gaps

- Delivery is at-least-once. Acknowledge and resolve cancel `pending` and `sending` deliveries, and the worker re-checks incident status before sending, but a request already accepted by an external provider before an acknowledgement can still arrive, and a crash after provider acceptance while the incident is still open re-sends the same row. Generic webhook payloads carry no HMAC signature or server idempotency key; receivers must tolerate duplicates.
- Escalation follows the live policy rather than a trigger-time snapshot; schedule targets page only the first on-call entry; there are no repeat rounds.
- `PUT /api/v1/config` is not transactional, counts upserts rather than diffs, prunes layers/overrides absent from listed schedules, ignores `channels` with a warning, and returns `400` for unresolved references. Import `--apply` is also not transactional.
- Importers only match existing workspace members, do not populate `unmatched_emails`, show conflicts only during `--apply`, sort rotation member emails alphabetically, approximate OnCall sub-day shifts to whole days with a warning, ignore Opsgenie rotation time restrictions without warning, ignore escalation rule conditions with a warning, do not import OnCall overrides, and read only the first 100 users/schedules/chains/policies from OnCall.
- No dashboard UI for maintenance windows, audit events, password reset, or importers. The dashboard is one route with React-state tabs: no deep links or hash history, no polling or auto-refresh, and a single-page incident list of up to 100 items.
- Handovers that fall in a DST gap or repeated hour depend on Go `time.Date` normalization and are not covered by tests.
- Foreign keys are single-column; tenant isolation relies on explicit predicates and application checks. Rate limits are per-process in memory. API tokens are not revoked by password reset or creator removal. Removed members can stay in rotation layers. Deleting a service deletes its incidents; deleting a channel removes its delivery history. Login timing can reveal whether an email exists. Bootstrap has no advisory lock.
- No committed Playwright/axe test suite and no CI browser job (the frontend was verified with a temporary harness outside the repository only; H6N-26); no crash/kill subprocess harness, no clean-host deployment dry run, no full route-by-route RBAC/tenant matrix, no Markdown link check in CI, no license inventory automation, no SBOM or artifact signing. CI does lint `api/openapi.yaml` with Redocly, but does not regenerate or diff `web/lib/api-types.gen.ts`.
- No user studies, pilots, case studies, or release tag. Not production-ready.

### Documentation

- Added the documentation set listed above, including the ADRs and the implementation notes in `docs/README.md`.

## [0.2.0] - Unreleased (beta, planned; no date)

Goal: close the gaps that would hurt real teams and validate with them.

### Planned

- Decide whether generic webhook payloads gain an idempotency key or signature; keep the residual in-flight-message race documented.
- Transactional `PUT /api/v1/config` with diff-based counters, or documented partial-apply behavior with an explicit contract; keep layer/override reconciliation predictable.
- Importer improvements: populate `unmatched_emails`, surface conflicts in preview (read-only DB check or documented preview limits), preserve rotation member order, report Opsgenie time restrictions, transactional apply, OnCall pagination, and hardening of escalation chain mapping.
- DST edge tests and an explicit handover rule for gap and repeated-hour times and skipped civil dates.
- Tenancy hardening decision: composite `(workspace_id, id)` foreign keys or RLS as defense in depth; route-by-route RBAC and cross-tenant matrices; CSRF tests for missing/mismatched Origin; log-redaction tests.
- Dashboard UI for maintenance windows, audit events, password reset, and URL-addressable incident views.
- Commit the Playwright + axe browser suite and run it in CI (H6N-26); crash/kill subprocess harness; expanded load scenarios for escalation skew, delivery throughput and retries, read load, crash recovery, and multiple workers.
- First tagged pre-release using the release workflow; clean-host Compose and binary dry run; backup/restore drill recorded.
- Alpha/beta onboarding interviews and the first case studies only for pilots that consent (see `docs/case-study.md`).

## [1.0.0] - Unreleased (stable, planned; no date)

Stable release for small teams, gated by the release criteria in `docs/prd.md`.

### Planned

- `api/openapi.yaml` version 1.0.0 and `ConfigDocument` version 1 declared stable with a documented compatibility policy; audit endpoints, ack routes, health, and metrics either in the contract or explicitly outside it.
- All `Must` requirements in `docs/srs.md` verified, including closed gaps listed above.
- Importers verified against representative Grafana OnCall and Opsgenie exports; cutover checklists validated in beta.
- Crash/kill harness green with zero lost escalations and zero duplicate step firings across repeated runs.
- Published performance results in `docs/performance.md` for ingest, escalation timing, delivery, read load, and crash recovery on documented hardware.
- Security review of auth, capability links, tenant isolation, and secret handling completed with residual risks accepted in `docs/threat-model.md`.
- Supported-versions policy in `SECURITY.md` in force for tagged releases.
- Not included: Terraform provider (deferred until the JSON config API is validated), and every non-goal in `docs/positioning.md` section 8.
