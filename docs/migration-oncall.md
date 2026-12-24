# Migrating from Grafana OnCall

h6n can read a Grafana OnCall deployment with a read-only API token, print a JSON import plan, and with `--apply` write non-conflicting schedules and escalation policies into one h6n workspace.

**Why migrate:** Grafana Labs put Grafana OnCall (OSS) into maintenance mode on 2025-03-11 and archived it on 2026-03-24. On the same date, the Grafana Cloud Connection that relayed SMS, phone, and mobile push for self-hosted OnCall was disabled. OnCall OSS was AGPLv3 ([Grafana Labs announcement](https://grafana.com/blog/2025/03/11/grafana-oncall-maintenance-mode/); see also [positioning.md](positioning.md)). Existing self-hosted deployments keep running, but the project receives no further fixes.

> **Status:** the importer is implemented (`internal/importer/oncall.go`, `cmd/h6n/main.go`) and unit-tested against fake OnCall HTTP servers (planning, bad token, pagination). It has not been exercised against a real OnCall instance in this repository's automated tests.

## 1. What the importer reads and writes

- **Reads from OnCall** with four `GET` requests carrying `Authorization: Bearer <api-token>`:
  - `/api/v1/users?limit=100`
  - `/api/v1/schedules?limit=100`
  - `/api/v1/escalation_chains?limit=100`
  - `/api/v1/escalation_policies?limit=100`
- Only the first page of each list is fetched. Users and schedules warn when `count` is greater than the returned results; chains and policies are also capped at the first 100 entries without a count check.
- **Writes to h6n** only with `--apply`: schedules (with layers), overrides (none are imported from OnCall), and escalation policies in the workspace named by `--workspace`. It never creates users, memberships, services, ingest sources, or channels.
- **Never overwrites.** A schedule or escalation policy whose name already exists in the workspace is left untouched and listed in `conflicts`.
- **Preview does not touch the database.** It prints the plan as JSON. Conflicts with existing h6n objects are therefore visible only in `--apply` output.

## 2. Command

```bash
export DATABASE_URL='postgres://h6n_app:...@db.internal:5432/h6n?sslmode=require'

# Preview: reads OnCall, prints the JSON report, writes nothing, does not connect to the database
h6n import oncall \
  --url https://oncall.example.com \
  --api-token "$ONCALL_TOKEN" \
  --workspace default

# Apply: migrates, looks up the workspace, creates non-conflicting schedules and policies
h6n import oncall \
  --url https://oncall.example.com \
  --api-token "$ONCALL_TOKEN" \
  --workspace default \
  --apply
```

| Flag | Meaning |
| --- | --- |
| `--url <base_url>` | Base URL of the OnCall API. The importer appends `/api/v1/...` paths to it. Must be an absolute `http://` or `https://` URL. Use `https://`: an `http://` URL sends the token in cleartext. |
| `--api-token <token>` | OnCall API token with read access, sent as a Bearer token to `--url` only. |
| `--workspace <slug>` | Existing h6n workspace slug (for example the `H6N_WORKSPACE_SLUG` you bootstrapped). Required. |
| `--apply` | Write non-conflicting items. Omit for preview. |

Requirements and behavior:

- `DATABASE_URL` must be exported even for preview, because configuration loading requires it. Preview validates it but does not open a connection.
- `--apply` runs embedded migrations, opens the database, looks up the workspace by slug, rebuilds the plan, and writes.
- **Import into an empty or dedicated workspace when possible.** v0.1 has no bulk delete API; undo means deleting objects via the dashboard/API or restoring a backup.
- `--apply` is not wrapped in one database transaction. A database error part-way leaves earlier creations in place. Back up first.
- Tokens passed as flags can appear in shell history and process listings. Run from a trusted workstation and revoke the OnCall token after cutover.
- Exit codes: `0` report printed; `1` any error (bad flags, missing workspace, network, auth, database). `2` is only used for a missing or unknown top-level command.

## 3. What maps

| OnCall object | h6n object | Rules as implemented |
| --- | --- | --- |
| User email from the API | Nothing is created | Emails are used to resolve `notify_to_users_queue` entries and layer members, and are listed in `matched_members`. They are not yet checked against workspace members during preview. |
| Schedule `name`, `time_zone` | Schedule `name`, `timezone` | Empty or invalid timezone falls back to `UTC` with a warning. |
| On-call shift (`on_call_shifts`, or `shifts` when the former is absent) | Schedule layer (`name`, `anchor_at`, `period_days`, `handover_time`, `member_emails`) | `start` is parsed as RFC 3339, `2006-01-02T15:04:05`, or `2006-01-02`; unparseable values skip the shift with a warning. `period_days = duration / 86400`, minimum 1, clamped to 366 (clamping above 366 warns; a sub-day remainder is **approximated** to whole days with a warning). `handover_time` is the anchor's local `HH:MM` in the schedule timezone. Member emails are deduplicated and sorted alphabetically. Shift name defaults to `Rotation N`. |
| Schedule overrides | Not imported | The importer does not request overrides. |
| Escalation chain (`escalation_chains`) | Escalation policy (`name`, `steps`) | Each chain becomes a policy named after the chain. Steps come from the referenced escalation policies (by ID, or by matching policy name when IDs are absent), are sorted by the source `step` value, and are renumbered 0..N-1. `delay_seconds` is the source `step` value clamped to 0..86400. |
| Escalation policy without chains | One-step policy | If the chain request fails but policies load, each flat policy becomes a one-step policy named after the policy (or `Escalation policy N`). If both requests fail, a warning is added and no policies are imported. |
| Targets | `schedule` or `user` step targets | `notify_on_call_from_schedule` becomes a `schedule` target (mapped from schedule ID to name when the ID is known). The first entry of `notify_to_users_queue` becomes a `user` target by email. Anything else becomes target type `unmapped` with a warning and is dropped during apply. |

h6n's schedule model is described in [ADR 0002](adr/0002-schedules-and-time.md): whole-day periods with one handover time, overrides as UTC intervals, layers listed by priority (the worker pages only the first entry from resolution).

## 4. What is skipped, approximated, or reported as a conflict

**Warnings (item skipped or approximated; the import continues):**

- Users or schedules beyond the first 100 (when `count` is greater than the returned results, a warning says so). Escalation chains and policies are also limited to the first 100 entries, without a count warning.
- A shift with an unsupported `start`, no mappable members, or a name-less/user-less entry.
- A schedule with no mappable shifts (whole schedule skipped).
- A shift with a sub-day duration (approximated to whole days), or a duration over 366 days (clamped).
- An invalid or missing timezone (falls back to `UTC`).
- An escalation step whose schedule or first user cannot be resolved (becomes `unmapped`, dropped on apply).
- A chain with no mappable steps (skipped).
- During apply: a schedule with no layers that had matched workspace members (skipped; a partially created schedule is deleted); a layer with no matched members (skipped); unmatched member emails (skipped); overrides that fail member lookup or overlap (skipped); policy steps whose target is missing in the workspace (skipped); steps beyond 20 in a policy (dropped).

**Conflicts (only reported during `--apply`; nothing overwritten):**

- A schedule with the same name already exists in the workspace: `"schedule \"<name>\" already exists; preserved existing"`.
- An escalation policy with the same name already exists: `"escalation policy \"<name>\" already exists; preserved existing"`.

**Not imported at all (configure in h6n manually):**

- Users, passwords, roles, and workspace memberships. Invite or create members in h6n first; members are matched by email during apply.
- Schedule overrides.
- Services and escalation-policy bindings for services; create services after the import.
- Integrations, routes, and webhooks; create h6n ingest sources and point monitoring at them.
- Notification policies and personal notification rules.
- Alert groups, alert history, ChatOps settings, maintenance records, RBAC/teams, and cloud connection settings (SMS, phone, mobile push). h6n v1 does not provide SMS, voice, or mobile push.

## 5. Report and preview/apply workflow

The JSON report printed to stdout has this shape (illustrative; arrays serialize as `[]` or `null` when empty):

```json
{
  "source": "grafana-oncall",
  "workspace": "default",
  "applied": false,
  "matched_members": ["alice@example.com", "bob@example.com"],
  "unmatched_emails": null,
  "schedules": [
    {
      "name": "Primary",
      "timezone": "Europe/Berlin",
      "layers": [
        { "name": "Week", "anchor_at": "2026-01-05T08:00:00Z", "period_days": 7, "handover_time": "09:00", "member_emails": ["alice@example.com", "bob@example.com"] }
      ],
      "overrides": []
    }
  ],
  "escalation_policies": [
    { "name": "Default", "steps": [{ "position": 0, "delay_seconds": 0, "target_type": "schedule", "target_name": "Primary" }] }
  ],
  "conflicts": null,
  "warnings": null,
  "created_schedules": 0,
  "created_policies": 0
}
```

- `matched_members` lists the source users' email addresses found in OnCall, not yet matched to the workspace. `unmatched_emails` is present in the schema but currently always `null`; unmatched users appear in `warnings` during apply.
- `created_schedules` and `created_policies` are zero in preview and count actual writes with `--apply`.
- `conflicts` stays `null` in preview; it is populated during apply.
- Runbooks or scripts should expect `null` or arrays for the list fields.

Step by step:

1. **Create workspace members first** in h6n for every email that should be on call (Settings -> Add member, or `POST /api/v1/members`). The importer does not create users, and members are matched by lowercase email.
2. **Back up** the h6n database if the workspace already has data.
3. **Run the preview.** Review schedules, layers, and policies; fix OnCall data that produces warnings (for example invalid timezones or unparseable shift starts) and re-run.
4. **Run `--apply`.** Review `conflicts`, `warnings`, and created counts. Existing same-name objects were preserved.
5. **Re-run `--apply` to confirm idempotency.** Previously created items now appear under `conflicts` and created counts are zero.
6. **Finish configuration in h6n:** channels, services bound to imported policies, and ingest sources with their keys.
7. **Cut over traffic** (section 6).

## 6. Cutover checklist

Use a parallel run so no alert is lost during the switch.

- [ ] **Inventory OnCall:** schedules, escalation chains, integrations/routes, and who relies on SMS, phone, or push through the old Grafana Cloud Connection. h6n v1 has none of those; decide replacements.
- [ ] **Create the workspace and members in h6n.** Passwords need 12+ characters. Imported users do not exist; only existing members can be placed on call.
- [ ] **Create channels in h6n** (at least one that reaches a phone: a Telegram group, or a webhook/push path you already use). Run `POST /api/v1/channels/{channelId}/test` for each.
- [ ] **Back up h6n**, or start from a fresh workspace.
- [ ] **Preview the import**, add missing members, fix warnings worth fixing, then **apply** and re-apply to confirm no new writes.
- [ ] **Spot-check imported rotations.** Member emails are sorted alphabetically, so verify that the rotation order in each layer is what you expect for 2+ member rotations and fix layers in the dashboard if not.
- [ ] **Create one service per monitored system**, bound to the imported escalation policy.
- [ ] **Create ingest sources** per service and protocol:
  - Alertmanager: set `webhook_configs.url` to `https://<h6n>/integrations/alertmanager/<key>` with `send_resolved: true`.
  - Senders that speak PagerDuty Events API v2 and allow a custom URL: point them at `https://<h6n>/v2/enqueue` with the source key as `routing_key`.
  - Scripts: post to `/v2/enqueue` or an `/integrations/...` endpoint directly.
- [ ] **Parallel run** for at least one rotation week where senders can duplicate alerts; otherwise start with non-critical services.
- [ ] **Test acknowledge from a phone** using a real notification: open `/ack/{token}`, press Acknowledge, confirm the dashboard shows the incident acknowledged and later steps do not fire. Press Resolve on another test incident and confirm it closes.
- [ ] **Test escalation:** trigger a critical test alert on a two-step policy, ignore the first notification, confirm the second fires after its delay, then acknowledge and confirm no later step fires.
- [ ] **Switch production alerts** to h6n endpoints.
- [ ] **Verify for 24 hours:** no `failed` deliveries, no overdue pending jobs or stuck deliveries (queries in [operations.md](operations.md) section 8), MTTA visible in Overview.
- [ ] **Retire OnCall:** disable its routes, revoke the import API token, archive any alert history you need to keep.
- [ ] **Record warnings you accepted** (approximated shifts, skipped policies) and assign owners to rebuild them manually.

### Rollback

- Before switching production traffic: delete the imported objects in h6n (or restore the backup taken before `--apply`).
- After switching traffic: point senders back to OnCall while it is still running, or to your secondary path, then investigate.

## 7. Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| Exit code `1`, `DATABASE_URL is required` | Environment variable not exported (required even for preview) | `export DATABASE_URL=...` in the same shell. |
| Exit code `1`, `workspace "x": not found` | `--workspace` slug does not exist | Use the slug from bootstrap (`H6N_WORKSPACE_SLUG`) or Settings. |
| Exit code `1`, `fetch users: ... HTTP 401/403/404` | Wrong `--url` (not the OnCall API base), token lacks read access, or URL has a wrong path prefix | Use the base URL where `/api/v1/users` is served; check the token. |
| Everything is in `warnings` / skipped | Shifts have unsupported `start` formats or no matching members; schedules have no mappable shifts | Fix the source data or rebuild manually; the warning text names the schedule and shift. |
| All shifts were "approximated" | OnCall shifts use sub-day durations | h6n supports whole-day periods only; adjust `period_days` in the dashboard after import if needed. |
| Conflicts on every name | The workspace already has schedules/policies with those names | Rename in OnCall or h6n, or use a fresh workspace. |
| Rotation order looks wrong | Member emails are sorted alphabetically | Reorder members in the schedule editor. |
| Imported members are skipped | Those emails are not workspace members | Add the members to the workspace first, then re-apply with a fresh name or workspace (existing same-name objects are preserved, so delete the incomplete schedule first). |
