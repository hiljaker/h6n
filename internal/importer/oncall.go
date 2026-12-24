package importer

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type oncallUser struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

func (u oncallUser) mail() string {
	if strings.Contains(u.Email, "@") {
		return strings.ToLower(strings.TrimSpace(u.Email))
	}
	if strings.Contains(u.Username, "@") {
		return strings.ToLower(strings.TrimSpace(u.Username))
	}
	return ""
}

type oncallShift struct {
	Name     string       `json:"name"`
	Type     string       `json:"type"`
	TimeZone string       `json:"time_zone"`
	Start    string       `json:"start"`
	Duration int          `json:"duration"`
	Users    []oncallUser `json:"users"`
}

type oncallSchedule struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	TimeZone     string        `json:"time_zone"`
	OnCallShifts []oncallShift `json:"on_call_shifts"`
	Shifts       []oncallShift `json:"shifts"`
}

type oncallEscalationPolicy struct {
	ID                       string   `json:"id"`
	Name                     string   `json:"name"`
	Step                     int      `json:"step"`
	Type                     string   `json:"type"`
	NotifyOnCallFromSchedule string   `json:"notify_on_call_from_schedule"`
	NotifyToUsersQueue       []string `json:"notify_to_users_queue"`
}

type oncallChain struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	EscalationPolicies []string `json:"escalation_policies"`
}

type oncallList[T any] struct {
	Count   int `json:"count"`
	Results []T `json:"results"`
}

// PlanOnCall fetches Grafana OnCall configuration and returns an import plan
// without modifying the workspace.
func PlanOnCall(ctx context.Context, baseURL, apiToken string) (*Report, error) {
	base, err := trimBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(apiToken) == "" {
		return nil, fmt.Errorf("OnCall API token is required")
	}
	client := newHTTPClient()
	headers := map[string]string{"Authorization": "Bearer " + apiToken}
	rep := &Report{Source: "grafana-oncall", Schedules: []SchedulePlan{}, EscalationPolicies: []PolicyPlan{}}

	var usersResp oncallList[oncallUser]
	if err := getJSON(ctx, client, base+"/api/v1/users?limit=100", headers, &usersResp); err != nil {
		return nil, fmt.Errorf("fetch users: %w", err)
	}
	if usersResp.Count > len(usersResp.Results) {
		rep.warn("users: fetched %d of %d; remaining users are not imported", len(usersResp.Results), usersResp.Count)
	}
	userByID := map[string]oncallUser{}
	emails := []string{}
	for _, u := range usersResp.Results {
		userByID[u.ID] = u
		if m := u.mail(); m != "" {
			emails = append(emails, m)
		}
	}
	rep.MatchedMembers = uniqueSorted(emails)

	var schedulesResp oncallList[oncallSchedule]
	if err := getJSON(ctx, client, base+"/api/v1/schedules?limit=100", headers, &schedulesResp); err != nil {
		return nil, fmt.Errorf("fetch schedules: %w", err)
	}
	if schedulesResp.Count > len(schedulesResp.Results) {
		rep.warn("schedules: fetched %d of %d; remaining schedules are not imported", len(schedulesResp.Results), schedulesResp.Count)
	}
	for _, sc := range schedulesResp.Results {
		tz := strings.TrimSpace(sc.TimeZone)
		if tz == "" {
			tz = "UTC"
		}
		loc, err := time.LoadLocation(tz)
		if err != nil {
			rep.warn("schedule %q has invalid timezone %q; using UTC", sc.Name, tz)
			tz = "UTC"
			loc = time.UTC
		}
		shifts := sc.OnCallShifts
		if len(shifts) == 0 {
			shifts = sc.Shifts
		}
		sp := SchedulePlan{Name: sc.Name, Timezone: tz, Layers: []LayerPlan{}, Overrides: []OverridePlan{}}
		for i, sh := range shifts {
			anchor, err := parseOnCallTime(sh.Start)
			if err != nil || anchor.IsZero() {
				rep.warn("schedule %q shift %q: unsupported start %q; skipped", sc.Name, sh.Name, sh.Start)
				continue
			}
			periodDays := sh.Duration / 86400
			if periodDays < 1 {
				periodDays = 1
			}
			if periodDays > 366 {
				rep.warn("schedule %q shift %q: duration %ds exceeds 366 days; clamped", sc.Name, sh.Name, sh.Duration)
				periodDays = 366
			}
			if sh.Duration > 0 && sh.Duration%86400 != 0 {
				rep.warn("schedule %q shift %q: sub-day duration %ds is approximated to %d day(s)", sc.Name, sh.Name, sh.Duration, periodDays)
			}
			members := []string{}
			for _, u := range sh.Users {
				full := u
				if full.ID != "" {
					if known, ok := userByID[u.ID]; ok {
						if full.Email == "" {
							full.Email = known.Email
						}
						if full.Username == "" {
							full.Username = known.Username
						}
					}
				}
				if mail := full.mail(); mail != "" {
					members = append(members, mail)
				} else {
					rep.warn("schedule %q shift %q: user %q has no email; skipped", sc.Name, sh.Name, u.DisplayName)
				}
			}
			members = uniqueSorted(members)
			if len(members) == 0 {
				rep.warn("schedule %q shift %q: no mappable members; skipped", sc.Name, sh.Name)
				continue
			}
			name := sh.Name
			if strings.TrimSpace(name) == "" {
				name = fmt.Sprintf("Rotation %d", i+1)
			}
			sp.Layers = append(sp.Layers, LayerPlan{
				Name: name, AnchorAt: anchor.UTC(), PeriodDays: periodDays,
				HandoverTime: anchor.In(loc).Format("15:04"), MemberEmails: members,
			})
		}
		if len(sp.Layers) == 0 {
			rep.warn("schedule %q skipped: no mappable rotation shifts", sc.Name)
			continue
		}
		rep.Schedules = append(rep.Schedules, sp)
		// OnCall schedules do not expose overrides through this importer path.
	}

	var chainsResp oncallList[oncallChain]
	chainsErr := getJSON(ctx, client, base+"/api/v1/escalation_chains?limit=100", headers, &chainsResp)
	var policiesResp oncallList[oncallEscalationPolicy]
	policiesErr := getJSON(ctx, client, base+"/api/v1/escalation_policies?limit=100", headers, &policiesResp)
	if chainsErr != nil && policiesErr != nil {
		rep.warn("escalation policies not imported: %v; %v", chainsErr, policiesErr)
		return rep, nil
	}
	if chainsErr != nil {
		rep.warn("escalation chains unavailable (%v); importing flat escalation policies by name", chainsErr)
		for i, p := range policiesResp.Results {
			name := strings.TrimSpace(p.Name)
			if name == "" {
				name = fmt.Sprintf("Escalation policy %d", i+1)
			}
			rep.EscalationPolicies = append(rep.EscalationPolicies, PolicyPlan{Name: name, Steps: []StepPlan{onCallStep(p, userByID, rep)}})
		}
		return rep, nil
	}
	policyByID := map[string]oncallEscalationPolicy{}
	if policiesErr == nil {
		for _, p := range policiesResp.Results {
			policyByID[p.ID] = p
		}
	}
	scheduleNameByID := map[string]string{}
	for _, sc := range schedulesResp.Results {
		scheduleNameByID[sc.ID] = sc.Name
	}
	for _, ch := range chainsResp.Results {
		steps := []StepPlan{}
		seen := map[string]bool{}
		// Chain policy references may be IDs, or policies may carry the chain name.
		for _, pid := range ch.EscalationPolicies {
			if p, ok := policyByID[pid]; ok && !seen[pid] {
				seen[pid] = true
				steps = append(steps, onCallStep(p, userByID, rep, scheduleNameByID))
			}
		}
		for _, p := range policiesResp.Results {
			if _, ok := policyByID[p.ID]; ok && !seen[p.ID] && strings.EqualFold(strings.TrimSpace(p.Name), ch.Name) {
				seen[p.ID] = true
				steps = append(steps, onCallStep(p, userByID, rep, scheduleNameByID))
			}
		}
		// Sort by source step value, then remap positions contiguously.
		for i := 1; i < len(steps); i++ {
			for j := i; j > 0 && steps[j].Position < steps[j-1].Position; j-- {
				steps[j], steps[j-1] = steps[j-1], steps[j]
			}
		}
		for i := range steps {
			steps[i].Position = i
		}
		if len(steps) == 0 {
			rep.warn("escalation chain %q has no mappable steps; skipped", ch.Name)
			continue
		}
		rep.EscalationPolicies = append(rep.EscalationPolicies, PolicyPlan{Name: ch.Name, Steps: steps})
	}
	return rep, nil
}

func onCallStep(p oncallEscalationPolicy, users map[string]oncallUser, rep *Report, schedNames ...map[string]string) StepPlan {
	sp := StepPlan{Position: p.Step, DelaySeconds: p.Step}
	if sp.DelaySeconds < 0 {
		sp.DelaySeconds = 0
	}
	if sp.DelaySeconds > 86400 {
		sp.DelaySeconds = 86400
	}
	if strings.TrimSpace(p.NotifyOnCallFromSchedule) != "" {
		ref := p.NotifyOnCallFromSchedule
		if len(schedNames) > 0 {
			if name, ok := schedNames[0][ref]; ok {
				ref = name
			}
		}
		sp.TargetType = "schedule"
		sp.TargetName = ref
		return sp
	}
	if len(p.NotifyToUsersQueue) > 0 {
		uid := p.NotifyToUsersQueue[0]
		if u, ok := users[uid]; ok {
			if mail := u.mail(); mail != "" {
				sp.TargetType = "user"
				sp.TargetName = mail
				return sp
			}
		}
		rep.warn("escalation step %d: user %q could not be mapped to an email; skipped", p.Step, uid)
		return StepPlan{Position: p.Step, TargetType: "unmapped"}
	}
	rep.warn("escalation step %d (type %q): unsupported target; skipped", p.Step, p.Type)
	return StepPlan{Position: p.Step, TargetType: "unmapped"}
}

func parseOnCallTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported time format")
}

var _ = http.MethodGet
