# Security policy

h6n is an on-call tool: it holds paging configuration, chat and email credentials, and incident data. Security reports are taken seriously. Please report privately and give the maintainers a chance to fix the issue before public disclosure.

## Reporting a vulnerability

**Use GitHub private vulnerability reporting:** open <https://github.com/hiljaker/h6n/security/advisories/new> (Security tab -> Report a vulnerability).

Do **not** open a public issue, pull request, discussion, or social post for a suspected vulnerability.

Please include:

- affected version or commit (`h6n version`), or "untagged main" since no release exists yet;
- deployment method (Docker Compose, binary, other), PostgreSQL version, `H6N_ENV`, and any non-secret configuration relevant to the issue;
- a description of the vulnerability and its impact;
- step-by-step reproduction or a minimal proof of concept (requests, payloads, config documents);
- any suggested fix or mitigation, and whether you plan to publish research.

Never include live secrets, real tokens, customer alert payloads, or personal data in a report. Rotate any credential you believe may have been exposed before sharing details.

### What to expect

- **Acknowledgement target:** within 5 business days.
- **Triage target:** an initial assessment (valid, needs more information, or out of scope) within 10 business days.
- **Fix:** severity and exploitability drive the timeline. Confirmed high-severity issues are prioritized. These are targets, not contractual service levels; h6n is a small open-source project with no bug bounty program.
- **Advisory:** for confirmed issues we will coordinate a GitHub security advisory and release notes, credit the reporter unless they prefer otherwise, and aim to publish within 90 days of the report or shortly after a fix is available, whichever is earlier. Earlier disclosure may be agreed if the issue is being exploited.
- **Out-of-scope reports:** you still get an acknowledgement with the reason.

## Supported versions

No version of h6n has been tagged or released yet. The table describes the policy that applies once versions are tagged.

| Version | Status | Security fixes |
| --- | --- | --- |
| v1.0.x | Planned, not released | Yes: latest v1.0 patch releases |
| v0.2.x | Planned, not released | Yes: until v1.0.0 is released, then best effort for 90 days |
| v0.1.x | v0.1.0 scope implemented in the repository, no tag yet | Best effort only, until v0.2.0 is released |
| Untagged commits and forks | Not supported | None |

- Only the latest patch release of a supported minor version receives fixes. Users are expected to upgrade.
- Backports to older lines happen only for high-severity issues and are decided case by case.
- Before v0.1.0 is tagged, fixes are made on `main` only.
- `api/openapi.yaml`'s version does not imply a released binary.

## Scope

### In scope

Vulnerabilities in first-party code in this repository, including:

- authentication and session handling: `h6n_session` cookie, login, logout, session expiry and revocation, Argon2id usage, bootstrap;
- authorization: role checks (`owner`, `admin`, `responder`, `viewer`), owner-only role changes and owner-token creation, last-owner protection, admin-only audit/config endpoints;
- tenant isolation: reading or modifying data across workspaces through the API, API tokens, ingest sources, capability links, background jobs, config apply, or importers;
- CSRF protections (Origin guard, SameSite) and anything that lets a third-party site change state with a victim's session;
- API token, ingest key, and acknowledge capability token generation, storage, scope, expiry, or revocation; capability links that do more than view limited data, acknowledge, or resolve the named incident;
- disclosure of channel secrets, tokens, passwords, raw session values, or raw alert payloads through API responses, config export, logs, errors, test responses, or metrics;
- injection: SQL injection, stored or reflected XSS in the dashboard or ack page, SMTP header injection, command injection, log injection;
- server-side request forgery through channels or any other server-side fetch (importers are CLI-only; importer redirect or credential-forwarding bugs are in scope);
- escalation and delivery integrity bugs that lose or duplicate escalations contrary to the documented guarantees (for example a step firing twice for the same incident and step, or a pending step firing after an acknowledgement commits);
- denial of service from a small number of requests: unbounded body parsing, algorithmic complexity, resource leaks, lock starvation, crash via malformed input (panic on a reachable request);
- cryptographic issues in Argon2id usage, AES-256-GCM secret encryption, HKDF derivation, or token hashing;
- `h6n migrate`, `h6n seed --demo`, and importer commands corrupting data or writing where they should not (for example seed in production);
- missing security headers only when they enable a concrete attack.

### Out of scope

- Vulnerabilities in PostgreSQL, the operating system, Docker, the reverse proxy, or the browser.
- Vulnerabilities in Telegram, Slack, Discord, SMTP relays, or webhook receivers.
- Operator misconfiguration: weak or reused `H6N_SESSION_SECRET`/`H6N_SECRET_KEY`, leaving the `.env.example` bootstrap password in production (rejected by startup validation), exposing `/metrics` publicly, setting `H6N_TRUST_PROXY=true` without a trusted proxy, or giving the runtime database role excessive privileges.
- Documented residual risks and known gaps in [docs/threat-model.md](docs/threat-model.md) and [docs/README.md](docs/README.md): no PostgreSQL RLS and single-column foreign keys; in-memory per-process rate limits; capability links as bearer tokens valid for 7 days (view, acknowledge, resolve) even after resolution; the Origin check allowing requests with no `Origin` header; no HMAC signature or idempotency key on generic webhooks; CSP `'unsafe-inline'` for scripts and styles; a message already accepted by an external provider before an acknowledgement can still arrive, and duplicates from at-least-once delivery; login timing that can reveal whether an email exists; API tokens not revoked by password reset or creator removal; workspace-level channels with only the first on-call entry targeted; admin-configured outbound webhook URLs; no advisory lock on bootstrap; destructive deletion cascades (deleting a service deletes its incidents; deleting a channel removes its delivery history); audit events not being tamper-evident, exportable, or listed in OpenAPI; removed members remaining in rotation layers; `h6n import oncall --url` accepting `http://`.
- Social engineering, phishing, or physical access to the operator's host, environment, or backups.
- Self-XSS; SPF/DKIM/DMARC and email deliverability; automated scanner output or dependency version reports without a demonstrated exploit path (report upstream issues upstream first; tell us if h6n's usage makes one exploitable).
- Attacks that require a valid owner or admin account, unless they cross a privilege boundary (for example admin becoming owner).
- Documentation wording without security impact, including the presence of the words "production-ready" (h6n does not claim to be production-ready).

## Testing guidelines

- Test only on your own instance or one you have explicit permission to test.
- Do not access, modify, or exfiltrate another person's data, and do not test against real customer or production chat channels.
- Avoid degrading service for others: use a local Compose stack with synthetic data, throttle scans, and do not run large load tests against shared instances.
- Stop and report as soon as you have confirmed a vulnerability; do not expand the proof of concept beyond what is needed to demonstrate impact.

Good-faith research that follows these guidelines and this policy will not be pursued or reported by the maintainers. We will work with you on disclosure timing and credit.

## Known residual risks and hardening baseline

Read [docs/threat-model.md](docs/threat-model.md) for the full STRIDE analysis, residual risks, and OWASP Top 10:2025 mapping, and [docs/operations.md](docs/operations.md) for deployment guidance. For operators:

- Terminate TLS at a reverse proxy, set `H6N_ENV=production`, and set `H6N_BASE_URL` to the exact `https://` origin (production refuses anything else).
- Generate strong, distinct `H6N_SESSION_SECRET` and `H6N_SECRET_KEY` values, store them outside database backups, and remove bootstrap variables after first login.
- Keep `/metrics` on a restricted network or behind proxy authentication.
- Use a dedicated runtime database role (`DATABASE_URL`) and an owner role for migrations (`MIGRATE_DATABASE_URL`).
- Limit who holds `owner` and `admin` roles; they control outbound URLs, channels, tokens, and config. Revoke API tokens when someone leaves or after a suspected compromise.
- Scrub `/integrations/...` paths from reverse-proxy access logs; h6n redacts them in its own logs.
- Configure an external dead-man's switch and a second paging path for critical alerts.
- Watch [CHANGELOG.md](CHANGELOG.md) for security fixes; only the latest supported version receives fixes.

## Dependency and supply-chain checks

CI runs `gitleaks`, `gosec`, and `govulncheck` on every push and pull request. All three were clean at the time of writing (2026-12-25); `gitleaks` was re-run clean after the first commit (`4fa7742`) and on the working tree after the delivery fixes. Release tags trigger GoReleaser (Linux/Darwin, amd64/arm64 archives plus `checksums.txt`) and a GHCR image; verify checksums when they exist. There is no SBOM, artifact signing, or license inventory automation yet. Advisories affecting released versions will be listed in GitHub security advisories and referenced from release notes and CHANGELOG.

## Contact

Only through GitHub private vulnerability reporting: <https://github.com/hiljaker/h6n/security/advisories/new>. Please do not send security reports to public issue trackers or social channels.
