// Package importer maps Grafana OnCall and Opsgenie configuration into h6n.
package importer

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/hiljaker/h6n/internal/store"
)

// LayerPlan is an imported rotation layer.
type LayerPlan struct {
	Name         string    `json:"name"`
	AnchorAt     time.Time `json:"anchor_at"`
	PeriodDays   int       `json:"period_days"`
	HandoverTime string    `json:"handover_time"`
	MemberEmails []string  `json:"member_emails"`
}

// OverridePlan is an imported override.
type OverridePlan struct {
	UserEmail string    `json:"user_email"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
}

// SchedulePlan is an imported schedule.
type SchedulePlan struct {
	Name      string         `json:"name"`
	Timezone  string         `json:"timezone"`
	Layers    []LayerPlan    `json:"layers"`
	Overrides []OverridePlan `json:"overrides"`
}

// StepPlan is an imported escalation step.
type StepPlan struct {
	Position     int    `json:"position"`
	DelaySeconds int    `json:"delay_seconds"`
	TargetType   string `json:"target_type"`
	TargetName   string `json:"target_name"`
}

// PolicyPlan is an imported escalation policy.
type PolicyPlan struct {
	Name  string     `json:"name"`
	Steps []StepPlan `json:"steps"`
}

// Report is the preview/apply result.
type Report struct {
	Source             string         `json:"source"`
	Workspace          string         `json:"workspace"`
	Applied            bool           `json:"applied"`
	MatchedMembers     []string       `json:"matched_members"`
	UnmatchedEmails    []string       `json:"unmatched_emails"`
	Schedules          []SchedulePlan `json:"schedules"`
	EscalationPolicies []PolicyPlan   `json:"escalation_policies"`
	Conflicts          []string       `json:"conflicts"`
	Warnings           []string       `json:"warnings"`
	CreatedSchedules   int            `json:"created_schedules"`
	CreatedPolicies    int            `json:"created_policies"`
}

func (r *Report) warn(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

func (r *Report) conflict(format string, args ...any) {
	r.Conflicts = append(r.Conflicts, fmt.Sprintf(format, args...))
}

func uniqueSorted(in []string) []string {
	set := map[string]bool{}
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			set[s] = true
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Apply writes non-conflicting schedules and escalation policies. Existing
// resources with the same name are left untouched and listed as conflicts.
func Apply(ctx context.Context, st *store.Store, ws uuid.UUID, r *Report) error {
	members, err := st.ListMembers(ctx, ws)
	if err != nil {
		return err
	}
	memberByEmail := map[string]uuid.UUID{}
	for _, m := range members {
		memberByEmail[strings.ToLower(m.Email)] = m.UserID
	}
	existingSchedules, err := st.ListSchedules(ctx, ws)
	if err != nil {
		return err
	}
	scheduleByName := map[string]store.Schedule{}
	for _, sc := range existingSchedules {
		scheduleByName[sc.Name] = sc
	}
	existingPolicies, err := st.ListPolicies(ctx, ws)
	if err != nil {
		return err
	}
	policyNames := map[string]bool{}
	for _, p := range existingPolicies {
		policyNames[p.Name] = true
	}

	for i := range r.Schedules {
		sp := &r.Schedules[i]
		if _, exists := scheduleByName[sp.Name]; exists {
			r.conflict("schedule %q already exists; preserved existing", sp.Name)
			continue
		}
		if len(sp.Layers) == 0 {
			r.warn("schedule %q skipped: no mappable rotation layers", sp.Name)
			continue
		}
		sc, err := st.CreateSchedule(ctx, ws, sp.Name, sp.Timezone)
		if err != nil {
			return fmt.Errorf("create schedule %q: %w", sp.Name, err)
		}
		createdLayers := 0
		for _, lp := range sp.Layers {
			ids := make([]uuid.UUID, 0, len(lp.MemberEmails))
			for _, em := range lp.MemberEmails {
				uid, ok := memberByEmail[strings.ToLower(strings.TrimSpace(em))]
				if !ok {
					r.warn("schedule %q layer %q: member %s not in workspace; skipped", sp.Name, lp.Name, em)
					continue
				}
				ids = append(ids, uid)
			}
			if len(ids) == 0 {
				r.warn("schedule %q layer %q skipped: no members matched", sp.Name, lp.Name)
				continue
			}
			if _, err := st.AddLayer(ctx, ws, sc.ID, lp.Name, lp.AnchorAt, lp.PeriodDays, lp.HandoverTime, ids); err != nil {
				return fmt.Errorf("add layer %q to %q: %w", lp.Name, sp.Name, err)
			}
			createdLayers++
		}
		if createdLayers == 0 {
			_ = st.DeleteSchedule(ctx, ws, sc.ID)
			r.warn("schedule %q skipped: no layer had matched members", sp.Name)
			continue
		}
		for _, op := range sp.Overrides {
			uid, ok := memberByEmail[strings.ToLower(strings.TrimSpace(op.UserEmail))]
			if !ok {
				r.warn("schedule %q override for %s skipped: not a workspace member", sp.Name, op.UserEmail)
				continue
			}
			if _, err := st.AddOverride(ctx, ws, sc.ID, uid, op.StartsAt, op.EndsAt); err != nil {
				r.warn("schedule %q override for %s skipped: %v", sp.Name, op.UserEmail, err)
			}
		}
		r.CreatedSchedules++
		scheduleByName[sp.Name] = sc
	}

	for _, pp := range r.EscalationPolicies {
		if policyNames[pp.Name] {
			r.conflict("escalation policy %q already exists; preserved existing", pp.Name)
			continue
		}
		steps := make([]store.StepInput, 0, len(pp.Steps))
		for _, s := range pp.Steps {
			if len(steps) >= 20 {
				r.warn("policy %q: more than 20 mapped steps, extra steps dropped", pp.Name)
				break
			}
			in := store.StepInput{Position: len(steps), DelaySeconds: s.DelaySeconds, TargetType: s.TargetType}
			switch s.TargetType {
			case "user":
				uid, found := memberByEmail[strings.ToLower(strings.TrimSpace(s.TargetName))]
				if !found {
					r.warn("policy %q step %d: user %s not in workspace; step skipped", pp.Name, s.Position, s.TargetName)
					continue
				}
				in.TargetID = uid
			case "schedule":
				sc, ok := scheduleByName[s.TargetName]
				if !ok {
					r.warn("policy %q step %d: schedule %q not found; step skipped", pp.Name, s.Position, s.TargetName)
					continue
				}
				in.TargetID = sc.ID
			default:
				continue
			}
			steps = append(steps, in)
		}
		if _, err := st.CreatePolicy(ctx, ws, pp.Name, steps); err != nil {
			return fmt.Errorf("create policy %q: %w", pp.Name, err)
		}
		r.CreatedPolicies++
		policyNames[pp.Name] = true
	}
	return nil
}
