package store

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const serviceSelect = `
	SELECT s.id, s.name, s.escalation_policy_id, p.name AS escalation_policy_name, s.created_at
	FROM services s LEFT JOIN escalation_policies p ON p.id = s.escalation_policy_id`

// ListServices returns services with their policy names.
func (s *Store) ListServices(ctx context.Context, ws uuid.UUID) ([]Service, error) {
	return collect[Service](s.Pool.Query(ctx, serviceSelect+` WHERE s.workspace_id = $1 ORDER BY s.name ASC`, ws))
}

// GetService returns one service.
func (s *Store) GetService(ctx context.Context, ws, id uuid.UUID) (Service, error) {
	svc, err := scanOne[Service](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, serviceSelect+` WHERE s.workspace_id = $1 AND s.id = $2`, ws, id), nil
	}())
	return svc, mapWriteErr(err)
}

// CreateService inserts a service with an optional policy.
func (s *Store) CreateService(ctx context.Context, ws uuid.UUID, name string, policyID *uuid.UUID) (Service, error) {
	if policyID != nil {
		ok, err := s.policyExists(ctx, s.Pool, ws, *policyID)
		if err != nil {
			return Service{}, err
		}
		if !ok {
			return Service{}, fmt.Errorf("%w: escalation policy not found", ErrInvalid)
		}
	}
	var id uuid.UUID
	err := s.Pool.QueryRow(ctx, `INSERT INTO services (workspace_id, name, escalation_policy_id) VALUES ($1, $2, $3) RETURNING id`, ws, name, policyID).Scan(&id)
	if err != nil {
		return Service{}, mapWriteErr(err)
	}
	return s.GetService(ctx, ws, id)
}

// UpdateService updates a service name and optionally its escalation policy.
func (s *Store) UpdateService(ctx context.Context, ws, id uuid.UUID, name *string, setPolicy bool, policyID *uuid.UUID) (Service, error) {
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var curName string
		var curPolicy *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT name, escalation_policy_id FROM services WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, ws, id).Scan(&curName, &curPolicy); err != nil {
			return mapWriteErr(err)
		}
		if name != nil {
			curName = *name
		}
		if setPolicy {
			if policyID != nil {
				ok, err := s.policyExists(ctx, tx, ws, *policyID)
				if err != nil {
					return err
				}
				if !ok {
					return fmt.Errorf("%w: escalation policy not found", ErrInvalid)
				}
			}
			curPolicy = policyID
		}
		_, err := tx.Exec(ctx, `UPDATE services SET name = $3, escalation_policy_id = $4 WHERE workspace_id = $1 AND id = $2`, ws, id, curName, curPolicy)
		return mapWriteErr(err)
	})
	if err != nil {
		return Service{}, err
	}
	return s.GetService(ctx, ws, id)
}

// DeleteService deletes a service and cascades its sources.
func (s *Store) DeleteService(ctx context.Context, ws, id uuid.UUID) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM services WHERE workspace_id = $1 AND id = $2`, ws, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Store) policyExists(ctx context.Context, q querier, ws, id uuid.UUID) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM escalation_policies WHERE workspace_id = $1 AND id = $2)`, ws, id).Scan(&ok)
	return ok, err
}

// IngestLookup is the resolved source for a public ingest key.
type IngestLookup struct {
	SourceID    uuid.UUID
	WorkspaceID uuid.UUID
	ServiceID   uuid.UUID
	Type        string
	Name        string
}

const ingestSourceSelect = `
	SELECT i.id, i.service_id, s.name AS service_name, i.type, i.name, i.key_prefix, i.created_at
	FROM ingest_sources i JOIN services s ON s.id = i.service_id`

// ListIngestSources returns sources in a workspace.
func (s *Store) ListIngestSources(ctx context.Context, ws uuid.UUID) ([]IngestSource, error) {
	return collect[IngestSource](s.Pool.Query(ctx, ingestSourceSelect+` WHERE i.workspace_id = $1 ORDER BY i.created_at ASC`, ws))
}

// GetIngestSource loads one source.
func (s *Store) GetIngestSource(ctx context.Context, ws, id uuid.UUID) (IngestSource, error) {
	src, err := scanOne[IngestSource](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, ingestSourceSelect+` WHERE i.workspace_id = $1 AND i.id = $2`, ws, id), nil
	}())
	return src, mapWriteErr(err)
}

// CreateIngestSource creates a source for a service.
func (s *Store) CreateIngestSource(ctx context.Context, ws, serviceID uuid.UUID, typ, name, keyPrefix string, keyHash []byte) (IngestSource, error) {
	var exists bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM services WHERE workspace_id = $1 AND id = $2)`, ws, serviceID).Scan(&exists); err != nil {
		return IngestSource{}, err
	}
	if !exists {
		return IngestSource{}, fmt.Errorf("%w: service not found", ErrInvalid)
	}
	var id uuid.UUID
	if err := s.Pool.QueryRow(ctx, `
		INSERT INTO ingest_sources (workspace_id, service_id, type, name, key_prefix, key_hash)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, ws, serviceID, typ, name, keyPrefix, keyHash).Scan(&id); err != nil {
		return IngestSource{}, mapWriteErr(err)
	}
	return s.GetIngestSource(ctx, ws, id)
}

// RotateIngestSource replaces the key hash and prefix.
func (s *Store) RotateIngestSource(ctx context.Context, ws, id uuid.UUID, keyPrefix string, keyHash []byte) (IngestSource, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE ingest_sources SET key_prefix = $3, key_hash = $4 WHERE workspace_id = $1 AND id = $2`, ws, id, keyPrefix, keyHash)
	if err != nil {
		return IngestSource{}, err
	}
	if tag.RowsAffected() == 0 {
		return IngestSource{}, ErrNotFound
	}
	return s.GetIngestSource(ctx, ws, id)
}

// DeleteIngestSource deletes a source.
func (s *Store) DeleteIngestSource(ctx context.Context, ws, id uuid.UUID) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM ingest_sources WHERE workspace_id = $1 AND id = $2`, ws, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// LookupIngestSourceByHash resolves a presented key hash across workspaces.
func (s *Store) LookupIngestSourceByHash(ctx context.Context, keyHash []byte) (IngestLookup, error) {
	var out IngestLookup
	err := s.Pool.QueryRow(ctx, `
		SELECT i.id, i.workspace_id, i.service_id, i.type, i.name
		FROM ingest_sources i WHERE i.key_hash = $1`, keyHash).
		Scan(&out.SourceID, &out.WorkspaceID, &out.ServiceID, &out.Type, &out.Name)
	if err != nil {
		return out, mapWriteErr(err)
	}
	return out, nil
}

// PolicySteps loads the ordered steps for a policy (used by the worker).
func (s *Store) PolicySteps(ctx context.Context, ws, policyID uuid.UUID) ([]EscalationStep, error) {
	return stepsForPolicy(ctx, s.Pool, ws, policyID)
}
