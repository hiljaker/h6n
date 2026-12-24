package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// GetSchedule loads a schedule with layers, members, and overrides.
func (s *Store) GetSchedule(ctx context.Context, ws, id uuid.UUID) (Schedule, error) {
	var out Schedule
	var err error
	out, err = scanOne[Schedule](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `SELECT id, name, timezone, created_at FROM schedules WHERE workspace_id = $1 AND id = $2`, ws, id), nil
	}())
	if err != nil {
		return out, mapWriteErr(err)
	}
	out.Layers = []ScheduleLayer{}
	out.Overrides = []ScheduleOverride{}

	rows, err := s.Pool.Query(ctx, `SELECT id, name, position, anchor_at, period_days, handover_time FROM schedule_layers WHERE workspace_id = $1 AND schedule_id = $2 ORDER BY position ASC`, ws, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var l ScheduleLayer
		if err := rows.Scan(&l.ID, &l.Name, &l.Position, &l.AnchorAt, &l.PeriodDays, &l.HandoverTime); err != nil {
			return out, err
		}
		l.Members = []ScheduleMember{}
		mrows, err := s.Pool.Query(ctx, `
			SELECT u.id, u.email, u.name, rm.position
			FROM rotation_members rm JOIN users u ON u.id = rm.user_id
			WHERE rm.layer_id = $1 ORDER BY rm.position ASC`, l.ID)
		if err != nil {
			return out, err
		}
		for mrows.Next() {
			var m ScheduleMember
			if err := mrows.Scan(&m.UserID, &m.Email, &m.Name, &m.Position); err != nil {
				mrows.Close()
				return out, err
			}
			l.Members = append(l.Members, m)
		}
		mrows.Close()
		if err := mrows.Err(); err != nil {
			return out, err
		}
		out.Layers = append(out.Layers, l)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	orows, err := s.Pool.Query(ctx, `
		SELECT o.id, o.user_id, u.email, u.name, o.starts_at, o.ends_at
		FROM schedule_overrides o JOIN users u ON u.id = o.user_id
		WHERE o.workspace_id = $1 AND o.schedule_id = $2 ORDER BY o.starts_at ASC`, ws, id)
	if err != nil {
		return out, err
	}
	defer orows.Close()
	for orows.Next() {
		var o ScheduleOverride
		if err := orows.Scan(&o.ID, &o.UserID, &o.Email, &o.Name, &o.StartsAt, &o.EndsAt); err != nil {
			return out, err
		}
		out.Overrides = append(out.Overrides, o)
	}
	return out, orows.Err()
}

// ListSchedules returns all schedules in a workspace.
func (s *Store) ListSchedules(ctx context.Context, ws uuid.UUID) ([]Schedule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id FROM schedules WHERE workspace_id = $1 ORDER BY name ASC`, ws)
	if err != nil {
		return nil, err
	}
	ids := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Schedule, 0, len(ids))
	for _, id := range ids {
		sc, err := s.GetSchedule(ctx, ws, id)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, nil
}

// CreateSchedule inserts an empty schedule.
func (s *Store) CreateSchedule(ctx context.Context, ws uuid.UUID, name, tz string) (Schedule, error) {
	var id uuid.UUID
	err := s.Pool.QueryRow(ctx, `INSERT INTO schedules (workspace_id, name, timezone) VALUES ($1, $2, $3) RETURNING id`, ws, name, tz).Scan(&id)
	if err != nil {
		return Schedule{}, mapWriteErr(err)
	}
	return s.GetSchedule(ctx, ws, id)
}

// UpdateSchedule updates name and/or timezone.
func (s *Store) UpdateSchedule(ctx context.Context, ws, id uuid.UUID, name, tz *string) (Schedule, error) {
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var curName, curTZ string
		if err := tx.QueryRow(ctx, `SELECT name, timezone FROM schedules WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, ws, id).Scan(&curName, &curTZ); err != nil {
			return mapWriteErr(err)
		}
		if name != nil {
			curName = *name
		}
		if tz != nil {
			curTZ = *tz
		}
		_, err := tx.Exec(ctx, `UPDATE schedules SET name = $3, timezone = $4 WHERE workspace_id = $1 AND id = $2`, ws, id, curName, curTZ)
		return mapWriteErr(err)
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.GetSchedule(ctx, ws, id)
}

// DeleteSchedule deletes a schedule unless an escalation step targets it.
func (s *Store) DeleteSchedule(ctx context.Context, ws, id uuid.UUID) error {
	return s.withTx(ctx, func(tx pgx.Tx) error {
		var refs int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM escalation_steps WHERE workspace_id = $1 AND target_type = 'schedule' AND target_id = $2`, ws, id).Scan(&refs); err != nil {
			return err
		}
		if refs > 0 {
			return ErrConflict
		}
		tag, err := tx.Exec(ctx, `DELETE FROM schedules WHERE workspace_id = $1 AND id = $2`, ws, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func verifyMembership(ctx context.Context, tx pgx.Tx, ws uuid.UUID, userIDs []uuid.UUID) error {
	if len(userIDs) == 0 {
		return fmt.Errorf("%w: at least one member is required", ErrInvalid)
	}
	for _, uid := range userIDs {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)`, ws, uid).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: member %s is not in this workspace", ErrInvalid, uid)
		}
	}
	return nil
}

// AddLayer appends a rotation layer and returns the updated schedule.
func (s *Store) AddLayer(ctx context.Context, ws, scheduleID uuid.UUID, name string, anchor time.Time, periodDays int, handover string, memberIDs []uuid.UUID) (Schedule, error) {
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schedules WHERE workspace_id = $1 AND id = $2)`, ws, scheduleID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if err := verifyMembership(ctx, tx, ws, memberIDs); err != nil {
			return err
		}
		var pos int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM schedule_layers WHERE schedule_id = $1`, scheduleID).Scan(&pos); err != nil {
			return err
		}
		var layerID uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO schedule_layers (workspace_id, schedule_id, name, position, anchor_at, period_days, handover_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
			ws, scheduleID, name, pos, anchor.UTC(), periodDays, handover).Scan(&layerID); err != nil {
			return mapWriteErr(err)
		}
		for i, uid := range memberIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO rotation_members (layer_id, position, user_id) VALUES ($1, $2, $3)`, layerID, i, uid); err != nil {
				return mapWriteErr(err)
			}
		}
		return nil
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.GetSchedule(ctx, ws, scheduleID)
}

// UpdateLayer replaces a layer's definition and ordered members.
func (s *Store) UpdateLayer(ctx context.Context, ws, scheduleID, layerID uuid.UUID, name string, anchor time.Time, periodDays int, handover string, memberIDs []uuid.UUID) (Schedule, error) {
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := verifyMembership(ctx, tx, ws, memberIDs); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE schedule_layers SET name = $4, anchor_at = $5, period_days = $6, handover_time = $7
			WHERE workspace_id = $1 AND schedule_id = $2 AND id = $3`,
			ws, scheduleID, layerID, name, anchor.UTC(), periodDays, handover)
		if err != nil {
			return mapWriteErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM rotation_members WHERE layer_id = $1`, layerID); err != nil {
			return err
		}
		for i, uid := range memberIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO rotation_members (layer_id, position, user_id) VALUES ($1, $2, $3)`, layerID, i, uid); err != nil {
				return mapWriteErr(err)
			}
		}
		return nil
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.GetSchedule(ctx, ws, scheduleID)
}

// DeleteLayer removes a rotation layer.
func (s *Store) DeleteLayer(ctx context.Context, ws, scheduleID, layerID uuid.UUID) (Schedule, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM schedule_layers WHERE workspace_id = $1 AND schedule_id = $2 AND id = $3`, ws, scheduleID, layerID)
	if err != nil {
		return Schedule{}, err
	}
	if tag.RowsAffected() == 0 {
		return Schedule{}, ErrNotFound
	}
	return s.GetSchedule(ctx, ws, scheduleID)
}

// AddOverride adds a temporary coverage replacement, rejecting overlaps.
func (s *Store) AddOverride(ctx context.Context, ws, scheduleID, userID uuid.UUID, startsAt, endsAt time.Time) (Schedule, error) {
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schedules WHERE workspace_id = $1 AND id = $2)`, ws, scheduleID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)`, ws, userID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: user is not a workspace member", ErrInvalid)
		}
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM schedule_overrides WHERE schedule_id = $1 AND starts_at < $3 AND ends_at > $2)`,
			scheduleID, startsAt.UTC(), endsAt.UTC()).Scan(&ok); err != nil {
			return err
		}
		if ok {
			return ErrConflict
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO schedule_overrides (workspace_id, schedule_id, user_id, starts_at, ends_at)
			VALUES ($1, $2, $3, $4, $5)`, ws, scheduleID, userID, startsAt.UTC(), endsAt.UTC())
		return mapWriteErr(err)
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.GetSchedule(ctx, ws, scheduleID)
}

// DeleteOverride removes an override.
func (s *Store) DeleteOverride(ctx context.Context, ws, scheduleID, overrideID uuid.UUID) (Schedule, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM schedule_overrides WHERE workspace_id = $1 AND schedule_id = $2 AND id = $3`, ws, scheduleID, overrideID)
	if err != nil {
		return Schedule{}, err
	}
	if tag.RowsAffected() == 0 {
		return Schedule{}, ErrNotFound
	}
	return s.GetSchedule(ctx, ws, scheduleID)
}

// ScheduleExists reports whether a schedule belongs to the workspace.
func (s *Store) ScheduleExists(ctx context.Context, ws, id uuid.UUID) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schedules WHERE workspace_id = $1 AND id = $2)`, ws, id).Scan(&ok)
	return ok, err
}

var _ = errors.Is
