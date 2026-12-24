package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/hiljaker/h6n/internal/schedule"
)

type jobRow struct {
	ID           uuid.UUID
	WorkspaceID  uuid.UUID
	IncidentID   uuid.UUID
	StepPosition int
	Round        int
	RunAt        time.Time
}

func quietHoursContains(now time.Time, q QuietHours) bool {
	if !q.Enabled || q.Start == q.End {
		return false
	}
	loc, err := time.LoadLocation(q.Timezone)
	if err != nil {
		return false
	}
	start, ok1 := parseClock(q.Start)
	end, ok2 := parseClock(q.End)
	if !ok1 || !ok2 {
		return false
	}
	local := now.In(loc)
	mins := local.Hour()*60 + local.Minute()
	if start < end {
		return mins >= start && mins < end
	}
	return mins >= start || mins < end
}

func parseClock(s string) (int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	if h > 23 || m > 59 || s[0] < '0' || s[1] > '9' || s[3] < '0' || s[4] > '9' {
		return 0, false
	}
	return h*60 + m, true
}

// ProcessNextEscalation claims and advances at most one due escalation step.
//
// The job row, incident row, step advancement, and delivery rows are committed
// in one transaction. A worker crash before commit reruns the same job without
// duplicating deliveries; per-step unique keys make delivery inserts idempotent.
func (s *Store) ProcessNextEscalation(ctx context.Context, now time.Time, maxAttempts int) (bool, error) {
	if maxAttempts < 1 {
		maxAttempts = 5
	}
	processed := false
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var job jobRow
		err := tx.QueryRow(ctx, `
			SELECT id, workspace_id, incident_id, step_position, round, run_at
			FROM escalation_jobs
			WHERE status = 'pending' AND run_at <= $1
			ORDER BY run_at ASC, created_at ASC
			FOR UPDATE SKIP LOCKED LIMIT 1`, now).
			Scan(&job.ID, &job.WorkspaceID, &job.IncidentID, &job.StepPosition, &job.Round, &job.RunAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim escalation job: %w", err)
		}
		processed = true

		var status, severity string
		var serviceID uuid.UUID
		err = tx.QueryRow(ctx, `SELECT status, severity, service_id FROM incidents WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, job.WorkspaceID, job.IncidentID).
			Scan(&status, &severity, &serviceID)
		if err != nil {
			return mapWriteErr(err)
		}
		finishJob := func() error {
			_, err := tx.Exec(ctx, `UPDATE escalation_jobs SET status = 'done', updated_at = now() WHERE id = $1`, job.ID)
			return err
		}
		if status != "open" {
			_, err := tx.Exec(ctx, `UPDATE escalation_jobs SET status = 'cancelled', updated_at = now() WHERE id = $1`, job.ID)
			return err
		}

		var policyID *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT escalation_policy_id FROM services WHERE workspace_id = $1 AND id = $2`, job.WorkspaceID, serviceID).Scan(&policyID); err != nil {
			return err
		}
		if policyID == nil {
			if err := finishJob(); err != nil {
				return err
			}
			return insertEventTx(ctx, tx, job.WorkspaceID, job.IncidentID, "escalation_skipped", map[string]any{"reason": "no_policy", "step_position": job.StepPosition}, now)
		}

		var step StepInput
		err = tx.QueryRow(ctx, `
			SELECT position, delay_seconds, target_type, target_id
			FROM escalation_steps WHERE workspace_id = $1 AND policy_id = $2 AND position = $3`,
			job.WorkspaceID, *policyID, job.StepPosition).
			Scan(&step.Position, &step.DelaySeconds, &step.TargetType, &step.TargetID)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := finishJob(); err != nil {
				return err
			}
			return insertEventTx(ctx, tx, job.WorkspaceID, job.IncidentID, "escalation_skipped", map[string]any{"reason": "step_missing", "step_position": job.StepPosition}, now)
		}
		if err != nil {
			return err
		}

		targetName, targetEmail, targetUserID, resolveErr := resolveStepTarget(ctx, tx, job.WorkspaceID, step, now)
		if resolveErr != nil {
			if errors.Is(resolveErr, ErrNotFound) {
				targetName = "unassigned"
			} else {
				return resolveErr
			}
		}

		suppressed := ""
		var maintenance bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_windows WHERE workspace_id = $1 AND starts_at <= $2 AND ends_at > $2)`, job.WorkspaceID, now).Scan(&maintenance); err != nil {
			return err
		}
		if maintenance {
			suppressed = "maintenance_window"
		} else if severity != "critical" {
			var qh QuietHours
			err := tx.QueryRow(ctx, `SELECT quiet_hours_enabled, quiet_hours_start, quiet_hours_end, quiet_hours_timezone FROM workspace_settings WHERE workspace_id = $1`, job.WorkspaceID).
				Scan(&qh.Enabled, &qh.Start, &qh.End, &qh.Timezone)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err == nil && quietHoursContains(now, qh) {
				suppressed = "quiet_hours"
			}
		}

		deliveries := 0
		rows, err := tx.Query(ctx, `SELECT id FROM channels WHERE workspace_id = $1 AND is_enabled = true ORDER BY created_at ASC`, job.WorkspaceID)
		if err != nil {
			return err
		}
		channelIDs := []uuid.UUID{}
		for rows.Next() {
			var cid uuid.UUID
			if err := rows.Scan(&cid); err != nil {
				rows.Close()
				return err
			}
			channelIDs = append(channelIDs, cid)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		deliveryStatus := "pending"
		lastError := ""
		if suppressed != "" {
			deliveryStatus = "suppressed"
			lastError = "suppressed: " + suppressed
		}
		for _, cid := range channelIDs {
			idem := fmt.Sprintf("inc:%s:step:%d:round:%d:ch:%s", job.IncidentID, job.StepPosition, job.Round, cid)
			payload := mustJSON(map[string]any{
				"step_position": job.StepPosition, "round": job.Round,
				"target_name": targetName, "target_email": targetEmail,
				"suppressed": suppressed,
			})
			tag, err := tx.Exec(ctx, `
				INSERT INTO notification_deliveries
					(workspace_id, incident_id, channel_id, step_position, round, idempotency_key, status, attempts, max_attempts, next_attempt_at, last_error, payload)
				VALUES ($1, $2, $3, $4, $5, $6, $7, 0, $8, $9, $10, $11)
				ON CONFLICT (idempotency_key) DO NOTHING`,
				job.WorkspaceID, job.IncidentID, cid, job.StepPosition, job.Round, idem, deliveryStatus, maxAttempts, now, lastError, payload)
			if err != nil {
				return err
			}
			deliveries += int(tag.RowsAffected())
		}

		eventData := map[string]any{
			"step_position": job.StepPosition, "round": job.Round,
			"target_name": targetName, "target_email": targetEmail,
			"deliveries": deliveries,
		}
		if targetUserID != nil {
			eventData["target_user_id"] = targetUserID.String()
		}
		if suppressed != "" {
			eventData["suppressed"] = suppressed
		}
		if err := insertEventTx(ctx, tx, job.WorkspaceID, job.IncidentID, "escalation", eventData, now); err != nil {
			return err
		}
		if err := finishJob(); err != nil {
			return err
		}

		var nextPos, nextDelay int
		err = tx.QueryRow(ctx, `
			SELECT position, delay_seconds FROM escalation_steps
			WHERE workspace_id = $1 AND policy_id = $2 AND position > $3
			ORDER BY position ASC LIMIT 1`, job.WorkspaceID, *policyID, job.StepPosition).Scan(&nextPos, &nextDelay)
		if err == nil {
			return insertEscalationJob(ctx, tx, job.WorkspaceID, job.IncidentID, nextPos, job.Round, now.Add(time.Duration(nextDelay)*time.Second))
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return processed, err
}

func insertEventTx(ctx context.Context, tx pgx.Tx, ws, incidentID uuid.UUID, typ string, data map[string]any, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO incident_events (workspace_id, incident_id, type, data, created_at) VALUES ($1, $2, $3, $4, $5)`,
		ws, incidentID, typ, mustJSON(data), at)
	return err
}

func resolveStepTarget(ctx context.Context, tx pgx.Tx, ws uuid.UUID, step StepInput, now time.Time) (name, email string, userID *uuid.UUID, err error) {
	switch step.TargetType {
	case "user":
		var uid uuid.UUID
		var n string
		err = tx.QueryRow(ctx, `
			SELECT u.id, u.name || ' <' || u.email || '>' FROM workspace_members m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND m.user_id = $2`, ws, step.TargetID).Scan(&uid, &n)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", nil, ErrNotFound
		}
		if err != nil {
			return "", "", nil, err
		}
		// Split display name back into name/email via a second query for clarity.
		var uName, uEmail string
		if err := tx.QueryRow(ctx, `SELECT name, email FROM users WHERE id = $1`, uid).Scan(&uName, &uEmail); err != nil {
			return "", "", nil, err
		}
		_ = n
		return uName, uEmail, &uid, nil
	case "schedule":
		sc, err := getScheduleTx(ctx, tx, ws, step.TargetID)
		if err != nil {
			return "", "", nil, err
		}
		entries, err := schedule.Resolve(sc, now)
		if err != nil {
			return "", "", nil, err
		}
		if len(entries) == 0 {
			return "unassigned", "", nil, nil
		}
		e := entries[0]
		return e.Name, e.Email, &e.UserID, nil
	default:
		return "", "", nil, fmt.Errorf("%w: unknown target type", ErrInvalid)
	}
}

func getScheduleTx(ctx context.Context, tx pgx.Tx, ws, id uuid.UUID) (schedule.Schedule, error) {
	var sc schedule.Schedule
	err := tx.QueryRow(ctx, `SELECT id, name, timezone FROM schedules WHERE workspace_id = $1 AND id = $2`, ws, id).Scan(&sc.ID, &sc.Name, &sc.Timezone)
	if errors.Is(err, pgx.ErrNoRows) {
		return sc, ErrNotFound
	}
	if err != nil {
		return sc, err
	}
	rows, err := tx.Query(ctx, `SELECT id, name, position, anchor_at, period_days, handover_time FROM schedule_layers WHERE workspace_id = $1 AND schedule_id = $2 ORDER BY position ASC`, ws, id)
	if err != nil {
		return sc, err
	}
	layers := []schedule.Layer{}
	for rows.Next() {
		var l schedule.Layer
		if err := rows.Scan(&l.ID, &l.Name, &l.Position, &l.Anchor, &l.PeriodDays, &l.HandoverTime); err != nil {
			rows.Close()
			return sc, err
		}
		layers = append(layers, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return sc, err
	}
	for i := range layers {
		l := layers[i]
		mrows, err := tx.Query(ctx, `
			SELECT u.id, u.email, u.name FROM rotation_members rm JOIN users u ON u.id = rm.user_id
			WHERE rm.layer_id = $1 ORDER BY rm.position ASC`, l.ID)
		if err != nil {
			return sc, err
		}
		for mrows.Next() {
			var m schedule.User
			if err := mrows.Scan(&m.ID, &m.Email, &m.Name); err != nil {
				mrows.Close()
				return sc, err
			}
			l.Members = append(l.Members, m)
		}
		mrows.Close()
		if err := mrows.Err(); err != nil {
			return sc, err
		}
		sc.Layers = append(sc.Layers, l)
	}
	orows, err := tx.Query(ctx, `
		SELECT o.id, o.user_id, u.email, u.name, o.starts_at, o.ends_at
		FROM schedule_overrides o JOIN users u ON u.id = o.user_id
		WHERE o.workspace_id = $1 AND o.schedule_id = $2 ORDER BY o.starts_at ASC`, ws, id)
	if err != nil {
		return sc, err
	}
	for orows.Next() {
		var o schedule.Override
		if err := orows.Scan(&o.ID, &o.UserID, &o.Email, &o.Name, &o.StartsAt, &o.EndsAt); err != nil {
			orows.Close()
			return sc, err
		}
		sc.Overrides = append(sc.Overrides, o)
	}
	orows.Close()
	return sc, orows.Err()
}

// ClaimDueDelivery leases one due notification delivery for sending.
func (s *Store) ClaimDueDelivery(ctx context.Context, now time.Time, lease time.Duration) (DeliveryClaim, bool, error) {
	var id uuid.UUID
	found := false
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT id FROM notification_deliveries
			WHERE status IN ('pending', 'sending') AND next_attempt_at <= $1
			ORDER BY next_attempt_at ASC, created_at ASC
			FOR UPDATE SKIP LOCKED LIMIT 1`, now).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		_, err = tx.Exec(ctx, `
			UPDATE notification_deliveries
			SET status = 'sending', attempts = attempts + 1, next_attempt_at = $2, updated_at = now()
			WHERE id = $1`, id, now.Add(lease))
		return err
	})
	if err != nil || !found {
		return DeliveryClaim{}, false, err
	}
	return s.deliveryClaim(ctx, id)
}

// CancelSendingDelivery marks a leased delivery canceled if it has not been
// finalized yet. It is used when the incident is acked/resolved after claim.
func (s *Store) CancelSendingDelivery(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE notification_deliveries SET status = 'cancelled', last_error = 'incident no longer open', updated_at = $2
		WHERE id = $1 AND status = 'sending'`, id, now)
	return err
}

// IncidentStatus returns the current status of an incident for delivery guards.
func (s *Store) IncidentStatus(ctx context.Context, ws, id uuid.UUID) (string, error) {
	var status string
	err := s.Pool.QueryRow(ctx, `SELECT status FROM incidents WHERE workspace_id = $1 AND id = $2`, ws, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return status, err
}

// ReleaseDelivery returns a leased delivery to pending without counting a
// delivery failure (used when graceful shutdown interrupts a send).
func (s *Store) ReleaseDelivery(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE notification_deliveries
		SET status = 'pending', next_attempt_at = $2, attempts = GREATEST(attempts - 1, 0), updated_at = now()
		WHERE id = $1 AND status = 'sending'`, id, now)
	return err
}

func (s *Store) deliveryClaim(ctx context.Context, id uuid.UUID) (DeliveryClaim, bool, error) {
	c, err := scanOne[DeliveryClaim](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `
			SELECT d.id, d.workspace_id, d.incident_id, d.channel_id, d.step_position, d.round, d.idempotency_key, d.attempts, d.max_attempts, d.payload,
				c.name AS channel_name, c.type AS channel_type, c.config AS channel_config, c.secret_enc AS channel_secret_enc,
				i.summary AS incident_summary, i.severity AS incident_severity, i.status AS incident_status, i.triggered_at AS incident_triggered_at,
				s.name AS service_name, w.name AS workspace_name
			FROM notification_deliveries d
			JOIN channels c ON c.id = d.channel_id
			JOIN incidents i ON i.id = d.incident_id
			JOIN services s ON s.id = i.service_id
			JOIN workspaces w ON w.id = d.workspace_id
			WHERE d.id = $1`, id), nil
	}())
	if err != nil {
		return DeliveryClaim{}, false, mapWriteErr(err)
	}
	return c, true, nil
}

// MarkDeliveryResult finalizes or reschedules a leased delivery.
func (s *Store) MarkDeliveryResult(ctx context.Context, id uuid.UUID, sent bool, errMsg string, now time.Time) error {
	if sent {
		_, err := s.Pool.Exec(ctx, `
			UPDATE notification_deliveries
			SET status = 'sent', sent_at = $2, last_error = '', updated_at = now()
			WHERE id = $1 AND status = 'sending'`, id, now)
		return err
	}
	return s.withTx(ctx, func(tx pgx.Tx) error {
		var attempts, maxAttempts int
		var incidentID, ws uuid.UUID
		var channelID uuid.UUID
		var stepPos int
		err := tx.QueryRow(ctx, `
			SELECT attempts, max_attempts, incident_id, workspace_id, channel_id, step_position
			FROM notification_deliveries WHERE id = $1 AND status = 'sending' FOR UPDATE`, id).
			Scan(&attempts, &maxAttempts, &incidentID, &ws, &channelID, &stepPos)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if attempts >= maxAttempts {
			if _, err := tx.Exec(ctx, `
				UPDATE notification_deliveries SET status = 'failed', last_error = $2, next_attempt_at = $3, updated_at = now()
				WHERE id = $1`, id, truncate(errMsg, 1000), now); err != nil {
				return err
			}
			return insertEventTx(ctx, tx, ws, incidentID, "delivery_failed", map[string]any{
				"channel_id": channelID.String(), "step_position": stepPos, "attempts": attempts, "error": truncate(errMsg, 300),
			}, now)
		}
		backoff := 30 * time.Second
		for i := 1; i < attempts && backoff < 10*time.Minute; i++ {
			backoff *= 2
		}
		if backoff > 10*time.Minute {
			backoff = 10 * time.Minute
		}
		_, err = tx.Exec(ctx, `
			UPDATE notification_deliveries SET status = 'pending', last_error = $2, next_attempt_at = $3, updated_at = now()
			WHERE id = $1`, id, truncate(errMsg, 1000), now.Add(backoff))
		return err
	})
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

var _ = json.RawMessage{}
