# Threat model

- **Scope:** h6n binary (`h6n`), HTTP API under `/api/v1`, ingest endpoints, public ack routes (`/ack/{token}` HTML and `/api/v1/ack/{token}` JSON), embedded dashboard, worker loop, CLI (`migrate`, `seed --demo`, `import`), and their data in PostgreSQL.
- **Out of scope:** PostgreSQL server hardening, the operating system, the reverse proxy and TLS termination, Telegram/Slack/Discord/SMTP providers, and backup storage (covered only where h6n must preserve guarantees).
- **Status (2026-12-25):** design-stage threat model reconciled with the implementation. No external penetration test or independent security review has been performed. `gosec`, `govulncheck`, and `gitleaks` were clean at the time of writing. `gitleaks` was re-run clean after the first commit (`4fa7742`) and on the working tree after the delivery fixes; no secrets found.
- **Related:** [ADR 0003](adr/0003-delivery-and-escalation.md), [ADR 0004](adr/0004-auth-tenancy.md), [ADR 0005](adr/0005-frontend-embedding.md), [ADR 0006](adr/0006-config-and-importers.md), [srs.md](srs.md) SEC- requirements, [operations.md](operations.md).

## 1. Assets

| Asset | Why it matters | Where it lives |
| --- | --- | --- |
| Schedules, overrides, escalation policies, services | Changing them changes who gets paged | PostgreSQL, `/api/v1` |
| Incident history, timeline, postmortem notes, action items, raw alert payloads | Sensitive operational and customer context | PostgreSQL, dashboard, incident detail API |
| Member emails and names | Personal data; also targets of user steps | PostgreSQL |
| Channel secrets (Telegram bot token, SMTP password, Slack/Discord/generic webhook URL) | Allow posting into team chat or sending mail as the team | `channels.secret_enc` (AES-256-GCM), never returned |
| Session tokens (`h6n_session`) | Account access while valid (7 days) | Browser cookie; SHA-256 hash in `sessions` |
| API tokens (`h6n_...`) | Automation access to `/api/v1` | Caller side; SHA-256 hash + 12-char prefix in `api_tokens` |
| Ingest keys | Ability to trigger, acknowledge, and resolve incidents on a service | Monitoring config; SHA-256 hash + 8-char prefix in `ingest_sources` |
| Acknowledge capability tokens | Ability to view limited incident data, acknowledge, or resolve one incident | Links in notifications; SHA-256 hash and AES-GCM encrypted copy in `ack_tokens` |
| `H6N_SESSION_SECRET`, `H6N_SECRET_KEY` | Session/CSRF context, channel-secret and ack-token encryption | Process environment / orchestration secrets |
| `DATABASE_URL`, `MIGRATE_DATABASE_URL` | Direct data access | Environment, orchestration secrets |
| Source API tokens for importers | Read access to the old on-call configuration | Operator shell; never stored by h6n |
| Availability of paging itself | The reason the product exists | h6n process, PostgreSQL, network egress to providers |

## 2. Actors and trust boundaries

| Actor | Trust level | Notes |
| --- | --- | --- |
| Anonymous internet user | Untrusted | Can reach login, public ack routes, and ingest endpoints if exposed. |
| Monitoring system | Semi-trusted | Holds an ingest key; may be compromised or send malformed or duplicate alerts. |
| Workspace member (`viewer`, `responder`, `admin`, `owner`) | Authenticated, role-limited | Legitimate user; may be phished or have a stolen session. |
| Notification recipient / phone browser | Holds a capability token | Not authenticated; can view limited incident data, acknowledge, or resolve the incident the token names for 7 days. |
| Operator / self-hoster | Highly trusted | Controls environment, database, backups, and proxies. Misconfiguration is still possible. |
| Source APIs (OnCall, Opsgenie) and notification providers | External | Responses are untrusted input; providers can be slow, hostile, or compromised. |
| Malicious dependency or build input | Supply chain | Risk to the shipped binary and image. |

Trust boundaries:

```
 Internet
   │  (1) browser → reverse proxy / TLS → h6n  [cookies, bearer tokens, Origin, capability links]
   │  (2) monitoring → h6n ingest endpoints     [ingest keys in body or URL path]
   │  (3) phone → /ack/{token}                   [capability token in URL]
   ▼
 h6n process ──(4) pgx/TLS or local socket──▶ PostgreSQL
   │
   ├──(5) outbound HTTPS/STARTTLS──▶ Telegram API, SMTP relay, Slack, Discord, generic webhooks
   └──(6) operator CLI ──▶ source APIs (read-only GET) and PostgreSQL directly
```

- **(1) Browser boundary.** The dashboard is same-origin with the API, so XSS in the dashboard is equivalent to full session access. CSRF relies on the Origin check plus `SameSite=Lax`.
- **(2) Ingest boundary.** The ingest key is a bearer secret. PagerDuty-compatible `/v2/enqueue` carries it in the JSON body (`routing_key`); Alertmanager and Uptime Kuma carry it in the URL path, where reverse-proxy access logs may record it unless scrubbed. The app's own access log redacts those paths.
- **(3) Capability link boundary.** Anyone who possesses the link can view limited incident data and acknowledge or resolve the incident. Links travel through chat providers and email.
- **(4) Database boundary.** The runtime role should have only DML privileges; migrations use `MIGRATE_DATABASE_URL`. The database is trusted; a compromised database can change any state.
- **(5) Provider boundary.** Outbound requests carry channel secrets in URLs or auth headers and incident text in bodies. Channel adapters use Go's default HTTP redirect behavior (up to 10 redirects; 301/302/303 on POST switch to GET, 307/308 re-send the POST body). Error messages include only the scheme and host, not the URL path.
- **(6) CLI boundary.** Importers receive source credentials as command-line flags and connect to PostgreSQL directly. They bypass HTTP auth by design and must be run by trusted operators.

## 3. STRIDE analysis

### Spoofing

| ID | Threat | Controls | Residual risk |
| --- | --- | --- | --- |
| S1 | Credential stuffing or brute force against `POST /api/v1/auth/login` | Argon2id hashing, per-IP token bucket (10/min, burst 10), generic `401 INVALID_CREDENTIALS`, session only on success | Distributed attacks bypass a single-instance limiter. Login timing reveals whether an email exists (no dummy hash). Restrict dashboard exposure with a proxy or VPN if needed. |
| S2 | Theft of `h6n_session` cookie via XSS or sniffing | HttpOnly, SameSite=Lax, Secure in production or with https `H6N_BASE_URL`, CSP without third-party sources, React escaping, no third-party scripts | CSP allows `'unsafe-inline'` scripts/styles for the Next.js export, so CSP is a weaker XSS backstop; XSS protection depends mainly on React escaping and no raw HTML injection. |
| S3 | Forged or leaked API token, ingest key, ack token | 160 to 256 bits of entropy, hashed at rest, shown once, rotatable/revocable; bearer tokens only over TLS | A token pasted into logs, CI output, or chat works until revoked. App log redaction does not cover operator logs or proxies. |
| S4 | Spoofed monitoring webhooks | Per-source keys; rotation; unknown key rejected (`400 INVALID_ROUTING_KEY` on `/v2/enqueue`, `404` on Alertmanager and Uptime Kuma); source type bound to the key | A leaked ingest key lets an attacker page the team or resolve incidents. No HMAC signatures on ingest. |
| S5 | CSRF forcing state changes with a victim's cookie | Origin guard on unsafe `/api/v1` and `/ack` requests (403 on mismatch with `H6N_BASE_URL` or request-host origin), SameSite=Lax, POST-only state changes, no CORS | Requests with **no** `Origin` header are allowed. Browsers send `Origin` on cross-site unsafe requests, and SameSite=Lax keeps the cookie off cross-site POSTs, but a client or proxy that strips `Origin` is not rejected. |
| S6 | Capability link guessed | 192-bit random token, SHA-256 lookup, 404 for unknown, 410 for expired/revoked, rate limit on actions | A leaked link is a bearer capability (see R2). |
| S7 | Bootstrap hijack on first start | Bootstrap only when `users` is empty; production requires a 12+ character password that does not contain `change-me`; owner created with Argon2id | Exposed pre-bootstrap instances can be claimed with the env credentials. No advisory lock: concurrent first starts race (one may fail on unique constraints). |

### Tampering

| ID | Threat | Controls | Residual risk |
| --- | --- | --- | --- |
| T1 | SQL injection | pgx bound parameters only; no string-built SQL with user data; validation of UUIDs, enums, dates, HH:MM, timezones | A hand-written query that concatenates identifiers would reintroduce the risk; none found in review, keep it that way. |
| T2 | Stored XSS via incident summary, notes, postmortem, action items, names | React escaping; no `dangerouslySetInnerHTML`; ack page uses `html/template` auto-escaping | No automated XSS test; CSP `'unsafe-inline'` does not stop injected inline script if an injection point is ever added. |
| T3 | Forged or replayed ingest events altering incident state | Dedupe scope `(workspace, service, dedupe_key)`; ack/resolve from ingest require a matching active incident; keys rotatable | A leaked key can resolve or re-trigger incidents. Replays are mostly idempotent. |
| T4 | Cross-tenant modification (IDOR) | Explicit `workspace_id` predicates, principal-derived workspace, application-level membership/target checks, 404 on mismatch | Foreign keys are single-column; a missed predicate or validation check in a new query is the primary risk. Full route-by-route cross-tenant matrix pending. |
| T5 | Tampering with config or import targets | Config apply is admin-only, validates references, never deletes schedules/policies/services and never exports secrets; importers never overwrite differing names and require `--apply` | Config apply is not transactional and prunes layers/overrides inside listed schedules; a failed apply can leave partial writes. Import `--apply` is also not transactional. |
| T6 | Tampering with channel secrets or ack tokens in the database | AES-256-GCM with random 96-bit nonces and authentication tags; decryption failure becomes a channel error | An attacker with database write access plus the key can forge ciphertexts. Protect database and environment separately. |
| T7 | Tampering with webhook bodies in transit | TLS to providers; webhook URLs and bot tokens treated as secrets | Generic webhook payloads carry no HMAC signature and no idempotency key; receivers cannot verify origin cryptographically (R8). |
| T8 | Altering escalation behavior mid-incident | None: the worker reads the live policy | An admin change to a policy (or deleting a step) affects open incidents; the timeline records `escalation_skipped` when a step disappears. Admins are trusted. |

### Repudiation

| ID | Threat | Controls | Residual risk |
| --- | --- | --- | --- |
| R1 | A responder denies acknowledging or resolving | `acknowledged` and `resolved` events record actor type and ID (`user:<uuid>`, `api_token:<uuid>`, `ack_link:<token-uuid>`, `ingest:<source-type>`); server timestamps | Capability links carry no person identity. A shared chat channel can obscure who tapped. |
| R2 | An operator denies changing configuration | `audit_events` rows are written for most management and incident actions (members, channels, schedules, policies, services, ingest sources, tokens, settings, maintenance windows, config apply, ack/resolve/note/postmortem, action items, login); readable via admin-only `GET /api/v1/audit-events` (newest 100) | Audit coverage is broad but not guaranteed for every write path; there is no dashboard view, export, retention policy, or tamper-evidence. `GET /api/v1/audit-events` is missing from `api/openapi.yaml`. |
| R3 | An import changes data with no record | Importers print the JSON report (created counts, conflicts, warnings) | Reports are not stored by h6n. If the operator discards stdout, no server-side record of the plan remains; created objects appear in later config exports. |

### Information disclosure

| ID | Threat | Controls | Residual risk |
| --- | --- | --- | --- |
| I1 | Secrets leak through API responses | Channel secrets are write-only and omitted from list/get/config export; API tokens and ingest keys are shown once; `User.PasswordHash` is `json:"-"`; `last_error` is truncated | A secret copied by an admin into a ticket or chat cannot be protected. |
| I2 | Secrets leak through logs or error envelopes | Structured logs omit cookies, Authorization headers, bodies, and secrets; access log redacts `/ack/`, `/api/v1/ack/`, `/integrations/alertmanager/`, `/integrations/uptime-kuma/`; error envelopes carry code, message, request_id; panic recovery logs and returns `500 INTERNAL` | Reverse proxies and load balancers are outside h6n's control and may log `/integrations/.../{key}` paths. Channel test `detail` and delivery `last_error` can contain the provider's response body (not the channel secret; HTTP errors include only scheme and host). |
| I3 | Cross-tenant read (IDOR) | Same controls as T4 | Same residual: one missed predicate. |
| I4 | Capability link leaks incident details | `AckInfo` and `/ack/{token}` expose workspace name, summary, severity, service name, status, and timestamps only; no notes, payloads, emails, or other incidents; `Referrer-Policy: no-referrer`; `noindex`; rate limited | The link is a bearer token in chat history, email archives, browser history, and proxy logs. It stays valid for 7 days even after the incident is resolved (ack returns 409; resolve is idempotent 200). |
| I5 | Raw alert payloads and postmortems contain sensitive data | Only authenticated workspace members can read incidents (all roles, including viewer) | Viewers can read raw payloads and postmortems. Limit viewer membership for sensitive payloads. |
| I6 | Metrics expose sensitive data | Labels are limited to method, route, status, channel_type, result; no emails, IDs, tokens, or workspace names | `/metrics` is unauthenticated at the app; traffic volumes and delivery health are visible if exposed (R7). |
| I7 | Backup or database dump exposure | Guidance keeps `H6N_SECRET_KEY` and `H6N_SESSION_SECRET` out of database dumps and calls for separate storage | Backup encryption and access control are operator responsibilities. Without the key, channel secrets and encrypted ack tokens are unreadable but hashes remain. |
| I8 | Login user enumeration through timing | Same generic `401` for unknown email and wrong password | Unknown emails skip Argon2id verification, so response time can distinguish them. |

### Denial of service

| ID | Threat | Controls | Residual risk |
| --- | --- | --- | --- |
| D1 | Ingest flood | Per-source token bucket (default 120/min, configurable, 0 disables), 256 KiB body limit, Alertmanager payload capped at 100 alerts, dedupe absorbs repeats, worker drains at most 200 jobs and 100 deliveries per tick | A source with a raised or disabled rate limit, or many distinct keys, can still create load; rate limit at the proxy for hostile networks. |
| D2 | Slow or oversized HTTP requests | HTTP server timeouts (read header 5s, read 30s, write 60s, idle 90s), body limits 1 MiB (API) and 256 KiB (ingest), panic recovery | Proxy-level timeouts should also be configured. |
| D3 | Slow notification provider stalls the worker | 10s HTTP client timeout, 15s send context, 2-minute lease, sequential per-tick delivery draining | A slow provider can delay other deliveries in the same tick by up to the timeout per delivery. Batch limits bound the tick. |
| D4 | Database outage | Pool limits (max 20 conns), `/readyz` 503, worker logs errors and retries next tick | While PostgreSQL is down h6n cannot page. Single point of failure (R4). |
| D5 | Login or ack hammered | Per-IP limits (login 10/min, ack POST 60/min); Argon2id cost creates CPU pressure | Memory-hard hashing makes login a CPU amplification target; the limiter is per process, in-memory, and resets on restart. Stale limiter buckets are pruned only when the map exceeds 4,096 keys. |

### Elevation of privilege

| ID | Threat | Controls | Residual risk |
| --- | --- | --- | --- |
| E1 | Viewer or responder performs admin actions | Route-level `requireAuth(minRole)` groups plus handler checks; integration RBAC tests | A new route registered in the wrong group would be mis-authorized unless tested; no route registry enforces coverage yet. |
| E2 | Admin mints an owner token or grants owner | Owner role and owner tokens are owner-only (`403` otherwise); admin is the highest non-owner role | An admin can still manage nearly everything except owner roles/owner tokens by design. |
| E3 | Removed or demoted user retains access | Roles read from `workspace_members` on every request; member removal and password reset revoke sessions in the workspace | API tokens created by the user keep working (R16). Removed users may remain in rotation layers. |
| E4 | Workspace escape through background jobs | Jobs and deliveries carry `workspace_id`; worker queries filter by it | Same predicate risk as T4. |
| E5 | Supply chain compromise | Lockfiles (`go.sum`, `pnpm-lock.yaml`), CI security scans, Apache-2.0-compatible dependency rule | No SBOM, artifact signing, or license automation yet; release workflow builds on tag push. |

## 4. Residual risks

| ID | Risk | Why it remains | Operator action |
| --- | --- | --- | --- |
| R1 | **Single-instance in-memory rate limiting** | No Redis. Limits reset on restart and are not shared across replicas. | Use proxy-level rate limits and network controls for public exposure. Keep `/metrics` off the public internet. |
| R2 | **Capability acknowledge links** | A link in chat or email can be forwarded, archived, or leaked. It can view limited incident data, acknowledge, or resolve that one incident for 7 days, even after resolution. | Treat links as sensitive; prefer channels with restricted membership; do not paste links into public channels. |
| R3 | **Email deliverability** | h6n sends through the operator's SMTP relay; SPF, DKIM, DMARC, greylisting, and spam filtering are outside its control. | Use a reputable relay, test channels, and add a second channel (Telegram or webhook) for critical services. |
| R4 | **Platform dependency and single point of failure** | If the host, PostgreSQL, or egress is down, h6n cannot notify anyone. Telegram, SMTP, Slack, Discord, and webhooks are external dependencies. | h6n must not be the only paging path. Run an external dead-man's switch (see [operations.md](operations.md)), back up PostgreSQL, and test restores. |
| R5 | **Workspace-level channels only** | No per-user notification destinations; a schedule target notifies only the first on-call entry and delivers to every enabled workspace channel. | Choose channel membership that fits who should see pages. Revisit after beta. |
| R6 | **Owner/admin-configured outbound URLs (SSRF)** | Generic webhook and incoming webhook channel URLs (http or https) are fetched by the server. | Restrict egress from the h6n host/container to expected destinations. Treat owner/admin as highly trusted. No URL allowlist in v1. |
| R7 | **Unauthenticated `/metrics`** | No app-level auth in v0.1. | Restrict by network policy or reverse-proxy auth. |
| R8 | **No outbound webhook signing or idempotency key** | Generic webhook payloads are plain JSON POSTs; there is no HMAC and no delivery key in the body or headers. | Use an unguessable URL path, network controls, or an authenticating proxy; receivers must tolerate duplicates. |
| R9 | **No RLS, single-column FKs** | Deliberate design choice plus an unimplemented hardening idea. | Require query and membership-check review for every SQL change; keep the runtime DB role least-privilege. |
| R10 | **In-flight send at ack; duplicate sends** | Ack and resolve cancel jobs and deliveries in `pending` or `sending` in the same transaction. Before sending, the worker re-checks incident status and cancels a leased row (`incident no longer open`) instead of sending. A request already accepted by the provider before the ack commits can still arrive; a crash after provider acceptance can re-send while the incident is still open. No server idempotency key or signature is sent to webhook receivers. | Treat duplicates as expected at-least-once behavior; receivers should tolerate repeats. Whether webhook payloads gain an idempotency key or signature is a v0.2 decision. |
| R11 | **API tokens outlive password resets and members** | Tokens are independent workspace credentials; `created_by` is informational. | Revoke tokens explicitly when someone leaves or a password is reset after compromise. |
| R12 | **Import CLI token exposure** | Source credentials are passed as flags (visible in shell history and process listings). OnCall `--url` also accepts plain `http://`. | Run imports from a trusted workstation, use `https://`, revoke source tokens after cutover. |
| R13 | **Secret rotation** | Changing `H6N_SECRET_KEY`, or `H6N_SESSION_SECRET` when the former is unset, breaks channel secrets and encrypted ack tokens. | Back up keys separately from database dumps; re-enter channel secrets after rotation. |
| R14 | **Audit log limits** | `audit_events` is not tamper-evident, has no retention policy, no UI, no export, and is absent from OpenAPI; coverage of every write path is not proven. | Use git-tracked config documents for traceability; restrict admin/owner accounts. |
| R15 | **Login timing enumeration** | Unknown email skips Argon2id. | Use rate limits; accept as low severity on a self-hosted login. |
| R16 | **Bootstrap race** | No advisory lock; concurrent first starts rely on unique constraints. | Start one instance first, then add replicas. |
| R17 | **Destructive cascades** | Deleting a service deletes its incidents; deleting a channel removes its delivery rows; removed members can stay in rotations. | Back up before cleanup; prefer disabling channels over deleting; check rotation layers after removing a member. |
| R18 | **CSP `'unsafe-inline'`** | Required by Next.js static export bootstrap. | Keep raw-HTML injection out of the frontend; add automated XSS tests. |

## 5. OWASP Top 10:2025 mapping

Source: <https://owasp.org/Top10/2025/>.

| Category | How h6n addresses it | Where | Verification status | Residual |
| --- | --- | --- | --- | --- |
| **A01:2025 Broken Access Control** (includes SSRF) | Per-route role groups + owner-only checks; explicit `workspace_id` predicates and membership checks; 404 cross-workspace; Origin guard; capability tokens scoped to one incident; no HTTP import endpoint; outbound URLs only configurable by owner/admin. | ADR 0004, SEC-03 to SEC-06, ACK-01, ADR 0006 §4 | Integration RBAC/tenant test exists for main resources; full route matrix pending | R6, R9, S5 |
| **A02:2025 Security Misconfiguration** | Startup validation fails fast (production requires https base URL, strong session secret, non-placeholder bootstrap password); Secure/HttpOnly/SameSite cookies; security headers + CSP + HSTS with https base; `H6N_TRUST_PROXY=false` default; `/metrics` restricted by network; `.env.example` placeholders rejected in production. | SEC-02, SEC-09, SEC-11, ADR 0005 | Implemented; automated header/env tests pending | R7, R18, operator proxy config |
| **A03:2025 Software Supply Chain Failures** | Locked Go modules and pnpm lockfile; Apache-2.0-compatible dependency rule; no CDN assets; CI runs gitleaks, gosec, govulncheck; GoReleaser + GHCR image on tags. | ADR 0001, OSS-01, `.github/workflows/` | Scans clean at time of writing; license inventory and SBOM pending; no tag pushed | E5 |
| **A04:2025 Cryptographic Failures** | Argon2id; opaque 256-bit sessions and 160 to 192-bit keys/tokens stored as SHA-256 hashes (ack token also AES-GCM encrypted); AES-256-GCM channel secrets with random nonces; HKDF derivation; no secrets in responses/exports/logs; TLS at the proxy. | ADR 0004, SEC-01, SEC-02, SEC-04, SEC-07 | Unit tests cover Argon2id, token hashing, secret box; integration test checks encrypted storage | R13, TLS is operator-owned |
| **A05:2025 Injection** | Bound SQL parameters; React escaping; `html/template` auto-escaping; SMTP subject CR/LF stripping; JSON-encoded webhook bodies; error envelopes without internals. | SEC-08, NOT-02, UX-04 | Basic validation tested; no dedicated SQLi/XSS suite; SMTP header sanitization unit-tested indirectly | T2, formatting injection in chat messages |
| **A06:2025 Insecure Design** | ADRs + threat model; explicit non-goals; no RLS chosen with tests as compensating control; capability links limited to one incident; importers preview by default and never overwrite; config never exports secrets. | ADR 0002 to 0006, positioning non-goals | Design reviewed; gaps listed in docs/README.md | R2, R5, R10, R17 |
| **A07:2025 Authentication Failures** | Argon2id with 12-character minimum on creation/reset; login rate limit; opaque 7-day sessions; logout; session revocation on member removal and password reset; owner-only owner grants/tokens; bootstrap restrictions. | ADR 0004, SEC-01, SEC-02, SEC-04, SEC-11, SEC-12 | Auth integration tests cover login, sessions, roles, tokens; password-reset revocation test pending | S1, E3, R11, R15, R16 |
| **A08:2025 Software or Data Integrity Failures** | Unique constraints and single-transaction step firing prevent duplicate step execution; append-only incident events; forward-only embedded migrations; import conflicts never overwrite; strict config JSON. | ADR 0003, ADR 0006, OPS-02, OPS-11, OPS-12 | Race test for concurrent workers and lease reclaim exists; config/import tests partial | T5, T7, T8, R8 |
| **A09:2025 Security Logging & Alerting Failures** | Structured JSON logs with `request_id`; secret and path redaction; `audit_events` with admin read endpoint; delivery failures visible in incident detail, `h6n_notification_deliveries_total`, `delivery_failed` events. h6n cannot alert on its own outage. | SEC-09, OPS-04, R2/OPS-06 | Redaction and audit implemented; no automated log-redaction test or audit coverage test; no dashboard UI | R14, R4, D4 |
| **A10:2025 Mishandling of Exceptional Conditions** | Unknown workspace/key/token/role fails closed (404/401/403); startup fails fast on invalid config; panic recovery returns sanitized 500 with request_id; body limits; lease reclaim instead of stuck sends; pre-send incident-status guard cancels leased deliveries for closed incidents (a transient check error leaves the lease to expire); `/readyz` reports DB failure. | SEC-08, SEC-11, OPS-03, OPS-05, NOT-04, ADR 0003 | Lease reclaim, pre-send cancellation, and suppression tested; transient check error, panic recovery, DB-down, and provider-hang tests pending | R10, R16 |

## 6. Security test list

Status reflects what exists in the repository on 2026-12-25. `Exists` means covered by Go unit or integration tests; `Partial` means some paths are covered; `Needed` means it must be added.

| ID | Test | Proves | Status |
| --- | --- | --- | --- |
| ST-01 | RBAC matrix: every route × 4 roles × allowed/denied | SEC-05, E1, E2 | Partial (`TestAuthRBACAndTenantIsolation` covers main boundaries) |
| ST-02 | Route registry guard: fails when a registered route is missing from RBAC and cross-tenant matrices | SEC-05, SEC-06 | Needed |
| ST-03 | Cross-tenant matrix across every route with nested IDs | SEC-06, T4, E4 | Partial |
| ST-04 | Cross-workspace reference attempts (layer member, step target, service policy, ingest source service, config references) | SEC-06, T4 | Partial |
| ST-05 | Query audit for `workspace_id` predicates on all tenant tables | SEC-06, R9 | Needed (review checklist only) |
| ST-06 | CSRF: mismatched Origin returns 403; missing Origin behavior documented; login with foreign Origin returns 403 | SEC-03, S5 | Needed |
| ST-07 | Cookie flags in development, test, production, and https base URL modes | SEC-02, S2 | Needed |
| ST-08 | Session storage hash-only; logout, expiry (fixed clock), member removal, and password reset revoke sessions | SEC-02, E3, SEC-12 | Partial (logout/login covered; expiry and reset revocation needed) |
| ST-09 | Login hardening: Argon2id PHC output, short password rejection, generic 401, login rate limit 429 | SEC-01, SEC-10, S1 | Partial (hashing unit-tested; limiter and dummy-hash timing missing) |
| ST-10 | API token tests: one-time display, hashed storage, owner-only owner tokens, revocation, creator removal does not revoke | SEC-04, E2, E3, R11 | Partial |
| ST-11 | On-call resolution: DST rotation, override ordering, randomized determinism | SCH-03, SCH-04 | Exists (`internal/schedule`) |
| ST-12 | DST edge table: nonexistent handover time, repeated hour, midnight gap, skipped date | SCH-04, gap 12 | Needed |
| ST-13 | Ingest mappings and rejections for PagerDuty, Alertmanager, Uptime Kuma (unknown key, malformed, oversized, rate limit, no-match ack/resolve) | ING-02 to ING-06, S4 | Partial (`TestIngestMappings` covers mappings; rejections partly covered by handler logic) |
| ST-14 | Dedupe and flapping table tests (open/acked/resolved, 300s boundary, per-service scope) | ING-05 | Partial (dedupe covered in lifecycle test; boundary timing needed) |
| ST-15 | Concurrent worker race: two workers, one job, one escalation event and one delivery | ESC-03, OPS-05 | Exists (`TestWorkerCrashRaceAndSuppression`) |
| ST-16 | Lease reclaim after simulated crash: not claimable before 2m, reclaimed with `attempts=2` | NOT-03, R10 | Exists (store-level in `TestWorkerCrashRaceAndSuppression`) |
| ST-17 | Subprocess `kill -9` crash-point matrix with real worker restarts | ESC-03, OPS-05 | Needed |
| ST-18 | Ack/resolve races: parallel acks, ack vs resolve, ack cancels pending step and leased delivery, in-flight request at ack | ESC-04, ACK-04, R10 | Partial (ack cancels pending step and leased delivery, tested; parallel acks, ack-vs-resolve, and in-flight send still untested) |
| ST-19 | Retry/backoff and max attempts: 5 failures -> failed + `delivery_failed`; no retry after cancel | NOT-04 | Partial (mark-failed path not directly asserted) |
| ST-20 | Quiet hours and maintenance windows: suppressed rows, critical bypass, maintenance overrides critical, window boundaries, midnight wrap | NOT-06, NOT-07 | Partial (`TestWorkerCrashRaceAndSuppression` covers quiet hours and maintenance suppression; boundary cases needed) |
| ST-21 | Channel secret at rest: round-trip, tamper, wrong key, nonce uniqueness, secret absent from responses/config/logs | SEC-07, T6, I1 | Partial (storage and crypto tested; log capture needed) |
| ST-22 | Log redaction capture over a full flow (ack token, ingest key, secret, session) | SEC-09, I2 | Needed |
| ST-23 | Ack capability lifecycle: 404/410/200, ack idempotency, 409 on resolved, token expiry at 7 days, no state change on GET | ACK-01, ACK-03 | Partial (`TestPostmortemActionItemsMetricsAndAckLink`, `TestWorkerEndToEndWebhookDeliveryAndAckLink`) |
| ST-24 | HTML ack page form POST (`action=ack|resolve`, 303 redirect) and 320px/resolved/expired rendering | ACK-02, ACK-03 | Needed |
| ST-25 | Stored XSS and SQL injection strings rendered as text or rejected | SEC-08, T1, T2 | Needed |
| ST-26 | Security headers, CSP, and HSTS assertions | SEC-09 | Needed |
| ST-27 | Startup validation table: each environment variable boundary and production placeholder rejection | SEC-11, S7 | Needed |
| ST-28 | Bootstrap: creates only when no users; second run no-op; concurrent startup behavior | SEC-11, S7 | Partial (single-run covered by test env/setup; concurrency needed) |
| ST-29 | Rate limits for login, ack POST, and ingest per-source; `H6N_TRUST_PROXY` behavior | SEC-10, R1 | Needed |
| ST-30 | Panic recovery returns sanitized 500 envelope with request_id | SEC-08, A10 | Needed |
| ST-31 | Config apply: export/apply/round-trip, reference 400s, partial-write behavior, counters, layer/override pruning | OPS-11, gap 4 | Partial (`TestConfigExportApply`; gap-specific tests needed) |
| ST-32 | Importer safety: fake sources see only GET, cross-host redirect/paging refused, bad token error, bad region error | OPS-12, R12 | Partial (planning and cross-host paging tested; apply path untested) |
| ST-33 | Backup/restore drill | OPS-06, R4 | Needed (manual) |

## 7. Assumptions and review triggers

Assumptions:

- Production runs behind TLS termination. `H6N_ENV=production` now refuses a non-https `H6N_BASE_URL`, but h6n itself does not terminate TLS.
- PostgreSQL is operated by the same team with a least-privilege runtime role and an owner role for migrations.
- Owner and admin accounts are trusted with configuration, including outbound webhook URLs and channel secrets.
- Workspace members, including viewers, are trusted with incident data, including raw alert payloads and postmortem notes.

Review this threat model when any of the following changes:

- a new channel type, ingest source, authentication method, or outbound network call is added;
- config apply, delivery leasing/cancellation, audit coverage, or API token binding changes;
- PostgreSQL RLS, composite foreign keys, webhook signing, or per-user notification routing is introduced;
- rate limiting moves out of process or multiple replicas become a documented deployment mode;
- before tagging v1.0.0, with ST-01 to ST-33 completed or explicitly accepted.
