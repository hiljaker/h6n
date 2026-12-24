package store

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// StepInput is a validated escalation step write model.
type StepInput struct {
	Position     int
	DelaySeconds int
	TargetType   string
	TargetID     uuid.UUID
}

const stepSelect = `
	SELECT es.id, es.position, es.delay_seconds, es.target_type, es.target_id,
		COALESCE(CASE
			WHEN es.target_type = 'user' THEN (
				SELECT u.email FROM workspace_members m JOIN users u ON u.id = m.user_id
				WHERE m.workspace_id = es.workspace_id AND m.user_id = es.target_id)
			WHEN es.target_type = 'schedule' THEN (
				SELECT s.name FROM schedules s WHERE s.workspace_id = es.workspace_id AND s.id = es.target_id)
		END, '') AS target_name
	FROM escalation_steps es`

func stepsForPolicy(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, ws, policyID uuid.UUID) ([]EscalationStep, error) {
	return collect[EscalationStep](q.Query(ctx, stepSelect+` WHERE es.workspace_id = $1 AND es.policy_id = $2 ORDER BY es.position ASC`, ws, policyID))
}

// GetPolicy loads a policy with its steps.
func (s *Store) GetPolicy(ctx context.Context, ws, id uuid.UUID) (EscalationPolicy, error) {
	p, err := scanOne[EscalationPolicy](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `SELECT id, name FROM escalation_policies WHERE workspace_id = $1 AND id = $2`, ws, id), nil
	}())
	if err != nil {
		return p, mapWriteErr(err)
	}
	p.Steps, err = stepsForPolicy(ctx, s.Pool, ws, id)
	return p, err
}

// ListPolicies returns every policy with steps.
func (s *Store) ListPolicies(ctx context.Context, ws uuid.UUID) ([]EscalationPolicy, error) {
	type policyHeader struct {
		ID   uuid.UUID `db:"id"`
		Name string    `db:"name"`
	}
	headers, err := collect[policyHeader](s.Pool.Query(ctx, `SELECT id, name FROM escalation_policies WHERE workspace_id = $1 ORDER BY name ASC`, ws))
	if err != nil {
		return nil, err
	}
	policies := make([]EscalationPolicy, 0, len(headers))
	for _, h := range headers {
		p := EscalationPolicy{ID: h.ID, Name: h.Name}
		p.Steps, err = stepsForPolicy(ctx, s.Pool, ws, p.ID)
		if err != nil {
			return nil, err
		}
		policies = append(policies, p)
	}
	return policies, nil
}

func validateSteps(ctx context.Context, tx pgx.Tx, ws uuid.UUID, steps []StepInput) error {
	if len(steps) > 20 {
		return fmt.Errorf("%w: at most 20 escalation steps", ErrInvalid)
	}
	seen := map[int]bool{}
	for _, st := range steps {
		if st.Position < 0 || st.Position > 19 {
			return fmt.Errorf("%w: step position must be between 0 and 19", ErrInvalid)
		}
		if seen[st.Position] {
			return fmt.Errorf("%w: duplicate step position %d", ErrInvalid, st.Position)
		}
		seen[st.Position] = true
		if st.DelaySeconds < 0 || st.DelaySeconds > 86400 {
			return fmt.Errorf("%w: delay_seconds must be between 0 and 86400", ErrInvalid)
		}
		var ok bool
		switch st.TargetType {
		case "user":
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)`, ws, st.TargetID).Scan(&ok); err != nil {
				return err
			}
		case "schedule":
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schedules WHERE workspace_id = $1 AND id = $2)`, ws, st.TargetID).Scan(&ok); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: target_type must be user or schedule", ErrInvalid)
		}
		if !ok {
			return fmt.Errorf("%w: escalation step target does not exist in this workspace", ErrInvalid)
		}
	}
	return nil
}

func insertSteps(ctx context.Context, tx pgx.Tx, ws, policyID uuid.UUID, steps []StepInput) error {
	if err := validateSteps(ctx, tx, ws, steps); err != nil {
		return err
	}
	for _, st := range steps {
		if _, err := tx.Exec(ctx, `
			INSERT INTO escalation_steps (workspace_id, policy_id, position, delay_seconds, target_type, target_id)
			VALUES ($1, $2, $3, $4, $5, $6)`, ws, policyID, st.Position, st.DelaySeconds, st.TargetType, st.TargetID); err != nil {
			return mapWriteErr(err)
		}
	}
	return nil
}

// CreatePolicy inserts a policy with optional steps.
func (s *Store) CreatePolicy(ctx context.Context, ws uuid.UUID, name string, steps []StepInput) (EscalationPolicy, error) {
	var id uuid.UUID
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO escalation_policies (workspace_id, name) VALUES ($1, $2) RETURNING id`, ws, name).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		return insertSteps(ctx, tx, ws, id, steps)
	})
	if err != nil {
		return EscalationPolicy{}, err
	}
	return s.GetPolicy(ctx, ws, id)
}

// UpdatePolicyName renames a policy.
func (s *Store) UpdatePolicyName(ctx context.Context, ws, id uuid.UUID, name string) (EscalationPolicy, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE escalation_policies SET name = $3 WHERE workspace_id = $1 AND id = $2`, ws, id, name)
	if err != nil {
		return EscalationPolicy{}, mapWriteErr(err)
	}
	if tag.RowsAffected() == 0 {
		return EscalationPolicy{}, ErrNotFound
	}
	return s.GetPolicy(ctx, ws, id)
}

// ReplacePolicySteps atomically replaces all steps.
func (s *Store) ReplacePolicySteps(ctx context.Context, ws, policyID uuid.UUID, steps []StepInput) (EscalationPolicy, error) {
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM escalation_policies WHERE workspace_id = $1 AND id = $2)`, ws, policyID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM escalation_steps WHERE workspace_id = $1 AND policy_id = $2`, ws, policyID); err != nil {
			return err
		}
		return insertSteps(ctx, tx, ws, policyID, steps)
	})
	if err != nil {
		return EscalationPolicy{}, err
	}
	return s.GetPolicy(ctx, ws, policyID)
}

// DeletePolicy deletes a policy that is not referenced by a service.
func (s *Store) DeletePolicy(ctx context.Context, ws, id uuid.UUID) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM escalation_policies p WHERE p.workspace_id = $1 AND p.id = $2 AND NOT EXISTS (SELECT 1 FROM services s WHERE s.escalation_policy_id = p.id)`, ws, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM escalation_policies WHERE workspace_id = $1 AND id = $2)`, ws, id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrConflict
		}
		return ErrNotFound
	}
	return nil
}
