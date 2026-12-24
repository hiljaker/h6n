package importer

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type opsUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	FullName string `json:"fullName"`
}

func (u opsUser) mail() string {
	if strings.Contains(u.Username, "@") {
		return strings.ToLower(strings.TrimSpace(u.Username))
	}
	return ""
}

type opsList[T any] struct {
	Data   []T `json:"data"`
	Paging struct {
		Next string `json:"next"`
	} `json:"paging"`
}

type opsParticipant struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Username string `json:"username"`
}

type opsRotation struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	StartDate       string           `json:"startDate"`
	EndDate         string           `json:"endDate"`
	Type            string           `json:"type"`
	Length          int              `json:"length"`
	Participants    []opsParticipant `json:"participants"`
	TimeRestriction *struct {
		StartHour int `json:"startHour"`
		EndHour   int `json:"endHour"`
	} `json:"timeRestriction"`
}

type opsSchedule struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Timezone  string        `json:"timezone"`
	Enabled   bool          `json:"enabled"`
	Rotations []opsRotation `json:"rotations"`
}

type opsOverride struct {
	User struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"user"`
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
}

type opsEscalation struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Rules []struct {
		Condition  string `json:"condition"`
		NotifyType string `json:"notifyType"`
		Recipient  struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"recipient"`
		Delay struct {
			TimeAmount int    `json:"timeAmount"`
			TimeUnit   string `json:"timeUnit"`
		} `json:"delay"`
	} `json:"rules"`
}

// PlanOpsgenie fetches Opsgenie users, schedules, overrides, and escalation
// policies and returns an import plan.
func PlanOpsgenie(ctx context.Context, apiKey, region string) (*Report, error) {
	region = strings.ToLower(strings.TrimSpace(region))
	base := "https://api.opsgenie.com"
	switch region {
	case "", "us":
	case "eu":
		base = "https://api.eu.opsgenie.com"
	default:
		return nil, fmt.Errorf("region must be us or eu")
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("opsgenie API key is required")
	}
	return planOpsgenie(ctx, base, apiKey)
}

func planOpsgenie(ctx context.Context, base, apiKey string) (*Report, error) {
	client := newHTTPClient()
	headers := map[string]string{"Authorization": "GenieKey " + apiKey}
	rep := &Report{Source: "opsgenie", Schedules: []SchedulePlan{}, EscalationPolicies: []PolicyPlan{}}

	users, err := fetchOpsAll[opsUser](ctx, client, base, "/v2/users?limit=100", headers)
	if err != nil {
		return nil, fmt.Errorf("fetch users: %w", err)
	}
	userByID := map[string]opsUser{}
	emails := []string{}
	for _, u := range users {
		userByID[u.ID] = u
		if m := u.mail(); m != "" {
			emails = append(emails, m)
		}
	}
	rep.MatchedMembers = uniqueSorted(emails)

	schedules, err := fetchOpsAll[opsSchedule](ctx, client, base, "/v2/schedules?limit=100", headers)
	if err != nil {
		return nil, fmt.Errorf("fetch schedules: %w", err)
	}
	scheduleNameByID := map[string]string{}
	for _, sc := range schedules {
		scheduleNameByID[sc.ID] = sc.Name
	}
	for _, sc := range schedules {
		var detailWrap struct {
			Data opsSchedule `json:"data"`
		}
		if err := getJSON(ctx, client, base+"/v2/schedules/"+url.PathEscape(sc.ID)+"?identifierType=id", headers, &detailWrap); err != nil {
			rep.warn("schedule %q: detail fetch failed: %v", sc.Name, err)
			continue
		}
		detail := detailWrap.Data
		tz := strings.TrimSpace(detail.Timezone)
		if tz == "" {
			tz = strings.TrimSpace(sc.Timezone)
		}
		if tz == "" {
			tz = "UTC"
		}
		loc, err := time.LoadLocation(tz)
		if err != nil {
			rep.warn("schedule %q has invalid timezone %q; using UTC", sc.Name, tz)
			tz, loc = "UTC", time.UTC
		}
		name := sc.Name
		if name == "" {
			name = detail.Name
		}
		sp := SchedulePlan{Name: name, Timezone: tz, Layers: []LayerPlan{}, Overrides: []OverridePlan{}}
		for i, rot := range detail.Rotations {
			if rot.Type == "empty" {
				continue
			}
			anchor, err := parseOnCallTime(rot.StartDate)
			if err != nil {
				rep.warn("schedule %q rotation %q: unsupported startDate %q; skipped", name, rot.Name, rot.StartDate)
				continue
			}
			period := rot.Length
			if period < 1 {
				period = 1
			}
			if period > 366 {
				rep.warn("schedule %q rotation %q: length %d exceeds 366 days; clamped", name, rot.Name, rot.Length)
				period = 366
			}
			members := []string{}
			for _, p := range rot.Participants {
				if p.Type != "user" {
					if p.Type != "" {
						rep.warn("schedule %q rotation %q: participant type %q skipped", name, rot.Name, p.Type)
					}
					continue
				}
				mail := ""
				if u, ok := userByID[p.ID]; ok {
					mail = u.mail()
				}
				if mail == "" && strings.Contains(p.Username, "@") {
					mail = strings.ToLower(strings.TrimSpace(p.Username))
				}
				if mail == "" {
					rep.warn("schedule %q rotation %q: participant %q has no email; skipped", name, rot.Name, p.ID)
					continue
				}
				members = append(members, mail)
			}
			members = uniqueSorted(members)
			if len(members) == 0 {
				rep.warn("schedule %q rotation %q: no mappable users; skipped", name, rot.Name)
				continue
			}
			layerName := rot.Name
			if strings.TrimSpace(layerName) == "" {
				layerName = fmt.Sprintf("Rotation %d", i+1)
			}
			sp.Layers = append(sp.Layers, LayerPlan{
				Name: layerName, AnchorAt: anchor.UTC(), PeriodDays: period,
				HandoverTime: anchor.In(loc).Format("15:04"), MemberEmails: members,
			})
		}
		if len(sp.Layers) == 0 {
			rep.warn("schedule %q skipped: no mappable rotations", name)
			continue
		}
		// Overrides.
		overrides, err := fetchOpsAll[opsOverride](ctx, client, base, "/v2/schedules/"+url.PathEscape(sc.ID)+"/overrides?identifierType=id", headers)
		if err != nil {
			rep.warn("schedule %q: overrides fetch failed: %v", name, err)
		}
		for _, o := range overrides {
			start, err1 := parseOnCallTime(o.StartDate)
			end, err2 := parseOnCallTime(o.EndDate)
			mail := ""
			if u, ok := userByID[o.User.ID]; ok {
				mail = u.mail()
			}
			if mail == "" && strings.Contains(o.User.Username, "@") {
				mail = strings.ToLower(strings.TrimSpace(o.User.Username))
			}
			if err1 != nil || err2 != nil || mail == "" || !end.After(start) {
				rep.warn("schedule %q: override for %q skipped (unmappable fields)", name, o.User.Username)
				continue
			}
			sp.Overrides = append(sp.Overrides, OverridePlan{UserEmail: mail, StartsAt: start.UTC(), EndsAt: end.UTC()})
		}
		rep.Schedules = append(rep.Schedules, sp)
	}

	escalations, err := fetchOpsAll[opsEscalation](ctx, client, base, "/v2/escalations?limit=100", headers)
	if err != nil {
		rep.warn("escalations not imported: %v", err)
		return rep, nil
	}
	for _, es := range escalations {
		var detailWrap struct {
			Data opsEscalation `json:"data"`
		}
		if err := getJSON(ctx, client, base+"/v2/escalations/"+url.PathEscape(es.ID)+"?identifierType=id", headers, &detailWrap); err != nil {
			rep.warn("escalation policy %q: detail fetch failed: %v", es.Name, err)
			continue
		}
		detail := detailWrap.Data
		if detail.Name == "" {
			detail.Name = es.Name
		}
		steps := []StepPlan{}
		prevCumulative := 0
		for i, rule := range detail.Rules {
			cum := prevCumulative + durationSeconds(rule.Delay.TimeAmount, rule.Delay.TimeUnit)
			delta := cum - prevCumulative
			prevCumulative = cum
			if delta < 0 {
				delta = 0
			}
			if delta > 86400 {
				delta = 86400
			}
			sp := StepPlan{Position: i, DelaySeconds: delta}
			switch strings.ToLower(rule.Recipient.Type) {
			case "user":
				mail := ""
				if u, ok := userByID[rule.Recipient.ID]; ok {
					mail = u.mail()
				}
				if mail == "" && strings.Contains(rule.Recipient.Name, "@") {
					mail = strings.ToLower(strings.TrimSpace(rule.Recipient.Name))
				}
				if mail == "" {
					rep.warn("escalation %q rule %d: user recipient has no email; skipped", detail.Name, i)
					continue
				}
				sp.TargetType = "user"
				sp.TargetName = mail
			case "schedule":
				sname, ok := scheduleNameByID[rule.Recipient.ID]
				if !ok {
					sname = rule.Recipient.Name
				}
				if sname == "" {
					rep.warn("escalation %q rule %d: schedule recipient unresolved; skipped", detail.Name, i)
					continue
				}
				sp.TargetType = "schedule"
				sp.TargetName = sname
			default:
				rep.warn("escalation %q rule %d: recipient type %q is not supported; skipped", detail.Name, i, rule.Recipient.Type)
				continue
			}
			steps = append(steps, sp)
		}
		if len(steps) == 0 {
			rep.warn("escalation policy %q has no mappable rules; skipped", detail.Name)
			continue
		}
		for i := range steps {
			steps[i].Position = i
		}
		rep.EscalationPolicies = append(rep.EscalationPolicies, PolicyPlan{Name: detail.Name, Steps: steps})
		rep.warn("escalation policy %q: rule conditions ignored; all rules imported in order", detail.Name)
	}
	return rep, nil
}

func durationSeconds(amount int, unit string) int {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "seconds", "second":
		return amount
	case "minutes", "minute":
		return amount * 60
	case "hours", "hour":
		return amount * 3600
	case "days", "day":
		return amount * 86400
	case "weeks", "week":
		return amount * 7 * 86400
	default:
		return 0
	}
}

// fetchOpsAll follows Opsgenie paging.next links, refusing cross-host URLs.
func fetchOpsAll[T any](ctx context.Context, client *http.Client, base, path string, headers map[string]string) ([]T, error) {
	baseURL, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL")
	}
	next := base + path
	all := []T{}
	for page := 0; page < 20; page++ {
		if next == "" {
			break
		}
		if strings.HasPrefix(next, "/") {
			next = base + next
		}
		u, err := url.Parse(next)
		if err != nil || u.Scheme != baseURL.Scheme || u.Host != baseURL.Host {
			return nil, fmt.Errorf("refusing to follow pagination URL outside %s", baseURL.Host)
		}
		var resp opsList[T]
		if err := getJSON(ctx, client, next, headers, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		next = strings.TrimSpace(resp.Paging.Next)
		if page == 19 && next != "" {
			return nil, fmt.Errorf("pagination limit reached; more data exists than the importer will fetch")
		}
	}
	return all, nil
}
