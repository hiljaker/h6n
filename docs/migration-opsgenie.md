# Migrating from Opsgenie

h6n can read an Opsgenie account with a read-only API key, print a JSON import plan, and with `--apply` write non-conflicting schedules, overrides, and escalation policies into one h6n workspace.

> **Deadline: treat April 5, 2027 as the hard shutdown date.**
>
> Atlassian's [Opsgenie Licensing FAQ](https://www.atlassian.com/licensing/opsgenie) states: end of sale was June 4, 2025; "Opsgenie end of support" is effective **April 5, 2027**, when "access to Opsgenie will be shut off, the product will no longer be accessible, and any customer data in Opsgenie that has not been moved to Jira Service Management will be deleted." Atlassian's March 2025 announcement says the same. Some later Atlassian migration or support pages mention **December 15, 2027**. Atlassian's materials conflict. h6n treats **April 5, 2027** as the deadline: if the later date applies to your contract you still finish early, and if it does not you are not caught by the shutdown. The Opsgenie APIs the importer reads stop working when access is shut off, so the import must happen before that date regardless. Ask Atlassian in writing which date applies to your account and do not plan around the later one.

> **Status:** the importer is implemented (`internal/importer/opsgenie.go`, `cmd/h6n/main.go`) and unit-tested against fake Opsgenie HTTP servers (planning, cross-host pagination refusal). It has not been exercised against a real Opsgenie account in this repository's automated tests.

## 1. What the importer reads and writes

- **Reads from Opsgenie** with `GET` requests carrying `Authorization: GenieKey <api-key>`, directed only at `https://api.opsgenie.com` (`--region us`) or `https://api.eu.opsgenie.com` (`--region eu`):
  - `/v2/users?limit=100`
  - `/v2/schedules?limit=100`
  - `/v2/schedules/{id}?identifierType=id`
  - `/v2/schedules/{id}/overrides?identifierType=id`
  - `/v2/escalations?limit=100`
  - `/v2/escalations/{id}?identifierType=id`
- List endpoints follow `paging.next` up to 20 pages and refuse links that leave the regional host. Detail endpoints (`/v2/schedules/{id}`, `/v2/escalations/{id}`) do not paginate.
- **Writes to h6n** only with `--apply`: schedules (with layers and overrides) and escalation policies in the workspace named by `--workspace`. It never creates users, memberships, services, ingest sources, or channels.
- **Never overwrites.** A schedule or escalation policy whose name already exists is left untouched and listed in `conflicts`.
- **Preview does not touch the database.** Conflicts with existing h6n objects appear only in `--apply` output.

## 2. Command

```bash
export DATABASE_URL='postgres://h6n_app:...@db.internal:5432/h6n?sslmode=require'

# Preview: reads Opsgenie, prints the JSON report, writes nothing, does not connect to the database
h6n import opsgenie \
  --api-key "$OPSGENIE_API_KEY" \
  --region eu \
  --workspace default

# Apply: migrates, looks up the workspace, creates non-conflicting schedules and policies
h6n import opsgenie \
  --api-key "$OPSGENIE_API_KEY" \
  --region eu \
  --workspace default \
  --apply
```

| Flag | Meaning |
| --- | --- |
| `--api-key <key>` | Opsgenie API key with read access. Use a dedicated read-only key and revoke it after cutover. |
| `--region us\|eu` | `us` (default) uses `https://api.opsgenie.com`; `eu` uses `https://api.eu.opsgenie.com`. Any other value fails. |
| `--workspace <slug>` | Existing h6n workspace slug. Required. |
| `--apply` | Write non-conflicting items. Omit for preview. |

Requirements and behavior:

- `DATABASE_URL` must be exported even for preview (configuration loading requires it); preview does not open a connection.
- `--apply` runs embedded migrations, opens the database, looks up the workspace by slug, rebuilds the plan, and writes.
- **Import into an empty or dedicated workspace when possible.** v0.1 has no bulk delete API.
- `--apply` is not wrapped in one database transaction; a database error part-way leaves earlier creations in place. Back up first.
- Passing the key as a flag can expose it in shell history and process listings. Run from a trusted workstation and revoke the key after cutover.
- Exit codes: `0` report printed; `1` any error (bad flags, wrong region, missing workspace, network, auth, database). `2` only for a missing or unknown top-level command.

## 3. What maps

| Opsgenie object | h6n object | Rules as implemented |
| --- | --- | --- |
| User `username` (email) | Nothing is created | Used to resolve rotation participants, overrides, and escalation recipients, and listed in `matched_members`. Preview does not check workspace membership. |
| Schedule `name`, `timezone` | Schedule `name`, `timezone` | Timezone falls back to `UTC` with a warning if empty or invalid. |
| Rotation (skipped when `type` is `"empty"`) | Schedule layer (`name`, `anchor_at`, `period_days`, `handover_time`, `member_emails`) | `anchor_at` from `startDate`; `period_days = length` clamped to 1..366 (values above 366 warn). `handover_time` is the anchor's local `HH:MM`. `user` participants map to emails; other participant types are skipped with a warning. Emails are deduplicated and sorted alphabetically. Rotation names default to `Rotation N`. **Rotation `timeRestriction` is not applied** (ignored without a warning; see gaps). |
| Schedule override (user, startDate, endDate) | Override (`user_email`, `starts_at`, `ends_at`) | Read per schedule. Overrides with unparseable dates, no mapped user email, or `endDate <= startDate` are skipped with a warning. Overlaps are reported as warnings by `AddOverride` during apply. |
| Escalation (`escalations`) | Escalation policy (`name`, `steps`) | Rules become steps. Each rule's own delay (`timeAmount` × `timeUnit`, units seconds/minutes/hours/days/weeks) becomes that step's `delay_seconds`, clamped to 0..86400; because h6n waits each step's delay after the previous step fires, the time to reach rule `i` equals the sum of rule delays up to `i`. `user` recipients map to email, `schedule` recipients to schedule name; any other recipient type (teams, escalations) is skipped with a warning. Rule conditions are ignored, and every policy with rules gets the warning `rule conditions ignored; all rules imported in order`. Policies with no mappable rules are skipped with a warning. |

h6n's schedule model is described in [ADR 0002](adr/0002-schedules-and-time.md): whole-day periods with one handover time, overrides as UTC intervals, layers listed by priority (the worker pages only the first entry from resolution).

## 4. What is skipped, approximated, or reported as a conflict

**Warnings (item skipped or approximated; the import continues):**

- Schedule detail fetch failure or override fetch failure for one schedule.
- Invalid or empty timezone (falls back to `UTC`).
- A rotation with an unsupported `startDate`, no mappable users, or a length over 366 (clamped).
- Non-`user` participants in a rotation (for example a participant that is a team or schedule).
- A schedule with no mappable rotations (whole schedule skipped).
- An override with unparseable dates, no email, `endDate <= startDate`, a user who is not a workspace member, or an overlap (during apply).
- An escalation detail fetch failure, or a rule whose recipient is a team/unsupported type, has no email, or references an unknown schedule (rule skipped).
- An escalation policy with no mappable rules (skipped).
- Rule conditions being ignored on every imported policy.
- Rule delays above 86400 (clamped), Opsgenie pagination exceeding 20 pages (error).
- During apply: schedules with no layers that produced members (skipped); layers with no matched workspace members (skipped); unmatched member emails; steps whose targets are not in the workspace (skipped); steps beyond 20 in one policy (dropped).

**Conflicts (only during `--apply`; nothing overwritten):**

- A schedule or escalation policy with the same name already exists in the workspace: listed in `conflicts` and preserved.

**Not imported at all (configure in h6n manually):**

- Teams, users, passwords, roles, and workspace memberships.
- Integrations and routing rules; create h6n ingest sources and update senders.
- Notification rules and notification policies.
- Heartbeats, maintenance windows, incident templates, custom fields, tags, saved searches, and alert/incident/on-call history.
- Account settings, SSO, and anything tied to Atlassian billing or Jira Service Management.

## 5. Report and preview/apply workflow

The JSON report printed to stdout has this shape (illustrative; arrays serialize as `[]` or `null` when empty):

```json
{
  "source": "opsgenie",
  "workspace": "default",
  "applied": false,
  "matched_members": ["alice@example.com", "bob@example.com"],
  "unmatched_emails": null,
  "schedules": [
    {
      "name": "Primary On-Call",
      "timezone": "Europe/Berlin",
      "layers": [
        { "name": "Weekly", "anchor_at": "2026-01-05T08:00:00Z", "period_days": 7, "handover_time": "09:00", "member_emails": ["alice@example.com", "bob@example.com"] }
      ],
      "overrides": [
        { "user_email": "bob@example.com", "starts_at": "2026-02-02T08:00:00Z", "ends_at": "2026-02-09T08:00:00Z" }
      ]
    }
  ],
  "escalation_policies": [
    { "name": "Default", "steps": [{ "position": 0, "delay_seconds": 0, "target_type": "schedule", "target_name": "Primary On-Call" }] }
  ],
  "conflicts": null,
  "warnings": null,
  "created_schedules": 0,
  "created_policies": 0
}
```

- `matched_members` lists source user emails, not yet matched to the workspace. `unmatched_emails` is currently always `null`; unmatched users appear in `warnings` during apply.
- `conflicts` stays `null` in preview and is populated during apply. `created_*` counts are zero in preview.
- Expect `null` or arrays for list fields in scripts.

Step by step:

1. **Create workspace members first** in h6n for every email that should be on call. The importer does not create users; membership is matched by lowercase email during apply.
2. **Back up** the h6n database if the workspace already has data.
3. **Run the preview** with the correct `--region`. Review schedules, layers, overrides, and policies; fix Opsgenie data that causes warnings and re-run.
4. **Run `--apply`.** Review `conflicts`, `warnings`, and created counts. Existing same-name objects are preserved.
5. **Re-run `--apply` to confirm idempotency.** Previously created schedules and policies now appear under `conflicts`, and created counts are zero.
6. **Finish configuration in h6n:** channels, services bound to imported policies, and ingest sources with their keys.
7. **Cut over traffic** (section 6).

## 6. Cutover checklist

Opsgenie exports schedules and escalation policies, not your integrations. Most of the cutover work is replacing what calls Opsgenie.

- [ ] **Inventory Opsgenie before the import:** teams, integrations and which systems send to them, routing rules, notification rules, heartbeats, and who relies on SMS/voice. h6n v1 has no SMS, voice, mobile push, heartbeats, or routing rules. Decide replacements before cutover.
- [ ] **Create the workspace and members in h6n.** Passwords need 12+ characters.
- [ ] **Create channels in h6n** (at least one that reaches a phone: a Telegram group, or a webhook/push path you already use). Run `POST /api/v1/channels/{channelId}/test` for each and confirm delivery.
- [ ] **Back up h6n**, or start from a fresh workspace.
- [ ] **Preview the import** with `--region us` or `--region eu` matching your account. Note every `timeRestriction` on rotations and every ignored rule condition; decide whether the simplified rotation/escalation is acceptable.
- [ ] **Apply the import** (`--apply`), then apply again and confirm created counts are zero.
- [ ] **Spot-check imported rotations and escalations.** Member emails are sorted alphabetically, rotation time restrictions are not applied, and escalation rule conditions are ignored. Fix layers and steps in the dashboard where needed.
- [ ] **Create one service per monitored system** in h6n, bound to the matching imported escalation policy.
- [ ] **Create ingest sources** and update monitoring senders:
  - Prometheus Alertmanager -> `https://<h6n>/integrations/alertmanager/<key>` with `send_resolved: true`.
  - Uptime Kuma -> a Webhook notification pointing at `https://<h6n>/integrations/uptime-kuma/<key>` with a JSON body containing `monitor.name` and `heartbeat.status` (0 down, 1 up).
  - Scripts and tools that can send a PagerDuty Events API v2 payload to a custom URL -> `https://<h6n>/v2/enqueue` with the ingest key as `routing_key`.
  - Email-inbound and other Opsgenie-specific integrations have no h6n equivalent; connect the source system to a supported ingest type or keep another tool for it.
- [ ] **Parallel run** for one to two rotation weeks where senders can duplicate alerts; otherwise move non-critical services first.
- [ ] **Test acknowledge from a phone** on a real message: open `/ack/{token}`, press Acknowledge, confirm acknowledged in the dashboard and no later step fires. Test Resolve on another incident.
- [ ] **Test escalation:** trigger a critical test alert on a two-step policy, ignore the first notification, confirm the second fires after its delay, then acknowledge and confirm no further step fires.
- [ ] **Switch production traffic** to h6n ingest endpoints.
- [ ] **Verify for 24 hours:** no `failed` deliveries, no overdue pending jobs or stuck deliveries (queries in [operations.md](operations.md) section 8), MTTA visible in Overview.
- [ ] **Retire Opsgenie for paging:** disable old integrations and routing rules, revoke the import API key, and export any history you must retain before the shutdown deletes unmigrated data.
- [ ] **Record warnings you accepted** and assign owners to rebuild skipped or simplified schedules and policies manually.

### Suggested timeline before April 5, 2027

| Milestone | Work |
| --- | --- |
| Now to 12 weeks before | Inventory integrations, routing rules, notification rules, and SMS/voice dependencies. Install h6n, connect channels, run the import preview against a copy of the database. |
| 12 to 8 weeks before | Add missing h6n members, simplify or rebuild unsupported rotations and escalation policies, finish the cutover checklist items above except the production switch. |
| 8 to 4 weeks before | Parallel run on non-critical services, then all services. Fix delivery and routing surprises. |
| 4 to 2 weeks before | Switch production alerts, monitor for a week, retire Opsgenie routing. |
| No later than 2 weeks before April 5, 2027 | Revoke the import key, archive exports, confirm no production dependency on Opsgenie remains. |

### Rollback

- Before switching production traffic: delete imported objects in h6n (or restore the backup taken before `--apply`).
- After switching traffic: point senders back to Opsgenie while it is still active, or use your secondary path, then investigate. Do not wait until close to the deadline to discover that rollback is needed.

## 7. Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| Exit code `1`, `DATABASE_URL is required` | Environment variable not exported (required even for preview) | `export DATABASE_URL=...`. |
| Exit code `1`, `region must be us or eu` | Invalid `--region` value | Use `us` or `eu` matching your Opsgenie account. |
| Exit code `1`, `opsgenie API key is required` | `--api-key` empty | Pass the key; create a read-only key in Opsgenie. |
| Exit code `1`, `fetch users: ... HTTP 403/404` | Wrong region for the account, or key lacks read access | Use the region matching your account; check key permissions. |
| Schedules missing | Detail fetch failed, no mappable rotations, or all rotation names had no user participants | Read the `warnings`; fix Opsgenie data or rebuild manually. |
| `timeRestriction` ignored | The importer does not apply rotation time restrictions | Rebuild the rotation manually or accept the simplified schedule. |
| Escalation policies have fewer steps than expected | Unsupported recipient types (teams), unknown users/schedules, or policies with no mappable rules | Read the `warnings`; rebuild those steps manually. |
| "rule conditions ignored" on every policy | Rule conditions are not evaluated by h6n | Accept the linear import or edit steps in the dashboard. |
| Rotation order looks wrong | Member emails are sorted alphabetically | Reorder members in the schedule editor. |
| Conflicts on every name | The workspace already has schedules/policies with those names | Rename in h6n or use a fresh workspace. |
