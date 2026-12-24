# Product requirements document (PRD)

- **Product:** h6n, self-hosted on-call, escalation, and lightweight postmortem tool
- **License:** Apache-2.0
- **Audience:** small developer teams (2 to 20 people), English-first, global
- **Status (2026-12-25):** the v0.1.0 scope described below is implemented in this repository. Go unit tests and PostgreSQL integration tests pass. The frontend was verified with a temporary Playwright harness against a mock API (kept outside the repository, not committed), including axe-core WCAG 2.0/2.1/2.2 A + AA with 0 violations. There is no release tag, no real-team usage, no committed Playwright/axe suite or CI browser job, and no clean-host deployment dry run yet. See [docs/README.md](README.md) for verified implementation details and known gaps.
- **Related:** [positioning.md](positioning.md), [srs.md](srs.md), [`api/openapi.yaml`](../api/openapi.yaml), [CHANGELOG.md](../CHANGELOG.md)

Every metric in section 5 is a **target** unless it is explicitly marked as measured. User hypotheses H1-H8 in [positioning.md](positioning.md) are unvalidated.

## 1. Summary

h6n gives a small team one place to define who is on call, page them when monitoring fires, let them acknowledge from a phone without installing an app or using Slack, keep a timeline of the incident, and write a short postmortem with action items.

It is delivered as:

- one Go binary, `h6n`, serving the HTTP API, ingest endpoints, the Go-rendered acknowledge page, the embedded Next.js dashboard, and (by default) the worker;
- one dependency, PostgreSQL 16+;
- an Apache-2.0 license;
- read-only importers for Grafana OnCall and Opsgenie, and a JSON configuration export/apply endpoint.

### Product principles

1. **Durable escalation.** Work lives in PostgreSQL rows (`escalation_jobs`, `notification_deliveries`) claimed with `FOR UPDATE SKIP LOCKED`, not in memory.
2. **Slack optional.** Every core action works without Slack: trigger by webhook, notify by Telegram, SMTP, Slack or Discord incoming webhook, generic webhook, or log; acknowledge by capability link.
3. **Explicit over hidden.** Workspace isolation is visible in every SQL query. No PostgreSQL RLS. No ORM. No message broker.
4. **Small surface, honest limits.** No SMS, voice, AI, status pages, or mobile apps in v1. Limits are documented, not hidden.
5. **Migratable and automatable.** Importers preview before writing. Config exports without secrets and applies by name.

## 2. Personas

| Persona | Role in h6n | Needs | Pain today |
| --- | --- | --- | --- |
| **Maya, team lead and operator** | `owner` (and self-hoster) | Install in minutes, add the team, define schedules and escalation, connect Telegram and email, back up, upgrade, leave Opsgenie or OnCall behind. | Per-seat SaaS pricing, AGPL/ELv2 uncertainty, manual migration, tools that assume Slack or a dedicated platform team. |
| **Sam, on-call engineer** | `responder` | Know when they are on call, get a page that reaches their phone, acknowledge in one tap at 03:00, hand over shifts with overrides, see what happened, add notes. | Pages buried in a chat channel, Slack-only acknowledge, schedules that break on DST change, unclear escalation state. |
| **Priya, stakeholder or reviewer** | `viewer` | See open incidents, MTTA/MTTR, timelines, postmortem drafts and action items without changing configuration. | Status scattered across chat threads; postmortems in separate documents with no link to the incident. |
| **Alex, automation user** | API token (`owner`/`admin`/`responder`/`viewer` role) | Push monitoring alerts, export/apply config from CI, read incidents, run import previews in a terminal. | Click-through tools with no stable API, secrets in config exports, importers that write before showing what will change. |

Non-personas (v1): enterprise NOC operators, ITIL service-desk agents, compliance officers requiring SSO/SCIM/audit export, and teams that need SMS, voice, or mobile push.

## 3. Core loop

```
 monitoring            h6n                                                   responder
 ──────────            ───                                                   ─────────
 PagerDuty Events v2 ─┐
 Alertmanager v4    ─┼─▶ ingest source key ─▶ dedupe / 300s flap window ─▶ incident (open)
 Uptime Kuma        ─┘                                              │
                                                                    ▼
                                                    escalation_jobs (one due step at a time, round 0)
                                                                    │  worker claims with
                                                                    │  FOR UPDATE SKIP LOCKED
                                                                    ▼
                                       resolve target (user, or first on-call entry of the schedule)
                                                                    │
                                                                    ▼
                          notification_deliveries (every enabled channel; quiet hours / maintenance windows)
                                                                    │
                              ┌──────────────────┬──────────────────┼───────────────────┐
                              ▼                  ▼                  ▼                   ▼
                          Telegram          SMTP email       Slack/Discord         generic webhook
                          inline URL        ack link         incoming webhook      ack link
                          button                                                  (log in dev)
                              │                  │                  │                   │
                              └──────────────────┴────────┬─────────┴───────────────────┘
                                                          ▼
                                         /ack/{token} on a phone (no login)
                                                          │  Acknowledge or Resolve
                                                          ▼
                                       incident (acked|resolved) ─▶ pending steps and pending deliveries cancelled
                                                          │
                                    resolve (ingest, dashboard, ack page, or API)
                                                          ▼
                                         incident (resolved) ─▶ postmortem draft ─▶ action items
                                                          │
                                                          ▼
                                             timeline, MTTA, MTTR, summary
```

Loop behavior as implemented (details in [ADR 0002](adr/0002-schedules-and-time.md) and [ADR 0003](adr/0003-delivery-and-escalation.md)):

- A trigger for a new dedupe key opens an incident, creates a 7-day capability token, and schedules the first step of the service's escalation policy.
- A trigger for an open or acked incident with the same `(workspace, service, dedupe_key)` updates summary, severity, payload, and `last_seen_at`, appends a `repeated` event, and starts no new escalation.
- A trigger within 300 seconds after that incident was resolved is absorbed: `last_seen_at` is updated and a `repeated` event with `absorbed: true` is appended. It does not reopen or escalate. After 300 seconds a new incident is created.
- Escalation fires one step at a time from the service's current policy. A missing step is recorded as `escalation_skipped`. After the step fires, the next step is scheduled at `now + delay_seconds` of that next step. There are no repeats.
- Acknowledge and resolve are idempotent for their own target state (acking an acked incident returns 200 without a new event; resolving a resolved incident returns 200). Acknowledging a resolved incident returns `409 INCIDENT_RESOLVED`.
- Ack and resolve cancel `pending` escalation jobs and deliveries in `pending` or `sending` in the same transaction. Before sending a claimed delivery, the worker re-checks that the incident is still `open`; if it is not, the row is marked `cancelled` (`incident no longer open`) and nothing is sent. A message already accepted by an external provider before the ack commits can still arrive, and webhook payloads carry no server idempotency key.
- Quiet hours suppress (`status='suppressed'`) deliveries for `error`, `warning`, and `info`; `critical` still delivers. An active maintenance window suppresses all deliveries, including `critical`. Suppressed rows are never sent.

## 4. Release scope

### 4.1 v0.1.0 alpha (implemented, untagged)

Goal: one team can install h6n, connect a monitoring source and at least one notification channel, get paged, acknowledge from a phone, resolve, and keep an incident record.

| Area | Implemented in v0.1.0 | Requirements |
| --- | --- | --- |
| Accounts and access | Local accounts, Argon2id, `h6n_session` cookie (7-day), Origin-based CSRF check, API tokens `h6n_...`, roles `owner`/`admin`/`responder`/`viewer`, first-run bootstrap, password reset through `PATCH /api/v1/members/{memberId}` | SEC-01 to SEC-12 |
| Workspace | One workspace per install (`H6N_WORKSPACE_SLUG`), members, quiet hours, maintenance windows (API only), audit events (API only) | SEC-07, NOT-06 to NOT-08, OPS-11 |
| Schedules | Layers (`anchor_at`, `period_days`, `handover_time`, ordered members), overrides, IANA timezones, civil-date resolution, on-call lookup at an instant | SCH-01 to SCH-06 |
| Escalation | Policies with up to 20 steps, `delay_seconds` 0 to 86400, targets `user` or `schedule`, durable `escalation_jobs`, once-per-step firing, ack/resolve cancellation of pending work | ESC-01 to ESC-05 |
| Services and ingest | Services bound to a policy; ingest sources `pagerduty`, `alertmanager`, `uptime_kuma`; `/v2/enqueue`, `/integrations/alertmanager/{key}`, `/integrations/uptime-kuma/{key}`; dedupe and 300s flap window; per-source rate limit | ING-01 to ING-06 |
| Notifications | Channels `telegram`, `smtp`, `slack`, `discord`, `webhook`, `log`; AES-256-GCM channel secrets; durable `notification_deliveries`; leases and exponential retries up to `H6N_DELIVERY_MAX_ATTEMPTS` | NOT-01 to NOT-05, NOT-07, OPS-05 |
| Acknowledge | 7-day capability token per incident; Go-rendered mobile-friendly `/ack/{token}` page with Acknowledge and Resolve; JSON `GET`/`POST /api/v1/ack/{token}`; Telegram inline URL button | ACK-01 to ACK-04 |
| Incidents | List, detail with timeline, deliveries, raw payload; notes; ack/resolve; summary with MTTA/MTTR | INC-01 to INC-06 |
| Postmortem | Draft fields `impact`, `root_cause`, `what_went_well`, `what_went_wrong` (the only required request fields; `updated_at` is optional and server-set); action items with owner, due date, done | INC-05 |
| Config and import | `GET`/`PUT /api/v1/config`; `h6n import oncall`; `h6n import opsgenie`; preview JSON report by default, `--apply` writes | OPS-11, OPS-12; [ADR 0006](adr/0006-config-and-importers.md) |
| Ops | `h6n serve` (auto-migrates), `h6n migrate`, `h6n seed --demo`, `h6n version`, `/healthz`, `/readyz`, `/metrics`, Dockerfile, Compose, GoReleaser config and tag-triggered release workflow | OPS-01 to OPS-10 |
| Frontend | Next.js 16.5.3 static export (React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, ESLint 10, plain CSS, inline SVG icons; no external fonts or CDNs) embedded in the binary: Overview, Incidents, On-call, Escalation, Services, Channels, Settings (quiet hours, members, API tokens, config); React-state tabs, no deep links, no polling, single-page incident list up to 100 | UX-01 to UX-06 |
| Automated tests | Go unit tests; Postgres integration tests; CI for Go lint/vet/golangci-lint/race unit/integration/build, web typecheck/build, Redocly OpenAPI lint, gitleaks/gosec/govulncheck; frontend verified with a temporary Playwright/axe harness outside the repository (not a CI gate) | OSS-02, OSS-05 |

Not in v0.1.0 (known gaps): dashboard UI for maintenance windows, audit events, and password reset; committed Playwright/axe browser suite and CI job (temporary external harness only, H6N-26); transactional config apply; importer support for creating users or preserving rotation member order; user-selectable per-user notification routing.

### 4.2 v0.2.0 beta

Goal: close the gaps that would hurt real teams and validate with them. Beta is feature-stabilizing.

| Area | Planned work |
| --- | --- |
| Delivery and config correctness | Decide whether generic webhook payloads gain an idempotency key or signature; make config apply atomic, or document partial apply explicitly in the contract and UI. |
| Dashboard coverage | UI for maintenance windows, audit events, password reset, and (if still desired) a channel secret indicator on config apply. URL-addressable views for incidents are a SHOULD. |
| Browser tests | Commit the Playwright + axe suite (H6N-26) and run it in CI against the embedded build and real Go API, covering the scenarios in [test-strategy.md](test-strategy.md); the temporary harness outside the repository is not a substitute for a committed gate. |
| Importer improvements | Populate `unmatched_emails`, show conflicts in preview (requires read-only DB access or an explicit note), preserve rotation member order, report Opsgenie time restrictions, make `--apply` transactional, and create users only if a safe credential handoff exists. |
| Scheduling edges | Tests and an explicit rule for handovers that fall in a DST gap or repeated hour and for skipped civil dates. |
| Tenancy hardening | Decide between composite `(workspace_id, id)` foreign keys and RLS as defense in depth; add full route x role x workspace matrices. |
| Release engineering | Produce a first tagged pre-release with binaries for linux/darwin amd64/arm64, checksums, and a GHCR image; run the deployment dry run on a clean host. |
| Validation | Alpha/beta onboarding interviews, measured install time, importer conflict counts, and published [performance.md](performance.md) results for escalation, delivery, read load, and crash recovery. |

### 4.3 v1.0.0 stable

Goal: a stable contract and verified reliability claims for small teams.

- Everything in v0.1 and v0.2, with every **Must** requirement in [srs.md](srs.md) verified.
- `api/openapi.yaml` version 1.0.0 and `ConfigDocument` version 1 documented as stable.
- Importers verified against representative OnCall and Opsgenie exports, with cutover checklists proven in beta.
- Crash/kill test harness green with zero lost escalations and zero duplicate step firings across repeated runs.
- Published performance results in [performance.md](performance.md) for ingest, escalation timing, delivery, read load, and crash recovery on documented hardware.
- At least one written beta case study with consent, or an explicit statement that none met the bar (see [case-study.md](case-study.md)).
- Supported-versions policy in [SECURITY.md](../SECURITY.md) in force for tagged releases.

Not in v1.0: Terraform provider (deferred until the JSON config API is validated), and everything in section 7.

## 5. Success metrics

Targets are goals for alpha/beta/v1.0. Measured values come only from [performance.md](performance.md) section 3.

### Usefulness

| Metric | Target | How measured | Status |
| --- | --- | --- | --- |
| Time to first acknowledged test alert from a clean checkout | Under 10 minutes, median, without maintainer help | Moderated onboarding during alpha; notes on where time is spent | Not measured |
| Beta recommendation | At least 4 of 5 beta teams say they would recommend h6n to a similar team | Short beta survey plus interview | Not measured |
| Importer usefulness | Every alpha/beta team leaving OnCall or Opsgenie runs a preview; at least half of applies need no manual rebuild of schedules | Importer reports and interviews | Not measured |

### Adoption

| Metric | Target | How measured | Status |
| --- | --- | --- | --- |
| Active workspaces in beta | At least 5 active workspaces (a workspace with at least one schedule layer, one service, and one incident triggered in the last 7 days) | Team-reported from their own dashboards during beta check-ins | Not measured |
| Core loop completion | At least 80% of beta workspaces have triggered, notified, acknowledged, and resolved at least one incident | Beta check-ins with team-exported incident summary | Not measured |
| Postmortem usage | At least half of beta teams fill in at least one postmortem draft after a real incident | Beta check-ins | Not measured |

### Reliability

| Metric | Target | How measured | Status |
| --- | --- | --- | --- |
| Lost escalations in crash/kill tests | Zero | Automated `kill -9` harness at the crash points in ADR 0003. Today the integration suite covers concurrent worker claims, lease reclaim after a simulated crash, and suppression; the subprocess kill harness does not exist yet | Partially exercised, not measured |
| Duplicate step firings | Zero steps fire twice for one incident and step | `UNIQUE (incident_id, step_position, round)` plus the race test in the integration suite; harness pending | Partially exercised |
| Ingest throughput on the reference laptop (not a target threshold; baseline) | No target set. Baseline measured 2026-12-25: 1,205 to 1,417 req/s for unique triggers; 652 req/s for dedupe-heavy traffic; 0 errors | `cmd/loadgen`, 5,000 events, concurrency 20, Apple M1 8 GB, PostgreSQL 16.16 in Docker on the same host, server worker idle, ingest rate limit raised to 1,000,000/min | Measured (ingest only) |
| Delivery success on healthy channels | At least 99% of deliveries to a reachable test endpoint succeed within 60 seconds of step firing under the reference load | `cmd/loadgen` + fake channels + `/metrics` | Not measured |
| Escalation timing skew | p95 scheduling skew under reference load within 5 seconds of `run_at` | Worker tick timestamps versus `run_at` | Not measured |
| Tenant isolation | Zero cross-tenant data access in the integration test suite, and every route covered by the matrix | Automated RBAC/tenant tests. Today `TestAuthRBACAndTenantIsolation` covers the main read/write paths; a full route-by-route matrix is pending | Partially exercised |

### Operability and security

| Metric | Target | How measured | Status |
| --- | --- | --- | --- |
| Backup restore | A restored `pg_dump` resumes pending escalations and serves the dashboard | Documented restore drill repeated before each release | Not measured |
| Dependency vulnerabilities | No known exploitable high or critical vulnerability in first-party code or direct dependencies at release time | `govulncheck` and Gosec in CI; clean at the time of writing | Checked once, repeat at release |
| Accessibility | Zero serious or critical axe violations on login, incident detail, and ack page; ack page usable at 320px width | Dashboard (login, all views, incident drawer, dialogs, settings) verified with a temporary Playwright + axe-core harness against a mock API: 0 violations at WCAG 2.0/2.1/2.2 A + AA; 360px mobile passed; ack page checked manually (52px buttons, 600px max width). Committed Playwright/axe CI gate and 320px automated check pending (H6N-26) | Verified in temporary harness only; not a CI gate |

## 6. Release criteria

### v0.1.0 alpha (current state)

Met or mostly met:

- v0.1 Must requirements implemented; `go test ./...` and `go test -tags=integration ./...` pass; `go test -race ./...` passes in CI configuration.
- Integration tests cover auth, RBAC, tenant isolation, incident lifecycle, worker delivery to a real local webhook receiver, lease reclaim, suppression, ack cancellation of pending escalation and of a leased delivery, config export/apply, and encrypted channel secrets.
- CI runs Go format, vet, golangci-lint, race unit tests, integration tests, build, web typecheck/build, Redocly OpenAPI lint, gitleaks, gosec, and govulncheck.
- Docs, migration guides, SECURITY.md, CONTRIBUTING.md, and CHANGELOG.md exist and match the implementation.

Still open before calling the alpha done:

- Committed Playwright + axe suite in CI (H6N-26), or an explicit decision to ship alpha without it, recorded in release notes. A temporary harness outside the repository verified UI flows, role checks, 360px mobile layout, and axe-core (0 violations), but it is not committed and is not a CI gate.
- Clean-host install dry run following [operations.md](operations.md) from an empty machine, timed.
- Full route-by-route RBAC and cross-tenant matrix.
- A tagged release via the release workflow, or an explicit decision to stay untagged.
- Known gaps in [docs/README.md](README.md) listed in the release notes. The release must be labeled **alpha**, not production-ready.

### v0.2.0 beta

- Alpha criteria green, including browser tests and the clean-host dry run.
- Config apply is made atomic (or partial apply is documented explicitly with matching tests); the question of webhook idempotency keys or signatures is decided and documented.
- At least 3 alpha teams onboarded; feedback recorded and addressed or listed as limitations.
- Importers idempotent on repeated `--apply` in tests and at least one real preview.
- Maintenance windows, audit events, and password reset reachable from the dashboard, or explicitly deferred with reasons.
- DST gap/repeated-hour handover rules tested.

### v1.0.0 stable

- All **Must** requirements in [srs.md](srs.md) verified.
- Crash/kill harness and load results published with hardware and workload.
- Importers verified against representative exports from Grafana OnCall and Opsgenie.
- Security review of auth, capability links, tenant isolation, and secret handling completed; residual risks accepted in [threat-model.md](threat-model.md).
- OpenAPI version 1.0.0 and upgrade notes from v0.2 published.
- At least 5 active beta workspaces, or a written decision to extend beta.

## 7. Explicitly out of scope for v1.0

- SMS and voice paging (Twilio or any telephony provider).
- AI triage, AI summaries, AI-written postmortems.
- Status page.
- Native mobile applications.
- Slack or Discord interactive bots, OAuth app installation, slash commands.
- PWA web push notifications.
- Terraform provider (deferred until the JSON config API is validated).
- Email provider integration beyond SMTP.
- SSO/SAML, SCIM, audit-log export or SIEM integrations.
- Per-user notification preferences and personal contact routing. Channels are workspace-level.
- Complex alert routing rules, alert grouping beyond per-source dedupe keys, and scheduled report exports.
- PostgreSQL RLS, multi-region deployment automation, or a hosted offering.
- Mobile push, browser push, or any cloud relay dependency.

## 8. Risks and open questions

| Risk | Impact | Mitigation / next step |
| --- | --- | --- |
| Unvalidated demand (H1, H2, H3, H5) | Building for an audience that prefers GoAlert, SaaS, or Slack-only tools | Alpha interviews; track reasons for choosing alternatives; no product-market-fit claims. |
| Unvalidated usefulness beyond ingest | Only ingest throughput has been measured | Measure escalation timing, delivery, read load, and crash recovery before v1.0; keep claims limited to measured facts. |
| Workspace-level channels only | Step targets may not reach an individual privately | Confirm with alpha teams; revisit per-user routing after beta if it blocks adoption. |
| In-flight message at ack | A request already handed to a provider before an ack or resolve commits can still arrive; crash-after-send retries can duplicate while the incident is open | Accepted at-least-once behavior; state it in operator and responder docs. Receivers should tolerate duplicates; no server idempotency key is sent to webhook receivers. |
| Config apply partial writes | A failed apply can leave earlier changes in place | Back up before applying; fix in v0.2. |
| Single instance and single database are a SPOF | If h6n or PostgreSQL is down, it cannot page | Dead-man's switch guidance in [operations.md](operations.md); h6n is not the only paging path. |
| Email deliverability | SMTP to the team inbox may land in spam or be delayed | Recommend a second channel; no deliverability guarantee. |
| Capability ack links | Anyone with the link can acknowledge, resolve, or view limited incident data for up to 7 days | POST/form state changes only, 404/410 handling, rate limits, no-referrer; residual risk documented. |
| Destructive cascades | Deleting a service deletes its incidents; deleting a channel removes its delivery rows | Documented in [operations.md](operations.md); no incident delete endpoint. |

## 9. Dependencies and constraints

- **Go 1.27+**, **PostgreSQL 16+**, Node 24 + pnpm 10 for building `web/`, modern browsers for the dashboard and ack page.
- **Secrets:** `H6N_SESSION_SECRET` (required in production, 32+ chars without `change-me`) and optional `H6N_SECRET_KEY`; either key change breaks stored channel secrets.
- **No external queue:** PostgreSQL is the only stateful dependency.
- **External providers:** Telegram Bot API, an SMTP server, Slack or Discord incoming webhooks, and generic webhook receivers are third parties; their availability and terms are outside h6n's control.
