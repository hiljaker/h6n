# ADR 0004: Auth and tenancy

- **Status:** Accepted; implemented in `internal/secure/secure.go`, `internal/store/identity.go`, `internal/api/server.go`, `internal/api/handlers_auth.go`, `internal/api/handlers_workspace.go`
- **Date:** 2026-12-25
- **Deciders:** h6n maintainers
- **Related:** [threat-model.md](../threat-model.md), [srs.md](../srs.md) SEC- requirements, [operations.md](../operations.md), [`api/openapi.yaml`](../../api/openapi.yaml)

## Context

h6n is self-hosted and holds data that matters during an outage: schedules, escalation policies, channel secrets, API tokens, ingest keys, incident history, and postmortem notes. It has three kinds of callers:

- **People in a browser** using the embedded dashboard with a session cookie.
- **Automation** using API tokens (`h6n_...`) against `/api/v1`.
- **Unauthenticated or capability-bearing callers**: ingest endpoints authenticate with a per-source key; the public acknowledge page and JSON ack API use a per-incident capability token.

h6n supports local accounts only. There is no SSO, OAuth, or Slack app. The data model is workspace-scoped ("workspace" is the tenant); v0.1 bootstraps one workspace per install and has no workspace management API.

## Decision

### 1. Identities and workspaces

- `users` are global identities: `email` (unique on `lower(email)`), `name`, `password_hash`.
- `workspaces` have `id`, `name`, and unique `slug`.
- `workspace_members` maps `(workspace_id, user_id)` to a `role` in `owner`, `admin`, `responder`, `viewer` (primary key `(workspace_id, user_id)`).
- Tenant-owned tables (`schedules`, `schedule_layers`, `schedule_overrides`, `escalation_policies`, `escalation_steps`, `services`, `ingest_sources`, `channels`, `incidents`, `incident_events`, `escalation_jobs`, `notification_deliveries`, `postmortem_action_items`, `ack_tokens`, `maintenance_windows`, `audit_events`, `api_tokens`, `sessions`, `workspace_settings`) carry `workspace_id NOT NULL`.
- `workspace_id` for authorization comes only from the session or API token. The only place a client supplies it is `POST /api/v1/auth/login`, where `workspace_slug` selects a membership when a user belongs to more than one workspace.
- **Foreign keys are single-column** (`REFERENCES users`, `REFERENCES schedules`, and so on) and do not include `workspace_id`. Same-workspace references are enforced in application code (for example layer member checks, step target checks, service policy checks). Composite foreign keys are a v0.2 hardening item (gap 14 in [docs/README.md](../README.md)).

### 2. Local accounts and Argon2id

- Passwords are hashed with **Argon2id** (`golang.org/x/crypto/argon2`): memory 64 MiB (`m=65536` KiB), iterations `t=3`, parallelism `p=2`, 16-byte random salt, 32-byte key, stored as a PHC string (`$argon2id$v=19$m=65536,t=3,p=2$...$...`). Verification compares in constant time.
- `secure.HashPassword` enforces a minimum of 8 characters. The member handlers enforce **12 to 200 characters** for account creation (`POST /api/v1/members`) and password reset (`PATCH /api/v1/members/{memberId}`).
- `POST /api/v1/auth/login` normalizes the email, looks up the user, and verifies the password. Unknown email and wrong password both return `401 INVALID_CREDENTIALS` ("invalid email or password"). There is no rehash-on-login and no dummy-hash verification for unknown emails; the timing difference is a known gap (SEC-01).
- Passwords are never logged or returned, and `User.PasswordHash` is `json:"-"`.

### 3. Sessions and the `h6n_session` cookie

- `POST /api/v1/auth/login` selects the workspace: the requested `workspace_slug` if given (unknown slug returns `401 INVALID_CREDENTIALS`), the only membership if there is one, or `400 WORKSPACE_REQUIRED` when the user belongs to several workspaces and no slug was supplied. Users with no membership get `403 NO_WORKSPACE`.
- A session token is 32 random bytes from `crypto/rand`, encoded with unpadded base64url (256 bits). Only `SHA-256(token)` is stored in `sessions` with `user_id`, `workspace_id`, `expires_at = now + 7 days`, and optional `revoked_at`.
- Cookie: `h6n_session`, `Path=/`, `HttpOnly`, `SameSite=Lax`, `MaxAge` 7 days, `Secure` when `H6N_ENV=production` **or** `H6N_BASE_URL` starts with `https://`.
- A request is authenticated with the cookie when no `Authorization: Bearer` header is present. The session is valid if `revoked_at IS NULL`, `expires_at > now`, and the user still has a membership in the session's workspace; the role is read from `workspace_members` on every request, so role changes apply immediately.
- There is no idle timeout and no token rotation on privilege change.
- `POST /api/v1/auth/logout` is unauthenticated: if a session cookie is present it sets `revoked_at`, clears the cookie, and returns `204`.
- Removing a member or resetting their password revokes that user's sessions in the calling workspace. An audit row `auth.login` is written on login.
- The worker purges sessions that expired or were revoked more than one day ago (`PurgeExpiredSessions`, hourly).

### 4. CSRF protection

- Unsafe methods (`POST`, `PUT`, `PATCH`, `DELETE`) on `/api/v1` and on the public `/ack` routes pass through `originGuard`:
  - no `Origin` header -> allowed (non-browser clients, curl, server-to-server);
  - `Origin` equal to the origin of `H6N_BASE_URL`, or to the request's own host origin (`https` when the request is TLS or `H6N_BASE_URL` is https) -> allowed;
  - anything else -> `403 ORIGIN_NOT_ALLOWED`.
- The check applies to bearer-token requests too when an `Origin` header is present, and to `POST /api/v1/auth/login`.
- `SameSite=Lax` is a second layer; browsers send `Origin` on cross-site POSTs, so cross-site form or fetch requests are rejected.
- **Known gap:** a cookie-authenticated unsafe request with no `Origin` header is allowed rather than rejected. The control relies on browsers always sending `Origin` for cross-site unsafe requests and on `SameSite=Lax`, not on failing closed.
- Safe methods (`GET`, `HEAD`, `OPTIONS`) never change state. This is why capability links look up with `GET` and change state only through `POST`.
- No CORS headers are emitted; the dashboard is same-origin.

### 5. API tokens

- Format: `h6n_` plus 32 random bytes encoded as unpadded base64url. `POST /api/v1/api-tokens` returns the plaintext once in `token`; only `SHA-256(token)` and `token_prefix` (the first 12 characters, `h6n_` plus 8) are stored.
- Transport: `Authorization: Bearer h6n_...`. Lookup resolves the token role and workspace from `api_tokens` where `revoked_at IS NULL` and updates `last_used_at` on every authenticated request. No checks against the creator's membership are made; `created_by` is informational.
- Role rules: listing, creating, and revoking require admin or owner. Only an owner can create an `owner` token (`403` otherwise); an admin can create `admin`, `responder`, or `viewer` tokens. Because admin is the highest non-owner role, no caller can create a role above their own.
- `DELETE /api/v1/api-tokens/{tokenId}` sets `revoked_at`; revoking an already-revoked or unknown token returns `404`. Revoked tokens are rejected on the next request.
- API tokens are independent of sessions: logging out, removing the creator from the workspace, or resetting their password does **not** revoke them. Revoke tokens explicitly (gap 15).

### 6. RBAC

Authorization is checked server-side on every request after authentication. Two route groups use `requireAuth(minRole)`, one uses `requireRole(RoleAdmin)` inside the viewer group, and handlers enforce owner-only restrictions.

| Capability | viewer | responder | admin | owner |
| --- | --- | --- | --- | --- |
| Read incidents, schedules, policies, services, channels (no secrets), members, settings, maintenance windows, ingest sources | yes | yes | yes | yes |
| Acknowledge/resolve incidents, add notes, edit postmortem, add/update/delete action items | no | yes | yes | yes |
| Manage schedules, layers, overrides, escalation policies, services, ingest sources | no | no | yes | yes |
| Manage channels and send channel tests | no | no | yes | yes |
| Update quiet hours; manage maintenance windows | no | no | yes | yes |
| Create members, remove non-owner members, change roles below owner | no | no | yes | yes |
| Grant, change, or remove the `owner` role | no | no | no | yes |
| List, create, revoke API tokens (owner tokens: owner only) | no | no | yes | yes |
| Export/apply config (`GET`/`PUT /api/v1/config`) | no | no | yes | yes |
| List audit events (`GET /api/v1/audit-events`) | no | no | yes | yes |

- Demoting or removing the last `owner` returns `409 LAST_OWNER`.
- Unauthenticated `/api/v1` requests return `401 UNAUTHENTICATED` with `WWW-Authenticate: Bearer`; insufficient role returns `403 FORBIDDEN`; missing or cross-workspace resources return `404 NOT_FOUND`.
- `GET /api/v1/audit-events` is implemented and admin-only but is not yet in `api/openapi.yaml` (gap 6).

### 7. Tenant isolation without PostgreSQL RLS

Tenant isolation is enforced by explicit `workspace_id` predicates in every SQL statement plus application-level checks. **PostgreSQL Row-Level Security is deliberately not used.**

Why explicit scoping:

- **No hidden behavior.** A reviewer can see the tenant predicate in every query. With RLS the effective filter depends on session settings, roles, and policies that are not visible at the call site.
- **Connection-pool pitfalls.** RLS usually relies on a per-connection setting (`SET LOCAL app.workspace_id`). With `pgxpool`, a missed or mis-scoped `SET` either denies valid work or, with session-level settings, can silently reuse another tenant's context.
- **Operational simplicity.** Table owners and `BYPASSRLS` roles bypass policies; migrations, backups, and admin scripts would need role and policy management. Small teams gain little from that complexity.
- **Debuggability.** `EXPLAIN`, slow-query logs, and manual `psql` queries show exactly what is filtered.

Rules that make explicit scoping hold:

1. Every tenant table has `workspace_id NOT NULL`; tenant indexes lead with `workspace_id` where lookups are tenant-scoped.
2. Store methods take `workspaceID` as an explicit argument; there is no "get by ID without workspace" helper for tenant tables.
3. Handlers derive `workspace_id` from the authenticated principal, never from request bodies or path parameters.
4. Writes validate referenced objects belong to the workspace (layer members, override users, step targets, service policies, ingest source services, config references). Because foreign keys are single-column, these checks are the only guard against cross-workspace references (gap 14).
5. Lookups that do not match the caller's workspace return `404`.
6. Background work carries `workspace_id` on jobs and deliveries and filters channels, incidents, and services by it.
7. `TestAuthRBACAndTenantIsolation` and other integration tests exercise cross-workspace reads and writes on the main resources. A route-registry-enforced full matrix is still pending.
8. RLS can be added later as defense in depth without removing explicit predicates. It is not part of v1.

### 8. Channel secrets and capability tokens at rest

- **Channel secrets** (Telegram bot token, SMTP password, Slack/Discord/generic webhook URL) are encrypted with **AES-256-GCM** before storage in `channels.secret_enc`: `base64url(nonce || ciphertext)` with a fresh 96-bit nonce per encryption; empty plaintext is stored as an empty string (for example `log` channels).
- **Key:** `H6N_SECRET_KEY` (standard base64 of exactly 32 bytes) when set; otherwise HKDF-SHA256 over `H6N_SESSION_SECRET` with nil salt and info `"h6n channel secret encryption v1"`.
- **Capability tokens** are 24 random bytes; `ack_tokens` stores both `token_hash` (SHA-256, for lookup) and `token_enc` (AES-GCM, so the worker can rebuild the acknowledge URL). Ingest keys and API tokens are stored as SHA-256 hashes only.
- Secrets are never returned by channel endpoints, config export, incident detail, or logs. A decryption failure (wrong key, tampered row) produces `secret cannot be decrypted (was the key changed?)`; deliveries for the channel fail and the admin must re-enter the secret. Channel tests return `{ok:false, detail}` with that message.
- Changing `H6N_SECRET_KEY`, or `H6N_SESSION_SECRET` when `H6N_SECRET_KEY` is unset, makes existing channel secrets and encrypted ack tokens undecryptable. Re-enter channel secrets; existing ack links in notifications still work because lookup uses the hash, but the worker can no longer rebuild old links.
- The access log redacts `/ack/...`, `/api/v1/ack/...`, `/integrations/alertmanager/...`, and `/integrations/uptime-kuma/...` paths.

### 9. First-run bootstrap

- `h6n serve` runs bootstrap when both `H6N_BOOTSTRAP_EMAIL` and `H6N_BOOTSTRAP_PASSWORD` are set. `BootstrapIfEmpty` opens a transaction, counts `users`, and returns without changes if any user exists. Otherwise it creates the workspace (`H6N_WORKSPACE_NAME`, `H6N_WORKSPACE_SLUG`), the owner user, an `owner` membership, and default workspace settings (quiet hours disabled, 22:00 to 07:00 UTC).
- The password hash is computed before the transaction; startup fails if `HashPassword` fails (for example fewer than 8 characters; production validation requires 12 or more). In production (`H6N_ENV=production`) with `H6N_BOOTSTRAP_EMAIL` set, startup fails if the password is shorter than 12 characters or contains `change-me`.
- Bootstrap logs the workspace slug and owner email once; it never logs the password.
- **Known gap:** there is no advisory lock. Two processes starting simultaneously against an empty database can both pass the `count(*) = 0` check; the unique constraints on `users.email` and `workspaces.slug` reject one of them (the failing process exits with an error).
- If a user already exists, bootstrap variables are ignored. Operators should remove them after first login.

### 10. Rate limits and proxies

- In-memory token buckets keyed by `prefix + client IP` and evaluated with the injected clock: login 10/minute (burst 10); capability `POST /ack/{token}` and `POST /api/v1/ack/{token}` 60/minute; ingest per source `H6N_INGEST_RATE_PER_MINUTE` (default 120, `0` disables). Exceeding a limit returns `429 RATE_LIMITED` with `Retry-After: 60`.
- `H6N_TRUST_PROXY=false` by default: the client IP is the TCP peer. `H6N_TRUST_PROXY=true` configures Gin to trust `X-Forwarded-For` from any address (`0.0.0.0/0`, `::/0`), so enable it only behind a reverse proxy that overwrites the header.
- Limits are per process and reset on restart. Stale buckets are pruned only when the map exceeds 4,096 entries.

### 11. Credential lifecycle

- `PATCH /api/v1/members/{memberId}` accepts `role`, `password` (12 to 200 characters), or both. A password change updates the global `users.password_hash` and revokes the user's sessions in the calling workspace. A user's password is therefore shared across workspaces, while session revocation is workspace-scoped.
- No self-service password change exists; there is no dashboard control for resetting another member's password (the dashboard supports add member, change role, remove member).
- Removing a member deletes the membership and revokes their sessions in the workspace. It does not delete the `users` row; the person may remain in `rotation_members` and still resolve as on-call until a layer is edited (known limitation).
- API tokens are not revoked by password reset or member removal.

### 12. Multi-workspace note

The schema allows a user to belong to several workspaces, and login accepts `workspace_slug`. `POST /api/v1/members` with an existing global email adds a membership (and updates the display name) without changing the password. There is no API or CLI to create additional workspaces or remove a workspace; the bootstrap workspace (or the demo seed workspace) is the supported v0.1 deployment.

## Consequences

### Positive

- No OAuth, SSO, or chat platform dependency for authentication.
- Opaque, revocable sessions and API tokens; no JWTs.
- Stolen database dumps do not directly yield plaintext session tokens, API tokens, ingest keys, or channel secrets.
- Tenant scoping is visible in every query and exercised by integration tests.
- CSRF protection is a small, understandable Origin check plus SameSite=Lax.

### Negative and risks

- **A missing `workspace_id` predicate or membership check is a cross-tenant leak.** Single-column FKs do not backstop it; tests and review do.
- **Cookie-auth writes without an `Origin` header are allowed.** Browsers send `Origin` cross-site; non-browser clients are unaffected by CSRF.
- **API tokens outlive creators and password resets** unless revoked manually.
- **Login timing can reveal whether an email exists**, because unknown emails skip Argon2id.
- **Removed members can remain on call** in existing rotation layers until edited.
- **Rate limits are per process and reset on restart.**
- **Key rotation breaks stored secrets** (channel secrets and encrypted ack tokens).

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| PostgreSQL RLS as primary isolation | Hidden behavior, pool-context pitfalls, owner/migration complexity, harder debugging. Can be added later. |
| Composite `(workspace_id, id)` foreign keys | Designed in an earlier draft but not in `0001_init.up.sql`; a v0.2 migration candidate. |
| JWT sessions | Hard to revoke, key management overhead, no benefit for same-origin use. |
| Plaintext or fast-hash tokens/keys | A database leak would expose live credentials. |
| bcrypt or scrypt | Argon2id is the current memory-hard recommendation and is in `golang.org/x/crypto`. |
| Double-submit CSRF cookie | Origin check plus SameSite=Lax and POST-only state changes is simpler for a same-origin JSON API. |
| OAuth/OIDC login | Out of scope; local accounts only. |
| Creator-bound API tokens (permission = intersection with creator membership) | Considered; not implemented. Tokens are independent workspace credentials. |
