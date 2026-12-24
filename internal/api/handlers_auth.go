package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
)

type loginRequest struct {
	Email         string `json:"email"`
	Password      string `json:"password"`
	WorkspaceSlug string `json:"workspace_slug"`
}

type meResponse struct {
	User      store.User      `json:"user"`
	Workspace store.Workspace `json:"workspace"`
	Role      string          `json:"role"`
}

func (s *Server) handleLogin(c *gin.Context) {
	var req loginRequest
	if !bindJSON(c, &req) {
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if !validEmail(req.Email) || req.Password == "" {
		respondError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid email or password")
		return
	}
	ctx := c.Request.Context()
	user, err := s.Store.LookupUserByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid email or password")
			return
		}
		s.fail(c, err)
		return
	}
	if !secure.VerifyPassword(req.Password, user.PasswordHash) {
		respondError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid email or password")
		return
	}
	memberships, err := s.Store.Memberships(ctx, user.ID)
	if err != nil {
		s.fail(c, err)
		return
	}
	if len(memberships) == 0 {
		respondError(c, http.StatusForbidden, "NO_WORKSPACE", "this account has no workspace membership")
		return
	}
	var chosen *store.Membership
	if req.WorkspaceSlug != "" {
		for i := range memberships {
			if memberships[i].Workspace.Slug == req.WorkspaceSlug {
				chosen = &memberships[i]
				break
			}
		}
		if chosen == nil {
			respondError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid email or password")
			return
		}
	} else if len(memberships) == 1 {
		chosen = &memberships[0]
	} else {
		respondError(c, http.StatusBadRequest, "WORKSPACE_REQUIRED", "workspace_slug is required when the account belongs to multiple workspaces")
		return
	}

	now := s.Clock.Now()
	token, err := secure.RandomToken(32)
	if err != nil {
		s.fail(c, err)
		return
	}
	expires := now.Add(7 * 24 * time.Hour)
	if err := s.Store.CreateSession(ctx, user.ID, chosen.Workspace.ID, secure.HashToken(token), expires); err != nil {
		s.fail(c, err)
		return
	}
	// #nosec G124 -- Secure is enabled whenever production or HTTPS base URL is configured.
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     "h6n_session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.Cfg.Env == "production" || strings.HasPrefix(s.Cfg.BaseURL, "https://"),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int((7 * 24 * time.Hour).Seconds()),
	})
	_ = s.Store.Audit(ctx, chosen.Workspace.ID, "user", user.ID.String(), "auth.login", "user", user.ID.String(), nil)
	c.JSON(http.StatusOK, meResponse{User: user, Workspace: chosen.Workspace, Role: chosen.Role})
}

func (s *Server) handleLogout(c *gin.Context) {
	if cookie, err := c.Cookie("h6n_session"); err == nil && cookie != "" {
		_ = s.Store.RevokeSession(c.Request.Context(), secure.HashToken(cookie), s.Clock.Now())
	}
	// #nosec G124 -- clearing cookie; HttpOnly and SameSite match the session cookie.
	http.SetCookie(c.Writer, &http.Cookie{
		Name: "h6n_session", Value: "", Path: "/", HttpOnly: true, MaxAge: -1,
		Secure: s.Cfg.Env == "production", SameSite: http.SameSiteLaxMode,
	})
	c.Status(http.StatusNoContent)
}

func (s *Server) handleMe(c *gin.Context) {
	id := identityFrom(c)
	if id == nil {
		respondError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	ws, err := s.Store.WorkspaceByID(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, meResponse{User: id.User, Workspace: ws, Role: id.Role})
}
