# Case study: alpha and beta pilots

> **Status: no pilots yet.** No external team has used h6n, no interviews have been conducted, and no case study exists. The manual browser smoke test (2026-12-25), the temporary Playwright/axe frontend harness (kept outside the repository, not committed), and the load and bundle numbers in [performance.md](performance.md) were produced internally and are not pilot evidence. This document is the plan and template for writing a case study honestly when pilot data exists. Nothing here is a result. Do not add names, quotes, logos, numbers, or dates to this file until they come from a real pilot with written permission.

h6n's product hypotheses (H1-H8 in [positioning.md](positioning.md)) are unvalidated. The only way they stop being hypotheses is evidence from real teams. This file describes how that evidence is collected, what is published, and what is deliberately not published.

## 1. What pilots are for

| Hypothesis | Question a pilot answers | Evidence collected |
| --- | --- | --- |
| H1 | Will a team leaving Opsgenie or Grafana OnCall OSS actually adopt a new self-hosted tool? | Trial-to-active-workspace outcome, reason for choosing h6n or not, time from first contact to first real incident |
| H2 | Did Apache-2.0 matter in the decision? | Interview answer, alternative considered, license concerns raised in review |
| H3 | Do non-Slack teams accept Telegram, email, and link-based acknowledges? | Channels connected, acknowledges by channel, response at night from interview, any missed pages |
| H4 | Is install time a real adoption factor? | Timed onboarding from clean host to first acknowledged test alert, where time was spent |
| H5 | Do OnCall/Opsgenie importers remove the migration blocker? | Import report counts (`create`, `conflict`, `skip`), time to cut over, manual rebuilds required, whether the team would have switched without the importer |
| H6 | Is the lightweight postmortem draft used? | Number of drafts filled after real incidents, whether the team keeps postmortems elsewhere, requested features |
| H7 | Is the JSON config endpoint enough for IaC-minded teams? | Whether config is stored in git, applied from CI, or unused; friction reported |
| H8 | Are capability ack links acceptable to responders and security reviewers? | Security review outcome, share of acknowledges through `/ack/{token}` versus dashboard, any concerns |

## 2. Pilot profile (recorded per pilot)

| Field | Value |
| --- | --- |
| Pilot label (for example "Pilot A"; real name only with written consent) | Pending |
| Team size and composition (developers, SRE, mixed) | Pending |
| Timezones and countries | Pending |
| Previous tool (Opsgenie, Grafana OnCall OSS, PagerDuty, spreadsheets, other) | Pending |
| Monitoring stack (Prometheus Alertmanager, Uptime Kuma, scripts) | Pending |
| Chat and notification tools (Telegram, Slack, Discord, email) | Pending |
| PostgreSQL hosting (Compose, VM, managed) | Pending |
| h6n version or commit | Pending |
| Pilot start and end dates | Pending |
| Channels enabled during the pilot | Pending |

## 3. How data is collected

h6n has no phone-home telemetry. Everything comes from the pilot team or from reports they choose to share.

1. **Kickoff call (30 minutes).** Record the current paging setup, what is broken or expensive, the decision criteria (license, Slack requirement, price, effort), and who needs to approve a change. Ask which hypotheses the team considers relevant and record disagreements.
2. **Moderated onboarding (screen share, optional).** The team installs h6n from the docs while we observe without driving. Record the start and end time of "clean host to first acknowledged test alert", every point where they needed help, and every doc line that was wrong or missing. Do not help silently; note the blocker and then help.
3. **Migration session.** The team adds its workspace members, then runs `h6n import oncall` or `h6n import opsgenie` in preview mode with a read-only token. Save the JSON report with permission. Record the counts of planned schedules and policies, every item in `warnings`, and (after `sandbox --apply` on a copy or the real workspace) the `conflicts`, `created_schedules`, and `created_policies` values and whether a second apply reports zero creates. Note any rotation order or skipped-policy fixes done by hand and how long cutover takes.
4. **Parallel run (one to two weeks, their choice of length).** The team invites h6n to at least one non-critical service first. Record incidents triggered, acknowledgements, deliveries, failures, and whether escalation behaved as expected. During this window h6n must not be the only paging path unless the team explicitly accepts that risk.
5. **Metrics exported by the team.** After the pilot, ask the team to share screenshots or JSON from their own instance with secrets removed:
   - `GET /api/v1/incidents/summary` (incident counts, MTTA, MTTR);
   - delivery status counts and failed delivery reasons from incident detail or `/metrics`;
   - escalation timing (steps fired versus their delays) from `/metrics` or the timeline;
   - import report from the migration session.
6. **Exit interview (30 to 45 minutes).** What worked, what broke, what was missing, whether they kept h6n, downgraded it to a secondary path, or removed it, and what they chose instead. Ask directly about SMS/voice/push, Slack dependency, license, and postmortems. Record the recommendation question separately from the decision.
7. **Written consent before publication.** The team reviews the draft case study, corrects factual errors, and approves the quoted text and any name or logo. If they prefer anonymity, the case study says "an anonymized 6-person team" and gives only the attributes they approve.

No usage data is collected from a team's instance unless the team exports and shares it. No public repository stars, download counts, or social media mentions are presented as adoption evidence.

## 4. What gets published

For each pilot that completes the process, add a section below in this format. Keep failures and negatives in the same section; do not publish only the flattering pilots.

### Template

#### Pilot <label>: <team description if consented, e.g. "6-person SaaS team, Berlin and Lisbon">

- **Published:** <date> with written consent
- **Previous setup:** <tools, pain points, what triggered the evaluation>
- **Decision criteria:** <license, Slack optional, migration, price, other>
- **Setup:** <PostgreSQL hosting, host, channels enabled>
- **Time to first acknowledged test alert:** <measured value> (<what took the most time>)
- **Migration:**
  - Source: <Grafana OnCall / Opsgenie>
  - Preview report: <N create, N unchanged, N conflict, N skip>
  - Skipped or rebuilt manually: <list with reasons>
  - Time to cutover: <measured value>
- **Pilot period:** <dates>, <N> incidents, <N> responders
- **Results from the team's own exports:**
  - Delivery success and failures: <values>
  - Escalation timing: <values>
  - MTTA/MTTR during the pilot: <values, and the source of any "before" number>
- **What did not work or was missing:** <honest list>
- **Outcome:** <kept as primary, kept as secondary, or removed; reason>
- **Quote (approved):** "<exact approved text>", <name and role or "anonymized">

## 5. Current pilot records

None. When the first pilot completes, replace this line with its section and update the status banner at the top.

If, after the beta period, no team completes a pilot or no pilot meets the bar for publication, this file will say so and summarize what was learned from the attempts (with consent and without invented data). "No completed case studies yet" is an acceptable outcome to publish; a fabricated or cherry-picked one is not.

## 6. Honesty rules

- **No composite or fictional teams.** Every pilot is one real team. Do not blend two pilots into a single story or invent a persona to make results look complete.
- **No unverified numbers.** Values come from the team's own exports, timed observations, or the import report. If a number is self-reported ("MTTA felt faster"), label it as self-reported. If a "before" baseline was never measured, say "not measured".
- **No cherry-picking.** Publish pilot outcomes in order, including teams that evaluated h6n and chose something else. If a team removed h6n, that is a result worth documenting.
- **No cherry-picking quotes.** Quotes are verbatim from the approved draft and are not merged from different conversations.
- **No hidden conflicts.** Note any relationship between the pilot team and h6n maintainers (for example, a colleague or a team using maintainer time).
- **Consent is revocable.** If a team withdraws consent, remove or anonymize its section promptly.
- **Remove secrets.** Reports must never include tokens, channel URLs, chat IDs, email addresses of people who did not consent, or raw alert payloads from production.

## 7. Taking part in alpha or beta

If your team (2 to 20 people) is leaving Opsgenie before April 5, 2027, running Grafana OnCall OSS, or replacing spreadsheets with an on-call rotation, open an issue titled "Alpha pilot" in the h6n repository (see [CONTRIBUTING.md](../CONTRIBUTING.md)) with:

- team size and timezones;
- current paging tool and monitoring stack;
- which channels you use (Telegram, Slack, Discord, email);
- which of H1-H8 matter to you and any hard requirements (for example, a must-have that is on the non-goals list).

Pilots are expected to include a real preview against your OnCall or Opsgenie account (read-only credentials), at least one acknowledged test alert, and a short exit interview. There is no cost and no service-level commitment; h6n is an untagged early implementation and the docs say so.
