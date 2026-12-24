# Positioning

**One-line position:** h6n is the Apache-2.0, Slack-optional on-call tool for small teams, with clean migration from Grafana OnCall and Opsgenie.

This document records the problem h6n is aimed at, who it is for, what makes it different, and what is still a guess. The guesses are labeled as hypotheses and none of them has been validated with users yet.

## 1. Problem

Small engineering teams (roughly 2 to 20 people) need someone to be woken up when a production system breaks. They need a rotation, a rule for who gets contacted next when nobody answers, a way to say "I am on it", a timeline of what happened, and a short postmortem. Most teams this size do not need a NOC, an ITSM suite, or a per-seat enterprise contract.

In 2025 and 2026 two events removed the obvious self-hosted options for part of this audience:

- **Opsgenie is shutting down.** Atlassian's licensing FAQ states that Opsgenie end of sale was June 4, 2025 and end of support is April 5, 2027, when "access to Opsgenie will be shut off, the product will no longer be accessible, and any customer data ... that has not been moved ... will be deleted" ([Atlassian, Opsgenie Licensing](https://www.atlassian.com/licensing/opsgenie)).
- **Grafana OnCall (OSS) is archived.** Grafana Labs announced maintenance mode on 2025-03-11 and archived the open-source project on 2026-03-24. On the same date the Grafana Cloud Connection that provided SMS, phone, and mobile push relays to self-hosted OnCall stopped working. OnCall OSS remains AGPLv3 ([Grafana Labs, "Grafana OnCall OSS in maintenance mode"](https://grafana.com/blog/2025/03/11/grafana-oncall-maintenance-mode/)).

The alternatives that remain each leave a gap for a small team:

- **PagerDuty and similar SaaS** are mature but priced per user and require a cloud dependency in the paging path. One Ask HN poster described PagerDuty as "surprisingly expensive and cumbersome to use for a small team" and noted Opsgenie is EOL ([HN 44009101](https://news.ycombinator.com/item?id=44009101)).
- **GoAlert** is mature, Apache-2.0, and self-hosted, but it is built around Go's own paging stack (SMS/voice through Twilio, Slack, email) and has no built-in postmortem or action-item workflow. Telegram is an open feature request ([GoAlert issue #4435](https://github.com/target/goalert/issues/4435)), and native push notifications are another ([GoAlert issue #3789](https://github.com/target/goalert/issues/3789)).
- **OpsKnight** is feature-rich (on-call, incident response, status pages) but moved to AGPL-3.0-only in v2.0.0 ([OpsKnight repository](https://github.com/opsknight-labs/OpsKnight), [license transition note](https://github.com/opsknight-labs/OpsKnight/blob/main/LICENSE-TRANSITION.md)).
- **IncidentRelay** is a broad Python platform under the Elastic License 2.0, which is source-available but not OSI-approved open source and restricts offering the software as a hosted or managed service ([IncidentRelay repository](https://github.com/roxy-wi/IncidentRelay), `LICENSE`).
- **Regen** (FluidifyAI) is AGPLv3 and centers on Slack/Teams plus AI-assisted postmortems ([Regen repository](https://github.com/FluidifyAI/Regen)).
- **Escalight** is MIT-licensed but very early-stage (repository created August 2026), so it is not a safe dependency for a team that needs to be paged tonight ([Escalight repository](https://github.com/Laaaaksh/escalight)).

The gap h6n targets: a small team that may not use Slack, wants a permissive license, wants to keep one PostgreSQL database and one binary, and needs a realistic way off OnCall or Opsgenie.

## 2. Ideal customer profile (ICP)

A team that matches most of these:

- 2 to 20 developers who share an on-call rotation. There may be no dedicated SRE or platform team.
- Already runs PostgreSQL 16+ (or is willing to run it) and is comfortable with Docker Compose or a single binary and systemd.
- Uses Telegram, email, Slack, and/or Discord for team chat. Slack is optional, not the center of the workflow.
- Is leaving Opsgenie before April 5, 2027, is running Grafana OnCall OSS and needs a maintained home, or is outgrowing a spreadsheet and a group chat.
- Cares about license terms: Apache-2.0 fits teams that cannot accept AGPL network obligations or Elastic License restrictions, or that want to embed h6n's API in their own tooling without copyleft questions.
- Has engineers in more than one timezone, or in a timezone with daylight saving time, and needs rotations that survive DST without manual fixes.
- Wants incident records and a lightweight postmortem draft, not a full incident-management suite.

Typical first user: the team lead or founding engineer who owns the pager today, can run `docker compose up`, and will run the OnCall or Opsgenie import before deciding.

## 3. Non-target users

h6n v1 is deliberately not aimed at:

- Organizations that need SMS, voice calls, or native mobile push as their primary paging path. h6n has none of those in v1.
- Enterprises needing SSO/SAML, SCIM provisioning, granular audit exports, data residency controls, or a vendor support SLA.
- Teams wanting a hosted, multi-tenant SaaS. h6n is self-hosted software, not a service.
- Teams whose core requirement is a status page, a public incident communications tool, AI triage or summaries, or Slack-native incident channels with interactive bots.
- Large NOCs with follow-the-sun hierarchies, complex alert routing rules, or hundreds of schedules. h6n's data model is workspace-scoped and simple by design.
- Regulated environments that require database-level row security as a hard control. h6n does not use PostgreSQL RLS (see [ADR 0004](adr/0004-auth-tenancy.md)).

## 4. Wedge

Three choices separate h6n from the alternatives. They are the product bet, not a claim of superiority.

1. **Apache-2.0, not AGPL or ELv2.** OpsKnight (AGPL-3.0-only), Regen (AGPLv3), and IncidentRelay (Elastic License 2.0) all carry stronger obligations or restrictions. GoAlert is also Apache-2.0 and is the closest license peer; h6n differentiates on workflow and channels rather than on license alone.
2. **Slack optional.** Telegram is a first-class channel with inline URL buttons for acknowledge. SMTP email, Slack/Discord incoming webhooks, a generic webhook, and a development `log` channel are peers. Acknowledge works through a capability link to a mobile-friendly page, so no Slack app, OAuth flow, or chat bot is required.
3. **Migration and IaC-ready config.** CLI importers read Grafana OnCall and Opsgenie with read-only credentials, print a JSON import plan by default, and only write with `--apply` (existing objects with the same name are preserved and reported as conflicts). The `GET`/`PUT /api/v1/config` JSON document lets a team keep schedules, policies, and services in version control. h6n is IaC-ready; it is not a Terraform provider (that is deferred until the JSON config API is validated).

## 5. Three pillars

### Pillar 1: Paging you can reason about

- Escalation and notification work is stored in PostgreSQL: `escalation_jobs` and `notification_deliveries`, claimed with `FOR UPDATE SKIP LOCKED`.
- Escalation fires once per step (one round) per incident. Acknowledgments cancel pending steps in the same transaction that records the ack.
- Notifications are at-least-once: each delivery row has a unique deterministic key and a lease, and delivery is retried until it succeeds, fails permanently, or is cancelled. A worker crash after sending can produce a duplicate notification; it does not drop a pending notification.
- An injectable clock makes due-time behavior testable, including DST handovers and escalation delays.
- No Redis, RabbitMQ, or Kafka. One database is the whole dependency.

### Pillar 2: Slack optional

- Channels: `telegram`, `smtp`, `slack`, `discord`, `webhook`, `log`.
- Telegram messages carry an inline URL button that opens the acknowledge page. Slack and Discord use incoming webhooks with a link (no app install, no OAuth, no interactive callbacks).
- The acknowledge page requires no account. The link is a capability: anyone holding it can acknowledge that one incident, and nothing else.
- Ingest is chat-agnostic: PagerDuty Events API v2 compatible `POST /v2/enqueue`, Prometheus Alertmanager v4 webhook, and Uptime Kuma webhook.

### Pillar 3: Migration and IaC-ready configuration

- `h6n import oncall --url <base_url> --api-token <token> --workspace <slug> [--apply]`
- `h6n import opsgenie --api-key <key> --region us|eu --workspace <slug> [--apply]`
- Preview is the default and prints a JSON plan without touching the database. `--apply` creates schedules (layers, and Opsgenie overrides), and escalation policies for existing workspace members, never overwriting a same-name object; those are reported as conflicts. Users are not created by importers.
- `GET /api/v1/config` exports schedules, escalation policies, services, and channels without secrets. `PUT /api/v1/config` creates or updates schedules, policies, and services by name and reconciles layers and overrides inside listed schedules. Channels are export-only.

## 6. Hypotheses and evidence

Desk research was done in 2025-2026 using Hacker News, Reddit, GitHub issues, competitor repositories, and vendor announcements. The table lists what each source actually shows and which hypothesis it informs. A source showing that people ask for something does not prove that they will adopt h6n.

| Source | What it shows | Informs |
| --- | --- | --- |
| [HN 43283178](https://news.ycombinator.com/item?id=43283178), "Atlassian announces end of support for Opsgenie" (2025-03-06) | The Opsgenie shutdown is widely visible to the HN audience. | H1, H5 |
| [HN 44009101](https://news.ycombinator.com/item?id=44009101), "What do people use for on-call these days?" (2025-05-16) | A small-team practitioner calls PagerDuty expensive and cumbersome, Opsgenie EOL, and Splunk On-Call awkward without Splunk. | H1, H2 |
| [HN 45715452](https://news.ycombinator.com/item?id=45715452), "Ask HN: Best open source opsgenie alternatives?" (2025-10-26) | Users explicitly ask for open-source Opsgenie replacements or a usable free plan. | H1, H5 |
| [r/devops thread 1x7rfha](https://www.reddit.com/r/devops/comments/1x7rfha/) | Practitioner discussion of on-call tooling in r/devops; part of the 2025-2026 desk research corpus. | H1, H2 |
| [r/sre thread 1mun5tj](https://www.reddit.com/r/sre/comments/1mun5tj/) | Practitioner discussion of on-call tooling in r/sre; part of the 2025-2026 desk research corpus. | H1, H2 |
| [Atlassian, Opsgenie Licensing](https://www.atlassian.com/licensing/opsgenie) | End of sale 2025-06-04; end of support 2027-04-05; access shut off and unmigrated data deleted. | H1, H5 |
| [Grafana Labs, OnCall OSS maintenance mode](https://grafana.com/blog/2025/03/11/grafana-oncall-maintenance-mode/) | Maintenance mode 2025-03-11; archive and Cloud Connection shutdown 2026-03-24; AGPLv3. | H1, H5 |
| [GoAlert issue #4435](https://github.com/target/goalert/issues/4435), "Feature Request: Telegram Message Integration" (opened 2025-11-07, open) | Telegram, including acknowledge from Telegram, is requested and not shipped in GoAlert. | H3 |
| [GoAlert issue #3789](https://github.com/target/goalert/issues/3789), "push notifications for users" (opened 2024-04-03, open) | Even a mature Apache-2.0 tool leaves notification gaps open for long periods. | H3, H4 |
| [OpsKnight repository](https://github.com/opsknight-labs/OpsKnight) | AGPL-3.0-only from v2.0.0; broad feature surface including status pages, integrations, and postmortems. | H2, H6 |
| [IncidentRelay repository](https://github.com/roxy-wi/IncidentRelay) | Elastic License 2.0; broad Python platform with orchestration and many channels. | H2, H7 |
| [Regen repository](https://github.com/FluidifyAI/Regen) | AGPLv3; Slack/Teams-centered with AI postmortems. | H2, H3 |
| [Escalight repository](https://github.com/Laaaaksh/escalight) | MIT, created 2026-08; very early stage. | H2, H8 |
| Content Snare (screened out) | Surfaced during desk research; it is a content-collection product unrelated to on-call or incident tooling. | None. Not used as evidence. |

Notes on the evidence:

- The Hacker News titles, dates, and quoted text were read through the Hacker News API in December 2026. The Reddit thread URLs are listed as part of the research corpus; unauthenticated fetches from Reddit were blocked when these docs were written, so their content was not re-verified line by line. Treat them as pointers for follow-up reading, not as proof of a specific claim.
- Competitor licenses and status were checked against their public repositories in December 2026. Licenses and features change; re-check before relying on any row of the comparison table.

### Hypotheses

All hypotheses below are **unvalidated**. No user interviews, design partners, or usability tests have been run. Evidence to date is desk research only.

| ID | Hypothesis | Evidence so far | How alpha/beta tests it | Falsified if |
| --- | --- | --- | --- | --- |
| H1 | Small teams left without Opsgenie or Grafana OnCall OSS will consider a new self-hosted tool rather than a SaaS or Jira Service Management. | HN threads, vendor announcements, GitHub issues. | Recruit 5 teams in the Opsgenie/OnCall exit window; measure trial-to-active-workspace conversion. | Teams evaluate h6n but choose SaaS or JSM anyway, citing missing SMS/voice/push or trust in a new project. |
| H2 | Apache-2.0 is a meaningful selection factor compared with AGPL-3.0 and Elastic License 2.0. | Competitor license differences. No user statements yet. | Ask directly in alpha interviews why a license did or did not matter; track reasons given by teams that choose GoAlert instead. | No interviewee mentions license terms as a factor in their choice. |
| H3 | A meaningful segment of small teams does not use Slack for paging and will accept Telegram, email, and incoming webhooks with URL-button or link acknowledges. | GoAlert Telegram and push requests; generic practitioner threads. | Two-sided: (a) alpha teams choose Slack anyway; (b) Telegram-first teams report whether link acknowledges are fast enough at 03:00. | Most beta workspaces connect only Slack, or Telegram teams say link acknowledgements are too slow or missed. |
| H4 | An install target of under 10 minutes (clone to acknowledged test alert) with Docker Compose is a meaningful adoption advantage. | None beyond general self-hosting friction; untested. | Time moderated installs during alpha onboarding; record where teams get stuck. | Median install time stays above 20 minutes or all teams need maintainer help. |
| H5 | Migration friction (OnCall and Opsgenie importers with a preview plan and conflict reporting) is the blocking step for teams leaving those tools. | Opsgenie EOL and OnCall archive are real; importer demand is assumed. | For each alpha team, run the import preview, then `--apply` on a copy, count warnings and conflicts, and ask whether they would have switched without it. | Imports mostly succeed trivially (few schedules/policies) or teams rebuild by hand anyway and say importers did not matter. |
| H6 | A lightweight postmortem draft (impact, root cause, what went well, what went wrong) with action items inside the on-call tool is enough for small teams. | GoAlert lacks it; OpsKnight and Regen advertise richer or AI-assisted postmortems. | Ask beta teams whether they use the draft fields after real incidents or keep postmortems elsewhere. | Beta teams never fill in the draft or say they need templates, reviews, or integrations that h6n does not have. |
| H7 | The JSON config export/apply endpoint covers the IaC need of small teams without a Terraform provider. | Competitors offer IaC or Terraform; no user validation. | Ask beta teams to store `GET /api/v1/config` output in git and apply changes through CI; record failures. | Teams require a Terraform provider or a plan/diff workflow before they will use config-as-code. |
| H8 | Capability acknowledge links with no login are acceptable to teams, including security reviewers. | No validation. | Security review of alpha teams; measure acknowledges made through `/ack/{token}` versus dashboard logins. | Teams refuse to put ack links in chat or email, or ack-link abuse occurs. |

## 7. Validation status

- **User interviews:** none.
- **Design partners:** none.
- **Usability tests:** none with real users. Engineering verification only: a temporary Playwright harness against a mock API (kept outside the repository, not committed) exercised the dashboard flows, role-based UI, a 360px mobile layout, and axe-core WCAG 2.0/2.1/2.2 A + AA checks (0 violations) on the frontend; this is not user validation.
- **Instrumented telemetry:** none. h6n does not include phone-home analytics. Validation during alpha/beta comes from moderated onboarding, interviews, importer conflict reports shared with consent, and workspace-level numbers that the team exports from its own dashboard.
- **Performance measurements:** ingest-only baseline runs (unique triggers and dedupe traffic) on one laptop-class host, plus the built dashboard bundle sizes, are recorded in [performance.md](performance.md). Dashboard load time, escalation timing, delivery throughput and retries, read load, crash recovery timing, and multi-worker scaling are not measured yet.

The alpha and beta plans in [prd.md](prd.md) exist to test H1-H8. Features listed as hypotheses are not treated as facts in the README or release notes.

## 8. Non-goals for v1

These are explicitly out of scope for v1.0 and should not be promised or partially built without revisiting this list:

- SMS and voice paging, Twilio or any telephony integration.
- AI triage, AI summaries, or AI-generated postmortems.
- A status page (public or private).
- Native mobile apps (iOS or Android).
- Slack or Discord interactive bots, slash commands, or OAuth app installation.
- PWA web push notifications.
- A Terraform provider. Deferred until the JSON config endpoint is validated with real users.
- Email provider integrations beyond generic SMTP (no SES, SendGrid, Postmark APIs, or inbound email).
- SSO/SAML, SCIM, audit-log export, per-user notification preferences, and multi-region orchestration.
