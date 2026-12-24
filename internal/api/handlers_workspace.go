package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/hiljaker/h6n/internal/notify"
	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
)

// --- members ---

type createMemberRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func (s *Server) handleListMembers(c *gin.Context) {
	id := identityFrom(c)
	members, err := s.Store.ListMembers(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"members": members})
}

func (s *Server) handleCreateMember(c *gin.Context) {
	id := identityFrom(c)
	var req createMemberRequest
	if !bindJSON(c, &req) {
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	req.Name = strings.TrimSpace(req.Name)
	if !validEmail(req.Email) {
		respondBadRequest(c, "email is invalid")
		return
	}
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	if len(req.Password) < 12 || len(req.Password) > 200 {
		respondBadRequest(c, "password must be between 12 and 200 characters")
		return
	}
	if !store.ValidRole(req.Role) {
		respondBadRequest(c, "role must be owner, admin, responder, or viewer")
		return
	}
	if req.Role == store.RoleOwner && id.Role != store.RoleOwner {
		respondError(c, http.StatusForbidden, "FORBIDDEN", "only owners can grant the owner role")
		return
	}
	hash, err := secure.HashPassword(req.Password)
	if err != nil {
		s.fail(c, err)
		return
	}
	member, err := s.Store.CreateMember(c.Request.Context(), id.WorkspaceID, req.Email, req.Name, hash, req.Role)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "member.create", "member", member.UserID.String(), map[string]any{"role": member.Role})
	c.JSON(http.StatusCreated, member)
}

func (s *Server) handleUpdateMember(c *gin.Context) {
	id := identityFrom(c)
	memberID, ok := parseUUIDParam(c, "memberId")
	if !ok {
		return
	}
	var req struct {
		Role     *string `json:"role"`
		Password *string `json:"password"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if req.Role == nil && req.Password == nil {
		respondBadRequest(c, "provide role or password")
		return
	}
	ctx := c.Request.Context()
	if req.Role != nil {
		if !store.ValidRole(*req.Role) {
			respondBadRequest(c, "role must be owner, admin, responder, or viewer")
			return
		}
		current, err := s.Store.MemberRole(ctx, id.WorkspaceID, memberID)
		if err != nil {
			s.fail(c, err)
			return
		}
		if id.Role != store.RoleOwner && (current == store.RoleOwner || *req.Role == store.RoleOwner) {
			respondError(c, http.StatusForbidden, "FORBIDDEN", "only owners can change owner roles")
			return
		}
		if _, err := s.Store.UpdateMemberRole(ctx, id.WorkspaceID, memberID, *req.Role); err != nil {
			s.fail(c, err)
			return
		}
		s.audit(c, "member.role.update", "member", memberID.String(), map[string]any{"role": *req.Role})
	}
	if req.Password != nil {
		if len(*req.Password) < 12 || len(*req.Password) > 200 {
			respondBadRequest(c, "password must be between 12 and 200 characters")
			return
		}
		hash, err := secure.HashPassword(*req.Password)
		if err != nil {
			s.fail(c, err)
			return
		}
		if err := s.Store.SetMemberPassword(ctx, id.WorkspaceID, memberID, hash, s.Clock.Now()); err != nil {
			s.fail(c, err)
			return
		}
		s.audit(c, "member.password.set", "member", memberID.String(), nil)
	}
	member, err := s.Store.GetMember(ctx, id.WorkspaceID, memberID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, member)
}

func (s *Server) handleRemoveMember(c *gin.Context) {
	id := identityFrom(c)
	memberID, ok := parseUUIDParam(c, "memberId")
	if !ok {
		return
	}
	current, err := s.Store.MemberRole(c.Request.Context(), id.WorkspaceID, memberID)
	if err != nil {
		s.fail(c, err)
		return
	}
	if current == store.RoleOwner && id.Role != store.RoleOwner {
		respondError(c, http.StatusForbidden, "FORBIDDEN", "only owners can remove owners")
		return
	}
	if err := s.Store.RemoveMember(c.Request.Context(), id.WorkspaceID, memberID, s.Clock.Now()); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "member.remove", "member", memberID.String(), nil)
	c.Status(http.StatusNoContent)
}

// --- settings & maintenance windows ---

func (s *Server) handleGetSettings(c *gin.Context) {
	id := identityFrom(c)
	set, err := s.Store.GetSettings(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, set)
}

func (s *Server) handlePutSettings(c *gin.Context) {
	id := identityFrom(c)
	var req store.Settings
	if !bindJSON(c, &req) {
		return
	}
	if !validHHMM(req.QuietHours.Start) || !validHHMM(req.QuietHours.End) {
		respondBadRequest(c, "quiet_hours start and end must be HH:MM")
		return
	}
	if !validTimezone(req.QuietHours.Timezone) {
		respondBadRequest(c, "quiet_hours.timezone must be a valid IANA timezone")
		return
	}
	set, err := s.Store.UpdateSettings(c.Request.Context(), id.WorkspaceID, req)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "settings.update", "workspace", id.WorkspaceID.String(), set)
	c.JSON(http.StatusOK, set)
}

func (s *Server) handleListMaintenance(c *gin.Context) {
	id := identityFrom(c)
	windows, err := s.Store.ListMaintenanceWindows(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"maintenance_windows": windows})
}

func (s *Server) handleCreateMaintenance(c *gin.Context) {
	id := identityFrom(c)
	var req struct {
		StartsAt time.Time `json:"starts_at"`
		EndsAt   time.Time `json:"ends_at"`
		Note     string    `json:"note"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if req.StartsAt.IsZero() || req.EndsAt.IsZero() || !req.EndsAt.After(req.StartsAt) {
		respondBadRequest(c, "ends_at must be after starts_at")
		return
	}
	if err := validateString("note", req.Note, 0, 500); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	win, err := s.Store.CreateMaintenanceWindow(c.Request.Context(), id.WorkspaceID, req.StartsAt.UTC(), req.EndsAt.UTC(), req.Note, id.ActorID)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "maintenance.create", "maintenance_window", win.ID.String(), map[string]any{"starts_at": win.StartsAt, "ends_at": win.EndsAt})
	c.JSON(http.StatusCreated, win)
}

func (s *Server) handleDeleteMaintenance(c *gin.Context) {
	id := identityFrom(c)
	windowID, ok := parseUUIDParam(c, "windowId")
	if !ok {
		return
	}
	if err := s.Store.DeleteMaintenanceWindow(c.Request.Context(), id.WorkspaceID, windowID); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "maintenance.delete", "maintenance_window", windowID.String(), nil)
	c.Status(http.StatusNoContent)
}

// --- channels ---

type channelRequest struct {
	Name      string          `json:"name"`
	Type      string          `json:"type"`
	IsEnabled *bool           `json:"is_enabled"`
	Config    json.RawMessage `json:"config"`
	Secret    string          `json:"secret"`
}

func validChannelType(t string) bool {
	switch t {
	case "telegram", "smtp", "slack", "discord", "webhook", "log":
		return true
	}
	return false
}

func validateChannelConfig(typ string, config json.RawMessage, secret string, requireSecret bool) error {
	cfg := map[string]json.RawMessage{}
	if len(config) > 0 && string(config) != "null" {
		if err := json.Unmarshal(config, &cfg); err != nil {
			return errors.New("config must be a JSON object")
		}
	}
	str := func(key string) string {
		var v string
		if raw, ok := cfg[key]; ok {
			_ = json.Unmarshal(raw, &v)
		}
		return strings.TrimSpace(v)
	}
	switch typ {
	case "telegram":
		if str("chat_id") == "" {
			return errors.New("telegram config requires chat_id")
		}
		if requireSecret && strings.TrimSpace(secret) == "" {
			return errors.New("telegram requires a bot token secret")
		}
	case "smtp":
		if str("host") == "" || str("from") == "" || str("to") == "" {
			return errors.New("smtp config requires host, from, and to")
		}
		if p := str("port"); p != "" {
			var n int
			if err := json.Unmarshal(cfg["port"], &n); err != nil || n < 1 || n > 65535 {
				return errors.New("smtp port must be an integer between 1 and 65535")
			}
		}
		switch t := strings.ToLower(str("tls")); t {
		case "", "starttls", "tls", "none":
		default:
			return errors.New("smtp tls must be starttls, tls, or none")
		}
		if str("username") != "" && requireSecret && secret == "" {
			return errors.New("smtp requires a password secret when username is set")
		}
	case "slack", "discord", "webhook":
		if requireSecret {
			if strings.TrimSpace(secret) == "" {
				return errors.New(typ + " requires a webhook URL secret")
			}
			if !isHTTPURL(strings.TrimSpace(secret)) {
				return errors.New(typ + " secret must be an http(s) URL")
			}
		}
	case "log":
	default:
		return errors.New("unsupported channel type")
	}
	return nil
}

func channelDTO(rec store.ChannelRecord) store.Channel {
	return store.Channel{ID: rec.ID, Name: rec.Name, Type: rec.Type, IsEnabled: rec.IsEnabled, Config: rec.Config, CreatedAt: rec.CreatedAt}
}

func (s *Server) handleListChannels(c *gin.Context) {
	id := identityFrom(c)
	recs, err := s.Store.ListChannels(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	out := make([]store.Channel, 0, len(recs))
	for _, r := range recs {
		out = append(out, channelDTO(r))
	}
	c.JSON(http.StatusOK, gin.H{"channels": out})
}

func (s *Server) handleCreateChannel(c *gin.Context) {
	id := identityFrom(c)
	var req channelRequest
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	if !validChannelType(req.Type) {
		respondBadRequest(c, "type must be telegram, smtp, slack, discord, webhook, or log")
		return
	}
	if err := validateChannelConfig(req.Type, req.Config, req.Secret, true); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	if len(req.Config) == 0 || string(req.Config) == "null" {
		req.Config = json.RawMessage(`{}`)
	}
	enc, err := s.Box.Encrypt(strings.TrimSpace(req.Secret))
	if err != nil {
		s.fail(c, err)
		return
	}
	enabled := true
	if req.IsEnabled != nil {
		enabled = *req.IsEnabled
	}
	ch, err := s.Store.CreateChannel(c.Request.Context(), id.WorkspaceID, req.Name, req.Type, enabled, req.Config, enc)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "channel.create", "channel", ch.ID.String(), map[string]any{"type": ch.Type, "name": ch.Name})
	c.JSON(http.StatusCreated, ch)
}

func (s *Server) handleUpdateChannel(c *gin.Context) {
	id := identityFrom(c)
	channelID, ok := parseUUIDParam(c, "channelId")
	if !ok {
		return
	}
	var req struct {
		Name      *string         `json:"name"`
		IsEnabled *bool           `json:"is_enabled"`
		Config    json.RawMessage `json:"config"`
		Secret    *string         `json:"secret"`
	}
	if !bindJSON(c, &req) {
		return
	}
	existing, err := s.Store.GetChannel(c.Request.Context(), id.WorkspaceID, channelID)
	if err != nil {
		s.fail(c, err)
		return
	}
	if req.Name != nil {
		*req.Name = strings.TrimSpace(*req.Name)
		if err := validateString("name", *req.Name, 1, 120); err != nil {
			respondBadRequest(c, err.Error())
			return
		}
	}
	var cfg *json.RawMessage
	if req.Config != nil {
		c2 := req.Config
		if len(c2) == 0 || string(c2) == "null" {
			c2 = json.RawMessage(`{}`)
		}
		cfg = &c2
	}
	var secretEnc *string
	secretProvided := req.Secret != nil
	if secretProvided {
		if err := validateChannelConfig(existing.Type, *cfgOr(existing.Config, cfg), *req.Secret, true); err != nil {
			respondBadRequest(c, err.Error())
			return
		}
		enc, err := s.Box.Encrypt(strings.TrimSpace(*req.Secret))
		if err != nil {
			s.fail(c, err)
			return
		}
		secretEnc = &enc
	} else if cfg != nil {
		// Keep the existing secret; config-only validation is sufficient for
		// non-secret fields.
		if err := validateChannelConfig(existing.Type, *cfg, "placeholder", false); err != nil {
			respondBadRequest(c, err.Error())
			return
		}
	}
	ch, err := s.Store.UpdateChannel(c.Request.Context(), id.WorkspaceID, channelID, req.Name, req.IsEnabled, cfg, secretEnc)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "channel.update", "channel", ch.ID.String(), map[string]any{"type": ch.Type, "enabled": ch.IsEnabled})
	c.JSON(http.StatusOK, ch)
}

func cfgOr(a json.RawMessage, b *json.RawMessage) *json.RawMessage {
	if b != nil {
		return b
	}
	return &a
}

func (s *Server) handleDeleteChannel(c *gin.Context) {
	id := identityFrom(c)
	channelID, ok := parseUUIDParam(c, "channelId")
	if !ok {
		return
	}
	if err := s.Store.DeleteChannel(c.Request.Context(), id.WorkspaceID, channelID); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "channel.delete", "channel", channelID.String(), nil)
	c.Status(http.StatusNoContent)
}

func (s *Server) handleTestChannel(c *gin.Context) {
	id := identityFrom(c)
	channelID, ok := parseUUIDParam(c, "channelId")
	if !ok {
		return
	}
	rec, err := s.Store.GetChannel(c.Request.Context(), id.WorkspaceID, channelID)
	if err != nil {
		s.fail(c, err)
		return
	}
	secret, err := s.Box.Decrypt(rec.SecretEnc)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "detail": "secret cannot be decrypted; set the channel secret again"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	msg := notify.Message{
		ChannelName: rec.Name, ChannelType: rec.Type, Config: rec.Config, Secret: secret,
		Workspace: "h6n", Service: "test-service", Summary: "Test notification from h6n",
		Severity: "warning", Status: "test", TriggeredAt: s.Clock.Now(), TargetName: "test",
	}
	if err := s.Dispatcher.Send(ctx, msg); err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "detail": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "detail": "test notification sent"})
}

// --- API tokens ---

func (s *Server) handleListTokens(c *gin.Context) {
	id := identityFrom(c)
	tokens, err := s.Store.ListAPITokens(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"api_tokens": tokens})
}

func (s *Server) handleCreateToken(c *gin.Context) {
	id := identityFrom(c)
	var req struct {
		Name string `json:"name"`
		Role string `json:"role"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	if !store.ValidRole(req.Role) {
		respondBadRequest(c, "role must be owner, admin, responder, or viewer")
		return
	}
	if req.Role == store.RoleOwner && id.Role != store.RoleOwner {
		respondError(c, http.StatusForbidden, "FORBIDDEN", "only owners can create owner tokens")
		return
	}
	token, prefix, err := secure.APIKey()
	if err != nil {
		s.fail(c, err)
		return
	}
	var createdBy *uuid.UUID
	if id.ActorType == "user" {
		uid := id.User.ID
		createdBy = &uid
	}
	tok, err := s.Store.CreateAPIToken(c.Request.Context(), id.WorkspaceID, req.Name, req.Role, prefix, secure.HashToken(token), createdBy)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "api_token.create", "api_token", tok.ID.String(), map[string]any{"name": tok.Name, "role": tok.Role})
	c.JSON(http.StatusCreated, store.APITokenCreated{APIToken: tok, Token: token})
}

func (s *Server) handleRevokeToken(c *gin.Context) {
	id := identityFrom(c)
	tokenID, ok := parseUUIDParam(c, "tokenId")
	if !ok {
		return
	}
	if err := s.Store.RevokeAPIToken(c.Request.Context(), id.WorkspaceID, tokenID, s.Clock.Now()); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "api_token.revoke", "api_token", tokenID.String(), nil)
	c.Status(http.StatusNoContent)
}

func (s *Server) handleListAudit(c *gin.Context) {
	id := identityFrom(c)
	entries, err := s.Store.ListAudit(c.Request.Context(), id.WorkspaceID, 100)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"audit_events": entries})
}
