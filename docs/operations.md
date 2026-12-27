# Operations guide

This guide covers installing, configuring, backing up, upgrading, and troubleshooting h6n as implemented in this repository.

- **Architecture in one line:** one Go binary (`h6n`) plus PostgreSQL 16+. The binary serves the API, ingest endpoints, the Go-rendered acknowledge page, the embedded dashboard, health endpoints, metrics, and (by default) the worker.
- **Security:** read [SECURITY.md](../SECURITY.md) and [threat-model.md](threat-model.md) before exposing an instance to the internet.
- **Migration:** for moving from Grafana OnCall or Opsgenie, see [migration-oncall.md](migration-oncall.md) and [migration-opsgenie.md](migration-opsgenie.md).

## 1. Prerequisites

- A Linux or macOS host (or Docker) with outbound HTTPS access to the providers you use.
- PostgreSQL 16 or newer (Compose starts `postgres:16-alpine`).
- A DNS name and TLS termination (reverse proxy) for any deployment beyond localhost. `H6N_ENV=production` refuses to start unless `H6N_BASE_URL` starts with `https://`.
- For building from source: Go 1.27+, Node.js 24, and pnpm 10.

## 2. Quickstart with Docker Compose

From a clean checkout:

```bash
cp .env.example .env && docker compose up --build
```

What happens (from `docker-compose.yml` and the `Dockerfile`):

- `db` runs `postgres:16-alpine` with user, password, and database `h6n`, a `pgdata` volume, and a `pg_isready` health check.
- `h6n` is built from the repository (Node 24 builds the web export, Go builds a static binary, runtime is `gcr.io/distroless/static-debian12:nonroot`). Compose passes `.env` into the container and overrides `PORT=8080`, `DATABASE_URL`/`MIGRATE_DATABASE_URL` (pointing at `db`), and `H6N_BASE_URL` (default `http://localhost:8080`).
- The container runs `serve`, which applies embedded migrations automatically and then starts the server. There is no separate migrate step.
- The container port `8080` is published on `${H6N_HTTP_PORT:-8080}`.

With the unchanged `.env.example` values, h6n runs in `development` mode on <http://localhost:8080>. Bootstrap creates workspace `default` with owner `owner@example.test` and password `change-me-now` because both bootstrap variables are set and the database has no users.

Before any real use, edit `.env`:

1. `H6N_SESSION_SECRET`: 32+ random characters, no `change-me` substring, for example `openssl rand -hex 32`.
2. `H6N_SECRET_KEY` (recommended): standard base64 of exactly 32 bytes, for example `openssl rand -base64 32`. If empty, a channel-secret key is derived from `H6N_SESSION_SECRET` with HKDF-SHA256.
3. `H6N_BOOTSTRAP_EMAIL`, a 12+ character `H6N_BOOTSTRAP_PASSWORD` without `change-me`, `H6N_WORKSPACE_NAME`, `H6N_WORKSPACE_SLUG`.
4. `H6N_BASE_URL` set to the exact public origin (for example `https://ops.example.com`). If you change `H6N_HTTP_PORT`, update this too.
5. For production: `H6N_ENV=production`. Startup then requires an `https://` `H6N_BASE_URL`, a valid session secret, and a non-placeholder bootstrap password. `H6N_ENV=production` with `http://localhost:8080` will fail to start; terminate TLS at a proxy and put the HTTPS URL in `.env` first.

After first sign-in, remove the `H6N_BOOTSTRAP_*` variables from `.env` and recreate the container (`docker compose up -d --force-recreate h6n`). They are ignored once any user exists, but the password should not stay in the environment file.

If `http://localhost:8080` returns `404` with the body `dashboard not built`, the binary was built without web assets. Use `docker compose up --build` (the Dockerfile builds `web/`), or `make web-build` before `make build` for a local binary.

## 3. Install from the binary

### 3.1 Build

```bash
make web-build      # pnpm install --frozen-lockfile && pnpm build in web/, copy web/out to internal/webui/dist
make build          # go build -trimpath -ldflags ... -o bin/h6n ./cmd/h6n
# or both:
make build-full
```

`internal/webui/dist` contains only `.gitkeep` in a fresh checkout. A binary built without `make web-build` serves the API and ack page but returns `404 dashboard not built` for dashboard routes. `h6n version` prints the build version.

### 3.2 Prepare PostgreSQL

Use a least-privilege runtime role and a separate owner role for migrations:

```sql
CREATE ROLE h6n_owner LOGIN PASSWORD 'replace-with-a-strong-password';
CREATE ROLE h6n_app LOGIN PASSWORD 'replace-with-a-strong-password';
CREATE DATABASE h6n OWNER h6n_owner;

\connect h6n
GRANT USAGE ON SCHEMA public TO h6n_app;
GRANT CONNECT ON DATABASE h6n TO h6n_app;
ALTER DEFAULT PRIVILEGES FOR ROLE h6n_owner IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO h6n_app;
ALTER DEFAULT PRIVILEGES FOR ROLE h6n_owner IN SCHEMA public
  GRANT USAGE, SELECT ON SEQUENCES TO h6n_app;
```

`MIGRATE_DATABASE_URL` (owner role) is used for migrations; `DATABASE_URL` (runtime role) is used for everything else. If you run migrations as the owner role after setting those default privileges, `h6n_app` receives DML grants on the created tables. The only extension-like dependency is `gen_random_uuid()` from core PostgreSQL 13+ (no extension required).

### 3.3 Configure the environment

h6n reads only process environment variables; it does not load `.env` itself.

```bash
cp .env.example .env
# edit .env
set -a; . ./.env; set +a
```

A production-like example:

```bash
H6N_ENV=production
H6N_BASE_URL=https://ops.example.com
DATABASE_URL=postgres://h6n_app:...@db.internal:5432/h6n?sslmode=require
MIGRATE_DATABASE_URL=postgres://h6n_owner:...@db.internal:5432/h6n?sslmode=require
H6N_SESSION_SECRET=<openssl rand -hex 32>
H6N_SECRET_KEY=<openssl rand -base64 32>
H6N_BOOTSTRAP_EMAIL=you@example.com
H6N_BOOTSTRAP_PASSWORD=<12+ characters, no "change-me">
H6N_WORKSPACE_NAME=Acme Ops
H6N_WORKSPACE_SLUG=acme
H6N_TRUST_PROXY=true    # only behind your own reverse proxy
```

### 3.4 Start

```bash
./bin/h6n serve       # migrates, then serves on :8080
./bin/h6n version
```

`serve` applies migrations on every start (a no-op when current) before opening the pool, so an explicit migrate is optional. `./bin/h6n migrate` applies migrations and exits; use it when you want migrations to run separately from serving, for example in a deploy pipeline.

### 3.5 Local demo data

```bash
make seed-demo
# equivalent: DATABASE_URL=... go run ./cmd/h6n seed --demo [--password <password>]
```

`seed --demo` migrates and creates workspace `demo`: owner `demo@h6n.local` (display name "Demo Owner"), responders `alice@h6n.local` and `bob@h6n.local`, all with the given password (default: `H6N_SEED_PASSWORD`, otherwise `h6n-demo-password`); a `log` channel `Delivery log (demo)`; schedule `Primary on-call` (`Europe/Berlin`, anchor 2026-01-05 09:00 CET, weekly, handover 09:00, members owner, Alice, Bob); policy `Default escalation` (one step at 0s to the schedule); service `checkout-api`; PagerDuty source `Checkout monitoring`; and one open incident "Checkout API latency above 2s". It prints the login, routing key, and `/v2/enqueue` endpoint. It refuses to run when `H6N_ENV=production` and is idempotent by the `demo` workspace slug (re-running prints "already exists"). Demo credentials are for local evaluation only.

### 3.6 systemd unit (example)

```ini
[Unit]
Description=h6n on-call
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
User=h6n
Group=h6n
EnvironmentFile=/etc/h6n/h6n.env
ExecStart=/usr/local/bin/h6n serve
Restart=on-failure
RestartSec=2
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

Keep `/etc/h6n/h6n.env` readable only by root and the `h6n` user. The unit runs `serve`, which applies migrations on start. For a separate migration step run `/usr/local/bin/h6n migrate` with the same environment before restarting.

### 3.7 Reverse proxy

Terminate TLS at a reverse proxy and forward to `127.0.0.1:8080`.

Caddy example:

```
ops.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

Notes:

- `H6N_BASE_URL` must equal the public origin. The CSRF Origin guard accepts that origin, the request's own host origin, or an origin listed in `H6N_ALLOWED_ORIGINS`; a mismatch (for example using `http://127.0.0.1:8080` when the base URL is `http://localhost:8080`, or a proxy that rewrites `Host`) causes `403 ORIGIN_NOT_ALLOWED` on writes. Ack links also use the base URL.
- `H6N_TRUST_PROXY=true` makes Gin trust `X-Forwarded-For` from any address. Enable it only when every request reaches h6n through a proxy that overwrites that header; otherwise clients can spoof their IP and evade login and ack rate limits.
- Do not cache `/api/`, `/ack/`, `/integrations/`, `/v2/`, `/healthz`, `/readyz`, or `/metrics`.
- Ingest keys for Alertmanager and Uptime Kuma appear in URL paths (`/integrations/.../{key}`). h6n redacts them in its own access log; disable or scrub access logging at the proxy for those paths.
- h6n does not terminate TLS itself. `H6N_ENV=production` refuses a non-https `H6N_BASE_URL`.

### 3.8 Managed deployment: Vercel (dashboard) + Railway (h6n) + Neon (PostgreSQL)

Templates: [`.env.development.example`](../.env.development.example) for local development and [`.env.production.example`](../.env.production.example) for Railway. Generate real secrets with `openssl rand -hex 32` (`H6N_SESSION_SECRET`), `openssl rand -base64 32` (`H6N_SECRET_KEY`), and `openssl rand -hex 16` (`H6N_BOOTSTRAP_PASSWORD`). The production template uses `change-me` placeholders for `H6N_BASE_URL`, `H6N_SESSION_SECRET`, and `H6N_BOOTSTRAP_PASSWORD`, and startup refuses them while `H6N_ENV=production`.

1. **Neon:** create a project or development branch. Copy the **pooled** connection string (host contains `-pooler`) to `DATABASE_URL` and the **direct** connection string to `MIGRATE_DATABASE_URL`. Neon runs PgBouncer in transaction mode; h6n uses transaction-safe SQL only, and migrations use the direct connection.
2. **Railway:** create a service from this repository with the Dockerfile builder (root `Dockerfile`), which builds the web export and the Go binary. In Variables (Raw Editor), paste `.env.production.example` and replace every placeholder: set `H6N_BASE_URL` to the final Vercel production origin (`https://`, no trailing slash), keep `H6N_TRUST_PROXY=true`, and use `/readyz` as the healthcheck path. Railway injects `PORT`. On first start h6n runs migrations with `MIGRATE_DATABASE_URL`, then bootstraps the owner and workspace while the database has no users; remove `H6N_BOOTSTRAP_*` after first sign-in and redeploy.
3. **Vercel:** import the same repository with Root Directory `web` and Framework Preset Next.js. Add the `RAILWAY_BACKEND_URL=https://<railway-public-domain>` environment variable (Production, and Preview if you deploy previews; no trailing slash). [`web/vercel.ts`](../web/vercel.ts) rewrites `/api/:path*` and `/ack/:path*` to Railway and disables CDN caching for them, so the browser stays on the Vercel origin: the session cookie stays same-origin and the CSRF `Origin` check matches `H6N_BASE_URL`, with no CORS. Deploy, then restart Railway with that Vercel production URL as `H6N_BASE_URL` so ack links point at the public dashboard.
4. **Previews and custom domains:** Vercel preview deployments have their own origins. If preview writes return `403 ORIGIN_NOT_ALLOWED`, add the exact preview origins to `H6N_ALLOWED_ORIGINS` on Railway (comma-separated, no paths). When switching domains, keep the canonical origin in `H6N_BASE_URL` and list old origins in `H6N_ALLOWED_ORIGINS` during cutover. `H6N_ALLOWED_ORIGINS` only widens the CSRF Origin check; it does not add CORS headers.
5. **Ingest and health:** send PagerDuty, Alertmanager, and Uptime Kuma events directly to the Railway URL, not the Vercel rewrite (only `/api` and `/ack` are proxied). `/healthz`, `/readyz`, and `/metrics` are served by Railway directly; `/metrics` is unauthenticated, so do not expose it on the public internet.
6. **Local development:** `.env.development.example` works either against local PostgreSQL with `docker compose up --build` or against a Neon development branch through a local `go run ./cmd/h6n serve` (Compose pins `DATABASE_URL` to its own `db` service).

## 4. Environment variables

| Variable | Default / example | Required | Notes |
| --- | --- | --- | --- |
| `H6N_ENV` | `development` | No | `development`, `test`, or `production`. Production enforces an https base URL, a strong session secret, non-placeholder bootstrap password, and `Secure` cookies. |
| `PORT` | `8080` | No | HTTP listen port (1 to 65535). |
| `H6N_BASE_URL` | `http://localhost:8080` | Yes in practice | Public origin for the dashboard, ack links, and Origin checks. Trailing slash is trimmed. Production requires `https://`. |
| `DATABASE_URL` | `postgres://h6n:h6n@localhost:5432/h6n?sslmode=disable` | Yes | Runtime PostgreSQL connection string. Required by every subcommand (including import preview, which validates it but does not connect). |
| `MIGRATE_DATABASE_URL` | unset | No | Owner-role connection used for migrations; defaults to `DATABASE_URL`. |
| `H6N_SESSION_SECRET` | example placeholder | Yes in production | 32+ characters without `change-me` in production. In development/test an empty value falls back to a fixed development secret. Used as HKDF input for channel-secret encryption when `H6N_SECRET_KEY` is unset. Rotating it does not invalidate sessions by itself. |
| `H6N_SECRET_KEY` | unset | Recommended | Standard base64 of exactly 32 bytes. Dedicated AES-256-GCM key for channel secrets and encrypted capability tokens. Changing it makes stored values undecryptable. |
| `H6N_BOOTSTRAP_EMAIL` | `owner@example.test` | First start only | Bootstrap owner email. Bootstrap runs only when this and the password are both set and the database has zero users. |
| `H6N_BOOTSTRAP_PASSWORD` | `change-me-now` | First start only | In production must be 12+ characters and must not equal or contain `change-me`. Remove after first login. |
| `H6N_WORKSPACE_NAME` | `My team` | First start only | Name of the bootstrapped workspace. |
| `H6N_WORKSPACE_SLUG` | `default` | First start only | Slug of the bootstrapped workspace; `--workspace` for importers. |
| `H6N_WORKER_ENABLED` | `true` | No | Anything other than the exact string `false` enables the worker in this process. Set `false` on web instances when running a dedicated worker. |
| `H6N_WORKER_INTERVAL` | `2s` | No | Poll interval; must be at least `100ms`. |
| `H6N_DELIVERY_MAX_ATTEMPTS` | `5` | No | Total attempts per delivery, 1 to 20; stored on each delivery row when created. |
| `H6N_INGEST_RATE_PER_MINUTE` | `120` | No | Per ingest source key token bucket (0 to 1,000,000; `0` disables). |
| `H6N_LOG_LEVEL` | `info` | No | `debug`, `info`, `warn`, `error`. JSON logs go to stdout. |
| `H6N_TRUST_PROXY` | `false` | No | Exact string `true` trusts `X-Forwarded-For` from any peer for rate limits and logs. |
| `H6N_ALLOWED_ORIGINS` | unset | No | Comma-separated exact browser origins (`scheme://host[:port]`, no path) accepted by the CSRF Origin check in addition to `H6N_BASE_URL` and the request host. Not a CORS allowlist. Invalid entries fail startup. |

Compose-only variables: `H6N_HTTP_PORT` (host port published for the container, default `8080`), `VERSION` (build arg), and `H6N_SEED_PASSWORD` (optional `seed --demo` password).

## 5. Bootstrap and first login

- `h6n serve` runs bootstrap when `H6N_BOOTSTRAP_EMAIL` and `H6N_BOOTSTRAP_PASSWORD` are both non-empty. If the `users` table is empty, it creates the workspace (name and slug from env), the owner, an `owner` membership, and default settings (quiet hours disabled, 22:00 to 07:00 UTC) in one transaction. If any user exists, it does nothing (the variables are ignored).
- There is no advisory lock; start one instance against an empty database before adding more. Two simultaneous first starts can collide on the unique email or slug, and one process exits with an error.
- After first login:
  1. Add members in Settings (or `POST /api/v1/members`); passwords need 12+ characters.
  2. Add at least one channel and run its test.
  3. Create an On-call schedule, an escalation policy, a service, and an ingest source.
  4. Remove `H6N_BOOTSTRAP_*` from the environment and restart.
- Password reset for an existing or imported user is done with `PATCH /api/v1/members/{memberId}` and `{"password":"..."}` (admin/owner). It revokes that user's sessions in the workspace. The dashboard has no reset control yet. API tokens are not revoked.

## 6. Notification channels

Channels are workspace-level destinations. Every fired escalation step creates one delivery for each enabled channel (subject to quiet hours and maintenance windows). Channel secrets are encrypted with AES-256-GCM and never returned by the API.

Create channels from the dashboard Channels tab or the API. Example:

```bash
curl -sS -X POST "$H6N_BASE_URL/api/v1/channels" \
  -H "Authorization: Bearer $H6N_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Ops Telegram","type":"telegram","config":{"chat_id":"-1001234567890"},"secret":"123456:ABC..."}'
```

A secret is required at creation for Telegram, Slack, Discord, and webhook channels, and for SMTP when `config.username` is set. Test any channel with the Test button or `POST /api/v1/channels/{channelId}/test`.

### 6.1 Telegram (recommended Slack-free path)

1. In Telegram, open `@BotFather`, run `/newbot`, and copy the bot token (the channel `secret`).
2. Create a group for on-call and add the bot to it. Everyone who should see pages and act on them belongs in the group.
3. Find the group `chat_id` (negative, often starting with `-100`): send a message in the group, then call `https://api.telegram.org/bot<TOKEN>/getUpdates` and read `result[].message.chat.id`.
4. Create a channel: `type: "telegram"`, `config: {"chat_id": "<chat_id>"}`, `secret: "<bot token>"`.
5. Run the channel test (sends a test message with no incident data).
6. Trigger a test incident. The message includes an inline URL button "Acknowledge / view incident" that opens `/ack/{token}` in the phone browser.

Acknowledging is capability-based: h6n cannot tell which Telegram user tapped the button. Anyone in the group can open the link and press Acknowledge or Resolve. A bot can post only in groups it belongs to and is allowed to send in.

### 6.2 SMTP email

- `config`: `host` (required), `from` (required), `to` (required; comma-separated recipients allowed), `port` (optional integer 1 to 65535; defaults to 587 in the sender), `username` (optional), `tls` (`""`, `starttls`, `tls`, `none`).
- `secret`: SMTP password. Required when `username` is set. Authentication uses `AUTH PLAIN` only when a username is configured.
- TLS modes: `tls` = implicit TLS from connect (conventionally port 465); `starttls` = STARTTLS required (conventionally port 587, fails if the server does not offer it); `none` = plaintext; empty = STARTTLS if the server offers it, otherwise plaintext.
- Subject is `[h6n] <SEVERITY> <status>: <summary>` truncated to 180 bytes with CR/LF replaced by spaces; body is plain text including "Acknowledge or resolve: <link>".
- Deliverability depends on your relay and DNS (SPF, DKIM, DMARC). Treat email as best effort and add a second channel for critical services.

### 6.3 Slack incoming webhook

1. Create an incoming webhook for the target Slack channel and copy its URL.
2. Create a channel: `type: "slack"`, `config: {}`, `secret: "<webhook URL>"`.
3. No Slack app install or OAuth is needed. The payload has `text` plus `blocks`: a code-formatted section and, when an ack URL exists, an actions block with a URL button "Acknowledge / view". URL buttons open the link; they are not interactive callbacks.

### 6.4 Discord incoming webhook

1. In Discord: Channel settings -> Integrations -> Webhooks -> New Webhook, then copy the URL.
2. Create a channel: `type: "discord"`, `config: {}`, `secret: "<webhook URL>"`. Messages are sent as `content` text including the ack link.

### 6.5 Generic webhook

- `type: "webhook"`, `config: {}`, `secret: "<http(s) URL>"`.
- h6n sends `POST` JSON: `event` (`"incident.notification"`), `workspace`, `service`, `summary`, `severity`, `status`, `triggered_at` (RFC 3339), `target_name`, `target_email`, `ack_url`, and `text` (the shared plain-text body).
- No HMAC signature and no idempotency key are sent. Receivers must tolerate duplicate deliveries (at-least-once) and should rely on an unguessable URL plus network controls for authenticity.
- Restrict outbound egress from the h6n host to destinations you expect.

### 6.6 Log channel

`type: "log"` needs no secret. It writes one structured log line per notification (channel, summary, severity, service) and reaches nobody. Use it for local testing; the demo seed uses it.

## 7. Ingest setup

Create an ingest source for a service (Services tab or `POST /api/v1/ingest-sources`). The response contains the `key` and `endpoint` once; lists show only `key_prefix` (8 characters). Keys are 32-character lowercase base32 (160 bits). Rotate a source if a key leaks; the old key stops working immediately.

### 7.1 PagerDuty Events API v2 compatible (`type: "pagerduty"`)

Use the source key as `routing_key` and post to `$H6N_BASE_URL/v2/enqueue`:

```bash
curl -sS -X POST "$H6N_BASE_URL/v2/enqueue" \
  -H 'Content-Type: application/json' \
  -d '{
    "routing_key": "<ingest key>",
    "event_action": "trigger",
    "dedup_key": "checkout-latency-prod",
    "payload": {
      "summary": "Checkout latency above 2s",
      "source": "checkout",
      "severity": "critical"
    }
  }'

# later: acknowledge or resolve the same dedupe key
curl -sS -X POST "$H6N_BASE_URL/v2/enqueue" \
  -H 'Content-Type: application/json' \
  -d '{"routing_key":"<ingest key>","event_action":"resolve","dedup_key":"checkout-latency-prod"}'
```

- Accepted events return `202 {"status":"success","message":"Event processed","dedup_key":"..."}`. A trigger without `dedup_key` returns a generated one (`auto:<hash>`).
- Unknown or non-pagerduty key returns `400` with code `INVALID_ROUTING_KEY`. Missing `payload.summary` returns `400 VALIDATION`. `acknowledge`/`resolve` with no matching active incident return `202` and change nothing.
- Severity: `critical`, `error`, `warning`, `info`; anything else becomes `error`. Summary is trimmed and truncated to 1,000 characters.
- Per-source rate limit: `H6N_INGEST_RATE_PER_MINUTE` (default 120/min) -> `429` with `Retry-After: 60`. Body limit 256 KiB -> `413`.

### 7.2 Prometheus Alertmanager v4 (`type: "alertmanager"`)

```yaml
route:
  receiver: h6n
receivers:
  - name: h6n
    webhook_configs:
      - url: https://ops.example.com/integrations/alertmanager/<ingest key>
        send_resolved: true
```

- Each alert in `alerts[]` is mapped separately: dedupe key `am:<fingerprint>` (or a hash of sorted labels if no fingerprint). `firing` creates/updates an incident; `resolved` resolves the active one. Summary is `annotations.summary`, else `labels.alertname`, else "Alertmanager alert firing". Severity comes from `labels.severity`; missing or unknown -> `error`.
- `version` may be empty or `"4"`. More than 100 alerts in one payload returns `400`. Empty `alerts` returns `202` with `processed: 0`. Unknown key returns `404`.

### 7.3 Uptime Kuma (`type: "uptime_kuma"`)

Add a Webhook notification to the monitor with POST URL `https://ops.example.com/integrations/uptime-kuma/<ingest key>` and a JSON body that contains:

- `monitor.name` (required),
- `heartbeat.status` (`0` = down, `1` = up), and optionally `msg`.

For example: `{"monitor":{"name":"checkout"},"heartbeat":{"status":0},"msg":"connect timeout"}`. Down creates an incident with severity `error` and summary `<name> is down[: msg]`; up resolves it; any other status returns `202 {"status":"ignored"}`. Unknown key returns `404`; missing `monitor.name` returns `400`.

## 8. Monitoring h6n itself

- `GET /healthz`: `200 {"status":"ok"}` whenever the process is serving. Use for liveness probes.
- `GET /readyz`: pings PostgreSQL (2s timeout). `200 {"status":"ready","database":"ready"}` or `503 {"status":"unavailable","database":"error"}`. Use for readiness probes and external checks.
- `GET /metrics`: Prometheus text format, unauthenticated at the app. Restrict access at the network or proxy layer.

Metrics exposed (`internal/metrics/metrics.go`):

| Metric | Type | Labels |
| --- | --- | --- |
| `h6n_http_requests_total` | counter | `method`, `route`, `status` |
| `h6n_http_request_duration_seconds` | histogram | `method`, `route` |
| `h6n_incidents_triggered_total` | counter | none |
| `h6n_notification_deliveries_total` | counter | `channel_type`, `result` (`sent`, `failed`, or `canceled` per attempt outcome; `canceled` is a leased delivery stopped by the pre-send incident-status guard) |
| `h6n_escalation_steps_total` | counter | none (every job processed, including cancelled and skipped) |

Plus the standard Go and process collectors. There is no queue-depth or overdue-job gauge. Supplement metrics with database checks:

```sql
-- pending escalation jobs that are overdue
SELECT count(*) FROM escalation_jobs WHERE status = 'pending' AND run_at < now() - interval '1 minute';
-- deliveries stuck pending or past their lease
SELECT count(*) FROM notification_deliveries
 WHERE status IN ('pending','sending') AND next_attempt_at < now() - interval '5 minutes';
-- recent failures
SELECT status, count(*) FROM notification_deliveries WHERE created_at > now() - interval '24 hours' GROUP BY status;
```

Suggested alerts: increase of `h6n_notification_deliveries_total{result="failed"}`, `/readyz` failing twice in a row, overdue-job or stuck-delivery counts above zero, and absence of `h6n_escalation_steps_total` growth while incidents are open.

h6n cannot alert you when h6n itself is down. Section 9 covers the external path.

## 9. High availability, single points of failure, and dead-man's switch

**h6n is not your only paging path.** A self-hosted on-call tool runs on infrastructure that can fail with the systems it monitors. Treat h6n as one of at least two independent ways to reach a human for your most important alerts.

Single points of failure in a default deployment: the h6n process and its host; PostgreSQL (shared by API and worker); network egress to Telegram, SMTP, Slack, Discord, or webhooks; the reverse proxy and DNS; the human path (one chat group, one email list).

Guidance:

1. **External dead-man's switch.** Use a heartbeat service or a second monitoring system outside your h6n host that alerts through a path h6n does not control (for example a phone call from another provider, or a second pager tool). Useful signals:
   - **Liveness:** an external checker polls `https://ops.example.com/readyz` and alerts when it fails. A cron job on the h6n host that pings a heartbeat service also works: if the host dies, pings stop and the external service alerts.
   - **Delivery canary:** a scheduled external job triggers an incident on a dedicated canary service and verifies that a notification reaches a sink outside the h6n host (a webhook receiver or an inbox rule), then acknowledges and resolves it. If no notification arrives, the external monitor alerts. This catches "h6n is up but cannot deliver" (bad token, SMTP broken, worker disabled, maintenance window left on, provider outage). Remember that an active maintenance window suppresses every notification workspace-wide, including the canary.
2. **Second path for critical alerts.** Configure your most important alerts to notify two destinations that fail independently: for example h6n plus a direct email or webhook to the team from the monitoring system, or two channels inside h6n on different providers (Telegram + SMTP). Two channels inside h6n still share h6n and PostgreSQL.
3. **Protect PostgreSQL.** Automated backups, tested restores, disk and connection monitoring, and point-in-time recovery if your provider supports it.
4. **Multiple h6n processes.** Several h6n processes can share one PostgreSQL: jobs and deliveries are claimed with `SKIP LOCKED`, sessions and tokens live in the database, and migrations are idempotent. Caveats: rate limits are per-process in memory; start only one instance against an empty database because bootstrap has no advisory lock; multi-worker behavior has only been exercised in integration tests, not load-tested. This removes the single process as a SPOF but not PostgreSQL.
5. **Dedicated worker.** Set `H6N_WORKER_ENABLED=false` on web instances and run a separate `h6n serve` process with `H6N_WORKER_ENABLED=true` (it also serves HTTP) if you want worker restarts decoupled from web restarts. It still needs PostgreSQL.
6. **Test the failure path.** Quarterly, stop h6n on purpose and confirm the dead-man's switch fires to a human.

## 10. Backup and restore

PostgreSQL is the only state store. Channel secrets and encrypted capability tokens are encrypted with a key held in the environment, so **back up database dumps and secrets separately**.

### 10.1 What to back up

1. PostgreSQL: scheduled `pg_dump` (below) or continuous archiving/PITR.
2. `H6N_SECRET_KEY` (or the original `H6N_SESSION_SECRET` when `H6N_SECRET_KEY` is unset) in a secret manager. Without it, restored channel secrets and encrypted capability tokens cannot be decrypted: channel tests and deliveries fail with `secret cannot be decrypted` until secrets are re-entered, and the worker cannot rebuild ack links for old incidents.
3. `.env` or orchestration secrets (`DATABASE_URL`, `MIGRATE_DATABASE_URL`), and any config documents kept in git.
4. Reverse proxy configuration if not managed elsewhere.

### 10.2 Backup

Run as the owner role or a role with read access to all tables:

```bash
pg_dump --format=custom --file="h6n-$(date -u +%Y%m%dT%H%M%SZ).dump" "$MIGRATE_DATABASE_URL"
```

Schedule it and copy dumps off the host. Test restores regularly.

### 10.3 Restore

```bash
# as h6n_owner or a superuser
createdb -O h6n_owner h6n_restore
pg_restore --no-owner --dbname=h6n_restore h6n-YYYYMMDDTHHMMSSZ.dump

# start h6n with DATABASE_URL pointing at h6n_restore, the same H6N_SECRET_KEY and
# H6N_SESSION_SECRET, and the same H6N_BASE_URL
./bin/h6n serve
```

If the backup predates the current binary's migrations, `serve` (or `h6n migrate` with `DATABASE_URL` pointed at the restored database) applies them on start.

After restore:

- `GET /readyz` returns `200`.
- Channel tests succeed (proves the encryption key matches).
- Existing sessions and API tokens still work.
- Pending escalation jobs and deliveries resume on the next worker tick. Steps that became due while h6n was down fire when the worker starts; delays for later steps are measured from that firing (ADR 0003).

`h6n_app` access on the restored database depends on the default privileges from section 3.2 being in place for the role that owned the restored objects. If you restored as another role, grant the runtime privileges again.

## 11. Upgrade

Migrations are forward-only. Rollback means restoring the previous backup.

1. Read [CHANGELOG.md](../CHANGELOG.md) for the target version.
2. Back up the database (section 10.2) and note the current `h6n version`.
3. Build or pull the new binary/image (release tags produce linux/darwin amd64/arm64 archives plus `checksums.txt` and a GHCR image; verify the checksum).
4. Replace the binary or image and restart. `serve` applies new migrations automatically; to run them separately first, run `h6n migrate` with `MIGRATE_DATABASE_URL`.
5. Verify `GET /healthz` and `GET /readyz` return `200`, sign-in works, and a channel test succeeds.
6. If anything fails, stop h6n and restore the backup with the previous binary. Do not run an older binary against a newer schema.

## 12. Routine maintenance and retention

- **Sessions:** the worker purges sessions that expired or were revoked more than one day ago, once per hour. No other automatic purge exists.
- **Growth:** `incidents`, `incident_events`, `escalation_jobs`, `notification_deliveries`, `audit_events`, `maintenance_windows`, `sessions`, and `api_tokens` grow with use. There is no incident retention or purge in v1; size disk and backups accordingly. Read-only checks:

```sql
SELECT relname, n_live_tup FROM pg_stat_user_tables ORDER BY n_live_tup DESC;
SELECT pg_size_pretty(pg_database_size(current_database()));
SELECT count(*) FROM notification_deliveries WHERE status = 'failed';
```

- **Cascades to know before deleting anything:**
  - Deleting a service deletes its incidents, and with them events, deliveries, postmortems, action items, and jobs, plus its ingest sources. There is no incident delete endpoint, but deleting the service removes its history.
  - Deleting a channel deletes its delivery rows from incident history (the incident and its timeline remain).
  - Deleting a schedule referenced by an escalation step returns `409`; deleting a policy used by a service returns `409`.
  - Removing a member revokes their sessions but leaves their `users` row and any `rotation_members` entries; edit layers to remove them from rotations.
- **Rotation:**
  - API tokens: create a new token, update the consumer, revoke the old one (`DELETE /api/v1/api-tokens/{tokenId}`).
  - Ingest keys: rotate the source and update the sender.
  - Channel secrets: `PATCH /api/v1/channels/{channelId}` with a new `secret`; omitting `secret` keeps the stored one.
  - `H6N_SECRET_KEY`: changing it breaks stored channel secrets and encrypted ack tokens; re-enter channel secrets afterward. `H6N_SESSION_SECRET` rotation alone does not log users out; it breaks derived encryption only when `H6N_SECRET_KEY` is unset.
- **Capability links:** valid for 7 days from trigger and not revoked when an incident resolves (lookup returns the resolved incident; ack returns 409; resolve is idempotent). Treat them as sensitive for that whole period.

## 13. Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| Startup fails: `H6N_BASE_URL must use https:// in production` | `H6N_ENV=production` with an http base URL (common with local Compose) | Terminate TLS at a proxy and set `H6N_BASE_URL=https://...`, or use `H6N_ENV=development` for local evaluation. |
| Startup fails: `H6N_BASE_URL must not use the .env.production.example placeholder` | `H6N_BASE_URL` still contains `change-me` | Replace the placeholder with the public HTTPS origin. |
| Startup fails: `H6N_SESSION_SECRET must be at least 32 random characters...` | Secret too short or still contains `change-me` | Generate with `openssl rand -hex 32`. |
| Startup fails: `H6N_BOOTSTRAP_PASSWORD must be at least 12 characters...` | `H6N_BOOTSTRAP_EMAIL` is set in production with a placeholder or short password | Set a real 12+ character password or unset both bootstrap variables. |
| Startup fails: `H6N_SECRET_KEY must be base64-encoded 32 bytes` | Key is hex or wrong length | Use `openssl rand -base64 32`. |
| `h6n` prints usage and exits `2` | Subcommand missing | Use `h6n serve`, `h6n migrate`, `h6n seed --demo`, `h6n import ...`, `h6n version`, or `h6n help`. |
| Sign-in returns 200 but the next request is `401` | Cookie not stored: production or https base URL over plain HTTP means `Secure` cookie is dropped; or proxy strips cookies | Use HTTPS via the reverse proxy and the matching `H6N_BASE_URL`. |
| `403 ORIGIN_NOT_ALLOWED` on browser writes | Browser origin differs from `H6N_BASE_URL` and from the request `Host` (for example `127.0.0.1` vs `localhost`, http vs https, proxy rewriting Host, Vercel preview origin) | Use the exact public origin and fix proxy headers, or add the exact frontend origin to `H6N_ALLOWED_ORIGINS` when a proxy fronts h6n. |
| `403 FORBIDDEN` | Role lacks permission (viewer/responder/admin boundaries; only owners change owners or create owner tokens) | Use an account with the right role. |
| `429 RATE_LIMITED` | Login (10/min per IP), capability POST (60/min per IP), or ingest source limit (`H6N_INGEST_RATE_PER_MINUTE`, default 120/min) exceeded | Wait for `Retry-After`; for ingest, raise the env value or rotate/partition sources; check proxy IP handling and `H6N_TRUST_PROXY`. |
| `/v2/enqueue` returns `400 INVALID_ROUTING_KEY` | Key rotated/deleted or it belongs to an `alertmanager`/`uptime_kuma` source | Create or rotate a `pagerduty` source and use its key as `routing_key`. |
| `/integrations/...` returns `404` | Unknown key, wrong source type for the URL, or payload invalid for Uptime Kuma (missing `monitor.name`) | Use the endpoint string returned when creating the source; check the key prefix against the source list. |
| `413 BODY_TOO_LARGE` | Ingest body over 256 KiB, or API body over 1 MiB | Reduce payload size or `custom_details`. |
| `410 LINK_EXPIRED` on an ack link | Token older than 7 days or revoked | Trigger or use a newer notification; incidents do not mint new tokens automatically. |
| `409 INCIDENT_RESOLVED` when acknowledging | Incident was already resolved | No action; resolving is final. |
| `409 LAST_OWNER` | Removing or demoting the only owner | Promote another member to owner first. |
| `409 CONFLICT` on delete/override/create | Schedule still targeted by a step; policy still used by a service; overlapping override; duplicate schedule/policy/service/channel/member name | Remove the reference or choose another name/interval. |
| No notifications, incidents stay `open` | No worker running (`H6N_WORKER_ENABLED=false` without a separate worker); no enabled channels; quiet hours suppressing non-critical severities; active maintenance window suppressing everything; job due in the future | Check logs and `/metrics`; enable and test a channel; check quiet hours and maintenance windows (`GET /api/v1/maintenance-windows`). |
| Deliveries remain `pending` | Worker not running or cannot reach PostgreSQL; retry backoff in progress after a failure; provider slow | Check logs, `/readyz`, `last_error` in incident detail, and the stuck-delivery SQL in section 8. |
| Delivery `failed` with `secret cannot be decrypted (was the key changed?)` | `H6N_SECRET_KEY` (or the `H6N_SESSION_SECRET` it was derived from) changed after the channel was saved | Re-save the channel secret with `PATCH /api/v1/channels/{channelId}`. |
| Telegram test fails `chat not found` or HTTP 403 | Wrong `chat_id`, bot not in the group, or bot blocked from sending | Re-read the group `chat.id` from `getUpdates` and add the bot to the group. |
| SMTP test fails | Wrong host/port, TLS mode mismatch (587 usually `starttls`, 465 usually `tls`), bad credentials, or relay rejects sender | Verify with the same settings from another client; check `last_error` in the test response. |
| Slack/Discord/webhook test fails with HTTP 4xx | Webhook URL revoked, wrong channel type, or receiver rejected the payload | Regenerate the URL and update `secret`; check receiver logs. |
| Delivery `cancelled` with `last_error` `incident no longer open` | The incident was acknowledged or resolved after the delivery was leased; the worker's pre-send status check cancelled it without sending | Expected. No notification is sent for that row. A request already handed to the provider before the ack can still arrive. |
| Duplicate notifications | At-least-once delivery after a crash or lease expiry while the incident is still open; a message already accepted by the provider before an ack/resolve can still arrive | Expected. Receivers should tolerate repeats; no server idempotency key or signature is sent to webhook receivers. |
| Ack page says "Link unavailable" / HTTP 410 | Token expired (7 days) or revoked | Not recoverable; use dashboard/API to act on the incident. |
| Ack link still shows the resolved incident with `200` | Tokens stay valid until 7-day expiry; `AckInfo.expired` is `false` and status is `resolved` | Expected; Acknowledge returns 409 in the JSON API and Resolve is a no-op. |
| `/readyz` returns `503` | PostgreSQL unreachable or wrong `DATABASE_URL`; startup migrations failed | Check connectivity/credentials and startup logs; run `h6n migrate` with `MIGRATE_DATABASE_URL`. |
| Migration fails with permission errors | Running with the runtime role | Set `MIGRATE_DATABASE_URL` to the owner role. |
| `404 dashboard not built` for `/` | Binary built without `make web-build`, or web build output not copied | Run `make web-build` (or `make build-full`) or use the Docker build. |
| `h6n import` fails immediately | `DATABASE_URL` not set (required even for preview); `--workspace` missing; bad region (`--region us\|eu`); token/URL rejected; source returns HTTP error | Export `DATABASE_URL`, pass `--workspace`, check source credentials and URL. Preview does not connect to the database. |
| Import shows conflicts only after `--apply` | Preview does not read the database | Back up first; conflicts are reported in the apply output and existing objects are preserved. |
| `PUT /api/v1/config` returns `400` or `409` | Wrong `version`, unknown top-level field, unknown member email, unknown schedule/policy target, overlap conflict, or duplicate name | Fix the document. Note: earlier writes in the same request may already be committed; restore the backup if needed. |
| Dashboard config apply says channels are ignored | Channels are export-only in the config document | Manage channel secrets and settings through the Channels tab or API. |

Logs are structured JSON on stdout. `H6N_LOG_LEVEL=debug` adds detail; switch back after troubleshooting. Logs never contain cookies, tokens, passwords, or channel secrets.

## 14. Security contact

Do not report vulnerabilities in public issues. Follow [SECURITY.md](../SECURITY.md): use GitHub private vulnerability reporting. Include the affected version or commit, reproduction steps, and impact; never include live secrets, tokens, or customer data.
