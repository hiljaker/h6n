# ADR 0001: Stack and licensing

- **Status:** Accepted
- **Date:** 2026-12-25
- **Deciders:** h6n maintainers
- **Related:** [ADR 0002](0002-schedules-and-time.md), [ADR 0003](0003-delivery-and-escalation.md), [ADR 0004](0004-auth-tenancy.md), [ADR 0005](0005-frontend-embedding.md), [ADR 0006](0006-config-and-importers.md)

## Context

h6n targets small developer teams (2 to 20 people) that self-host their tooling and need on-call scheduling, escalation, notifications, acknowledge links, and lightweight postmortems. The target operator is comfortable with Docker Compose or a binary plus PostgreSQL, but is not running a platform team.

Constraints that drive this decision:

- Install and operate as few moving parts as possible. Every extra stateful service is another thing that can be down when an alert fires.
- Keep license terms permissive so teams can use, modify, and embed h6n without copyleft or hosted-service restrictions.
- Keep escalation durability in a store that survives process crashes.
- Ship a UI that is pleasant enough to use at 03:00 on a phone, without adding a Node.js runtime to production.
- Keep data access explicit and auditable, including workspace scoping.

## Decision

### Language and runtime

- **Go 1.27** (the module declares `go 1.27.5`), producing a single static binary named `h6n`.
- HTTP framework: **Gin** (`github.com/gin-gonic/gin` v1.12.0).
- Database access: **pgx/v5** (`github.com/jackc/pgx/v5` v5.13.0) with **explicit SQL** and a `pgxpool` connection pool.
- Migrations: numbered SQL files applied by `github.com/golang-migrate/migrate/v4` through the `h6n migrate` command.
- Metrics: `github.com/prometheus/client_golang`.
- Password hashing: Argon2id from `golang.org/x/crypto/argon2` (see [ADR 0004](0004-auth-tenancy.md)).

### Explicit SQL, not sqlc and not an ORM

All queries are written by hand and executed through pgx. There is no code generator (no sqlc) and no ORM. Reasons:

- Workspace scoping (`WHERE workspace_id = $1`) must be visible in every query and reviewable in a diff. An ORM or generated layer can hide or rewrite predicates.
- The query set is small and performance-sensitive paths (job claiming with `FOR UPDATE SKIP LOCKED`, delivery leasing) need SQL that is easier to read directly than to express through an abstraction.
- Fewer tools in the build and fewer generated files to review.
- The cost is verbosity and no compile-time query checking. This is mitigated with integration tests against real PostgreSQL 16 (no mocked database) and parameterized queries everywhere.

### Database

- **PostgreSQL 16 or newer** is the only stateful dependency.
- No Redis, RabbitMQ, Kafka, or other broker. Durable work queues are PostgreSQL tables (`escalation_jobs`, `notification_deliveries`) claimed with `FOR UPDATE SKIP LOCKED` (see [ADR 0003](0003-delivery-and-escalation.md)).
- No PostgreSQL RLS. Tenant isolation is enforced by explicit `workspace_id` predicates and cross-tenant integration tests (see [ADR 0004](0004-auth-tenancy.md)).

### Process model

- One process, one binary. `h6n` serves:
  - the JSON API under `/api/v1`;
  - ingest endpoints `/v2/enqueue`, `/integrations/alertmanager/{key}`, `/integrations/uptime-kuma/{key}`;
  - public acknowledge routes (`/ack/{token}` and `/api/v1/ack/{token}`);
  - the embedded dashboard;
  - operational endpoints `/healthz`, `/readyz`, `/metrics`;
  - the escalation worker loop, enabled by default and controlled by `H6N_WORKER_ENABLED` and `H6N_WORKER_INTERVAL`.
- Operators can set `H6N_WORKER_ENABLED=false` on web instances and run a separate process (same binary) as a dedicated worker. Multiple workers are safe by construction because jobs and deliveries are claimed with `SKIP LOCKED`.

### Frontend

- The dashboard is a **Next.js 16** application in `web/` (pnpm, static export with `trailingSlash: true`), built into `web/out`, copied into `internal/webui/dist`, and embedded into the Go binary with `embed.FS`. Only `internal/webui/dist/.gitkeep` is committed. See [ADR 0005](0005-frontend-embedding.md).
- No Node.js runtime in production. No CDN assets; the dashboard works without outbound internet access.

### CLI commands

The binary requires a subcommand; running `h6n` with no arguments prints usage and exits `2`. Command errors print `error: ...` to stderr and exit `1`.

| Command | Purpose |
| --- | --- |
| `h6n serve` | Applies embedded migrations, then starts the HTTP server, embedded dashboard, and worker (subject to `H6N_WORKER_ENABLED`). |
| `h6n migrate` | Applies embedded migrations using `MIGRATE_DATABASE_URL` if set, otherwise `DATABASE_URL`, and prints `migrations applied`. |
| `h6n seed --demo [--password P]` | Creates the local demo workspace (`demo`) with three users, a schedule, policy, service, PagerDuty-style source, log channel, and one synthetic incident. Refuses to run when `H6N_ENV=production`; re-running when the `demo` workspace exists changes nothing. |
| `h6n import oncall --url <base_url> --api-token <token> --workspace <slug> [--apply]` | Read-only Grafana OnCall import. Preview by default; `--apply` migrates and writes. |
| `h6n import opsgenie --api-key <key> [--region us\|eu] --workspace <slug> [--apply]` | Read-only Opsgenie import (`--region` defaults to `us`). Preview by default. |
| `h6n version`, `h6n help` | Print the build version or usage. |

Migrations are embedded in the binary and applied automatically by `h6n serve` and `h6n seed --demo` before the connection pool is opened. `h6n migrate` exists for explicit runs and CI. Docker Compose does not run a separate migrate command: the container's `CMD ["serve"]` triggers migration on startup. There are no down-migration commands in the CLI; golang-migrate is used for forward `Up` only.

### Licensing

- The repository is licensed under **Apache License 2.0** (`LICENSE`).
- All first-party code, migrations, OpenAPI contract, and docs are contributed under Apache-2.0. No CLA is required.
- Dependencies must be compatible with Apache-2.0 distribution. AGPL, SSPL, Elastic License, Business Source License, and "source-available" dependencies are not accepted in the shipped binary without an explicit exception recorded in an ADR.

## Consequences

### Positive

- One binary and one database to deploy, back up, and reason about.
- A crash of the process does not lose work: pending jobs and deliveries live in PostgreSQL.
- No Node runtime, no message broker, no cache server, no ORM runtime.
- Apache-2.0 removes copyleft and hosted-service questions for small teams and internal tooling.
- Explicit SQL keeps workspace scoping and locking semantics visible in code review.

### Negative and risks

- **Verbose data layer.** Every query is hand-written and tested against real PostgreSQL. Schema changes touch more files than with an ORM.
- **No compile-time SQL checking.** Column typos surface in integration tests, not at build time.
- **Static export limits the frontend.** No server-side rendering, route handlers, server actions, middleware, or ISR in `web/` (see [ADR 0005](0005-frontend-embedding.md)).
- **Go 1.27 is a recent toolchain.** Release builds are configured through GoReleaser (linux/darwin, amd64/arm64) and a GHCR image on `v*` tags, but no tag has been pushed yet.
- **PostgreSQL polling has a resolution floor** equal to `H6N_WORKER_INTERVAL` (default 2s) plus claim time. Only ingest throughput has been measured so far; escalation timing and delivery throughput are pending (see [performance.md](../performance.md)).
- **Single database is a single point of failure.** HA guidance and dead-man's switch recommendations are in [operations.md](../operations.md).
- **Scaling ceiling is unknown.** PostgreSQL-as-queue is expected to be sufficient for small teams; no benchmark exists yet and none is claimed.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| AGPL-3.0 (like Grafana OnCall OSS, OpsKnight, Regen) | Network copyleft obligations deter some small teams and internal tooling reuse. The license is part of the wedge, and GoAlert already shows Apache-2.0 is viable for this category. |
| Elastic License 2.0 (like IncidentRelay) | Not OSI-approved open source and restricts offering the software as a hosted service. |
| MIT instead of Apache-2.0 | MIT is simpler but lacks the explicit patent grant and trademark language that some teams prefer. Apache-2.0 is still permissive. |
| GraphQL API (GoAlert's choice) | REST + OpenAPI is easier to call from curl and CI, matches the config/import workflow, and keeps the handler surface small. GraphQL adds schema and resolver machinery that the target user does not need. |
| sqlc | Nice compile-time checking, but adds code generation to the workflow and hides workspace predicates behind generated structs. Not worth it for this query set. |
| ORM (GORM, ent) | Hides SQL, complicates `SKIP LOCKED` claiming and explicit workspace scoping, and adds reflection/magic. |
| SQLite instead of PostgreSQL | Single-writer limits concurrent workers, lacks `SKIP LOCKED`, and the target ICP already runs PostgreSQL. |
| Redis or a message broker for jobs | A second stateful service with its own durability rules, for throughput this product does not need. |
| `LISTEN`/`NOTIFY` or in-memory timers instead of polling | Not durable or not crash-safe. An in-memory timer is exactly how escalations get lost. |
| Server-rendered Go templates instead of Next.js | Less interactive UI and more custom frontend code. Next static export gives a modern UI while still shipping one binary. |
| Next.js server mode in a second container | Requires a Node runtime in production and another process to operate. |
| Separate cloud/SaaS control plane | Contradicts self-hosted, single-binary positioning. |

## Follow-up

- Extend the measured baseline beyond ingest: escalation skew, delivery throughput and retries, read load, and crash recovery timing. Ingest-only results are in [performance.md](../performance.md) section 3.
- Validate the JSON config document before considering a Terraform provider (deferred).
- Close the implementation gaps tracked in [docs/README.md](../README.md) (transactional config apply, leased-delivery cancellation rule, full route RBAC/tenant matrices).
