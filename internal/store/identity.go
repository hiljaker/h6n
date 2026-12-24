package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// BootstrapResult reports what happened during first-run bootstrap.
type BootstrapResult struct {
	Created   bool
	Workspace Workspace
	User      User
}

// BootstrapIfEmpty creates the first workspace, owner, and default settings when
// the database has no users yet. It is safe to call on every start.
func (s *Store) BootstrapIfEmpty(ctx context.Context, wsName, slug, email, name, passwordHash string) (BootstrapResult, error) {
	var out BootstrapResult
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var users int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
			return err
		}
		if users > 0 {
			return nil
		}
		ws, err := scanOne[Workspace](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `INSERT INTO workspaces (name, slug) VALUES ($1, $2) RETURNING id, name, slug, created_at`, wsName, slug), nil
		}())
		if err != nil {
			return mapWriteErr(err)
		}
		email = strings.ToLower(strings.TrimSpace(email))
		u, err := scanOne[User](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `INSERT INTO users (email, name, password_hash) VALUES ($1, $2, $3) RETURNING id, email, name, password_hash, created_at`, email, name, passwordHash), nil
		}())
		if err != nil {
			return mapWriteErr(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, ws.ID, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_settings (workspace_id) VALUES ($1)`, ws.ID); err != nil {
			return err
		}
		out = BootstrapResult{Created: true, Workspace: ws, User: u}
		return nil
	})
	return out, err
}

// CreateWorkspaceWithOwner creates a new workspace and owner account. Used by
// the demo seed command.
func (s *Store) CreateWorkspaceWithOwner(ctx context.Context, wsName, slug, email, name, passwordHash string) (Workspace, User, error) {
	var ws Workspace
	var u User
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var scanErr error
		ws, scanErr = scanOne[Workspace](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `INSERT INTO workspaces (name, slug) VALUES ($1, $2) RETURNING id, name, slug, created_at`, wsName, slug), nil
		}())
		if scanErr != nil {
			return mapWriteErr(scanErr)
		}
		u, scanErr = scanOne[User](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `INSERT INTO users (email, name, password_hash) VALUES ($1, $2, $3) RETURNING id, email, name, password_hash, created_at`, strings.ToLower(email), name, passwordHash), nil
		}())
		if scanErr != nil {
			return mapWriteErr(scanErr)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, ws.ID, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_settings (workspace_id) VALUES ($1)`, ws.ID); err != nil {
			return err
		}
		return nil
	})
	return ws, u, err
}

// LookupUserByEmail returns a user by case-insensitive email.
func (s *Store) LookupUserByEmail(ctx context.Context, email string) (User, error) {
	return scanOne[User](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `SELECT id, email, name, password_hash, created_at FROM users WHERE lower(email) = lower($1)`, email), nil
	}())
}

// Memberships lists workspaces a user belongs to.
func (s *Store) Memberships(ctx context.Context, userID uuid.UUID) ([]Membership, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT w.id, w.name, w.slug, w.created_at, m.role
		FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = $1 ORDER BY w.created_at ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Membership{}
	for rows.Next() {
		var m Membership
		if err := rows.Scan(&m.Workspace.ID, &m.Workspace.Name, &m.Workspace.Slug, &m.Workspace.CreatedAt, &m.Role); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateSession stores a hashed session token.
func (s *Store) CreateSession(ctx context.Context, userID, workspaceID uuid.UUID, tokenHash []byte, expiresAt time.Time) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO sessions (user_id, workspace_id, token_hash, expires_at) VALUES ($1, $2, $3, $4)`, userID, workspaceID, tokenHash, expiresAt)
	return err
}

// SessionIdentity resolves a session cookie hash to an Identity.
func (s *Store) SessionIdentity(ctx context.Context, tokenHash []byte, now time.Time) (Identity, error) {
	var id Identity
	var tokenID *uuid.UUID
	err := s.Pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.name, u.password_hash, u.created_at, s.workspace_id, m.role
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		JOIN workspace_members m ON m.workspace_id = s.workspace_id AND m.user_id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > $2`, tokenHash, now).
		Scan(&id.User.ID, &id.User.Email, &id.User.Name, &id.User.PasswordHash, &id.User.CreatedAt, &id.WorkspaceID, &id.Role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return id, ErrNotFound
		}
		return id, err
	}
	id.TokenID = tokenID
	id.ActorType = "user"
	id.ActorID = id.User.ID.String()
	return id, nil
}

// RevokeSession marks a session revoked.
func (s *Store) RevokeSession(ctx context.Context, tokenHash []byte, now time.Time) error {
	_, err := s.Pool.Exec(ctx, `UPDATE sessions SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`, tokenHash, now)
	return err
}

// PurgeExpiredSessions deletes expired or old revoked sessions.
func (s *Store) PurgeExpiredSessions(ctx context.Context, now time.Time) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < $1 OR (revoked_at IS NOT NULL AND revoked_at < $1)`, now.AddDate(0, 0, -1))
	return err
}

// ListMembers returns workspace members.
func (s *Store) ListMembers(ctx context.Context, ws uuid.UUID) ([]Member, error) {
	return collect[Member](s.Pool.Query(ctx, `
		SELECT u.id AS user_id, u.email, u.name, m.role, m.created_at
		FROM workspace_members m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 ORDER BY m.created_at ASC, u.email ASC`, ws))
}

// CreateMember creates a local user if needed and adds them to the workspace.
func (s *Store) CreateMember(ctx context.Context, ws uuid.UUID, email, name, passwordHash, role string) (Member, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var out Member
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var userID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM users WHERE lower(email) = lower($1)`, email).Scan(&userID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if err := tx.QueryRow(ctx, `INSERT INTO users (email, name, password_hash) VALUES ($1, $2, $3) RETURNING id`, email, name, passwordHash).Scan(&userID); err != nil {
				return mapWriteErr(err)
			}
		case err != nil:
			return err
		default:
			if _, err := tx.Exec(ctx, `UPDATE users SET name = $2 WHERE id = $1`, userID, name); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, ws, userID, role); err != nil {
			return mapWriteErr(err)
		}
		var scanErr error
		out, scanErr = scanOne[Member](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `SELECT u.id AS user_id, u.email, u.name, m.role, m.created_at FROM workspace_members m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = $1 AND m.user_id = $2`, ws, userID), nil
		}())
		return scanErr
	})
	return out, err
}

// UpdateMemberRole changes a member role, protecting the last owner.
func (s *Store) UpdateMemberRole(ctx context.Context, ws uuid.UUID, userID uuid.UUID, role string) (Member, error) {
	var out Member
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var current string
		if err := tx.QueryRow(ctx, `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2 FOR UPDATE`, ws, userID).Scan(&current); err != nil {
			return mapWriteErr(err)
		}
		if current == RoleOwner && role != RoleOwner {
			var owners int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace_members WHERE workspace_id = $1 AND role = 'owner'`, ws).Scan(&owners); err != nil {
				return err
			}
			if owners <= 1 {
				return ErrLastOwner
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE workspace_members SET role = $3 WHERE workspace_id = $1 AND user_id = $2`, ws, userID, role); err != nil {
			return mapWriteErr(err)
		}
		var scanErr error
		out, scanErr = scanOne[Member](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `SELECT u.id AS user_id, u.email, u.name, m.role, m.created_at FROM workspace_members m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = $1 AND m.user_id = $2`, ws, userID), nil
		}())
		return scanErr
	})
	return out, err
}

// MemberRole returns a member's role in the workspace.
func (s *Store) MemberRole(ctx context.Context, ws, userID uuid.UUID) (string, error) {
	var role string
	err := s.Pool.QueryRow(ctx, `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, ws, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return role, err
}

// GetMember returns one workspace member.
func (s *Store) GetMember(ctx context.Context, ws, userID uuid.UUID) (Member, error) {
	m, err := scanOne[Member](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `
			SELECT u.id AS user_id, u.email, u.name, m.role, m.created_at
			FROM workspace_members m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND m.user_id = $2`, ws, userID), nil
	}())
	return m, mapWriteErr(err)
}

// SetMemberPassword updates a member's password hash and revokes their sessions
// in this workspace.
func (s *Store) SetMemberPassword(ctx context.Context, ws, userID uuid.UUID, passwordHash string, now time.Time) error {
	return s.withTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)`, ws, userID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, userID, passwordHash); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = $3 WHERE workspace_id = $1 AND user_id = $2 AND revoked_at IS NULL`, ws, userID, now)
		return err
	})
}

// RemoveMember removes a member and revokes their sessions in this workspace.
func (s *Store) RemoveMember(ctx context.Context, ws, userID uuid.UUID, now time.Time) error {
	return s.withTx(ctx, func(tx pgx.Tx) error {
		var role string
		if err := tx.QueryRow(ctx, `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2 FOR UPDATE`, ws, userID).Scan(&role); err != nil {
			return mapWriteErr(err)
		}
		if role == RoleOwner {
			var owners int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace_members WHERE workspace_id = $1 AND role = 'owner'`, ws).Scan(&owners); err != nil {
				return err
			}
			if owners <= 1 {
				return ErrLastOwner
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, ws, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = $3 WHERE workspace_id = $1 AND user_id = $2 AND revoked_at IS NULL`, ws, userID, now)
		return err
	})
}

// ListAPITokens returns tokens for a workspace.
func (s *Store) ListAPITokens(ctx context.Context, ws uuid.UUID) ([]APIToken, error) {
	return collect[APIToken](s.Pool.Query(ctx, `
		SELECT id, name, role, token_prefix, created_at, last_used_at, revoked_at
		FROM api_tokens WHERE workspace_id = $1 ORDER BY created_at DESC`, ws))
}

// CreateAPIToken stores a hashed token.
func (s *Store) CreateAPIToken(ctx context.Context, ws uuid.UUID, name, role, prefix string, hash []byte, createdBy *uuid.UUID) (APIToken, error) {
	var out APIToken
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO api_tokens (workspace_id, name, role, token_prefix, token_hash, created_by)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, ws, name, role, prefix, hash, createdBy).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var scanErr error
		out, scanErr = scanOne[APIToken](func() (pgx.Row, error) {
			return tx.QueryRow(ctx, `SELECT id, name, role, token_prefix, created_at, last_used_at, revoked_at FROM api_tokens WHERE id = $1`, id), nil
		}())
		return scanErr
	})
	return out, err
}

// RevokeAPIToken marks a token revoked.
func (s *Store) RevokeAPIToken(ctx context.Context, ws, id uuid.UUID, now time.Time) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE api_tokens SET revoked_at = $3 WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL`, ws, id, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// LookupAPIToken resolves a bearer token hash to an Identity.
func (s *Store) LookupAPIToken(ctx context.Context, hash []byte, now time.Time) (Identity, error) {
	var id Identity
	var tokenID uuid.UUID
	err := s.Pool.QueryRow(ctx, `
		SELECT id, workspace_id, role FROM api_tokens
		WHERE token_hash = $1 AND revoked_at IS NULL`, hash).Scan(&tokenID, &id.WorkspaceID, &id.Role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return id, ErrNotFound
		}
		return id, err
	}
	_, _ = s.Pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = $2 WHERE id = $1`, tokenID, now)
	id.TokenID = &tokenID
	id.ActorType = "api_token"
	id.ActorID = tokenID.String()
	return id, nil
}

// WorkspaceByID fetches a workspace.
func (s *Store) WorkspaceByID(ctx context.Context, id uuid.UUID) (Workspace, error) {
	return scanOne[Workspace](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `SELECT id, name, slug, created_at FROM workspaces WHERE id = $1`, id), nil
	}())
}

// WorkspaceBySlug fetches a workspace by slug.
func (s *Store) WorkspaceBySlug(ctx context.Context, slug string) (Workspace, error) {
	return scanOne[Workspace](func() (pgx.Row, error) {
		return s.Pool.QueryRow(ctx, `SELECT id, name, slug, created_at FROM workspaces WHERE slug = $1`, slug), nil
	}())
}

// RoleRank orders roles for permission checks.
func RoleRank(role string) int {
	switch role {
	case RoleOwner:
		return 4
	case RoleAdmin:
		return 3
	case RoleResponder:
		return 2
	case RoleViewer:
		return 1
	default:
		return 0
	}
}

// ValidRole reports whether role is a known workspace role.
func ValidRole(role string) bool { return RoleRank(role) > 0 }
