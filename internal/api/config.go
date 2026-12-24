package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/hiljaker/h6n/internal/store"
)

// ConfigDocument is the declarative export/apply document.
type ConfigDocument struct {
	Version            int              `json:"version"`
	Schedules          []ConfigSchedule `json:"schedules"`
	EscalationPolicies []ConfigPolicy   `json:"escalation_policies"`
	Services           []ConfigService  `json:"services"`
	Channels           []ConfigChannel  `json:"channels,omitempty"`
}

type ConfigSchedule struct {
	Name      string           `json:"name"`
	Timezone  string           `json:"timezone"`
	Layers    []ConfigLayer    `json:"layers"`
	Overrides []ConfigOverride `json:"overrides"`
}

type ConfigLayer struct {
	Name         string    `json:"name"`
	AnchorAt     time.Time `json:"anchor_at"`
	PeriodDays   int       `json:"period_days"`
	HandoverTime string    `json:"handover_time"`
	MemberEmails []string  `json:"member_emails"`
}

type ConfigOverride struct {
	UserEmail string    `json:"user_email"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
}

type ConfigPolicy struct {
	Name  string       `json:"name"`
	Steps []ConfigStep `json:"steps"`
}

type ConfigStep struct {
	Position     int    `json:"position"`
	DelaySeconds int    `json:"delay_seconds"`
	TargetType   string `json:"target_type"`
	TargetName   string `json:"target_name"`
}

type ConfigService struct {
	Name             string  `json:"name"`
	EscalationPolicy *string `json:"escalation_policy"`
}

type ConfigChannel struct {
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	IsEnabled bool           `json:"is_enabled"`
	Config    map[string]any `json:"config"`
}

type ConfigApplyResult struct {
	Applied  bool     `json:"applied"`
	Created  int      `json:"created"`
	Updated  int      `json:"updated"`
	Warnings []string `json:"warnings"`
}

func (s *Server) handleExportConfig(c *gin.Context) {
	id := identityFrom(c)
	ctx := c.Request.Context()
	doc := ConfigDocument{Version: 1, Schedules: []ConfigSchedule{}, EscalationPolicies: []ConfigPolicy{}, Services: []ConfigService{}}

	schedules, err := s.Store.ListSchedules(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	for _, sc := range schedules {
		cs := ConfigSchedule{Name: sc.Name, Timezone: sc.Timezone, Layers: []ConfigLayer{}, Overrides: []ConfigOverride{}}
		for _, l := range sc.Layers {
			cl := ConfigLayer{Name: l.Name, AnchorAt: l.AnchorAt, PeriodDays: l.PeriodDays, HandoverTime: l.HandoverTime, MemberEmails: []string{}}
			for _, m := range l.Members {
				cl.MemberEmails = append(cl.MemberEmails, m.Email)
			}
			cs.Layers = append(cs.Layers, cl)
		}
		for _, o := range sc.Overrides {
			cs.Overrides = append(cs.Overrides, ConfigOverride{UserEmail: o.Email, StartsAt: o.StartsAt, EndsAt: o.EndsAt})
		}
		doc.Schedules = append(doc.Schedules, cs)
	}
	policies, err := s.Store.ListPolicies(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	for _, p := range policies {
		cp := ConfigPolicy{Name: p.Name, Steps: []ConfigStep{}}
		for _, st := range p.Steps {
			cp.Steps = append(cp.Steps, ConfigStep{Position: st.Position, DelaySeconds: st.DelaySeconds, TargetType: st.TargetType, TargetName: st.TargetName})
		}
		doc.EscalationPolicies = append(doc.EscalationPolicies, cp)
	}
	services, err := s.Store.ListServices(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	for _, svc := range services {
		cs := ConfigService{Name: svc.Name}
		if svc.EscalationPolicyName != nil {
			cs.EscalationPolicy = svc.EscalationPolicyName
		}
		doc.Services = append(doc.Services, cs)
	}
	channels, err := s.Store.ListChannels(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	for _, ch := range channels {
		cfg := map[string]any{}
		_ = json.Unmarshal(ch.Config, &cfg)
		doc.Channels = append(doc.Channels, ConfigChannel{Name: ch.Name, Type: ch.Type, IsEnabled: ch.IsEnabled, Config: cfg})
	}
	c.JSON(http.StatusOK, doc)
}

func (s *Server) handleApplyConfig(c *gin.Context) {
	id := identityFrom(c)
	var doc ConfigDocument
	if !bindJSON(c, &doc) {
		return
	}
	if doc.Version != 1 {
		respondBadRequest(c, "version must be 1")
		return
	}
	ctx := c.Request.Context()
	result := ConfigApplyResult{Applied: true, Warnings: []string{}}
	if len(doc.Channels) > 0 {
		result.Warnings = append(result.Warnings, "channels are exported for reference only; secrets must be set in the dashboard or API")
	}

	members, err := s.Store.ListMembers(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	memberByEmail := map[string]uuid.UUID{}
	for _, m := range members {
		memberByEmail[strings.ToLower(m.Email)] = m.UserID
	}
	resolveMember := func(email string) (uuid.UUID, error) {
		uid, ok := memberByEmail[strings.ToLower(strings.TrimSpace(email))]
		if !ok {
			return uuid.Nil, fmt.Errorf("unknown workspace member email %q", email)
		}
		return uid, nil
	}

	existingSchedules, err := s.Store.ListSchedules(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	scheduleByName := map[string]store.Schedule{}
	for _, sc := range existingSchedules {
		scheduleByName[sc.Name] = sc
	}

	for _, cs := range doc.Schedules {
		cs.Name = strings.TrimSpace(cs.Name)
		if cs.Name == "" || !validTimezone(cs.Timezone) {
			respondBadRequest(c, "each schedule needs a name and a valid timezone")
			return
		}
		cur, exists := scheduleByName[cs.Name]
		if !exists {
			cur, err = s.Store.CreateSchedule(ctx, id.WorkspaceID, cs.Name, cs.Timezone)
			if err != nil {
				s.fail(c, err)
				return
			}
			result.Created++
		} else {
			if cur.Timezone != cs.Timezone {
				if _, err := s.Store.UpdateSchedule(ctx, id.WorkspaceID, cur.ID, nil, &cs.Timezone); err != nil {
					s.fail(c, err)
					return
				}
				result.Updated++
			}
		}
		// Reconcile layers by name.
		existingLayers := map[string]store.ScheduleLayer{}
		for _, l := range cur.Layers {
			existingLayers[l.Name] = l
		}
		desiredLayers := map[string]bool{}
		for _, cl := range cs.Layers {
			cl.Name = strings.TrimSpace(cl.Name)
			if cl.Name == "" {
				respondBadRequest(c, "layer name is required")
				return
			}
			desiredLayers[cl.Name] = true
			memberIDs := make([]uuid.UUID, 0, len(cl.MemberEmails))
			for _, em := range cl.MemberEmails {
				uid, err := resolveMember(em)
				if err != nil {
					respondBadRequest(c, err.Error())
					return
				}
				memberIDs = append(memberIDs, uid)
			}
			if el, ok := existingLayers[cl.Name]; ok {
				_, err = s.Store.UpdateLayer(ctx, id.WorkspaceID, cur.ID, el.ID, cl.Name, cl.AnchorAt, cl.PeriodDays, cl.HandoverTime, memberIDs)
				if err != nil {
					s.fail(c, err)
					return
				}
				result.Updated++
			} else {
				_, err = s.Store.AddLayer(ctx, id.WorkspaceID, cur.ID, cl.Name, cl.AnchorAt, cl.PeriodDays, cl.HandoverTime, memberIDs)
				if err != nil {
					s.fail(c, err)
					return
				}
				result.Created++
			}
		}
		for name, l := range existingLayers {
			if !desiredLayers[name] {
				if _, err := s.Store.DeleteLayer(ctx, id.WorkspaceID, cur.ID, l.ID); err != nil {
					s.fail(c, err)
					return
				}
				result.Updated++
			}
		}
		// Reconcile overrides by (email, start, end).
		fresh, err := s.Store.GetSchedule(ctx, id.WorkspaceID, cur.ID)
		if err != nil {
			s.fail(c, err)
			return
		}
		type okey struct {
			email      string
			start, end int64
		}
		desired := map[okey]ConfigOverride{}
		for _, o := range cs.Overrides {
			if _, err := resolveMember(o.UserEmail); err != nil {
				respondBadRequest(c, err.Error())
				return
			}
			if !o.EndsAt.After(o.StartsAt) {
				respondBadRequest(c, "override ends_at must be after starts_at")
				return
			}
			desired[okey{strings.ToLower(o.UserEmail), o.StartsAt.Unix(), o.EndsAt.Unix()}] = o
		}
		existingKeys := map[okey]bool{}
		for _, o := range fresh.Overrides {
			k := okey{strings.ToLower(o.Email), o.StartsAt.Unix(), o.EndsAt.Unix()}
			if _, ok := desired[k]; ok {
				existingKeys[k] = true
				continue
			}
			if _, err := s.Store.DeleteOverride(ctx, id.WorkspaceID, cur.ID, o.ID); err != nil {
				s.fail(c, err)
				return
			}
			result.Updated++
		}
		for k, o := range desired {
			if existingKeys[k] {
				continue
			}
			uid, _ := resolveMember(o.UserEmail)
			if _, err := s.Store.AddOverride(ctx, id.WorkspaceID, cur.ID, uid, o.StartsAt, o.EndsAt); err != nil {
				s.fail(c, err)
				return
			}
			result.Created++
		}
	}

	// Policies.
	existingPolicies, err := s.Store.ListPolicies(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	policyByName := map[string]store.EscalationPolicy{}
	for _, p := range existingPolicies {
		policyByName[p.Name] = p
	}
	scheduleIDs := map[string]uuid.UUID{}
	if list, err := s.Store.ListSchedules(ctx, id.WorkspaceID); err == nil {
		for _, sc := range list {
			scheduleIDs[sc.Name] = sc.ID
		}
	}
	for _, cp := range doc.EscalationPolicies {
		cp.Name = strings.TrimSpace(cp.Name)
		if cp.Name == "" {
			respondBadRequest(c, "escalation policy name is required")
			return
		}
		steps := make([]store.StepInput, 0, len(cp.Steps))
		for _, st := range cp.Steps {
			in := store.StepInput{Position: st.Position, DelaySeconds: st.DelaySeconds, TargetType: st.TargetType}
			switch st.TargetType {
			case "user":
				uid, err := resolveMember(st.TargetName)
				if err != nil {
					respondBadRequest(c, err.Error())
					return
				}
				in.TargetID = uid
			case "schedule":
				sid, ok := scheduleIDs[st.TargetName]
				if !ok {
					respondBadRequest(c, fmt.Sprintf("unknown schedule target %q", st.TargetName))
					return
				}
				in.TargetID = sid
			default:
				respondBadRequest(c, "step target_type must be user or schedule")
				return
			}
			steps = append(steps, in)
		}
		if _, exists := policyByName[cp.Name]; exists {
			if _, err := s.Store.ReplacePolicySteps(ctx, id.WorkspaceID, policyByName[cp.Name].ID, steps); err != nil {
				s.fail(c, err)
				return
			}
			result.Updated++
		} else {
			if _, err := s.Store.CreatePolicy(ctx, id.WorkspaceID, cp.Name, steps); err != nil {
				s.fail(c, err)
				return
			}
			result.Created++
		}
	}
	// Reload policies for service mapping.
	policyIDs := map[string]uuid.UUID{}
	if list, err := s.Store.ListPolicies(ctx, id.WorkspaceID); err == nil {
		for _, p := range list {
			policyIDs[p.Name] = p.ID
		}
	}
	existingServices, err := s.Store.ListServices(ctx, id.WorkspaceID)
	if err != nil {
		s.fail(c, err)
		return
	}
	serviceByName := map[string]store.Service{}
	for _, svc := range existingServices {
		serviceByName[svc.Name] = svc
	}
	for _, csvc := range doc.Services {
		csvc.Name = strings.TrimSpace(csvc.Name)
		if csvc.Name == "" {
			respondBadRequest(c, "service name is required")
			return
		}
		var policyID *uuid.UUID
		if csvc.EscalationPolicy != nil && strings.TrimSpace(*csvc.EscalationPolicy) != "" {
			pid, ok := policyIDs[*csvc.EscalationPolicy]
			if !ok {
				respondBadRequest(c, fmt.Sprintf("unknown escalation policy %q", *csvc.EscalationPolicy))
				return
			}
			policyID = &pid
		}
		if _, exists := serviceByName[csvc.Name]; exists {
			svc := serviceByName[csvc.Name]
			if _, err := s.Store.UpdateService(ctx, id.WorkspaceID, svc.ID, nil, true, policyID); err != nil {
				s.fail(c, err)
				return
			}
			result.Updated++
		} else {
			if _, err := s.Store.CreateService(ctx, id.WorkspaceID, csvc.Name, policyID); err != nil {
				s.fail(c, err)
				return
			}
			result.Created++
		}
	}
	s.audit(c, "config.apply", "workspace", id.WorkspaceID.String(), map[string]any{"created": result.Created, "updated": result.Updated})
	c.JSON(http.StatusOK, result)
}
