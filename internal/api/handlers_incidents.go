package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hiljaker/h6n/internal/store"
)

func (s *Server) handleListIncidents(c *gin.Context) {
	id := identityFrom(c)
	status := c.DefaultQuery("status", "all")
	switch status {
	case "all", "open", "acked", "resolved":
	default:
		respondBadRequest(c, "status must be all, open, acked, or resolved")
		return
	}
	limit := 50
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			respondBadRequest(c, "limit must be between 1 and 200")
			return
		}
		limit = n
	}
	list, err := s.Store.ListIncidents(c.Request.Context(), id.WorkspaceID, status, limit)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"incidents": list})
}

func (s *Server) handleIncidentSummary(c *gin.Context) {
	id := identityFrom(c)
	sum, err := s.Store.IncidentSummary(c.Request.Context(), id.WorkspaceID, s.Clock.Now())
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, sum)
}

func (s *Server) handleGetIncident(c *gin.Context) {
	id := identityFrom(c)
	iid, ok := parseUUIDParam(c, "incidentId")
	if !ok {
		return
	}
	detail, err := s.Store.GetIncidentDetail(c.Request.Context(), id.WorkspaceID, iid)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (s *Server) handleAckIncident(c *gin.Context) {
	id := identityFrom(c)
	iid, ok := parseUUIDParam(c, "incidentId")
	if !ok {
		return
	}
	inc, changed, err := s.Store.AcknowledgeIncident(c.Request.Context(), id.WorkspaceID, iid, id.ActorType, id.ActorID, s.Clock.Now())
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			respondError(c, http.StatusConflict, "INCIDENT_RESOLVED", "resolved incidents cannot be acknowledged")
			return
		}
		s.fail(c, err)
		return
	}
	_ = changed
	c.JSON(http.StatusOK, inc)
}

func (s *Server) handleResolveIncident(c *gin.Context) {
	id := identityFrom(c)
	iid, ok := parseUUIDParam(c, "incidentId")
	if !ok {
		return
	}
	inc, _, err := s.Store.ResolveIncident(c.Request.Context(), id.WorkspaceID, iid, id.ActorType, id.ActorID, s.Clock.Now())
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, inc)
}

func (s *Server) handleAddNote(c *gin.Context) {
	id := identityFrom(c)
	iid, ok := parseUUIDParam(c, "incidentId")
	if !ok {
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Body = strings.TrimSpace(req.Body)
	if len(req.Body) < 1 || len([]rune(req.Body)) > 4000 {
		respondBadRequest(c, "body must be between 1 and 4000 characters")
		return
	}
	ev, err := s.Store.AddNote(c.Request.Context(), id.WorkspaceID, iid, req.Body, id.ActorType, id.ActorID, s.Clock.Now())
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, ev)
}

func (s *Server) handlePutPostmortem(c *gin.Context) {
	id := identityFrom(c)
	iid, ok := parseUUIDParam(c, "incidentId")
	if !ok {
		return
	}
	var req struct {
		Impact        string `json:"impact"`
		RootCause     string `json:"root_cause"`
		WhatWentWell  string `json:"what_went_well"`
		WhatWentWrong string `json:"what_went_wrong"`
	}
	if !bindJSON(c, &req) {
		return
	}
	for name, v := range map[string]string{
		"impact": req.Impact, "root_cause": req.RootCause, "what_went_well": req.WhatWentWell, "what_went_wrong": req.WhatWentWrong,
	} {
		if len([]rune(v)) > 10000 {
			respondBadRequest(c, name+" must be at most 10000 characters")
			return
		}
	}
	pm, err := s.Store.UpdatePostmortem(c.Request.Context(), id.WorkspaceID, iid, store.Postmortem{
		Impact: req.Impact, RootCause: req.RootCause, WhatWentWell: req.WhatWentWell, WhatWentWrong: req.WhatWentWrong,
	}, id.ActorType, id.ActorID, s.Clock.Now())
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, pm)
}

func parseDatePointer(raw *string) (*time.Time, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", strings.TrimSpace(*raw))
	if err != nil {
		return nil, errors.New("due_date must be YYYY-MM-DD")
	}
	utc := t.UTC()
	return &utc, nil
}

func (s *Server) handleAddActionItem(c *gin.Context) {
	id := identityFrom(c)
	iid, ok := parseUUIDParam(c, "incidentId")
	if !ok {
		return
	}
	var req struct {
		Title   string  `json:"title"`
		Owner   string  `json:"owner"`
		DueDate *string `json:"due_date"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if err := validateString("title", req.Title, 1, 240); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	if err := validateString("owner", strings.TrimSpace(req.Owner), 0, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	due, err := parseDatePointer(req.DueDate)
	if err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	item, err := s.Store.AddActionItem(c.Request.Context(), id.WorkspaceID, iid, req.Title, strings.TrimSpace(req.Owner), due)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "action_item.create", "incident", iid.String(), map[string]any{"action_item_id": item.ID.String()})
	c.JSON(http.StatusCreated, item)
}

func (s *Server) handleUpdateActionItem(c *gin.Context) {
	id := identityFrom(c)
	itemID, ok := parseUUIDParam(c, "actionItemId")
	if !ok {
		return
	}
	var req struct {
		Title   *string `json:"title"`
		Owner   *string `json:"owner"`
		DueDate *string `json:"due_date"`
		Done    *bool   `json:"done"`
	}
	if !bindJSON(c, &req) {
		return
	}
	item, err := s.Store.GetActionItem(c.Request.Context(), id.WorkspaceID, itemID)
	if err != nil {
		s.fail(c, err)
		return
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if err := validateString("title", t, 1, 240); err != nil {
			respondBadRequest(c, err.Error())
			return
		}
		item.Title = t
	}
	if req.Owner != nil {
		o := strings.TrimSpace(*req.Owner)
		if err := validateString("owner", o, 0, 120); err != nil {
			respondBadRequest(c, err.Error())
			return
		}
		item.Owner = o
	}
	if req.DueDate != nil {
		due, err := parseDatePointer(req.DueDate)
		if err != nil {
			respondBadRequest(c, err.Error())
			return
		}
		item.DueDate = due
	}
	if req.Done != nil {
		item.Done = *req.Done
	}
	updated, err := s.Store.UpdateActionItem(c.Request.Context(), id.WorkspaceID, itemID, item.Title, item.Owner, item.DueDate, item.Done)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "action_item.update", "action_item", itemID.String(), map[string]any{"done": updated.Done})
	c.JSON(http.StatusOK, updated)
}

func (s *Server) handleDeleteActionItem(c *gin.Context) {
	id := identityFrom(c)
	itemID, ok := parseUUIDParam(c, "actionItemId")
	if !ok {
		return
	}
	if err := s.Store.DeleteActionItem(c.Request.Context(), id.WorkspaceID, itemID); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "action_item.delete", "action_item", itemID.String(), nil)
	c.Status(http.StatusNoContent)
}
