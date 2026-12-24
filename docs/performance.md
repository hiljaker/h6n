# Performance

> **Status (2026-12-25): ingest-only baseline and dashboard bundle sizes measured.** One set of runs covers PagerDuty-compatible `trigger` ingest (unique and dedupe-heavy traffic) on a single laptop-class host, and the built static dashboard bundle was measured from `web/out`. Escalation timing, delivery throughput and retries, read API throughput, CPU/memory usage, crash recovery timing, multi-worker scaling, storage growth in bytes, and dashboard load time have **not** been measured. Those sections stay marked **Pending**. Do not cite results outside section 3, and do not generalize section 3 beyond its recorded environment.

The success targets in [prd.md](prd.md) (for example p95 escalation skew within 5 seconds and 99% of deliveries within 60 seconds on healthy channels under the reference load) are targets, not measurements. Nothing here is a benchmark against other tools.

## 1. Questions to answer

1. How fast does h6n accept PagerDuty-compatible ingest events at sustained rates, and how do latency and error rate behave? *(partially answered: section 3)*
2. How expensive is dedupe-heavy traffic (repeated triggers for one open incident)? *(partially answered: section 3)*
3. How closely does the worker fire escalation steps to their `run_at` time (default polling interval `2s`)?
4. How many deliveries per minute can the worker send to healthy and failing fake channels, and how do retries behave?
5. How do incident list/detail/summary reads behave while ingest and delivery run?
6. How many rows and bytes does each batch of incidents add?
7. How quickly do pending escalations and deliveries drain after a restart or crash?
8. How does adding worker processes affect escalation lag and delivery throughput?

## 2. How measurements are taken

The generator is `cmd/loadgen` (OPS-09). It sends PagerDuty Events API v2 compatible `trigger` requests with `severity: "warning"` and a synthetic summary, then prints a JSON object.

```text
go run ./cmd/loadgen -url URL -key ROUTING_KEY [-n 5000] [-concurrency 20] [-same-dedupe] [-prefix load] [-timeout 30s]
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-url` | `http://localhost:8080/v2/enqueue` | Target endpoint |
| `-key` | required | Ingest source key (`routing_key`) of a `pagerduty` source |
| `-n` | `2000` | Number of events |
| `-concurrency` | `20` | Concurrent senders |
| `-same-dedupe` | `false` | Reuse one `dedup_key` (`<prefix>-shared`) to measure dedupe-heavy traffic |
| `-prefix` | `load` | `dedup_key` prefix; change it between runs on the same service so runs do not dedupe into each other |
| `-timeout` | `30s` | Per-request HTTP timeout |

Output fields: `events`, `concurrency`, `errors`, `elapsed_seconds`, `rps`, `p50_ms`, `p95_ms`, `p99_ms`, `max_ms`. Exit code `1` if any request failed, `2` for invalid flags.

`make load-test KEY=<routing key> [URL=...] [N=...] [CONCURRENCY=...]` wraps the same command with `-n` default 2000 and `-concurrency` default 20. It does not expose `-same-dedupe`; run `cmd/loadgen` directly for dedupe tests.

What the tool measures: end-to-end HTTP latency on the client from sending the request to receiving the response (including any 4xx/5xx, which count as errors), and throughput as `events / elapsed_seconds`. It does not read the database, does not verify incident or event counts, and does not exercise `acknowledge`/`resolve`, escalation, or delivery. Database counts in section 3 were checked separately with SQL after the runs.

## 3. Measured results (2026-12-25)

### Environment

| Item | Value |
| --- | --- |
| Hardware | Apple M1, 8 GB RAM |
| OS | macOS 27.0.1 |
| Go | 1.27.5 darwin/arm64 |
| h6n build | Built locally from this repository on 2026-12-25 |
| PostgreSQL | 16.16 in Docker on the same host (`localhost`) |
| h6n environment | `H6N_ENV=test`; worker interval default `2s`; the worker was idle for this ingest-only test |
| Ingest rate limit | `H6N_INGEST_RATE_PER_MINUTE=1000000` so the default 120/min per-source limit would not cap the test |
| Workspace setup | A dedicated service with **no escalation policy and no channels**, so no delivery or escalation work happened. Load generator and server ran on the same host |
| Placement | loadgen and h6n on one laptop, PostgreSQL in Docker on the same laptop (loopback) |
| Date | 2026-12-25 |

### Warmup

200 unique events, concurrency 10: **930.4 rps, p95 12.6 ms, 0 errors** (p50/p99/max were not recorded for the warmup).

### S1: unique ingest

5,000 unique `dedup_key` events per run, concurrency 20, three runs. A fresh prefix was used per run.

| Run | Events | Concurrency | rps | p50 (ms) | p95 (ms) | p99 (ms) | max (ms) | Errors |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | 5,000 | 20 | 1,417.0 | 12.9 | 19.5 | 43.2 | 144.8 | 0 |
| 2 | 5,000 | 20 | 1,218.1 | 15.1 | 28.0 | 38.7 | 63.3 | 0 |
| 3 | 5,000 | 20 | 1,205.0 | 14.4 | 28.9 | 43.4 | 180.8 | 0 |

### S2: dedupe-heavy ingest

5,000 events sharing one `dedup_key`, concurrency 20.

| Events | Concurrency | rps | p50 (ms) | p95 (ms) | p99 (ms) | max (ms) | Errors |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 5,000 | 20 | 651.9 | 21.5 | 88.1 | 138.2 | 260.7 | 0 |

Database state after the dedupe run: **exactly 1 distinct incident** for the shared key and **4,999 `repeated` events**.

### Database after all runs (warmup + three S1 runs + S2)

| Table | Rows |
| --- | --- |
| `incidents` | 15,201 (200 + 3 x 5,000 + 1) |
| `incident_events` | 20,200 (15,201 `triggered` + 4,999 `repeated`) |
| `notification_deliveries` | 0 (no channels configured) |

Row counts are consistent with the dedupe design: every unique trigger creates one incident and one event; a repeated trigger for an open incident updates the row and appends one `repeated` event without escalating.

### How to read these numbers

- These are **single-host, laptop-class, loopback** numbers. They include the load generator, h6n, and PostgreSQL competing for the same CPU and memory. They are not a promise for a small VPS, a network filesystem, or real provider traffic.
- Unique ingest held roughly 1,205 to 1,417 requests per second across three runs with p95 between 19.5 and 28.9 ms and no errors.
- Dedupe-heavy ingest was slower per request (652 rps, p95 88.1 ms) than unique ingest. That fits the extra work per repeated trigger (row update, `repeated` event insert, contention on one incident row), but no profiling was done to attribute the difference.
- CPU and memory usage, PostgreSQL settings beyond defaults, and Docker resource limits were not recorded.
- Only `trigger` events were sent. `acknowledge`, `resolve`, escalation, suppression, and delivery were not part of this run.

### Dashboard bundle (measured 2026-12-25)

Sizes of the static export in `web/out` from the frontend verification build (Next.js 16.5.3, React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, plain CSS, inline SVG, no external fonts or CDNs). Figures are build output sizes; load time over a network was not measured.

| Asset group | Size |
| --- | --- |
| Total `web/out` | about 972 KB |
| JS chunks (gzip total) | about 224 KB |
| CSS (gzip) | 10.5 KB |
| `index.html` | 6.3 KB |

### Not measured (Pending)

The following are **Pending** in this repository snapshot. Run the described scenarios and record results with the environment table above before making any claim:

- Escalation timing skew (actual fire time minus `run_at`) with one and several workers, idle and under ingest load.
- Delivery throughput, success ratio, retries, backoff timing, and duplicate counts against healthy, failing, and slow fake channel endpoints.
- Read API throughput and latency (`GET /api/v1/incidents`, incident detail, summary) under concurrent ingest and delivery.
- CPU and memory usage of h6n and PostgreSQL during any scenario.
- Crash recovery timing: how long after a worker restart due jobs and deliveries drain, and duplicate counts after `kill -9`.
- Multiple worker processes sharing one PostgreSQL.
- Storage growth in bytes per 1,000 incidents (row counts alone are known).
- Dashboard load and runtime timing (bundle sizes of the built `web/out` are recorded above; first load, interaction latency, and mobile-network timings are pending).

## 4. Pending scenario templates

Fill these in only with measured data. Until then they remain Pending.

### Escalation timing

| Condition | Steps measured | Skew p50 | Skew p95 | Skew max | Lost steps | Duplicate steps |
| --- | --- | --- | --- | --- | --- | --- |
| 1 worker, idle | Pending | Pending | Pending | Pending | Pending | Pending |
| 1 worker, with ingest load | Pending | Pending | Pending | Pending | Pending | Pending |
| 2 workers, with ingest load | Pending | Pending | Pending | Pending | Pending | Pending |

### Delivery throughput and retries

| Receiver mode | Channels | Deliveries/min | Send p95 | Sent within 60s of step fire | Retries | Failed | Duplicates |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Healthy (200) | 1 | Pending | Pending | Pending | Pending | Pending | Pending |
| Transient 500 then 200 | 1 | Pending | Pending | Pending | Pending | Pending | Pending |
| Permanent 4xx | 1 | Pending | Pending | Pending | Pending | Pending | Pending |
| Slow near timeout | 1 | Pending | Pending | Pending | Pending | Pending | Pending |

### Read load

| Endpoint | Rate | p50 | p95 | p99 | Error rate |
| --- | --- | --- | --- | --- | --- |
| Incident list | Pending | Pending | Pending | Pending | Pending |
| Incident detail | Pending | Pending | Pending | Pending | Pending |
| Incident summary | Pending | Pending | Pending | Pending | Pending |

### Crash recovery and restart

| Scenario | Due items at restart | Time to drain | Lost | Duplicate steps | Duplicate deliveries |
| --- | --- | --- | --- | --- | --- |
| Clean stop, 30s pause | Pending | Pending | Pending | Pending | Pending |
| `kill -9` during sends | Pending | Pending | Pending | Pending | Pending |

### Storage growth per 1,000 incidents

| Table | Rows added per 1,000 incidents | Bytes added |
| --- | --- | --- |
| `incidents` | Pending | Pending |
| `incident_events` | Pending | Pending |
| `escalation_jobs` | Pending | Pending |
| `notification_deliveries` | Pending | Pending |
| Total database size delta | Pending | Pending |

## 5. How to run and publish results

1. Start from a clean checkout at a recorded commit; build with `make build-full` or use the Docker image.
2. Start h6n against a recorded environment. For ingest tests, create a dedicated service with no escalation policy and no channels and a `pagerduty` ingest source; raise `H6N_INGEST_RATE_PER_MINUTE` if needed and record the value. For escalation and delivery tests, add a policy and local fake channels.
3. Warm up, then run each scenario at least three times. Record the environment table, every run (or median with min/max), and the loadgen JSON output. Check database state with SQL where relevant.
4. Add a "Measured results (<date>)" section above with the new environment table and raw values. Link raw outputs if they are stored.
5. Update [CHANGELOG.md](../CHANGELOG.md) under `[Unreleased]`. If targets in the PRD were missed, say so plainly.

## 6. Limits of this methodology and what will not be claimed

- **Fake providers are not real providers.** Telegram, SMTP, Slack, and Discord rate limits and latency are not represented.
- **Loopback is optimistic.** Network latency and packet loss between h6n and PostgreSQL, and between h6n and providers, are absent in the baseline.
- **Ingest tests exclude the worker.** A real deployment runs the worker in the same process, competing for CPU and database connections.
- **No comparisons.** h6n will not be compared to GoAlert or other tools unless both are measured in the same environment with the same workload and the method is published.
- **No extrapolation.** Numbers from one laptop are not stated as production capacities. Sizing guidance stays qualitative until repeated runs on representative hardware exist.
