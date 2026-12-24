# Contributing to h6n

Thanks for considering a contribution. h6n is an early implementation (v0.1.0 scope, untagged). The highest-value contributions right now are bug reports, tests for the gaps listed in [docs/README.md](docs/README.md), importer fixtures, DST edge cases, browser tests, and documentation corrections that match the code and contract.

By contributing you agree that your contributions are licensed under Apache-2.0 (see [LICENSE](LICENSE)). No separate CLA is required.

## Before you start

- For bugs and small fixes, open an issue or a pull request directly.
- For new features, open an issue first and describe the user problem. Check the non-goals in [docs/positioning.md](docs/positioning.md) section 8 and the scope in [docs/prd.md](docs/prd.md).
- For security issues, do **not** open a public issue. Follow [SECURITY.md](SECURITY.md).
- By participating you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).

## Development setup

Prerequisites:

- Go 1.27+ (see `go.mod`)
- Node.js 24 and pnpm 10 for `web/`
- PostgreSQL 16+ or Docker with Compose
- `make` (optional convenience)
- Optional tools used by `make lint` / `make security` when installed: `golangci-lint` v2, `gitleaks`, `gosec`, `govulncheck`

Repository layout:

```text
cmd/h6n/                  binary: serve, migrate, seed --demo, import oncall|opsgenie, version
cmd/loadgen/              PagerDuty-compatible ingest load generator
internal/api/             Gin server, handlers, middleware, config export/apply, ack page (public.go)
internal/store/           pgx/v5 explicit SQL: identity, schedules, policies, services, incidents, queue, workspace
internal/worker/          escalation and delivery loop
internal/schedule/        civil-date rotation resolution (with embedded tzdata)
internal/notify/          Telegram, SMTP, Slack, Discord, webhook, log adapters
internal/importer/        Grafana OnCall and Opsgenie planners, HTTP client, apply
internal/secure/          Argon2id, tokens, AES-256-GCM SecretBox
internal/config/          environment parsing and validation
internal/clock/           Clock interface and system/fixed clocks
internal/metrics/         Prometheus registry and h6n metrics
internal/seed/            demo workspace
internal/webui/           embed.FS for dist/ and static serving
migrations/               embedded forward-only SQL migrations (golang-migrate)
api/openapi.yaml          HTTP contract
web/                      Next.js 16 static export dashboard source (client-rendered, one route)
docs/                     positioning, PRD, SRS, ADRs, threat model, test strategy, operations, migration, performance
.github/workflows/        CI and tag-triggered release (GoReleaser + GHCR image)
```

Local loop:

```bash
cp .env.example .env
# edit .env if you like; the example values work for local development
set -a; . ./.env; set +a          # h6n does not load .env automatically

make db-up                        # docker compose up -d db (PostgreSQL 16 on localhost:5432, user/pass/db h6n)
make run                          # go run ./cmd/h6n serve; migrates automatically, serves on :8080
```

- The dashboard is not present in a fresh checkout (`internal/webui/dist` has only `.gitkeep`); `/` returns `404 dashboard not built` until you run `make web-build` and rebuild. The API and ack page work without it.
- Demo data: `make seed-demo` (runs `go run ./cmd/h6n seed --demo`; password from `--password`, `H6N_SEED_PASSWORD`, or `h6n-demo-password`). Do not run it with `H6N_ENV=production`.
- Embedded dashboard build: `make web-build` (pnpm install, `pnpm build`, copies `web/out` into `internal/webui/dist`), then `make build` or `make build-full`. `make run` does not rebuild web assets.
- `pnpm --dir web dev` starts the Next.js dev server on its own port; `web/next.config.ts` has no API proxy, so use `make web-build && make run` for a full local stack, or put your own proxy in front of `:8080`.

## Tests

Every behavior change needs a test. Bug fixes need a regression test that fails without the fix. The full strategy, including what is still missing, is in [docs/test-strategy.md](docs/test-strategy.md).

| What | Command | Notes |
| --- | --- | --- |
| Unit tests (schedule, secure, notify, importer) | `make test` or `go test ./...` | No external services. |
| Unit tests with race detector | `make test-race` | Same as CI. |
| Integration tests | `TEST_DATABASE_URL='postgres://h6n:h6n@localhost:5432/h6n_test?sslmode=disable' make test-integration` | Runs `go test -tags=integration -count=1 ./...`. **`TestMain` drops and recreates the `public` schema in the `TEST_DATABASE_URL` database.** Never point it at data you care about. If `TEST_DATABASE_URL` is unset, the integration package prints a skip message and exits 0. |
| Web typecheck and build | `pnpm --dir web install --frozen-lockfile && pnpm --dir web exec tsc --noEmit && pnpm --dir web build` | CI runs these three and checks `web/out/index.html`. `pnpm --dir web lint` exists too. |
| Lint | `make lint` | `gofmt` check (excluding `web/`), `go vet`, and `golangci-lint run` if installed. |
| Security scans | `make security` | Runs `gitleaks`, `gosec`, `govulncheck` when installed; CI runs all three. |
| Load | `KEY=<routing key> make load-test` or `go run ./cmd/loadgen -url ... -key ... -n 5000 -concurrency 20 [-same-dedupe]` | Requires a running server and a PagerDuty-type ingest source. Results belong in [docs/performance.md](docs/performance.md) only when measured. |
| Browser tests | Not present yet | Playwright + axe is a planned v0.2 addition. Manual smoke checks are listed in [docs/test-strategy.md](docs/test-strategy.md). |

Test rules:

- Use the injected clock (`internal/clock`); do not add sleeps to test scheduling, backoff, expiry, or quiet hours.
- Integration tests create isolated workspaces through store functions and use `httptest` servers; do not mock PostgreSQL.
- Use synthetic identities and reserved domains (`example.test`, `example.com`, `h6n.local` for demo seed) and runtime-generated tokens. Never commit real tokens, emails, chat IDs, or customer data.
- New `/api/v1` routes must be added to `api/openapi.yaml` and covered by role and cross-workspace tests.
- When you fix one of the known gaps in [docs/README.md](docs/README.md), update the gap row and the matching SRS requirement in the same PR.

## Code conventions

Follow the patterns already in the code.

- **Go:** idiomatic Go, small interfaces where they help testing, errors wrapped with `%w`. Run `gofmt` and `go vet`; CI runs `golangci-lint` v2.15.0 (`.golangci.yml`).
- **SQL:** explicit SQL through pgx. No ORM, no sqlc, no query builder. Every tenant query takes `workspace_id` explicitly and filters by it. Validate same-workspace references in code (foreign keys are single-column).
- **Time:** take `now` from the injected clock and pass it as a parameter. Do not compare due times with PostgreSQL `now()`.
- **Secrets:** never log or return passwords, session tokens, API tokens, ingest keys, ack tokens, channel secrets, cookies, `Authorization` headers, or raw alert bodies. Keep the access-log redaction in `redactPath` current when adding token-bearing paths.
- **Auth and access:** register routes in the right role group (`read`, `responder`, `admin`) and add handler checks for owner-only operations. Authorization is server-side; the UI only hides controls.
- **Migrations:** forward-only, numbered, embedded via `migrations/embed.go`. Never edit a released migration. New tenant tables need `workspace_id NOT NULL`; call out migration changes in the PR.
- **Frontend:** TypeScript strict, no third-party runtime assets (fonts, scripts, analytics, CDNs), no tokens in web storage, no raw HTML injection of user data. The dashboard is one route with tab state; the ack page is Go-rendered HTML in `internal/api/public.go`. Keep both usable on a 320px viewport and with a keyboard.
- **API contract:** behavior changes that affect routes, fields, enums, status codes, or error codes update `api/openapi.yaml` in the same PR. If the contract is silent on something the code decides, update the contract or record the difference in [docs/README.md](docs/README.md).
- **Docs:** use names from the code and `api/openapi.yaml`. Describe what the code does today; put unimplemented ideas under v0.2/v1.0 or "known gaps". No unmeasured performance numbers, no invented users, stars, testimonials, or dates, and no "production-ready" claims. Only [docs/performance.md](docs/performance.md) section 3 may contain measured numbers, with environment and method.

## Commit style

Use Conventional Commits with a scope where it helps:

```text
feat(schedules): reject overlapping overrides with 409
fix(worker): release interrupted deliveries on graceful shutdown
docs(operations): document Compose startup and demo seed
test(importer): cover cross-host pagination refusal
refactor(api): extract config document types
```

- Subject in the imperative mood, lowercase after the type, no trailing period, 72 characters or fewer.
- Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`. Add `!` or a `BREAKING CHANGE:` footer for contract or behavior breaks.
- The body explains why and any decision or trade-off a reviewer should know. Reference issues with `Closes #123` when applicable.
- Keep formatting-only changes in their own commit or PR.
- Sign-off (`git commit -s`) is welcome but not required.

## Pull request rules

1. **One concern per PR.** Keep structural refactors separate from behavior changes.
2. **Small and reviewable.** If it cannot be explained in a few paragraphs, split it.
3. **Describe it:** what changed and why, how it was tested (commands and results), contract/migration impact, known risks or follow-ups. Link requirement IDs where relevant (for example `SCH-04`, `ESC-03`) or a gap row.
4. **Tests included and CI green.** The CI jobs are Go (format, vet, golangci-lint, race unit tests, Postgres integration tests, build), Web (pnpm install, typecheck, build, export check), and Security (gitleaks, gosec, govulncheck).
5. **Contract, docs, and changelog together.** API changes update `api/openapi.yaml`, affected docs, and `CHANGELOG.md` under `[Unreleased]`.
6. **Migrations called out.** If the PR adds a migration, say so and confirm the integration tests pass from an empty schema.
7. **No secrets or real data.** No `.env` files, tokens, webhook URLs, chat IDs, customer payloads, or screenshots with real incident data.
8. **Screenshots for UI changes** from a local instance with synthetic data, plus a note on what you clicked through.
9. **Draft PRs** are fine for early feedback; mark ready only when CI passes and the description is complete.
10. **Reviewers may push back on scope.** If a change conflicts with an ADR, the non-goals list, or the threat model, open an ADR or issue rather than expanding the PR.

## AI-assisted contributions

AI tools are allowed. Unverified AI output is not. The project closes PRs and issues that are clearly generated without human verification.

- **You own every line.** You must be able to explain why each change is there and how it was tested.
- **Run the checks yourself.** Paste the commands you actually ran and their results. Do not claim tests pass if you did not run them.
- **No AI-dumped PRs.** No large unreviewed code drops, mass-edited docs, or speculative features "for completeness". Keep the diff focused and delete generated noise.
- **Check facts against the repository.** API names, flags, env vars, file paths, versions, and behavior must match the code and `api/openapi.yaml`. AI tools invent plausible names; verify them.
- **No invented data.** Never generate benchmark numbers, user quotes, testimonials, adoption metrics, competitor claims without sources, or release dates. Performance and case-study results come only from real runs and real pilots.
- **Disclose substantial assistance.** A short line in the PR description such as "Drafted with AI assistance; reviewed, tested, and verified by me" is enough.
- **Generated tests are not automatically good tests.** They must fail without the fix, assert behavior rather than implementation details, and avoid sleeps and real secrets.

## Documentation contributions

- Start at [docs/README.md](docs/README.md) for the index, conventions, and "Implementation notes and known gaps".
- Match `api/openapi.yaml` and code names exactly (`/api/v1/incidents`, `escalation_jobs`, `notification_deliveries`, `H6N_*` variables, `/ack/{token}`, `/api/v1/maintenance-windows`).
- Keep facts, decisions, hypotheses, and targets labeled. Cite public sources with URLs for competitor or market claims and include the date checked.
- Do not fill `docs/performance.md` placeholders or `docs/case-study.md` with estimates, sample values, or made-up teams. Only the measured section in performance.md carries numbers.
- Check relative links before opening the PR.

## Reporting bugs and requesting features

Open an issue with:

- h6n version (`h6n version`) or commit, deployment method (Compose, binary, other), PostgreSQL version, and relevant non-secret environment settings (`H6N_ENV`, `H6N_WORKER_ENABLED`, `H6N_WORKER_INTERVAL`, `H6N_INGEST_RATE_PER_MINUTE`);
- what you expected, what happened, and the smallest reproduction you can find (ingest payload, config document, schedule definition in UTC plus timezone);
- sanitized logs or API error responses with `request_id`; never include tokens, cookies, channel secrets, or customer alert content.

For DST or schedule bugs, include the schedule timezone, `anchor_at`, `period_days`, `handover_time`, and the exact instant in question.

## Release process (maintainers)

1. Move `[Unreleased]` entries into the version section in [CHANGELOG.md](CHANGELOG.md) and set the release date only when the tag is created.
2. Run the release criteria for the target version in [docs/prd.md](docs/prd.md), including manual drills in [docs/test-strategy.md](docs/test-strategy.md).
3. Confirm `api/openapi.yaml` version, docs, and the known-gaps table are accurate for the tagged commit.
4. Tag `vX.Y.Z`; `.github/workflows/release.yml` builds the web export, runs GoReleaser (linux/darwin, amd64/arm64 archives and `checksums.txt`), and pushes `ghcr.io/hiljaker/h6n:<tag>` plus `:latest`. Release notes are generated by GoReleaser from commits, so also paste the CHANGELOG section into the GitHub release.
5. Update supported versions in [SECURITY.md](SECURITY.md).
