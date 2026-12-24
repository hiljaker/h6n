# ADR 0006: Config document and importers

- **Status:** Accepted; implemented in `internal/api/config.go`, `internal/importer/*`
- **Date:** 2026-12-25
- **Deciders:** h6n maintainers
- **Related:** [`api/openapi.yaml`](../../api/openapi.yaml), [migration-oncall.md](../migration-oncall.md), [migration-opsgenie.md](../migration-opsgenie.md), [srs.md](../srs.md) OPS-11, OPS-12

## Context

Teams leaving Grafana OnCall or Opsgenie need to move schedules and escalation policies without rebuilding everything by hand. Teams that stay want their on-call configuration reviewable and repeatable, ideally stored in git and applied from CI.

Two surfaces address this:

1. `GET /api/v1/config` and `PUT /api/v1/config`: a JSON configuration document, exported without secrets and applied by name. This is "IaC-ready". It is **not** a Terraform provider; a Terraform provider is deferred until this API is validated.
2. `h6n import oncall ...` and `h6n import opsgenie ...`: CLI importers that read the source with read-only credentials, print a JSON report, and write only with `--apply`.

`api/openapi.yaml` describes `ConfigDocument` loosely (items use `additionalProperties: true` with field descriptions). This ADR pins the actual document shape, the real apply semantics, and the importer report and mapping rules.

## Decision

### 1. Config document, version 1

`ConfigDocument` (Go struct tags in `internal/api/config.go`):

```json
{
  "version": 1,
  "schedules": [
    {
      "name": "Primary",
      "timezone": "Europe/Berlin",
      "layers": [
        {
          "name": "Weekly",
          "anchor_at": "2026-03-02T12:00:00+01:00",
          "period_days": 7,
          "handover_time": "09:00",
          "member_emails": ["alice@example.com", "bob@example.com"]
        }
      ],
      "overrides": [
        {
          "user_email": "carol@example.com",
          "starts_at": "2026-04-06T09:00:00+02:00",
          "ends_at": "2026-04-13T09:00:00+02:00"
        }
      ]
    }
  ],
  "escalation_policies": [
    {
      "name": "Default",
      "steps": [
        { "position": 0, "delay_seconds": 0, "target_type": "schedule", "target_name": "Primary" },
        { "position": 1, "delay_seconds": 600, "target_type": "user", "target_name": "maya@example.com" }
      ]
    }
  ],
  "services": [
    { "name": "API", "escalation_policy": "Default" }
  ],
  "channels": [
    { "name": "Ops Telegram", "type": "telegram", "is_enabled": true, "config": { "chat_id": "-1001234567890" } }
  ]
}
```

Field rules:

- Top-level fields are `version`, `schedules`, `escalation_policies`, `services`, and optional `channels`; unknown fields are rejected (`400`). `schedules`, `escalation_policies`, and `services` must be present (use `[]`); `version` must be `1`.
- Names are the identity keys within a workspace (schedules, policies, services, and channels each have `UNIQUE (workspace_id, name)` in the schema; channel names are unique separately). Layer names are not required to be unique, but lookup during apply is by layer name within the schedule.
- References use natural keys: `member_emails` and `user_email` reference workspace members by email (case-insensitive); `target_name` is a user email for `target_type: "user"` and a schedule name for `target_type: "schedule"`; a service's `escalation_policy` is a policy name or `null`.
- `channels` never include secrets. They are exported for reference and **ignored on apply** with a warning.
- Steps follow the API limits: positions 0 to 19, `delay_seconds` 0 to 86400, target type `user` or `schedule`.

### 2. `GET /api/v1/config`

- Requires admin or owner.
- Returns `version: 1`, schedules (with layers in position order, members by position, overrides by `starts_at`), policies (steps by position, with `target_name`), services (`escalation_policy` name or `null`), and channels (`name`, `type`, `is_enabled`, `config`). Export order follows the underlying list queries.
- Never returns channel secrets, tokens, or ingest keys. Ingest sources, maintenance windows, quiet hours, and members are not part of the document.

### 3. `PUT /api/v1/config` semantics (as implemented)

`handleApplyConfig` runs these steps sequentially with no surrounding transaction, workspace lock, or dry-run:

1. **Strict parse.** Unknown fields, trailing JSON, or malformed JSON return `400 VALIDATION`. `version != 1` returns `400`.
2. **Warnings.** If `channels` is non-empty, append `"channels are exported for reference only; secrets must be set in the dashboard or API"`. Channels are not created or updated.
3. **Schedules.** For each schedule: name and timezone are validated (`400` if invalid). Missing schedule -> create (`created++`); existing with a different timezone -> update (`updated++`).
4. **Layers (reconciled by name).** Each listed layer's `member_emails` must resolve to workspace members (`400` with the unknown email otherwise). Existing layer with the same name -> `UpdateLayer` (`updated++`); missing -> `AddLayer` (`created++`). Any existing layer of that schedule whose name is **not** listed is deleted (`updated++`).
5. **Overrides (reconciled by key).** `user_email` must resolve to a member and `ends_at` must be after `starts_at` (`400` otherwise). Existing overrides not matching a listed `(lower(email), starts_at, ends_at)` key are deleted (`updated++`); missing listed overrides are added (`created++`). An added override that overlaps another override makes `AddOverride` return `ErrConflict`, which surfaces as `409 CONFLICT`.
6. **Policies.** Each listed policy: name required; every step target must resolve (user email or schedule name, including schedules created in step 3) or the request returns `400`. Existing policy with the name -> `ReplacePolicySteps` (`updated++`); missing -> `CreatePolicy` (`created++`).
7. **Services.** Each listed service: name required; `escalation_policy` must name an existing policy or be empty/null (`400` otherwise). Existing -> `UpdateService` (`updated++`); missing -> `CreateService` (`created++`).
8. **Audit and response.** An `audit_events` row `config.apply` records `created` and `updated`. Response: `200 {"applied": true, "created": N, "updated": N, "warnings": [...]}`.

Important consequences and known gaps (gap 4 in [docs/README.md](../README.md)):

- **Not atomic.** Every store call commits on its own. A validation error or database conflict after some objects were written leaves those earlier writes in place. Take a backup before applying a large document.
- **Counters are upserts, not diffs.** Re-applying an unchanged document increments `updated` for every existing layer, policy, and service (and for timezone changes only when the timezone differs; unchanged override keys are skipped). Export followed by apply therefore does not return `created: 0, updated: 0`.
- **Partial pruning.** Layers and overrides inside listed schedules are pruned when absent from the document. Schedules, policies, and services are never deleted. Omitting a schedule from the document leaves it untouched.
- **Channels are export-only.**
- **References fail hard.** Unknown emails, schedule targets, or policy names return `400` instead of warnings; there is no partial-success warning path for references.

### 4. Why importers are CLI-only

There is no HTTP import endpoint and none is planned for v1.

- An HTTP import would make the h6n server fetch an operator-supplied URL while holding source credentials, creating a server-side request forgery surface and credential-forwarding risk.
- Source APIs paginate over users, schedules, rotations, overrides, and policies. Running that as a server job adds state and failure modes the outbox does not need.
- The operator already has shell and database access. A CLI keeps preview output in the terminal or CI logs and keeps the HTTP surface small.

## 5. Importer commands and behavior

```
h6n import oncall --url <base_url> --api-token <token> --workspace <slug> [--apply]
h6n import opsgenie --api-key <key> [--region us|eu] --workspace <slug> [--apply]
```

Common behavior (`cmd/h6n/main.go`, `internal/importer/`):

- Configuration is loaded first, so `DATABASE_URL` must be set for every invocation (it is validated but not connected to for a preview). `--workspace` is required. `--region` defaults to `us`; `us` uses `https://api.opsgenie.com`, `eu` uses `https://api.eu.opsgenie.com`.
- **Preview (no `--apply`)**: builds the plan from source `GET` requests only, sets `workspace`, and prints the JSON report to stdout. It does not open the database, so it cannot detect name conflicts with existing h6n objects.
- **`--apply`**: runs migrations, opens the database, looks up the workspace by slug, rebuilds the plan, applies non-conflicting items through `importer.Apply`, sets `applied: true`, prints the report.
- **Exit codes:** `0` when a report is printed; `1` for errors (invalid flags, missing workspace, network/auth failures, database errors); `2` only for a missing or unknown top-level command (and in `loadgen` for invalid flags).
- Source requests are `GET` only, with a 30-second client timeout, an 8 MiB response cap, and at most three redirects; cross-host redirects are refused.

### 6. Import report (actual JSON shape)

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

- `source` is `"grafana-oncall"` or `"opsgenie"`.
- `matched_members` lists the source users' email addresses that were found in the source (not yet checked against the workspace). `unmatched_emails` exists in the struct but is currently never populated; unmatched users are reported in `warnings`.
- `schedules`, `escalation_policies`, `conflicts`, and `warnings` serialize as `[]` when initialized, or `null` when untouched (for example `conflicts` in a preview).
- `conflicts` entries are added during `--apply` when a schedule or policy with the same name already exists in the workspace: `"schedule \"X\" already exists; preserved existing"`. Existing objects are never overwritten.
- `warnings` records skipped or approximated items (for example a layer with no matched members, a step whose user/schedule is not in the workspace, a policy with more than 20 mapped steps, ignored rule conditions, invalid timezones defaulted to UTC, sub-day durations approximated).
- `created_schedules` and `created_policies` count what `--apply` actually created.

### 7. Mapping rules (as implemented)

**Grafana OnCall** (`internal/importer/oncall.go`, source `"grafana-oncall"`):

- Auth: `Authorization: Bearer <api-token>` against `/api/v1/users?limit=100`, `/api/v1/schedules?limit=100`, `/api/v1/escalation_chains?limit=100`, and `/api/v1/escalation_policies?limit=100`. Only the first page of each is fetched. Users and schedules warn when `count` exceeds the returned results; chains and policies are also capped at the first 100 without a count check.
- Users are used only to map IDs to emails and to fill `matched_members`; no users or memberships are created.
- Schedules: timezone defaults to `UTC` (invalid zones warn); shifts come from `on_call_shifts` or `shifts`. Each shift maps to a layer: `period_days = max(1, duration / 86400)` clamped to 366 (durations over 366 days warn; sub-day remainders are approximated with a warning), `anchor_at` from `start` (RFC 3339, `2006-01-02T15:04:05`, or `2006-01-02`; unsupported values skip the shift with a warning), `handover_time` = the anchor's local `HH:MM` in the schedule timezone. Member emails are deduplicated and sorted alphabetically. Schedules with no mappable layer are skipped with a warning. **Overrides are not imported** (the importer does not read them).
- Escalation policies: if both chain and policy fetches fail, a warning is added and none are imported. If chains are unavailable, flat policies are imported as one-step policies. Otherwise each chain becomes a policy whose steps come from referenced policy IDs (or policies whose name equals the chain name); steps are sorted by source `step`, renumbered contiguously, and `delay_seconds` is the source `step` value clamped to 0..86400. Targets: `notify_on_call_from_schedule` -> schedule (mapped from ID to name when known), first entry of `notify_to_users_queue` -> user email; anything else becomes target type `unmapped` with a warning.

**Opsgenie** (`internal/importer/opsgenie.go`, source `"opsgenie"`):

- Auth: `Authorization: GenieKey <api-key>` against `/v2/users?limit=100`, `/v2/schedules?limit=100`, `/v2/schedules/{id}?identifierType=id`, `/v2/schedules/{id}/overrides?identifierType=id`, `/v2/escalations?limit=100`, `/v2/escalations/{id}?identifierType=id`. List endpoints follow `paging.next` up to 20 pages, refusing URLs outside the regional host. Detail endpoints do not paginate.
- Schedules: timezone defaults to `UTC` (invalid zones warn). Rotations of type `empty` are skipped. Each rotation maps to a layer: `anchor_at` from `startDate`, `period_days = length` clamped to 1..366 (warn above 366), `handover_time` from the anchor's local HH:MM, `user` participants mapped to emails (other participant types warn), deduplicated and sorted alphabetically. Rotation `timeRestriction` and `type` (other than `empty`) are ignored without a warning. Schedules with no mappable rotation are skipped with a warning.
- Overrides: read per schedule; those with unmappable fields or `endDate <= startDate` are skipped with a warning; resulting overlap conflicts surface as warnings from `AddOverride`.
- Escalation policies: each policy's rules become steps. Each rule's own delay (`timeAmount` × `timeUnit`) becomes that step's `delay_seconds`, clamped to 0..86400. Because h6n waits each step's delay after the previous step fires, the time to a rule equals the sum of rule delays up to it. Recipients: `user` -> email, `schedule` -> schedule name; anything else (including teams) is skipped with a warning. Rule conditions are ignored and every policy with rules gets the warning `rule conditions ignored; all rules imported in order`. Policies with no mappable rules are skipped with a warning.

**Apply rules (`importer.Apply`, used by both sources):**

- Workspace members are looked up by lowercase email; only existing members are used. Unmatched member emails in layers are skipped with a warning; a layer with no matched members is skipped; a schedule with no layers that produced a layer is deleted and skipped with a warning. Overrides for non-members or failing `AddOverride` are skipped with warnings.
- Existing schedules and policies with the same name are preserved and listed in `conflicts`; new ones are created. Policies drop steps whose targets are missing; steps beyond 20 are dropped with a warning. A policy whose steps are all dropped is still created with zero steps.
- `Apply` is a sequence of store calls, not one transaction. A database error part-way leaves earlier creations in place.
- Re-running `--apply` is idempotent for names: previously created schedules and policies appear in `conflicts` and nothing is duplicated.

### 8. Security notes

- Importers only issue `GET` requests; source tokens are never stored in the database.
- `--url` accepts `http://` or `https://` absolute URLs. Prefer `https://`; plain `http://` sends the OnCall token in cleartext. Cross-host redirects are refused; same-host redirects are followed up to three times. Opsgenie credentials are only ever sent to the regional `api.opsgenie.com` or `api.eu.opsgenie.com` host, and pagination links to other hosts are refused.
- Tokens are passed as command-line flags and can appear in shell history and process listings. Run imports from a trusted workstation and revoke source tokens after cutover.
- The server never fetches source URLs; there is no HTTP import endpoint.

## Consequences

### Positive

- The config document is strict JSON with a clear natural-key model, and secrets never leave the server.
- Importers preview without touching the database and never overwrite existing objects.
- No HTTP import endpoint keeps server-side fetch and credential-forwarding risks out of the service.

### Negative and risks (current gaps)

- Config apply is not atomic, counters count upserts, layers/overrides are pruned, channels are ignored, and reference errors are `400` rather than warnings (gap 4).
- Importers never create users, lose rotation member order by sorting emails, do not populate `unmatched_emails`, show conflicts only on `--apply`, and are not transactional (gap 13).
- OnCall imports are limited to the first 100 users, schedules, chains, and policies; Opsgenie detail calls are not paginated.
- OnCall escalation mapping is best-effort and can produce `unmapped` steps or single-step policies from flat policy objects.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| Declarative apply with full prune | A truncated document could delete paging configuration. Only layers and overrides inside listed schedules are pruned today. |
| HTTP import endpoint | SSRF and credential-forwarding risk, plus long-running job state. |
| Overwriting differing objects | Silent changes to who gets paged during migration; conflicts need a human. |
| Creating users during import | No safe credential handoff exists yet (random passwords would be unusable; no invite flow). |
| Terraform provider first | Higher maintenance before the JSON config API is validated. |
| Fully transactional apply | Not implemented; a v0.2 fix because partial writes surprise operators. |
