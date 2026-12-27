# h6n

**h6n is the Apache-2.0, Slack-optional on-call tool for small teams, with clean migration from Grafana OnCall and Opsgenie.**

One Go binary. One PostgreSQL database. Schedules, escalation, Telegram and email notifications, tap-to-acknowledge links, incident timelines, and lightweight postmortems. No Slack app, no OAuth flow, no message broker, no per-seat pricing.

> **Project status (2026-12-25): implementation snapshot, pre-release.** The v0.1.0 scope is implemented in this repository. Go unit tests and PostgreSQL integration tests pass, and `gosec`, `govulncheck`, and `gitleaks` were clean at the time of writing. The dashboard was verified with a temporary Playwright harness against a mock API (kept outside the repository, not committed): CRUD flows, role checks for owner/responder/viewer, a 360px mobile layout, and axe-core WCAG 2.0/2.1/2.2 A + AA with 0 violations all passed. There is no committed Playwright/axe test suite or CI browser job yet. There is no release tag, no real team has used h6n yet, a clean-host deployment dry run is still pending, and only ingest throughput has been measured (on one laptop). h6n is not production-ready. Details and known gaps: [docs/README.md](docs/README.md).

## What it is

h6n sits between your monitoring and your team.

- Monitoring sends alerts to h6n: a PagerDuty Events API v2 compatible `POST /v2/enqueue`, a Prometheus Alertmanager v4 webhook, or an Uptime Kuma webhook.
- h6n opens or dedupes an incident and works through the service's escalation policy: steps with delays, targeting a person or a schedule.
- Notifications go to the channels you configure: Telegram, SMTP email, Slack or Discord incoming webhooks, a generic webhook, or a development `log` channel.
- Whoever is on call acknowledges from the notification: a Telegram inline URL button, a Slack URL button, or a link to a mobile-friendly page that needs no account. The same page also offers Resolve.
- Resolving closes the incident and keeps the timeline. A short postmortem draft and action items live next to it, and MTTA and MTTR come from the same data.

## Who it is for

- Developer teams of 2 to 20 people who already run PostgreSQL and prefer to self-host.
- Teams leaving Opsgenie (access ends April 5, 2027) or Grafana OnCall OSS (archived March 24, 2026).
- Teams that page through Telegram, email, Slack, Discord, or a webhook and do not want to install a chat bot or OAuth app.
- Teams that need Apache-2.0 terms, not AGPL or Elastic License 2.0.

**Not for (v1):** teams that need SMS, voice calls, or native mobile push as a primary paging path; enterprises needing SSO, SCIM, audit exports, or vendor SLAs; teams wanting a hosted service or a status page; or Slack-first incident suites with bots and AI summaries. Full list: [docs/positioning.md](docs/positioning.md#8-non-goals-for-v1).

## Quickstart

Prerequisites: Docker with Compose, and a terminal.

```bash
cp .env.example .env && docker compose up --build
```

Compose builds the web dashboard and the Go binary, starts PostgreSQL 16, and runs `h6n serve`, which applies embedded migrations on startup. With the unchanged `.env.example` values the instance runs in development mode at <http://localhost:8080> with workspace `default` and login `owner@example.test` / `change-me-now` (created by first-run bootstrap). The host port is `${H6N_HTTP_PORT:-8080}`; if you change it, update `H6N_BASE_URL` too.

Before anything beyond localhost, edit `.env`:

```bash
openssl rand -hex 32      # H6N_SESSION_SECRET (32+ chars, no "change-me")
openssl rand -base64 32   # H6N_SECRET_KEY (dedicated encryption key for channel secrets)
```

Set `H6N_BOOTSTRAP_EMAIL`, a 12+ character `H6N_BOOTSTRAP_PASSWORD` without `change-me`, `H6N_WORKSPACE_NAME`, and `H6N_WORKSPACE_SLUG`. For real use set `H6N_ENV=production`, `H6N_BASE_URL` to your HTTPS origin, and put a TLS-terminating reverse proxy in front. Production refuses to start with an `http://` base URL, a placeholder session secret, or a placeholder bootstrap password. Remove the `H6N_BOOTSTRAP_*` variables after first sign-in.

Building without Docker: `make build-full` (runs `make web-build` with pnpm, then `go build`), then `bin/h6n serve`. A binary built without the web export serves the API and ack page but no dashboard. `DATABASE_URL=... bin/h6n seed --demo` creates a populated demo workspace for local evaluation. For deployment on Neon (PostgreSQL), Railway (h6n), and Vercel (dashboard), start from `.env.development.example` / `.env.production.example` and follow [docs/operations.md](docs/operations.md) section 3.8. Full instructions, env vars, systemd, and proxy setup: [docs/operations.md](docs/operations.md).

### What you get in 5 minutes

1. Sign in. Open **Channels**, add a channel, and run its test. Telegram is the shortest Slack-free path: bot token from `@BotFather`, the bot added to your on-call group, the group `chat_id`.
2. Open **On-call**, create a schedule, add a rotation layer (`anchor_at`, `period_days`, `handover_time`, ordered members), and preview who is on call now or at a chosen time. Add an override.
3. Open **Escalation** and create a policy (for example step 0 at 0 seconds to the schedule, step 1 at 600 seconds to a person). Open **Services**, create a service bound to that policy, and add a PagerDuty-compatible ingest source. The key and endpoint are shown once.
4. Send a test alert:

```bash
curl -sS -X POST http://localhost:8080/v2/enqueue \
  -H 'Content-Type: application/json' \
  -d '{"routing_key":"<ingest key>","event_action":"trigger","dedup_key":"hello-h6n","payload":{"summary":"Test alert","source":"curl","severity":"critical"}}'
```

5. Your channel gets a notification with the acknowledge link. Open it on a phone, tap Acknowledge, and watch the incident become acknowledged and pending steps cancel in the dashboard. Resolve the incident, fill in the postmortem draft, and add an action item.

## Features

- **Schedules:** rotation layers (`anchor_at`, `period_days`, `handover_time`, ordered members), overrides and swaps, IANA timezones, civil-date resolution across DST, on-call lookup at any instant.
- **Escalation:** up to 20 steps per policy, delays from 0 to 86,400 seconds, `user` or `schedule` targets. The step reads the current policy when it fires; the next step is scheduled from the actual fire time. No repeat rounds in v0.1.
- **Durability:** `escalation_jobs` and `notification_deliveries` in PostgreSQL, claimed with `FOR UPDATE SKIP LOCKED`. An injectable clock, escalation steps that fire once, and at-least-once delivery with unique deterministic keys, 2-minute leases, and exponential retries (30s doubling, capped at 10 minutes, up to `H6N_DELIVERY_MAX_ATTEMPTS`). A worker crash or restart does not lose pending escalations. Acknowledge and resolve cancel pending jobs and deliveries that are pending or leased, and the worker re-checks incident status immediately before sending so a closed incident is not paged.
- **Ingest:** PagerDuty Events API v2 compatible `POST /v2/enqueue` (`trigger`, `acknowledge`, `resolve`), Prometheus Alertmanager v4 webhook, Uptime Kuma webhook. Per-source keys (hashed at rest, shown once, rotatable), 300-second dedupe/flap window, per-source rate limit (default 120/min), raw payload kept on the incident.
- **Notifications:** Telegram (inline URL acknowledge button), SMTP email, Slack incoming webhook (URL button in a block), Discord incoming webhook, generic webhook, and a `log` channel. Channel secrets are encrypted with AES-256-GCM; every channel can be tested from the dashboard or API.
- **Acknowledge:** a 7-day capability link to a mobile-friendly, server-rendered `/ack/{token}` page with Acknowledge and Resolve. No login and no Slack app. JSON equivalents: `GET`/`POST /api/v1/ack/{token}`.
- **Incidents and postmortems:** timeline events, notes, delivery attempts with errors, MTTA/MTTR summary, postmortem draft fields (impact, root cause, what went well, what went wrong), and action items with owner, due date, and done state.
- **Suppression:** workspace quiet hours in their own timezone suppress `error`, `warning`, and `info` notifications while `critical` still delivers. Maintenance windows (`/api/v1/maintenance-windows`, API only in v0.1) suppress every notification workspace-wide while active.
- **Access and audit:** local accounts with Argon2id, a 7-day `h6n_session` cookie (opaque, hashed at rest, HttpOnly, SameSite=Lax, Secure in production or with an HTTPS base URL), Origin-based CSRF checks, `h6n_...` API tokens hashed at rest and shown once, roles `owner` / `admin` / `responder` / `viewer`, password reset through `PATCH /api/v1/members/{memberId}`, and an audit log readable by admins at `GET /api/v1/audit-events`. Workspace isolation is explicit in every query; PostgreSQL RLS is deliberately not used.
- **Config and migration:** `GET`/`PUT /api/v1/config` exports and applies a JSON document of schedules, escalation policies, and services by name (no secrets; channels are export-only). `h6n import oncall` and `h6n import opsgenie` read the source with read-only credentials, print a JSON report by default, and write only with `--apply`. IaC-ready; not a Terraform provider.
- **Dashboard:** Next.js 16.5.3 static export with React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, plain CSS, and inline SVG icons. No external fonts, CDNs, or runtime assets. One route `/` with React-state tabs (no deep links or hash history), no polling or auto-refresh, and a single-page incident list of up to 100 items.
- **Operations:** single binary, embedded Next.js 16 dashboard, `h6n serve` / `h6n migrate` / `h6n seed --demo` / `h6n version`, `/healthz`, `/readyz`, Prometheus `/metrics`, Dockerfile, Compose, and tag-triggered GoReleaser + GHCR workflows. CI lints `api/openapi.yaml` with Redocly (`make openapi-lint`; three style rules disabled in `redocly.yaml`), and the dashboard's API types are generated from the contract into `web/lib/api-types.gen.ts` (`make web-types`).

Known limitations worth reading before relying on h6n: delivery is at-least-once, so a message already accepted by an external provider before an acknowledgement can still arrive, and crash-after-send retries can duplicate while an incident is open (generic webhooks carry no server idempotency key or signature); config apply is not a single transaction and prunes layers/overrides inside listed schedules; importers match existing members and sort rotation members alphabetically; there is no per-user notification routing and no dashboard UI for maintenance windows, audit, or password reset; the dashboard has no deep links, no polling, and no committed browser test suite in CI. The complete list is in [docs/README.md](docs/README.md).

## Architecture

```text
                         +------------------------------------------------+
  PagerDuty Events v2 -->| POST /v2/enqueue                               |
  Alertmanager v4     -->| POST /integrations/alertmanager/{key}          |
  Uptime Kuma         -->| POST /integrations/uptime-kuma/{key}           |
                         |                                                |
  Browser (dashboard) -->| GET /            single-page Next.js export    |
                         | /api/v1/*        cookie h6n_session or         |
                         |                  Authorization: Bearer h6n_...  |
  Phone (ack link)    -->| GET/POST /ack/{token}   Go HTML page           |
                         | /api/v1/ack/{token}     JSON lookup + action   |
                         |                                                |
                         |   h6n  (single Go binary)                      |
                         |   Gin API + embedded Next.js 16 static export  |
                         |   worker loop (H6N_WORKER_ENABLED=true)        |
                         +-----------------------+------------------------+
                                                 | pgx/v5, explicit SQL, pgxpool
                                                 v
                         +------------------------------------------------+
                         | PostgreSQL 16+                                 |
                         |  users, workspaces, workspace_members          |
                         |  sessions, api_tokens, workspace_settings      |
                         |  schedules, schedule_layers, rotation_members  |
                         |  schedule_overrides, escalation_policies       |
                         |  escalation_steps, services, ingest_sources    |
                         |  channels, incidents, incident_events          |
                         |  ack_tokens, escalation_jobs                   |
                         |  notification_deliveries, maintenance_windows  |
                         |  postmortem_action_items, audit_events         |
                         +-----------------------+------------------------+
                                                 | outbound notifications
                                                 v
             Telegram | SMTP | Slack/Discord incoming webhooks | generic webhook | log
```

The worker runs inside the same process (set `H6N_WORKER_ENABLED=false` to split it out) and polls every `H6N_WORKER_INTERVAL` (default `2s`). Each tick fires due `escalation_jobs` one at a time in a transaction (`FOR UPDATE SKIP LOCKED`, incident row locked) and drains up to 100 due `notification_deliveries`, sending outside the transaction with a 15-second timeout. Acknowledging or resolving cancels pending jobs and deliveries in `pending` or `sending` in the same transaction, so a cancelled lease is never reclaimed or sent; before sending a claimed delivery, the worker also re-checks that the incident is still `open` and otherwise marks the row `cancelled` (`incident no longer open`). If the process dies after a provider accepted a message but before `sent` was recorded and the incident is still open, the delivery is retried after its lease expires (at-least-once, duplicates possible). A request already handed to a provider before an acknowledgement commits can still arrive, and webhook payloads carry no server idempotency key or signature. A crash before a firing transaction commits leaves the job pending. There is no Redis, RabbitMQ, or Kafka. Details: [ADR 0003](docs/adr/0003-delivery-and-escalation.md), [ADR 0001](docs/adr/0001-stack-and-licensing.md), [ADR 0002](docs/adr/0002-schedules-and-time.md).

## How it compares

Summary of public licenses, repositories, and docs checked in December 2026. It is not a benchmark. Re-check licenses and features before you choose.

| Project | License | Status (Dec 2026) | Messaging and channels | Where h6n differs |
| --- | --- | --- | --- | --- |
| **h6n** | Apache-2.0 | v0.1.0 scope implemented, no release tag yet | Telegram with inline URL button, SMTP, Slack/Discord incoming webhooks, generic webhook, `log` | No SMS, voice, or mobile push. Smallest scope of this list. |
| [GoAlert](https://github.com/target/goalert) | Apache-2.0 | Active, mature (public since 2019) | SMS/voice via Twilio, email, Slack; Telegram is an open feature request ([#4435](https://github.com/target/goalert/issues/4435)) | h6n adds a Telegram-first acknowledge path, postmortem draft and action items, OnCall/Opsgenie importers, and JSON config. GoAlert is far more mature and established. |
| [Grafana OnCall OSS](https://grafana.com/blog/2025/03/11/grafana-oncall-maintenance-mode/) | AGPLv3 | Archived 2026-03-24; Cloud Connection (SMS, phone, push relay) disabled the same day | Slack, Telegram, email, webhooks and more while it ran | h6n imports OnCall schedules and escalation policies. h6n has no Grafana Cloud relay and no mobile push. |
| [OpsKnight](https://github.com/opsknight-labs/OpsKnight) | AGPL-3.0-only since v2.0.0 (v1.4.0 and earlier Apache-2.0) | Active | Broad integration set; see repository | h6n is Apache-2.0 and deliberately narrower. OpsKnight has a larger surface, including status pages and postmortems. |
| [IncidentRelay](https://github.com/roxy-wi/IncidentRelay) | Elastic License 2.0 (source-available; restricts offering it as a hosted service) | Active | Many channels and event-orchestration features; see repository | h6n is Apache-2.0 and a single Go binary. IncidentRelay is a broader Python platform with routing and orchestration features h6n does not have. |
| [Regen](https://github.com/FluidifyAI/Regen) | AGPLv3 | Active | Slack and Teams-centered, bring-your-own SMS/voice providers, AI postmortems | h6n is Slack-optional and Apache-2.0. Regen has AI features and integrations h6n does not have. |

Sources: each linked repository, its `LICENSE` file, and the linked vendor pages. "No documented X" in any comparison means it was not found in public documentation at the time of review, not that it is impossible.

## Documentation

Full index and reading order: [docs/README.md](docs/README.md). Implementation notes and known gaps are listed there too.

- [Positioning](docs/positioning.md): problem, ideal customer, wedge, hypotheses and evidence, non-goals
- [PRD](docs/prd.md): v0.1 alpha, v0.2 beta, v1.0 scope, personas, core loop, targets, and release criteria
- [SRS](docs/srs.md): numbered requirements (SCH, ESC, ING, NOT, ACK, INC, SEC, OPS, UX, OSS) with acceptance criteria and current coverage
- Architecture decisions: [stack and licensing](docs/adr/0001-stack-and-licensing.md), [schedules and time](docs/adr/0002-schedules-and-time.md), [delivery and escalation](docs/adr/0003-delivery-and-escalation.md), [auth and tenancy](docs/adr/0004-auth-tenancy.md), [frontend embedding](docs/adr/0005-frontend-embedding.md), [config and importers](docs/adr/0006-config-and-importers.md)
- [Threat model](docs/threat-model.md): STRIDE, trust boundaries, residual risks, OWASP Top 10:2025 mapping, security test status
- [Test strategy](docs/test-strategy.md): what runs today, what is still needed, CI gates
- [Operations](docs/operations.md): install, bootstrap, channels, ingest, monitoring, backup and restore, upgrade, HA and dead-man's switch, troubleshooting
- Migration: [from Grafana OnCall](docs/migration-oncall.md), [from Opsgenie](docs/migration-opsgenie.md)
- [Performance](docs/performance.md): measured 2026-12-25 ingest baseline with environment, and pending methodology for everything else
- [Case study](docs/case-study.md): pilot plan and template. No pilots yet.
- [Changelog](CHANGELOG.md), [Contributing](CONTRIBUTING.md), [Security policy](SECURITY.md), [Code of Conduct](CODE_OF_CONDUCT.md)

## Security notes

- **Report vulnerabilities privately.** Use GitHub private vulnerability reporting as described in [SECURITY.md](SECURITY.md). Do not open public issues for security problems.
- **Secrets at rest.** Channel secrets and encrypted capability tokens use AES-256-GCM. Session, API, ingest, and ack tokens are stored as SHA-256 hashes. API tokens (`h6n_...`) are shown once; channel secrets are never returned.
- **Tenant isolation is explicit.** Every query scopes by `workspace_id`, with application-level reference checks and integration tests for cross-tenant access. Foreign keys are single-column and PostgreSQL RLS is deliberately not used; the rationale and risk are in [ADR 0004](docs/adr/0004-auth-tenancy.md) and the [threat model](docs/threat-model.md).
- **Residual risks you accept when self-hosting:** h6n and its PostgreSQL are a single point of failure, capability links (view, acknowledge, resolve) are bearer tokens valid for 7 days, email deliverability is best effort, rate limits are in-memory per process, API tokens are not revoked by password resets, and delivery is at-least-once: a message already accepted by a provider before an acknowledgement can still arrive, and crash-after-send retries can duplicate while an incident is open. Read [docs/threat-model.md](docs/threat-model.md) before exposing an instance.
- **Before going live:** terminate TLS at a reverse proxy, set `H6N_ENV=production`, strong `H6N_SESSION_SECRET` and `H6N_SECRET_KEY` values, and an `https://` `H6N_BASE_URL`; keep `/metrics` off the public internet; start one instance against an empty database; and configure an external dead-man's switch. h6n must not be your only paging path.

## Contributing

Issues and pull requests are welcome: bug reports, doc fixes, importer fixtures, DST edge cases, and tests. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. AI-assisted pull requests are acceptable only when the author has run the tests and can explain every change; unreviewed generated code and docs will be closed. By participating you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
