package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TriggerInput is the normalized alert received from an ingest source.
type TriggerInput struct {
	WorkspaceID   uuid.UUID
	ServiceID     uuid.UUID
	SourceID      *uuid.UUID
	SourceType    string
	DedupeKey     string
	Summary       string
	Severity      string
	Payload       json.RawMessage
	At            time.Time
	AckTokenEnc   string
	AckTokenHash  []byte
	AckTokenUntil time.Time
}

const incidentSelect = `
	SELECT i.id, i.service_id, s.name AS service_name, i.source_type, i.dedupe_key, i.summary, i.severity, i.status,
		i.payload, i.triggered_at, i.last_seen_at, i.acknowledged_at, i.acknowledged_by, i.resolved_at, i.created_at, i.updated_at
	FROM incidents i JOIN services s ON s.id = i.service_id`

// TriggerIncident creates a new active incident or updates the existing active
// one with the same dedupe key. New incidents schedule the first escalation step.
func (s *Store) TriggerIncident(ctx context.Context, in TriggerInput) (Incident, bool, error) {
	if in.Severity == "" {
		in.Severity = "error"
	}
	if in.At.IsZero() {
		in.At = time.Now().UTC()
	}
	if len(in.Payload) == 0 {
		in.Payload = json.RawMessage(`{}`)
	}
	for attempt := 0; attempt < 3; attempt++ {
		created, inc, err := s.triggerOnce(ctx, in)
		if err == nil {
			return inc, created, nil
		}
		if isUnique(err) {
			continue
		}
		return Incident{}, false, err
	}
	return Incident{}, false, fmt.Errorf("trigger incident: concurrent update conflict")
}

func (s *Store) triggerOnce(ctx context.Context, in TriggerInput) (bool, Incident, error) {
	created := false
	var incID uuid.UUID
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var existing uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT id FROM incidents
			WHERE workspace_id = $1 AND service_id = $2 AND dedupe_key = $3 AND status <> 'resolved'
			FOR UPDATE`, in.WorkspaceID, in.ServiceID, in.DedupeKey).Scan(&existing)
		switch {
		case err == nil:
			if _, err := tx.Exec(ctx, `
				UPDATE incidents SET summary = $2, severity = $3, payload = $4, last_seen_at = $5, updated_at = now()
				WHERE id = $1`, existing, in.Summary, in.Severity, in.Payload, in.At); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at) VALUES ($1, $2, 'repeated', $3, $4)`,
				in.WorkspaceID, existing, mustJSON(map[string]any{"summary": in.Summary, "severity": in.Severity}), in.At); err != nil {
				return err
			}
			incID = existing
			return nil
		case errors.Is(err, pgx.ErrNoRows):
			// Absorb triggers inside the flap window after resolution.
			var absorbed uuid.UUID
			err := tx.QueryRow(ctx, `
				SELECT id FROM incidents
				WHERE workspace_id = $1 AND service_id = $2 AND dedupe_key = $3 AND status = 'resolved'
					AND resolved_at IS NOT NULL AND resolved_at > $4
				ORDER BY resolved_at DESC LIMIT 1`,
				in.WorkspaceID, in.ServiceID, in.DedupeKey, in.At.Add(-FlapWindowSeconds*time.Second)).Scan(&absorbed)
			if err == nil {
				if _, err := tx.Exec(ctx, `UPDATE incidents SET last_seen_at = $2, updated_at = now() WHERE id = $1`, absorbed, in.At); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at) VALUES ($1, $2, 'repeated', $3, $4)`,
					in.WorkspaceID, absorbed, mustJSON(map[string]any{"summary": in.Summary, "severity": in.Severity, "absorbed": true, "flap_window_seconds": FlapWindowSeconds}), in.At); err != nil {
					return err
				}
				incID = absorbed
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err := tx.QueryRow(ctx, `
				INSERT INTO incidents (workspace_id, service_id, source_id, source_type, dedupe_key, summary, severity, payload, triggered_at, last_seen_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9) RETURNING id`,
				in.WorkspaceID, in.ServiceID, in.SourceID, in.SourceType, in.DedupeKey, in.Summary, in.Severity, in.Payload, in.At).Scan(&incID); err != nil {
				return err
			}
			created = true
			if _, err := tx.Exec(ctx, `INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at) VALUES ($1, $2, 'triggered', $3, $4)`,
				in.WorkspaceID, incID, mustJSON(map[string]any{"summary": in.Summary, "severity": in.Severity, "source_type": in.SourceType}), in.At); err != nil {
				return err
			}
			if len(in.AckTokenHash) > 0 && in.AckTokenEnc != "" {
				if _, err := tx.Exec(ctx, `INSERT INTO ack_tokens (workspace_id, incident_id, token_hash, token_enc, expires_at) VALUES ($1, $2, $3, $4, $5)`,
					in.WorkspaceID, incID, in.AckTokenHash, in.AckTokenEnc, in.AckTokenUntil); err != nil {
					return err
				}
			}
			var policyID *uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT escalation_policy_id FROM services WHERE workspace_id = $1 AND id = $2`, in.WorkspaceID, in.ServiceID).Scan(&policyID); err != nil {
				return err
			}
			if policyID != nil {
				var pos, delay int
				err := tx.QueryRow(ctx, `SELECT position, delay_seconds FROM escalation_steps WHERE workspace_id = $1 AND policy_id = $2 ORDER BY position ASC LIMIT 1`, in.WorkspaceID, *policyID).Scan(&pos, &delay)
				if err == nil {
					runAt := in.At.Add(time.Duration(delay) * time.Second)
					if err := insertEscalationJob(ctx, tx, in.WorkspaceID, incID, pos, 0, runAt); err != nil {
						return err
					}
				} else if !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
			}
			return nil
		default:
			return err
		}
	})
	if err != nil {
		return false, Incident{}, err
	}
	inc, err := s.GetIncident(ctx, in.WorkspaceID, incID)
	return created, inc, err
}

// GetIncident returns the basic incident row.
func (s *Store) GetIncident(ctx context.Context, ws, id uuid.UUID) (Incident, error) {
	inc, err := scanOne[Incident](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, incidentSelect+` WHERE i.workspace_id = $1 AND i.id = $2`, ws, id), nil
	}())
	return inc, mapWriteErr(err)
}

// FlapWindowSeconds is the fixed window in which a trigger for a recently
// resolved incident is absorbed instead of opening a new incident.
const FlapWindowSeconds = 300

// FindActiveIncident returns the id of the non-resolved incident for a dedupe key.
func (s *Store) FindActiveIncident(ctx context.Context, ws, serviceID uuid.UUID, dedupeKey string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.Pool.QueryRow(ctx, `
		SELECT id FROM incidents
		WHERE workspace_id = $1 AND service_id = $2 AND dedupe_key = $3 AND status <> 'resolved'`, ws, serviceID, dedupeKey).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return id, err
}

// ListIncidents returns incidents newest first, with active states first.
func (s *Store) ListIncidents(ctx context.Context, ws uuid.UUID, status string, limit int) ([]Incident, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := incidentSelect + ` WHERE i.workspace_id = $1`
	args := []any{ws}
	if status != "" && status != "all" {
		q += ` AND i.status = $2`
		args = append(args, status)
	}
	q += fmt.Sprintf(` ORDER BY CASE i.status WHEN 'open' THEN 0 WHEN 'acked' THEN 1 ELSE 2 END, i.triggered_at DESC LIMIT $%d`, len(args)+1)
	args = append(args, limit)
	return collect[Incident](s.Pool.Query(ctx, q, args...))
}

// GetIncidentDetail returns an incident with timeline, deliveries, postmortem,
// action items, and derived timings.
func (s *Store) GetIncidentDetail(ctx context.Context, ws, id uuid.UUID) (IncidentDetail, error) {
	var d IncidentDetail
	inc, err := s.GetIncident(ctx, ws, id)
	if err != nil {
		return d, err
	}
	d.Incident = inc
	d.RawPayload = inc.Payload

	d.Events, err = collect[IncidentEvent](s.Pool.Query(ctx, `
		SELECT id, type, data, created_at FROM incident_events
		WHERE workspace_id = $1 AND incident_id = $2 ORDER BY id ASC`, ws, id))
	if err != nil {
		return d, err
	}
	d.Deliveries, err = collect[Delivery](s.Pool.Query(ctx, `
		SELECT d.id, d.channel_id, c.name AS channel_name, c.type AS channel_type, d.step_position, d.status, d.attempts, d.last_error, d.created_at, d.sent_at
		FROM notification_deliveries d JOIN channels c ON c.id = d.channel_id
		WHERE d.workspace_id = $1 AND d.incident_id = $2 ORDER BY d.created_at ASC`, ws, id))
	if err != nil {
		return d, err
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT postmortem_impact, postmortem_root_cause, postmortem_what_went_well, postmortem_what_went_wrong, postmortem_updated_at
		FROM incidents WHERE workspace_id = $1 AND id = $2`, ws, id).
		Scan(&d.Postmortem.Impact, &d.Postmortem.RootCause, &d.Postmortem.WhatWentWell, &d.Postmortem.WhatWentWrong, &d.Postmortem.UpdatedAt)
	if err != nil {
		return d, err
	}
	d.ActionItems, err = collect[ActionItem](s.Pool.Query(ctx, `
		SELECT id, incident_id, title, owner, due_date, done, created_at
		FROM postmortem_action_items WHERE workspace_id = $1 AND incident_id = $2 ORDER BY created_at ASC`, ws, id))
	if err != nil {
		return d, err
	}
	if d.AcknowledgedAt != nil {
		v := int(d.AcknowledgedAt.Sub(d.TriggeredAt).Seconds())
		if v < 0 {
			v = 0
		}
		d.Metrics.MTTASeconds = &v
	}
	if d.ResolvedAt != nil {
		v := int(d.ResolvedAt.Sub(d.TriggeredAt).Seconds())
		if v < 0 {
			v = 0
		}
		d.Metrics.MTTRSeconds = &v
	}
	return d, nil
}

// IncidentSummary computes workspace counts and averages.
func (s *Store) IncidentSummary(ctx context.Context, ws uuid.UUID, now time.Time) (IncidentSummary, error) {
	var out IncidentSummary
	err := s.Pool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE status = 'open')::int AS open,
			count(*) FILTER (WHERE status = 'acked')::int AS acknowledged,
			count(*) FILTER (WHERE status = 'resolved' AND resolved_at >= $2)::int AS resolved_24h,
			count(*) FILTER (WHERE triggered_at >= $3)::int AS total_30d,
			AVG(EXTRACT(EPOCH FROM (acknowledged_at - triggered_at))) FILTER (WHERE acknowledged_at IS NOT NULL AND triggered_at >= $3)::bigint AS mtta_seconds,
			AVG(EXTRACT(EPOCH FROM (resolved_at - triggered_at))) FILTER (WHERE resolved_at IS NOT NULL AND triggered_at >= $3)::bigint AS mttr_seconds
		FROM incidents WHERE workspace_id = $1`, ws, now.Add(-24*time.Hour), now.Add(-30*24*time.Hour)).
		Scan(&out.Open, &out.Acknowledged, &out.Resolved24h, &out.Total30d, &out.MTTASeconds, &out.MTTRSeconds)
	return out, err
}

func auditTx(ctx context.Context, tx pgx.Tx, ws uuid.UUID, actorType, actorID, action, entityType, entityID string, data any) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_events (workspace_id, actor_type, actor_id, action, entity_type, entity_id, data)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, ws, actorType, actorID, action, entityType, entityID, mustJSON(data))
	return err
}

// AcknowledgeIncident transitions an incident to acked and cancels pending steps.
// It is idempotent for already acknowledged incidents and rejects resolved ones.
func (s *Store) AcknowledgeIncident(ctx context.Context, ws, id uuid.UUID, actorType, actorID string, now time.Time) (Incident, bool, error) {
	changed := false
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM incidents WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, ws, id).Scan(&status); err != nil {
			return mapWriteErr(err)
		}
		if status == "resolved" {
			return ErrConflict
		}
		if status == "acked" {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE incidents SET status = 'acked', acknowledged_at = $3, acknowledged_by = $4, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, ws, id, now, actorType+":"+actorID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE escalation_jobs SET status = 'cancelled', updated_at = now() WHERE workspace_id = $1 AND incident_id = $2 AND status = 'pending'`, ws, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE notification_deliveries SET status = 'cancelled', updated_at = now() WHERE workspace_id = $1 AND incident_id = $2 AND status IN ('pending','sending')`, ws, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at) VALUES ($1, $2, 'acknowledged', $3, $4)`,
			ws, id, mustJSON(map[string]any{"actor_type": actorType, "actor_id": actorID}), now); err != nil {
			return err
		}
		if err := auditTx(ctx, tx, ws, actorType, actorID, "incident.ack", "incident", id.String(), nil); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return Incident{}, false, err
	}
	inc, err := s.GetIncident(ctx, ws, id)
	return inc, changed, err
}

// ResolveIncident transitions an incident to resolved and cancels pending steps.
func (s *Store) ResolveIncident(ctx context.Context, ws, id uuid.UUID, actorType, actorID string, now time.Time) (Incident, bool, error) {
	changed := false
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM incidents WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, ws, id).Scan(&status); err != nil {
			return mapWriteErr(err)
		}
		if status == "resolved" {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE incidents SET status = 'resolved', resolved_at = $3, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, ws, id, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE escalation_jobs SET status = 'cancelled', updated_at = now() WHERE workspace_id = $1 AND incident_id = $2 AND status = 'pending'`, ws, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE notification_deliveries SET status = 'cancelled', updated_at = now() WHERE workspace_id = $1 AND incident_id = $2 AND status IN ('pending','sending')`, ws, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at) VALUES ($1, $2, 'resolved', $3, $4)`,
			ws, id, mustJSON(map[string]any{"actor_type": actorType, "actor_id": actorID}), now); err != nil {
			return err
		}
		if err := auditTx(ctx, tx, ws, actorType, actorID, "incident.resolve", "incident", id.String(), nil); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return Incident{}, false, err
	}
	inc, err := s.GetIncident(ctx, ws, id)
	return inc, changed, err
}

// AddNote appends a timeline note.
func (s *Store) AddNote(ctx context.Context, ws, incidentID uuid.UUID, body, actorType, actorID string, now time.Time) (IncidentEvent, error) {
	var ev IncidentEvent
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM incidents WHERE workspace_id = $1 AND id = $2)`, ws, incidentID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at)
			VALUES ($1, $2, 'note', $3, $4) RETURNING id, type, data, created_at`,
			ws, incidentID, mustJSON(map[string]any{"body": body, "actor_type": actorType, "actor_id": actorID}), now).
			Scan(&ev.ID, &ev.Type, &ev.Data, &ev.CreatedAt); err != nil {
			return err
		}
		return auditTx(ctx, tx, ws, actorType, actorID, "incident.note", "incident", incidentID.String(), nil)
	})
	return ev, err
}

// UpdatePostmortem saves editable postmortem fields.
func (s *Store) UpdatePostmortem(ctx context.Context, ws, id uuid.UUID, pm Postmortem, actorType, actorID string, now time.Time) (Postmortem, error) {
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE incidents SET postmortem_impact = $3, postmortem_root_cause = $4, postmortem_what_went_well = $5, postmortem_what_went_wrong = $6, postmortem_updated_at = $7, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, ws, id, pm.Impact, pm.RootCause, pm.WhatWentWell, pm.WhatWentWrong, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at) VALUES ($1, $2, 'postmortem_updated', '{}', $3)`, ws, id, now); err != nil {
			return err
		}
		return auditTx(ctx, tx, ws, actorType, actorID, "incident.postmortem.update", "incident", id.String(), nil)
	})
	if err != nil {
		return Postmortem{}, err
	}
	pm.UpdatedAt = &now
	return pm, nil
}

// AddActionItem creates a postmortem follow-up.
func (s *Store) AddActionItem(ctx context.Context, ws, incidentID uuid.UUID, title, owner string, due *time.Time) (ActionItem, error) {
	var out ActionItem
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM incidents WHERE workspace_id = $1 AND id = $2)`, ws, incidentID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO postmortem_action_items (workspace_id, incident_id, title, owner, due_date)
			VALUES ($1, $2, $3, $4, $5) RETURNING id, incident_id, title, owner, due_date, done, created_at`,
			ws, incidentID, title, owner, due).Scan(&out.ID, &out.IncidentID, &out.Title, &out.Owner, &out.DueDate, &out.Done, &out.CreatedAt); err != nil {
			return err
		}
		return nil
	})
	return out, err
}

// GetActionItem loads one action item.
func (s *Store) GetActionItem(ctx context.Context, ws, id uuid.UUID) (ActionItem, error) {
	return scanOne[ActionItem](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `SELECT id, incident_id, title, owner, due_date, done, created_at FROM postmortem_action_items WHERE workspace_id = $1 AND id = $2`, ws, id), nil
	}())
}

// UpdateActionItem writes the full action item state.
func (s *Store) UpdateActionItem(ctx context.Context, ws, id uuid.UUID, title, owner string, due *time.Time, done bool) (ActionItem, error) {
	item, err := scanOne[ActionItem](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `
			UPDATE postmortem_action_items SET title = $3, owner = $4, due_date = $5, done = $6
			WHERE workspace_id = $1 AND id = $2
			RETURNING id, incident_id, title, owner, due_date, done, created_at`, ws, id, title, owner, due, done), nil
	}())
	return item, mapWriteErr(err)
}

// DeleteActionItem removes an action item.
func (s *Store) DeleteActionItem(ctx context.Context, ws, id uuid.UUID) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM postmortem_action_items WHERE workspace_id = $1 AND id = $2`, ws, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// LookupAckToken resolves a capability token hash.
func (s *Store) LookupAckToken(ctx context.Context, hash []byte) (AckRecord, error) {
	var a AckRecord
	var ackAt, resolvedAt *time.Time
	var inc Incident
	err := s.Pool.QueryRow(ctx, `
		SELECT t.id, t.workspace_id, w.name, i.id, t.expires_at, t.revoked_at, t.token_enc,
			i.id, i.service_id, s.name, i.source_type, i.dedupe_key, i.summary, i.severity, i.status,
			i.triggered_at, i.last_seen_at, i.acknowledged_at, i.resolved_at
		FROM ack_tokens t
		JOIN incidents i ON i.id = t.incident_id
		JOIN services s ON s.id = i.service_id
		JOIN workspaces w ON w.id = t.workspace_id
		WHERE t.token_hash = $1`, hash).
		Scan(&a.TokenID, &a.WorkspaceID, &a.WorkspaceName, &a.IncidentID, &a.ExpiresAt, &a.RevokedAt, &a.TokenEnc,
			&inc.ID, &inc.ServiceID, &inc.ServiceName, &inc.SourceType, &inc.DedupeKey, &inc.Summary, &inc.Severity, &inc.Status,
			&inc.TriggeredAt, &inc.LastSeenAt, &ackAt, &resolvedAt)
	if err != nil {
		return a, mapWriteErr(err)
	}
	inc.AcknowledgedAt = ackAt
	inc.ResolvedAt = resolvedAt
	inc.AcknowledgedBy = ""
	// fix duplicated id scan target (selected twice: t.id and i.id)
	a.Incident = inc
	a.IncidentID = inc.ID
	return a, nil
}

// AckTokenEnc returns the encrypted capability token for an incident.
func (s *Store) AckTokenEnc(ctx context.Context, ws, incidentID uuid.UUID) (string, error) {
	var enc string
	err := s.Pool.QueryRow(ctx, `
		SELECT token_enc FROM ack_tokens
		WHERE workspace_id = $1 AND incident_id = $2 AND revoked_at IS NULL
		ORDER BY created_at DESC LIMIT 1`, ws, incidentID).Scan(&enc)
	if err != nil {
		return "", mapWriteErr(err)
	}
	return enc, nil
}

func insertEscalationJob(ctx context.Context, tx pgx.Tx, ws, incidentID uuid.UUID, stepPos, round int, runAt time.Time) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO escalation_jobs (workspace_id, incident_id, step_position, round, run_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (incident_id, step_position, round) DO NOTHING`, ws, incidentID, stepPos, round, runAt.UTC())
	return err
}

func mustJSON(v any) json.RawMessage {
	if v == nil {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
