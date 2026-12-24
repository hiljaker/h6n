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

// GetSettings returns workspace notification settings.
func (s *Store) GetSettings(ctx context.Context, ws uuid.UUID) (Settings, error) {
	var out Settings
	err := s.Pool.QueryRow(ctx, `
		SELECT quiet_hours_enabled, quiet_hours_start, quiet_hours_end, quiet_hours_timezone
		FROM workspace_settings WHERE workspace_id = $1`, ws).
		Scan(&out.QuietHours.Enabled, &out.QuietHours.Start, &out.QuietHours.End, &out.QuietHours.Timezone)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{QuietHours: QuietHours{Start: "22:00", End: "07:00", Timezone: "UTC"}}, nil
	}
	return out, err
}

// UpdateSettings upserts workspace notification settings.
func (s *Store) UpdateSettings(ctx context.Context, ws uuid.UUID, in Settings) (Settings, error) {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO workspace_settings (workspace_id, quiet_hours_enabled, quiet_hours_start, quiet_hours_end, quiet_hours_timezone, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (workspace_id) DO UPDATE SET
			quiet_hours_enabled = EXCLUDED.quiet_hours_enabled,
			quiet_hours_start = EXCLUDED.quiet_hours_start,
			quiet_hours_end = EXCLUDED.quiet_hours_end,
			quiet_hours_timezone = EXCLUDED.quiet_hours_timezone,
			updated_at = now()`, ws, in.QuietHours.Enabled, in.QuietHours.Start, in.QuietHours.End, in.QuietHours.Timezone)
	if err != nil {
		return Settings{}, err
	}
	return in, nil
}

// ListMaintenanceWindows lists maintenance windows ordered by start.
func (s *Store) ListMaintenanceWindows(ctx context.Context, ws uuid.UUID) ([]MaintenanceWindow, error) {
	return collect[MaintenanceWindow](s.Pool.Query(ctx, `
		SELECT id, starts_at, ends_at, note, created_by, created_at
		FROM maintenance_windows WHERE workspace_id = $1 ORDER BY starts_at DESC`, ws))
}

// CreateMaintenanceWindow creates a suppression window.
func (s *Store) CreateMaintenanceWindow(ctx context.Context, ws uuid.UUID, startsAt, endsAt time.Time, note, createdBy string) (MaintenanceWindow, error) {
	var out MaintenanceWindow
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO maintenance_windows (workspace_id, starts_at, ends_at, note, created_by)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, starts_at, ends_at, note, created_by, created_at`, ws, startsAt, endsAt, note, createdBy).
		Scan(&out.ID, &out.StartsAt, &out.EndsAt, &out.Note, &out.CreatedBy, &out.CreatedAt)
	return out, err
}

// DeleteMaintenanceWindow removes a window.
func (s *Store) DeleteMaintenanceWindow(ctx context.Context, ws, id uuid.UUID) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM maintenance_windows WHERE workspace_id = $1 AND id = $2`, ws, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ActiveMaintenanceWindow reports whether a suppression window covers at.
func (s *Store) ActiveMaintenanceWindow(ctx context.Context, ws uuid.UUID, at time.Time) (bool, error) {
	var exists bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_windows WHERE workspace_id = $1 AND starts_at <= $2 AND ends_at > $2)`, ws, at).Scan(&exists)
	return exists, err
}

// Audit appends an audit record. Audit records are never updated or deleted by
// application code.
func (s *Store) Audit(ctx context.Context, ws uuid.UUID, actorType, actorID, action, entityType, entityID string, data any) error {
	raw := []byte("{}")
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("marshal audit data: %w", err)
		}
		raw = b
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO audit_events (workspace_id, actor_type, actor_id, action, entity_type, entity_id, data)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, ws, actorType, actorID, action, entityType, entityID, raw)
	return err
}

// ListAudit returns recent audit entries.
func (s *Store) ListAudit(ctx context.Context, ws uuid.UUID, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	return collect[AuditEntry](s.Pool.Query(ctx, `
		SELECT id, actor_type, actor_id, action, entity_type, entity_id, data, created_at
		FROM audit_events WHERE workspace_id = $1 ORDER BY id DESC LIMIT $2`, ws, limit))
}

func channelFromRecord(r ChannelRecord) Channel {
	return Channel{ID: r.ID, Name: r.Name, Type: r.Type, IsEnabled: r.IsEnabled, Config: r.Config, CreatedAt: r.CreatedAt}
}

// ListChannels returns all channels including encrypted secrets for internal use.
func (s *Store) ListChannels(ctx context.Context, ws uuid.UUID) ([]ChannelRecord, error) {
	return collect[ChannelRecord](s.Pool.Query(ctx, `
		SELECT id, workspace_id, name, type, is_enabled, config, secret_enc, created_at
		FROM channels WHERE workspace_id = $1 ORDER BY created_at ASC`, ws))
}

// ListEnabledChannels returns enabled channels for notification fan-out.
func (s *Store) ListEnabledChannels(ctx context.Context, ws uuid.UUID) ([]ChannelRecord, error) {
	return collect[ChannelRecord](s.Pool.Query(ctx, `
		SELECT id, workspace_id, name, type, is_enabled, config, secret_enc, created_at
		FROM channels WHERE workspace_id = $1 AND is_enabled = true ORDER BY created_at ASC`, ws))
}

// GetChannel returns one channel record.
func (s *Store) GetChannel(ctx context.Context, ws, id uuid.UUID) (ChannelRecord, error) {
	return scanOne[ChannelRecord](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `
			SELECT id, workspace_id, name, type, is_enabled, config, secret_enc, created_at
			FROM channels WHERE workspace_id = $1 AND id = $2`, ws, id), nil
	}())
}

// CreateChannel inserts a channel.
func (s *Store) CreateChannel(ctx context.Context, ws uuid.UUID, name, typ string, enabled bool, config json.RawMessage, secretEnc string) (Channel, error) {
	if len(config) == 0 {
		config = json.RawMessage(`{}`)
	}
	rec, err := scanOne[ChannelRecord](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `
			INSERT INTO channels (workspace_id, name, type, is_enabled, config, secret_enc)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING id, workspace_id, name, type, is_enabled, config, secret_enc, created_at`, ws, name, typ, enabled, config, secretEnc), nil
	}())
	if err != nil {
		return Channel{}, mapWriteErr(err)
	}
	return channelFromRecord(rec), nil
}

// UpdateChannel atomically applies partial updates.
func (s *Store) UpdateChannel(ctx context.Context, ws, id uuid.UUID, name *string, enabled *bool, config *json.RawMessage, secretEnc *string) (Channel, error) {
	var out Channel
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		rec, err := scanOne[ChannelRecord](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `SELECT id, workspace_id, name, type, is_enabled, config, secret_enc, created_at FROM channels WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, ws, id), nil
		}())
		if err != nil {
			return mapWriteErr(err)
		}
		if name != nil {
			rec.Name = *name
		}
		if enabled != nil {
			rec.IsEnabled = *enabled
		}
		if config != nil {
			rec.Config = *config
		}
		if secretEnc != nil {
			rec.SecretEnc = *secretEnc
		}
		_, err = tx.Exec(ctx, `UPDATE channels SET name = $3, is_enabled = $4, config = $5, secret_enc = $6 WHERE workspace_id = $1 AND id = $2`, ws, id, rec.Name, rec.IsEnabled, rec.Config, rec.SecretEnc)
		if err != nil {
			return mapWriteErr(err)
		}
		out = channelFromRecord(rec)
		return nil
	})
	return out, err
}

// DeleteChannel deletes a channel.
func (s *Store) DeleteChannel(ctx context.Context, ws, id uuid.UUID) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM channels WHERE workspace_id = $1 AND id = $2`, ws, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
