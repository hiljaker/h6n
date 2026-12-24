package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/hiljaker/h6n/internal/schedule"
	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
)

// --- schedules ---

func (s *Server) handleListSchedules(c *gin.Context) {
	id := identityFrom(c)
	list, err := s.Store.ListSchedules(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"schedules": list})
}

func (s *Server) handleGetSchedule(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	sc, err := s.Store.GetSchedule(c.Request.Context(), id.WorkspaceID, sid)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, sc)
}

func (s *Server) handleCreateSchedule(c *gin.Context) {
	id := identityFrom(c)
	var req struct {
		Name     string `json:"name"`
		Timezone string `json:"timezone"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	if !validTimezone(req.Timezone) {
		respondBadRequest(c, "timezone must be a valid IANA timezone")
		return
	}
	sc, err := s.Store.CreateSchedule(c.Request.Context(), id.WorkspaceID, req.Name, req.Timezone)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.create", "schedule", sc.ID.String(), map[string]any{"name": sc.Name, "timezone": sc.Timezone})
	c.JSON(http.StatusCreated, sc)
}

func (s *Server) handleUpdateSchedule(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	var req struct {
		Name     *string `json:"name"`
		Timezone *string `json:"timezone"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if req.Name != nil {
		*req.Name = strings.TrimSpace(*req.Name)
		if err := validateString("name", *req.Name, 1, 120); err != nil {
			respondBadRequest(c, err.Error())
			return
		}
	}
	if req.Timezone != nil && !validTimezone(*req.Timezone) {
		respondBadRequest(c, "timezone must be a valid IANA timezone")
		return
	}
	sc, err := s.Store.UpdateSchedule(c.Request.Context(), id.WorkspaceID, sid, req.Name, req.Timezone)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.update", "schedule", sid.String(), map[string]any{"name": sc.Name, "timezone": sc.Timezone})
	c.JSON(http.StatusOK, sc)
}

func (s *Server) handleDeleteSchedule(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	if err := s.Store.DeleteSchedule(c.Request.Context(), id.WorkspaceID, sid); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.delete", "schedule", sid.String(), nil)
	c.Status(http.StatusNoContent)
}

type layerRequest struct {
	Name         string      `json:"name"`
	AnchorAt     time.Time   `json:"anchor_at"`
	PeriodDays   int         `json:"period_days"`
	HandoverTime string      `json:"handover_time"`
	MemberIDs    []uuid.UUID `json:"member_ids"`
}

func validateLayerRequest(req layerRequest) error {
	l := schedule.Layer{Name: strings.TrimSpace(req.Name), PeriodDays: req.PeriodDays, HandoverTime: req.HandoverTime}
	for _, id := range req.MemberIDs {
		l.Members = append(l.Members, schedule.User{ID: id})
	}
	if req.AnchorAt.IsZero() {
		return errSimple("anchor_at is required")
	}
	return schedule.ValidateLayer(l)
}

type simpleError string

func (e simpleError) Error() string { return string(e) }
func errSimple(s string) error      { return simpleError(s) }

func (s *Server) handleAddLayer(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	var req layerRequest
	if !bindJSON(c, &req) {
		return
	}
	if err := validateLayerRequest(req); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	sc, err := s.Store.AddLayer(c.Request.Context(), id.WorkspaceID, sid, strings.TrimSpace(req.Name), req.AnchorAt, req.PeriodDays, req.HandoverTime, req.MemberIDs)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.layer.create", "schedule", sid.String(), map[string]any{"name": req.Name})
	c.JSON(http.StatusCreated, sc)
}

func (s *Server) handleUpdateLayer(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	lid, ok := parseUUIDParam(c, "layerId")
	if !ok {
		return
	}
	var req layerRequest
	if !bindJSON(c, &req) {
		return
	}
	if err := validateLayerRequest(req); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	sc, err := s.Store.UpdateLayer(c.Request.Context(), id.WorkspaceID, sid, lid, strings.TrimSpace(req.Name), req.AnchorAt, req.PeriodDays, req.HandoverTime, req.MemberIDs)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.layer.update", "schedule", sid.String(), map[string]any{"layer_id": lid.String()})
	c.JSON(http.StatusOK, sc)
}

func (s *Server) handleDeleteLayer(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	lid, ok := parseUUIDParam(c, "layerId")
	if !ok {
		return
	}
	sc, err := s.Store.DeleteLayer(c.Request.Context(), id.WorkspaceID, sid, lid)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.layer.delete", "schedule", sid.String(), map[string]any{"layer_id": lid.String()})
	c.JSON(http.StatusOK, sc)
}

func (s *Server) handleAddOverride(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	var req struct {
		UserID   uuid.UUID `json:"user_id"`
		StartsAt time.Time `json:"starts_at"`
		EndsAt   time.Time `json:"ends_at"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if req.UserID == uuid.Nil || req.StartsAt.IsZero() || req.EndsAt.IsZero() || !req.EndsAt.After(req.StartsAt) {
		respondBadRequest(c, "user_id, starts_at, and ends_at are required and ends_at must be after starts_at")
		return
	}
	sc, err := s.Store.AddOverride(c.Request.Context(), id.WorkspaceID, sid, req.UserID, req.StartsAt, req.EndsAt)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.override.create", "schedule", sid.String(), map[string]any{"user_id": req.UserID.String()})
	c.JSON(http.StatusCreated, sc)
}

func (s *Server) handleDeleteOverride(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	oid, ok := parseUUIDParam(c, "overrideId")
	if !ok {
		return
	}
	sc, err := s.Store.DeleteOverride(c.Request.Context(), id.WorkspaceID, sid, oid)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "schedule.override.delete", "schedule", sid.String(), map[string]any{"override_id": oid.String()})
	c.JSON(http.StatusOK, sc)
}

func toDomainSchedule(sc store.Schedule) schedule.Schedule {
	out := schedule.Schedule{ID: sc.ID, Name: sc.Name, Timezone: sc.Timezone}
	for _, l := range sc.Layers {
		sl := schedule.Layer{ID: l.ID, Name: l.Name, Position: l.Position, Anchor: l.AnchorAt, PeriodDays: l.PeriodDays, HandoverTime: l.HandoverTime}
		for _, m := range l.Members {
			sl.Members = append(sl.Members, schedule.User{ID: m.UserID, Email: m.Email, Name: m.Name})
		}
		out.Layers = append(out.Layers, sl)
	}
	for _, o := range sc.Overrides {
		out.Overrides = append(out.Overrides, schedule.Override{ID: o.ID, UserID: o.UserID, Email: o.Email, Name: o.Name, StartsAt: o.StartsAt, EndsAt: o.EndsAt})
	}
	return out
}

func (s *Server) handleOnCall(c *gin.Context) {
	id := identityFrom(c)
	sid, ok := parseUUIDParam(c, "scheduleId")
	if !ok {
		return
	}
	at := s.Clock.Now()
	if raw := c.Query("at"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			respondBadRequest(c, "at must be an RFC3339 timestamp")
			return
		}
		at = parsed.UTC()
	}
	sc, err := s.Store.GetSchedule(c.Request.Context(), id.WorkspaceID, sid)
	if err != nil {
		s.fail(c, err)
		return
	}
	entries, err := schedule.Resolve(toDomainSchedule(sc), at)
	if err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	if entries == nil {
		entries = []schedule.Entry{}
	}
	c.JSON(http.StatusOK, gin.H{"at": at, "entries": entries})
}

// --- escalation policies ---

type stepRequest struct {
	Position     int       `json:"position"`
	DelaySeconds int       `json:"delay_seconds"`
	TargetType   string    `json:"target_type"`
	TargetID     uuid.UUID `json:"target_id"`
}

func toStepInputs(reqs []stepRequest) []store.StepInput {
	out := make([]store.StepInput, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, store.StepInput{Position: r.Position, DelaySeconds: r.DelaySeconds, TargetType: r.TargetType, TargetID: r.TargetID})
	}
	return out
}

func (s *Server) handleListPolicies(c *gin.Context) {
	id := identityFrom(c)
	list, err := s.Store.ListPolicies(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"escalation_policies": list})
}

func (s *Server) handleCreatePolicy(c *gin.Context) {
	id := identityFrom(c)
	var req struct {
		Name  string        `json:"name"`
		Steps []stepRequest `json:"steps"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	p, err := s.Store.CreatePolicy(c.Request.Context(), id.WorkspaceID, req.Name, toStepInputs(req.Steps))
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "policy.create", "escalation_policy", p.ID.String(), map[string]any{"name": p.Name})
	c.JSON(http.StatusCreated, p)
}

func (s *Server) handleUpdatePolicy(c *gin.Context) {
	id := identityFrom(c)
	pid, ok := parseUUIDParam(c, "policyId")
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	p, err := s.Store.UpdatePolicyName(c.Request.Context(), id.WorkspaceID, pid, req.Name)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "policy.update", "escalation_policy", pid.String(), map[string]any{"name": p.Name})
	c.JSON(http.StatusOK, p)
}

func (s *Server) handleDeletePolicy(c *gin.Context) {
	id := identityFrom(c)
	pid, ok := parseUUIDParam(c, "policyId")
	if !ok {
		return
	}
	if err := s.Store.DeletePolicy(c.Request.Context(), id.WorkspaceID, pid); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "policy.delete", "escalation_policy", pid.String(), nil)
	c.Status(http.StatusNoContent)
}

func (s *Server) handlePutSteps(c *gin.Context) {
	id := identityFrom(c)
	pid, ok := parseUUIDParam(c, "policyId")
	if !ok {
		return
	}
	var req struct {
		Steps []stepRequest `json:"steps"`
	}
	if !bindJSON(c, &req) {
		return
	}
	p, err := s.Store.ReplacePolicySteps(c.Request.Context(), id.WorkspaceID, pid, toStepInputs(req.Steps))
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "policy.steps.replace", "escalation_policy", pid.String(), map[string]any{"steps": len(p.Steps)})
	c.JSON(http.StatusOK, p)
}

// --- services ---

func (s *Server) handleListServices(c *gin.Context) {
	id := identityFrom(c)
	list, err := s.Store.ListServices(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"services": list})
}

func (s *Server) handleCreateService(c *gin.Context) {
	id := identityFrom(c)
	var req struct {
		Name               string     `json:"name"`
		EscalationPolicyID *uuid.UUID `json:"escalation_policy_id"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	svc, err := s.Store.CreateService(c.Request.Context(), id.WorkspaceID, req.Name, req.EscalationPolicyID)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "service.create", "service", svc.ID.String(), map[string]any{"name": svc.Name})
	c.JSON(http.StatusCreated, svc)
}

func (s *Server) handleUpdateService(c *gin.Context) {
	id := identityFrom(c)
	svcID, ok := parseUUIDParam(c, "serviceId")
	if !ok {
		return
	}
	var req struct {
		Name               *string         `json:"name"`
		EscalationPolicyID json.RawMessage `json:"escalation_policy_id"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if req.Name != nil {
		*req.Name = strings.TrimSpace(*req.Name)
		if err := validateString("name", *req.Name, 1, 120); err != nil {
			respondBadRequest(c, err.Error())
			return
		}
	}
	setPolicy := false
	var policyID *uuid.UUID
	if len(req.EscalationPolicyID) > 0 {
		setPolicy = true
		if string(req.EscalationPolicyID) != "null" {
			var pid uuid.UUID
			if err := json.Unmarshal(req.EscalationPolicyID, &pid); err != nil {
				respondBadRequest(c, "escalation_policy_id must be a UUID or null")
				return
			}
			policyID = &pid
		}
	}
	svc, err := s.Store.UpdateService(c.Request.Context(), id.WorkspaceID, svcID, req.Name, setPolicy, policyID)
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "service.update", "service", svcID.String(), map[string]any{"name": svc.Name})
	c.JSON(http.StatusOK, svc)
}

func (s *Server) handleDeleteService(c *gin.Context) {
	id := identityFrom(c)
	svcID, ok := parseUUIDParam(c, "serviceId")
	if !ok {
		return
	}
	if err := s.Store.DeleteService(c.Request.Context(), id.WorkspaceID, svcID); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "service.delete", "service", svcID.String(), nil)
	c.Status(http.StatusNoContent)
}

// --- ingest sources ---

func (s *Server) handleListSources(c *gin.Context) {
	id := identityFrom(c)
	list, err := s.Store.ListIngestSources(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ingest_sources": list})
}

func validSourceType(t string) bool {
	return t == "pagerduty" || t == "alertmanager" || t == "uptime_kuma"
}

func (s *Server) sourceEndpoint(typ, key string) string {
	base := strings.TrimRight(s.Cfg.BaseURL, "/")
	switch typ {
	case "pagerduty":
		return base + "/v2/enqueue"
	case "alertmanager":
		return base + "/integrations/alertmanager/" + key
	case "uptime_kuma":
		return base + "/integrations/uptime-kuma/" + key
	}
	return ""
}

func (s *Server) handleCreateSource(c *gin.Context) {
	id := identityFrom(c)
	var req struct {
		ServiceID uuid.UUID `json:"service_id"`
		Type      string    `json:"type"`
		Name      string    `json:"name"`
	}
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.ServiceID == uuid.Nil {
		respondBadRequest(c, "service_id is required")
		return
	}
	if !validSourceType(req.Type) {
		respondBadRequest(c, "type must be pagerduty, alertmanager, or uptime_kuma")
		return
	}
	if err := validateString("name", req.Name, 1, 120); err != nil {
		respondBadRequest(c, err.Error())
		return
	}
	key, err := secure.SourceKey()
	if err != nil {
		s.fail(c, err)
		return
	}
	src, err := s.Store.CreateIngestSource(c.Request.Context(), id.WorkspaceID, req.ServiceID, req.Type, req.Name, key[:8], secure.HashToken(key))
	if err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "ingest_source.create", "ingest_source", src.ID.String(), map[string]any{"type": src.Type})
	c.JSON(http.StatusCreated, store.IngestSourceCreated{IngestSource: src, Key: key, Endpoint: s.sourceEndpoint(src.Type, key)})
}

func (s *Server) handleRotateSource(c *gin.Context) {
	id := identityFrom(c)
	srcID, ok := parseUUIDParam(c, "sourceId")
	if !ok {
		return
	}
	list, err := s.Store.ListIngestSources(c.Request.Context(), id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	typ := ""
	found := false
	for _, src := range list {
		if src.ID == srcID {
			typ, found = src.Type, true
			break
		}
	}
	if !found {
		s.fail(c, store.ErrNotFound)
		return
	}
	key, err := secure.SourceKey()
	if err != nil {
		s.fail(c, err)
		return
	}
	src, err := s.Store.RotateIngestSource(c.Request.Context(), id.WorkspaceID, srcID, key[:8], secure.HashToken(key))
	if err != nil {
		s.fail(c, err)
		return
	}
	_ = typ
	s.audit(c, "ingest_source.rotate", "ingest_source", src.ID.String(), nil)
	c.JSON(http.StatusOK, store.IngestSourceCreated{IngestSource: src, Key: key, Endpoint: s.sourceEndpoint(src.Type, key)})
}

func (s *Server) handleDeleteSource(c *gin.Context) {
	id := identityFrom(c)
	srcID, ok := parseUUIDParam(c, "sourceId")
	if !ok {
		return
	}
	if err := s.Store.DeleteIngestSource(c.Request.Context(), id.WorkspaceID, srcID); err != nil {
		s.fail(c, err)
		return
	}
	s.audit(c, "ingest_source.delete", "ingest_source", srcID.String(), nil)
	c.Status(http.StatusNoContent)
}
