# Test strategy

This document describes the tests that exist today, the CI gates that run them, and what must still be added before v0.2 and v1.0. It distinguishes clearly between automated coverage, one-off external verification (the temporary frontend Playwright/axe harness, which is not committed), and manual verification.

## 1. Principles

- **Test against real PostgreSQL 16.** Unit tests cover pure logic; integration tests use a real database, migrations, HTTP router, store, and worker. No mocked database.
- **Time is injected.** Integration tests use `clock.Fixed`; schedule, quiet hours, escalation delays, leases, dedupe, and summary windows are exercised by moving the clock, not by sleeping.
- **No network egress in tests.** Telegram, Slack, Discord, generic webhooks, OnCall, and Opsgenie are replaced by local `httptest` servers.
- **Synthetic data only.** Fixtures use `example.test` and `example.com` addresses and runtime-generated tokens.
- **Honest status.** A requirement without an automated test is listed as manual or pending, not as covered.

## 2. What exists today (2026-12-25)

| Suite | Location | Command | Coverage |
| --- | --- | --- | --- |
| Schedule unit tests | `internal/schedule/schedule_test.go` | `go test ./internal/schedule` | Handover validation; weekly Europe/Berlin rotation anchored 2026-03-23 09:00 across the 2026-03-29 DST transition; timezone-independent instants (New York vs Tokyo representation); override precedence, half-open override end, layer ordering by position; 250 randomized cases across UTC, Europe/Berlin, America/New_York, Asia/Jakarta, Australia/Sydney |
| Crypto unit tests | `internal/secure/secure_test.go` | `go test ./internal/secure` | Argon2id hash/verify and short-password rejection; token generation and API/inject key formats; SecretBox round-trip, tamper and wrong-key detection |
| Notify unit tests | `internal/notify/notify_test.go` | `go test ./internal/notify` | Message text contains the ack link; webhook JSON fields; Telegram inline URL button; channel validation errors; HTTP failure errors do not leak secrets |
| Importer unit tests | `internal/importer/importer_test.go` | `go test ./internal/importer` | OnCall and Opsgenie planning against fake HTTP servers; bad token handling; cross-host Opsgenie pagination is refused |
| API integration tests | `internal/api/integration_test.go` (`//go:build integration`) | `TEST_DATABASE_URL=... go test -tags=integration -count=1 ./...` | See section 3 |
| Temporary frontend Playwright + axe harness (not committed, outside the repository) | kept outside `web/`; run against a mock API | one-off verification, not a repository command | All CRUD flows passed (login errors 401/429/500, logout, session expiry reset, overview quick actions, incident filters/drawer/notes/postmortem/action items, schedules/layers/overrides/on-call preview, escalation steps/rename/delete conflicts, services and ingest sources reveal/copy/rotate, channels create/edit/test/toggle/delete, quiet hours, members, tokens, config export/apply/warnings, empty-workspace onboarding). Role checks passed for owner, responder, and viewer (write actions hidden, read-only notices shown, viewer/responder sessions made no admin endpoint calls). 360px mobile passed (no horizontal overflow on any view, full-screen drawer sheet, controls at least 44px, channel dialog fits viewport). axe-core (WCAG 2.0/2.1/2.2 A + AA) reported 0 violations across login, all views, incident drawer, dialogs, and settings; skip link, reduced-motion handling, focus trap/restore, nested confirm-over-drawer, and background inert while dialogs are open were exercised. Built `web/out` measured about 972 KB total (JS chunks about 224 KB gzip total, CSS 10.5 KB gzip, `index.html` 6.3 KB). **Not a committed suite or CI gate (H6N-26).** |
| Manual browser smoke | recorded 2026-12-25 | manual | Sign-in, Overview, incident detail, acknowledge via the ack page, all navigation tabs |

The integration `TestMain` requires `TEST_DATABASE_URL`; if it is unset the package prints a skip message and exits `0` (the Makefile target and CI both require the variable). It drops and recreates the `public` schema, applies the embedded migrations, and each test creates an isolated workspace with a random suffix, an `httptest.Server` with a fixed clock, and a cookie-jar client.

There are no committed frontend test files and no CI Playwright or axe job. The temporary harness above ran against a mock API, not the Go server, so it does not cover the embedded production build, real session cookies/Origin checks, the Go-rendered ack page, or CSP headers; those remain for the committed suite (H6N-26).

## 3. Integration test coverage

`internal/api/integration_test.go` contains eight tests:

| Test | What it exercises |
| --- | --- |
| `TestAuthRBACAndTenantIsolation` | Login, session cookie, roles (viewer/responder/admin/owner boundaries), owner-only owner changes, last-owner protection, API tokens, cross-workspace reads/writes |
| `TestIncidentLifecycleAndWorker` | Trigger, dedupe, ack, resolve, timeline, worker processing, summary |
| `TestPostmortemActionItemsMetricsAndAckLink` | Postmortem upsert, action items, notes, MTTA/MTTR, capability link lookup/ack |
| `TestIngestMappings` | PagerDuty, Alertmanager, and Uptime Kuma payload mapping and error cases |
| `TestWorkerCrashRaceAndSuppression` | Two concurrent `ProcessNextEscalation` calls produce one escalation and one delivery; lease blocks a second claim and reclaims after 2 minutes with `attempts=2`; quiet-hours suppression for `warning` vs `critical`; maintenance window suppresses `critical` |
| `TestWorkerEndToEndWebhookDeliveryAndAckLink` | Trigger -> worker -> local webhook receiver -> incident detail; acknowledge through the capability link |
| `TestConfigExportApply` | Config export, apply, re-apply, reference validation errors |
| `TestAckCancelsPendingEscalationAndSecretsEncrypted` | Ack cancels a pending second step; leases a delivery, acks the incident, asserts the leased row becomes `cancelled`, and confirms no further escalation or delivery rows are created after the lease/step time passes; channel secret is encrypted at rest |

These tests run in CI against a `postgres:16-alpine` service with `TEST_DATABASE_URL` set, using `-race`.

## 4. CI gates (`.github/workflows/ci.yml`, `release.yml`)

| Job | Steps | Blocking |
| --- | --- | --- |
| Go | `gofmt -l .` check (excluding `web/`), `go vet ./...`, `golangci-lint` v2.15.0, `go test -race ./...`, `go test -tags=integration -count=1 ./...` with PostgreSQL 16, `go build -trimpath -o bin/h6n ./cmd/h6n` | Yes |
| Web | Node 24, pnpm 10, `pnpm install --frozen-lockfile`, `pnpm exec tsc --noEmit`, `pnpm build`, `test -f out/index.html`, `pnpm --package=@redocly/cli dlx redocly lint api/openapi.yaml` | Yes |
| Security | `gitleaks` action, `gosec -quiet ./...`, `govulncheck ./...` | Yes |

Release workflow (`on: push: tags: v*`): builds the web export, runs GoReleaser (Linux/Darwin, amd64/arm64 tar.gz, `checksums.txt`, GitHub release with prerelease auto), and builds/pushes `ghcr.io/hiljaker/h6n:<tag>` and `:latest`. No tag has been pushed yet.

OpenAPI tooling: the lint step runs in the CI web job and is wrapped by `make openapi-lint`; `redocly.yaml` extends `recommended` and disables only `operation-operationId`, `operation-4xx-response`, and `tag-description`. The lint passes with 0 errors and 0 warnings. `make web-types` regenerates `web/lib/api-types.gen.ts` from `api/openapi.yaml` with openapi-typescript; the generated file is in the repository and typechecks as part of `tsc --noEmit`. CI does not regenerate or diff the types file, so run `make web-types` when the contract changes.

Not in CI today: Playwright/axe (a temporary harness outside the repository verified the UI and axe-core with 0 violations, but it is not committed; H6N-26), Markdown link checks, dependency license inventory, SBOM/artifact signing, load tests, and the crash/kill harness. These are required additions, not existing gates.

## 5. Required additions

### 5.1 Schedule and DST properties (`SCH-04`, gap 12)

- Table tests for handovers inside a spring-forward gap and a fall-back repeated hour, at midnight transitions (`America/Santiago`), and across a skipped civil date (`Pacific/Apia` 2011-12-30), pinning the behavior described in ADR 0002 or the replacement rule chosen in v0.2.
- Property test: exactly one member per layer; membership changes only at the computed handover; period boundaries at `handover(day0 + n*period_days)`; two anchors on the same local date resolve identically.

### 5.2 Notification and delivery

- Retry and final failure: fake provider returning 500 for all attempts; assert backoff instants (30s, 60s, 120s, 240s), `attempts`, final `status='failed'`, and one `delivery_failed` event.
- Permanent-error behavior (current code retries everything): test that documents current behavior; if v0.2 adds fail-fast classification, test that instead.
- Suppression boundaries: quiet hours across midnight, `start == end` never active, DST times in the quiet-hours zone, maintenance window start inclusive and end exclusive.
- **Leased delivery after ack** (resolved; covered by `TestAckCancelsPendingEscalationAndSecretsEncrypted`): lease a delivery, ack the incident, assert the leased row becomes `cancelled`, advance the clock past the lease and step time, and confirm no further escalation or delivery rows are created. The worker's pre-send status check independently cancels a claimed row when the incident is not `open` (`incident no longer open`). Still worth adding: a test that a transient database error in that status check leaves the lease to expire and retry, and a test for a send already in flight when an ack commits (the provider may still accept it).
- Generic webhook payload contract: exact JSON fields, no channel secret, URL host only in error messages, and no server idempotency key or signature (receivers must tolerate duplicates).

### 5.3 Crash, kill, and race harness (`ESC-03`, `OPS-05`)

The current tests simulate a crash by leaving a row in `sending` and advancing the clock. A real harness is still needed:

- Run a worker subprocess, pause it at named points (after job claim/before commit, after firing commit/before delivery claim, after delivery claim/before send, after fake provider accepts/before recording `sent`, during ack), send `SIGKILL`, restart, and assert: every non-acked step eventually fired exactly once (`UNIQUE (incident_id, step_position, round)` and one `escalation` event); at least one delivery attempt for every step/channel; a crash after send while the incident is still open produces a second attempt on the same row (duplicate, not lost); an ack committed before the kill leaves no `pending` or `sending` rows (they are `cancelled` and never reclaimed).
- Concurrency: N parallel acks (link, API, ingest) produce one transition and one event; ack vs resolve; graceful shutdown releases an in-flight send without counting an attempt.
- Run the reduced matrix on every PR and repeated randomized kills nightly once a CI job exists.

### 5.4 RBAC and tenant matrices (`SEC-05`, `SEC-06`)

- Enumerate every registered Gin route and require an explicit authentication mode and minimum role; fail when a route is not in the matrix.
- For every `/api/v1` route, test all four roles plus unauthenticated, both session and bearer, asserting the exact status.
- For every route with an ID, test a second workspace's ID and assert `404` with the other workspace unchanged. Do the same for state-changing reference fields (member IDs, step targets, service policies, config references).
- Add cross-workspace tests for audit events, maintenance windows, API tokens, ack tokens, and ingest keys.

### 5.5 Browser tests: Playwright and axe (committed suite pending, H6N-26)

No Playwright or axe test files are committed and CI has no browser job. A temporary Playwright harness against a mock API (kept outside the repository) verified the following on the frontend; the results are evidence that the UI works, not a substitute for a committed gate:

- **CRUD flows:** login errors (401/429/500), logout, session expiry reset; overview quick actions; incident filters, drawer, notes, postmortem, action items; schedules, layers, overrides, on-call preview; escalation steps, rename, delete conflicts; services and ingest sources reveal/copy/rotate; channels create/edit/test/toggle/delete; quiet hours; members; tokens; config export/apply/warnings; empty-workspace onboarding.
- **Roles:** owner, responder, and viewer checks passed; write actions are hidden, read-only notices are shown, and viewer/responder sessions made no admin endpoint calls.
- **Mobile (360px):** no horizontal overflow on any view, the incident drawer is a full-screen sheet, controls are at least 44px, and the channel dialog fits the viewport.
- **Accessibility:** axe-core (WCAG 2.0/2.1/2.2 A + AA) reported 0 violations across login, all views, incident drawer, dialogs, and settings; skip link, reduced-motion handling, focus trap/restore, nested confirm-over-drawer, and background inert while dialogs are open were exercised.
- **Bundle (built `web/out`):** about 972 KB total; JS chunks about 224 KB gzip total; CSS 10.5 KB gzip; `index.html` 6.3 KB. Stack: Next.js 16.5.3, React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, ESLint 10, plain CSS, inline SVG; no external fonts or CDNs.

Limits of that verification: it ran against a mock API, not the Go server; it did not cover the embedded production build, real session cookies and Origin checks, the Go-rendered ack page, CSP headers, or cross-browser behavior. The committed suite (H6N-26) should:

- live in the repository (for example `web/` Playwright tests) and run in CI against the production build (Go binary with embedded `web/out` from `make web-build`, production CSP headers, fake providers) at `http://127.0.0.1:<port>`;
- cover the flows above end to end through the real API, plus triggering via `/v2/enqueue`, acknowledge from `/ack/{token}` in a logged-out 320px mobile context, resolved/expired/unknown ack pages, role-based hiding enforced alongside API RBAC, and error/empty states;
- run `@axe-core/playwright` on the login view, all dashboard views, the incident drawer, dialogs, settings, and the Go-rendered ack page, with serious/critical violations failing the job;
- assert that all network requests are same-origin and that web storage contains no tokens.

Until then, accessibility and mobile behavior outside the temporary harness rest on the manual smoke test (2026-12-25) and the ack page CSS (52px buttons, 600px max-width mobile layout).

### 5.6 Load tests

`cmd/loadgen` and `make load-test` exist and are documented in [performance.md](performance.md). They currently exercise only PagerDuty-compatible `trigger` traffic (unique keys or `-same-dedupe`). Still needed: scenarios for escalation timing skew, delivery throughput and failure modes against fake channels, read API load, crash recovery timing, and multi-worker scaling. Any extension must preserve the existing JSON output fields or add new ones without breaking recorded commands.

### 5.7 Config, importers, and operations

- Config: partial-write behavior on `400`/`409` partway through, counter semantics on re-apply, layer/override pruning, channel-ignored warning, duplicate names.
- Importers: CLI-level tests for preview (no DB connection) and `--apply` (migrations, workspace lookup, creates, conflicts on second run, warnings), report JSON shape, exit codes, redirects and region pinning.
- Startup validation: table tests for every env boundary in `internal/config` (production https base URL, session secret length and `change-me`, bootstrap password rules, HKDF key size, worker interval, max attempts, ingest rate, log level, PORT).
- Headers and redaction: assert security headers and CSP on HTML/API/ack responses; capture logs during a full flow and assert no ack token, ingest key, session token, or channel secret appears.
- Backup/restore drill: document the result in the release checklist.

## 6. Coverage notes

- Coverage is collected with `go test -covermode=atomic -coverprofile=coverage.out ./...`; `coverage.out` and `coverage.html` are ignored and not committed.
- There is no global percentage threshold. Priority areas for branch coverage: schedule resolution, delivery state machine and leases, auth/session/token rejection paths, tenant-scoped handlers, config apply, importers.
- Frontend coverage is scenario-based through Playwright once a committed suite exists; there are no committed frontend test files and no frontend unit test suite today. The temporary external harness exercised the flows and axe checks listed in section 5.5 against a mock API only.
- New behavior needs tests; bug fixes need a regression test that fails without the fix.

## 7. Manual and drill checks per release

- Clean-host install following [operations.md](operations.md) for Compose and binary; record time and friction.
- Backup and restore drill with a pending escalation, verifying channel secrets still decrypt and jobs resume.
- Upgrade from the previous tag (once a second schema version exists).
- Real-provider smoke with disposable endpoints: channel test, trigger, acknowledge via the real Telegram/Slack/Discord/email message, resolve. Never use production channels for tests.
- Dead-man's switch check: stop h6n and confirm the external monitor alerts through an independent path.
