# h6n documentation

h6n is the Apache-2.0, Slack-optional on-call tool for small teams, with clean migration from Grafana OnCall and Opsgenie. It is a single Go binary backed by PostgreSQL 16+ that combines alert ingest, schedules, escalation, notifications, acknowledge links, incident timelines, and lightweight postmortem drafts.

**Status (2026-12-25):** the v0.1.0 scope is implemented in this repository. Go unit tests and PostgreSQL integration tests pass, and security scans (`gosec`, `govulncheck`, `gitleaks`) were clean at the time of writing. The frontend was verified with a temporary Playwright harness against a mock API (kept outside the repository, not committed): CRUD flows, owner/responder/viewer role checks, a 360px mobile layout, and axe-core WCAG 2.0/2.1/2.2 A + AA with 0 violations all passed. There is no committed Playwright/axe suite or CI browser job yet (H6N-26). There is no release tag, no real team has used h6n yet, and a deployment dry run on a clean external host has not been done. Ingest-only load numbers measured on one laptop and the built dashboard bundle sizes are in [performance.md](performance.md); everything else there is pending. h6n is not production-ready.

This documentation describes the implementation in the repository. Where the code and an earlier design document disagreed, the code wins and the difference is listed below under "Implementation notes and known gaps".

## Reading order

**New to h6n (10 minutes)**

1. [README.md](../README.md): what h6n is, quickstart, comparison with alternatives.
2. [positioning.md](positioning.md): problem, ideal customer, wedge, hypotheses and evidence.
3. [prd.md](prd.md): scope, personas, success targets, release criteria.
4. [operations.md](operations.md): install, configure channels, back up, upgrade.

**Evaluating h6n for your team**

1. [positioning.md](positioning.md) and the comparison table in [README.md](../README.md).
2. [prd.md](prd.md) and [performance.md](performance.md) (what was measured and what was not).
3. [migration-oncall.md](migration-oncall.md) or [migration-opsgenie.md](migration-opsgenie.md).
4. [operations.md](operations.md), especially SPOF and dead-man's switch guidance.

**Implementing, reviewing, or operating h6n**

1. [prd.md](prd.md) and [srs.md](srs.md).
2. Architecture decision records:
   - [ADR 0001: Stack and licensing](adr/0001-stack-and-licensing.md)
   - [ADR 0002: Schedules and time](adr/0002-schedules-and-time.md)
   - [ADR 0003: Delivery and escalation](adr/0003-delivery-and-escalation.md)
   - [ADR 0004: Auth and tenancy](adr/0004-auth-tenancy.md)
   - [ADR 0005: Frontend embedding](adr/0005-frontend-embedding.md)
   - [ADR 0006: Config document and importers](adr/0006-config-and-importers.md)
3. [threat-model.md](threat-model.md), [test-strategy.md](test-strategy.md), [`api/openapi.yaml`](../api/openapi.yaml), [`.env.example`](../.env.example).
4. "Implementation notes and known gaps" below before changing behavior.

**Contributing or reporting a vulnerability**

- [CONTRIBUTING.md](../CONTRIBUTING.md), [CODE_OF_CONDUCT.md](../CODE_OF_CONDUCT.md), [SECURITY.md](../SECURITY.md), [CHANGELOG.md](../CHANGELOG.md)

## Index

| Document | What it answers |
| --- | --- |
| [positioning.md](positioning.md) | Who h6n is for, what problem it solves, why these choices, which hypotheses are still unvalidated. |
| [prd.md](prd.md) | What is in v0.1 alpha, v0.2 beta, v1.0, for which personas, with which targets and release criteria. |
| [srs.md](srs.md) | Numbered requirements (SCH, ESC, ING, NOT, ACK, INC, SEC, OPS, UX, OSS) with acceptance criteria and verification method. |
| [adr/0001-stack-and-licensing.md](adr/0001-stack-and-licensing.md) | Go 1.27, Gin, pgx/v5, explicit SQL, PostgreSQL 16+, embedded Next.js static export, one process, Apache-2.0. |
| [adr/0002-schedules-and-time.md](adr/0002-schedules-and-time.md) | Civil-date rotation model, handover computation, DST behavior, overrides, limits. |
| [adr/0003-delivery-and-escalation.md](adr/0003-delivery-and-escalation.md) | `escalation_jobs` and `notification_deliveries`, `FOR UPDATE SKIP LOCKED`, leases, retries, cancellation, dedupe, suppression. |
| [adr/0004-auth-tenancy.md](adr/0004-auth-tenancy.md) | Argon2id, sessions, API tokens, CSRF Origin check, RBAC, explicit workspace scoping without RLS, secret encryption, bootstrap. |
| [adr/0005-frontend-embedding.md](adr/0005-frontend-embedding.md) | Next.js 16 static export in `internal/webui/dist`, serving rules, headers and CSP, the Go-rendered ack page. |
| [adr/0006-config-and-importers.md](adr/0006-config-and-importers.md) | `GET`/`PUT /api/v1/config` semantics, why importers are CLI-only, importer behavior and report shape. |
| [threat-model.md](threat-model.md) | Assets, trust boundaries, STRIDE, controls, residual risks, OWASP Top 10:2025 mapping, security test list. |
| [test-strategy.md](test-strategy.md) | What exists today (unit, Postgres integration, CI, temporary frontend verification) and what is still required (committed Playwright/axe suite, crash-kill harness, tenant matrices). |
| [operations.md](operations.md) | Install with Compose, binary, or Vercel + Railway + Neon, env vars, bootstrap, channels, ingest, monitoring, backup/restore, upgrade, HA, troubleshooting. |
| [migration-oncall.md](migration-oncall.md) | OnCall import behavior, what maps, what is skipped, preview/apply, cutover checklist. |
| [migration-opsgenie.md](migration-opsgenie.md) | Opsgenie import behavior, April 5, 2027 deadline, preview/apply, cutover checklist. |
| [performance.md](performance.md) | Measured 2026-12-25 ingest results with environment, and pending methodology for everything else. |
| [case-study.md](case-study.md) | Pilot plan and template. No pilots yet; placeholders only. |

Repository files: [README.md](../README.md), [CONTRIBUTING.md](../CONTRIBUTING.md), [SECURITY.md](../SECURITY.md), [CODE_OF_CONDUCT.md](../CODE_OF_CONDUCT.md), [CHANGELOG.md](../CHANGELOG.md), [LICENSE](../LICENSE).

## Documentation conventions

- **Code is the source of truth.** `api/openapi.yaml`, `migrations/0001_init.up.sql`, `.env.example`, `.env.development.example`, `.env.production.example`, and Go handlers define names and behavior. Docs use those names; when the contract is silent or differs, this page records it. CI lints the contract with Redocly (`make openapi-lint`; `redocly.yaml` disables only `operation-operationId`, `operation-4xx-response`, and `tag-description`), and `web/lib/api-types.gen.ts` is generated from it with openapi-typescript (`make web-types`).
- **Facts, decisions, hypotheses, and targets are labeled.** Success metrics in the PRD are targets, not results. Product hypotheses in positioning are unvalidated.
- **Measured numbers need a method and an environment.** Only [performance.md](performance.md) section 3 contains measured numbers, with the hardware and test setup recorded. Nothing else may claim numbers.
- **Evidence links** in [positioning.md](positioning.md) point to public sources reviewed during desk research in 2025-2026.

## Implementation notes and known gaps

These are places where the implementation is narrower, different, or has a known weakness relative to what an earlier draft of these docs assumed. They are written down so operators and contributors are not surprised. Items marked **gap** would need code changes to close.

| # | Topic | What the code does today |
| --- | --- | --- |
| 1 | Per-user notification routing (**gap/design limit**) | Channels are workspace-level. Every fired escalation step fans out one delivery per enabled channel. A step targeting a `user` names that user; a step targeting a `schedule` pages only the first entry from `GET /oncall` resolution (active override first, then layers by position). Other on-call entries are reported by the API but not paged separately. |
| 2 | Delivery after acknowledge/resolve (resolved) | Ack and resolve cancel `pending` jobs and deliveries with `status IN ('pending','sending')` in the same transaction, so a cancelled lease is never reclaimed or sent. Before sending a claimed delivery, the worker re-checks incident status with `Store.IncidentStatus`; if the incident is not `open` it marks the leased row `cancelled` (`last_error = 'incident no longer open'`) and does not send. A transient database error during that check leaves the lease to expire and be retried. A message already accepted by an external provider before the ack commits can still arrive (at-least-once), and generic webhook payloads still carry no server idempotency key or HMAC signature. |
| 3 | Duplicate notifications | Delivery is at-least-once. A crash or lease expiry after a claim can re-send the same delivery row. Generic webhook payloads carry no idempotency key or HMAC signature. |
| 4 | Config apply semantics (**gap**) | `PUT /api/v1/config` is a sequence of store calls, not one transaction, so a `400` or database error partway through can leave earlier objects written. Counters count upserts, not diffs (re-applying increments `updated` for layers, policies, and services). Layers and overrides inside listed schedules are reconciled: ones absent from the document are deleted. Schedules, policies, and services are never deleted. `channels` are export-only and ignored on `PUT` with a warning. Unknown emails, schedule targets, or policy names return `400` rather than warnings. |
| 5 | Escalation follows the live policy (**gap vs snapshot idea**) | Steps are read from the policy when the job fires. Removing a step makes the pending job record `escalation_skipped` (`step_missing`); edits to later steps change their delays. The next job's `run_at` is fire time plus the successor's `delay_seconds`. `round` is always `0`; there are no repeats. |
| 6 | Audit log | `GET /api/v1/audit-events` (admin/owner, newest 100) exists and most management and incident actions write `audit_events`, but it is not in `api/openapi.yaml`, has no dashboard UI, and is not an exportable compliance log. |
| 7 | Maintenance windows | Backend, OpenAPI, and integration tests exist: `GET/POST /api/v1/maintenance-windows`, `DELETE /api/v1/maintenance-windows/{windowId}`. Windows are workspace-wide (no service scope) and suppress all outbound notifications, including `critical`, while active. There is no dashboard UI for them in v0.1. |
| 8 | Quiet hours | During quiet hours `error`, `warning`, and `info` deliveries are stored with `status='suppressed'`, `attempts=0`, `last_error='suppressed: quiet_hours'`; `critical` still delivers. `start == end` is accepted and means quiet hours are never active. Maintenance windows take precedence over quiet hours. |
| 9 | Flapping window | Fixed at 300 seconds (`store.FlapWindowSeconds`), not configurable. A trigger for the same workspace, service, and `dedupe_key` within 300 seconds after a resolution updates `last_seen_at` and adds a `repeated` event with `absorbed: true`; it does not reopen or re-escalate. |
| 10 | Password reset | `PATCH /api/v1/members/{memberId}` accepts optional `role` and/or `password` (12 to 200 characters). A password change revokes that user's sessions in the calling workspace. It does not revoke API tokens. The dashboard supports role change and member removal, not password reset; use the API. A user's password hash is global across workspaces. |
| 11 | Dashboard shape | Next.js 16.5.3 static export with React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, ESLint 10, plain CSS, and inline SVG icons (no external fonts or CDNs). One client-rendered route `/` with React-state tabs: Overview, Incidents, On-call, Escalation, Services, Channels, Settings. No deep links or hash history, no polling or auto-refresh; the incident list is a single page of up to 100 items (the API allows up to 200). Settings covers quiet hours, members, API tokens, and config export/apply. There is no UI for maintenance windows, audit events, password reset, or importers. The acknowledge page is Go-rendered HTML at `/ack/{token}` and offers Acknowledge and Resolve. |
| 12 | DST edge cases (**gap**) | Handover instants use Go's `time.Date` normalization: a nonexistent local time shifts forward by the gap (02:30 becomes 03:30 in Europe/Berlin) and an ambiguous time resolves to the later occurrence (02:30 CET, not 02:30 CEST). Tests cover 09:00 handovers across DST; nonexistent or ambiguous handover times and skipped civil dates are untested. |
| 13 | Importers (**gaps**) | Existing workspace members only; new users are never created. Preview does not read the database, so conflicts appear only in `--apply` output. `--apply` is not one transaction. Rotation member emails are deduplicated and sorted alphabetically, so source member order is not preserved. OnCall shifts with sub-day durations are approximated to whole days with a warning; OnCall overrides are not imported. For Opsgenie escalations each rule's own delay becomes that step's `delay_seconds`; rule conditions are ignored with a warning; rotation time restrictions are ignored without a warning. Policies whose steps cannot be mapped are still created with the remaining steps (possibly zero). `unmatched_emails` is currently always empty; unmatched users are listed in `warnings`. |
| 14 | Tenant constraints (**gap**) | Tenant isolation uses explicit `workspace_id` predicates and application-level membership checks. Foreign keys are single-column (no composite `(workspace_id, id)` constraints). RLS is not used. |
| 15 | API tokens | Workspace-scoped bearer credentials independent of the creator's membership. `created_by` is informational. Removing a member or resetting a password does not revoke tokens. Owner tokens can only be created by an owner. |
| 16 | Deletion cascades | Deleting a service deletes its incidents (events, deliveries, postmortems, action items, jobs). Deleting a channel removes its delivery rows from incident history. Deleting a schedule referenced by a step returns `409`; deleting a policy used by a service returns `409`. There is no incident or workspace delete endpoint. |
| 17 | Bootstrap | Creates the workspace and owner only when `users` is empty and both `H6N_BOOTSTRAP_EMAIL` and `H6N_BOOTSTRAP_PASSWORD` are set. Runs on every `h6n serve` start. There is no advisory lock; two processes racing on an empty database can collide on the unique email or slug and one fails to start. |
| 18 | Metrics | `h6n_http_requests_total`, `h6n_http_request_duration_seconds`, `h6n_incidents_triggered_total`, `h6n_notification_deliveries_total`, `h6n_escalation_steps_total`, plus Go and process collectors. No queue-depth or overdue-job gauge and no delivery latency histogram. |
| 19 | Capability links | JSON: `GET`/`POST /api/v1/ack/{token}`. HTML: `GET`/`POST /ack/{token}` (form `action=ack\|resolve`, 303 redirect on success). Unknown token `404`; expired or revoked (7 days after trigger) `410`; ack on resolved incident `409 INCIDENT_RESOLVED`; ack on already-acked and resolve on already-resolved are idempotent `200`. A resolved but unexpired token returns `200` with `"expired": false` and incident status `resolved`. |
| 20 | Sessions | Fixed 7-day lifetime, no idle timeout, no rotation. Cookie `Secure` is set when `H6N_ENV=production` or `H6N_BASE_URL` starts with `https://`; the logout cookie clear checks only `H6N_ENV=production`. |
| 21 | Browser tests (**pending CI gate, H6N-26**) | No committed Playwright/axe suite and no CI browser job. The frontend was verified with a temporary Playwright harness against a mock API (kept outside the repository, not committed): all CRUD flows passed; owner/responder/viewer role checks passed (write actions hidden, read-only notices shown, viewer and responder sessions made no admin endpoint calls); 360px mobile passed (no horizontal overflow, full-screen drawer sheet, controls at least 44px, channel dialog fits); axe-core WCAG 2.0/2.1/2.2 A + AA reported 0 violations across login, all views, incident drawer, dialogs, and settings; focus trap/restore, background inert during dialogs, nested confirm-over-drawer, skip link, and reduced-motion handling worked. A manual browser smoke test passed on 2026-12-25. Because the harness is not committed, the Playwright/axe suite and CI job remain pending (H6N-26); the ack page is still checked manually. |
| 22 | Ingest status codes and dedupe scope | PagerDuty-compatible `/v2/enqueue`: unknown or rotated `routing_key` returns `400 INVALID_ROUTING_KEY`; malformed events return `400 VALIDATION`; oversized body `413`; rate limit `429` with `Retry-After: 60`. Alertmanager and Uptime Kuma return `404` for unknown keys. Dedupe scope is `(workspace_id, service_id, dedupe_key)`; ingest ack/resolve look up by workspace, service, and dedupe key, not by source ID. |
