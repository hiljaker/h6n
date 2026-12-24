package importer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPlanOnCall(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux.HandleFunc("/api/v1/users", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		write(w, map[string]any{"count": 2, "results": []map[string]any{
			{"id": "u1", "email": "alice@example.test", "username": "alice"},
			{"id": "u2", "username": "bob@example.test", "email": ""},
		}})
	})
	mux.HandleFunc("/api/v1/schedules", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"count": 1, "results": []map[string]any{{
			"id": "s1", "name": "Primary", "time_zone": "Europe/Berlin",
			"on_call_shifts": []map[string]any{{
				"name": "Weekly", "type": "rolling_users", "start": "2026-01-05T09:00:00+01:00", "duration": 604800,
				"users": []map[string]any{{"id": "u1"}, {"id": "u2"}},
			}},
		}}})
	})
	mux.HandleFunc("/api/v1/escalation_chains", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"count": 1, "results": []map[string]any{{"id": "c1", "name": "Default chain", "escalation_policies": []string{"p2", "p1"}}}})
	})
	mux.HandleFunc("/api/v1/escalation_policies", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"count": 2, "results": []map[string]any{
			{"id": "p1", "step": 0, "type": "notify_on_call", "notify_on_call_from_schedule": "s1"},
			{"id": "p2", "step": 300, "type": "notify_persons", "notify_to_users_queue": []string{"u2"}},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	rep, err := PlanOnCall(context.Background(), srv.URL, "secret-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Schedules) != 1 || len(rep.Schedules[0].Layers) != 1 {
		t.Fatalf("schedules = %+v", rep.Schedules)
	}
	sp := rep.Schedules[0]
	if sp.Timezone != "Europe/Berlin" || sp.Layers[0].PeriodDays != 7 || sp.Layers[0].HandoverTime != "09:00" {
		t.Fatalf("schedule layer = %+v", sp.Layers[0])
	}
	if got := strings.Join(sp.Layers[0].MemberEmails, ","); got != "alice@example.test,bob@example.test" {
		t.Fatalf("members = %q", got)
	}
	if len(rep.EscalationPolicies) != 1 {
		t.Fatalf("policies = %+v", rep.EscalationPolicies)
	}
	steps := rep.EscalationPolicies[0].Steps
	if len(steps) != 2 {
		t.Fatalf("steps = %+v", steps)
	}
	// Sorted by source step: 0 schedule then 300s user.
	if steps[0].TargetType != "schedule" || steps[0].TargetName != "Primary" || steps[0].DelaySeconds != 0 {
		t.Fatalf("step 0 = %+v", steps[0])
	}
	if steps[1].TargetType != "user" || steps[1].TargetName != "bob@example.test" || steps[1].DelaySeconds != 300 {
		t.Fatalf("step 1 = %+v", steps[1])
	}
}

func TestPlanOnCallRejectsBadToken(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "nope", http.StatusUnauthorized) }))
	defer srv.Close()
	if _, err := PlanOnCall(context.Background(), srv.URL, "bad"); err == nil {
		t.Fatal("expected auth failure")
	}
}

func TestPlanOpsgenie(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux.HandleFunc("/v2/users", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "GenieKey test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		write(w, map[string]any{"data": []map[string]any{
			{"id": "u1", "username": "alice@example.test", "fullName": "Alice"},
			{"id": "u2", "username": "bob@example.test", "fullName": "Bob"},
		}})
	})
	mux.HandleFunc("/v2/schedules", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": []map[string]any{{"id": "s1", "name": "Primary", "timezone": "UTC"}}})
	})
	mux.HandleFunc("/v2/schedules/s1", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": map[string]any{
			"id": "s1", "name": "Primary", "timezone": "Europe/Berlin",
			"rotations": []map[string]any{{
				"id": "r1", "name": "Weekly", "startDate": "2026-01-05T09:00:00Z", "type": "weekly", "length": 7,
				"participants": []map[string]any{{"type": "user", "id": "u1"}, {"type": "user", "id": "u2"}},
			}},
		}})
	})
	mux.HandleFunc("/v2/schedules/s1/overrides", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": []map[string]any{{"user": map[string]any{"id": "u2", "username": "bob@example.test"}, "startDate": "2026-01-10T00:00:00Z", "endDate": "2026-01-12T00:00:00Z"}}})
	})
	mux.HandleFunc("/v2/escalations", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": []map[string]any{{"id": "e1", "name": "Default"}}})
	})
	mux.HandleFunc("/v2/escalations/e1", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": map[string]any{
			"id": "e1", "name": "Default",
			"rules": []map[string]any{
				{"recipient": map[string]any{"type": "user", "id": "u1"}, "delay": map[string]any{"timeAmount": 0, "timeUnit": "minutes"}},
				{"recipient": map[string]any{"type": "schedule", "id": "s1"}, "delay": map[string]any{"timeAmount": 5, "timeUnit": "minutes"}},
				{"recipient": map[string]any{"type": "team", "id": "t1"}, "delay": map[string]any{"timeAmount": 10, "timeUnit": "minutes"}},
			},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	rep, err := planOpsgenie(context.Background(), srv.URL, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Schedules) != 1 || len(rep.Schedules[0].Layers) != 1 || len(rep.Schedules[0].Overrides) != 1 {
		t.Fatalf("schedules = %+v warnings=%v", rep.Schedules, rep.Warnings)
	}
	layer := rep.Schedules[0].Layers[0]
	if layer.PeriodDays != 7 || layer.HandoverTime != "10:00" {
		t.Fatalf("layer = %+v (start 09:00Z should be 10:00 Europe/Berlin)", layer)
	}
	if len(rep.EscalationPolicies) != 1 {
		t.Fatalf("policies = %+v", rep.EscalationPolicies)
	}
	steps := rep.EscalationPolicies[0].Steps
	if len(steps) != 2 {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[0].DelaySeconds != 0 || steps[1].DelaySeconds != 300 {
		t.Fatalf("cumulative delays not converted: %+v", steps)
	}
	if steps[1].TargetType != "schedule" || steps[1].TargetName != "Primary" {
		t.Fatalf("schedule target = %+v", steps[1])
	}
	foundTeamWarning := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "team") {
			foundTeamWarning = true
		}
	}
	if !foundTeamWarning {
		t.Fatalf("expected unsupported team warning, got %v", rep.Warnings)
	}
}

func TestFetchOpsAllRejectsCrossHostPaging(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{}, "paging": map[string]any{"next": "https://evil.example/steal"}})
	}))
	defer srv.Close()
	_, err := fetchOpsAll[opsUser](context.Background(), newHTTPClient(), srv.URL, "/v2/users", nil)
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("expected cross-host rejection, got %v", err)
	}
}

var _ = time.Now
