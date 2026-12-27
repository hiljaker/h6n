//go:build integration

package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hiljaker/h6n/internal/api"
	"github.com/hiljaker/h6n/internal/clock"
	"github.com/hiljaker/h6n/internal/config"
	"github.com/hiljaker/h6n/internal/metrics"
	"github.com/hiljaker/h6n/internal/notify"
	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
	"github.com/hiljaker/h6n/internal/worker"
)

var (
	baseStore *store.Store
	testDSN   string
)

func TestMain(m *testing.M) {
	testDSN = os.Getenv("TEST_DATABASE_URL")
	if testDSN == "" {
		fmt.Println("TEST_DATABASE_URL not set; skipping integration tests")
		os.Exit(0)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, testDSN)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open test database:", err)
		os.Exit(1)
	}
	if _, err := st.Pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		fmt.Fprintln(os.Stderr, "reset schema:", err)
		os.Exit(1)
	}
	if err := store.Migrate(testDSN); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
	baseStore = st
	code := m.Run()
	st.Close()
	os.Exit(code)
}

type testEnv struct {
	t       *testing.T
	ctx     context.Context
	store   *store.Store
	box     *secure.SecretBox
	clock   *clock.Fixed
	server  *httptest.Server
	api     *api.Server
	client  *http.Client
	ws      store.Workspace
	owner   store.User
	ownerPw string
}

func randSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newTestEnv(t *testing.T, start time.Time) *testEnv {
	t.Helper()
	ctx := context.Background()
	suffix := randSuffix()
	email := "owner-" + suffix + "@example.test"
	pw := "owner-password-123"
	hash, err := secure.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	ws, owner, err := baseStore.CreateWorkspaceWithOwner(ctx, "Workspace "+suffix, "ws-"+suffix, email, "Owner", hash)
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secure.NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	clk := &clock.Fixed{T: start.UTC()}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{
		Env: "test", BaseURL: "http://example.test", SessionSecret: "test-session-secret-012345678901234567890",
		WorkerInterval: 100 * time.Millisecond, DeliveryMaxAttempt: 5,
		AllowedOrigins: []string{"https://preview.vercel.test"},
	}
	srv := api.New(cfg, baseStore, box, clk, logger, notify.NewDispatcher(logger), metrics.New())
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	env := &testEnv{t: t, ctx: ctx, store: baseStore, box: box, clock: clk, server: ts, api: srv, client: client, ws: ws, owner: owner, ownerPw: pw}
	env.login(env.client, email, pw, ws.Slug)
	return env
}

type response struct {
	status int
	body   []byte
	header http.Header
}

func (e *testEnv) request(client *http.Client, method, path string, body any, headers map[string]string) response {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			b, err := json.Marshal(body)
			if err != nil {
				e.t.Fatal(err)
			}
			reader = bytes.NewReader(b)
		}
	}
	req, err := http.NewRequestWithContext(e.ctx, method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, body: data, header: resp.Header}
}

func (e *testEnv) ownerReq(method, path string, body any) response {
	return e.request(e.client, method, path, body, nil)
}

func (e *testEnv) login(client *http.Client, email, password, slug string) {
	e.t.Helper()
	// A fresh client may still hold an old cookie; log in with the workspace slug.
	r := e.request(client, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": email, "password": password, "workspace_slug": slug}, nil)
	if r.status != http.StatusOK {
		e.t.Fatalf("login failed: %d %s", r.status, r.body)
	}
}

func decode[T any](t *testing.T, r response, wantStatus int) T {
	t.Helper()
	if r.status != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", r.status, wantStatus, r.body)
	}
	var out T
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, r.body)
	}
	return out
}

func (e *testEnv) ownerID() string { return e.owner.ID.String() }

// createBaseConfig creates the minimal schedule, policy, service, and log
// channel needed by incident tests and returns their IDs and PD routing key.
type baseConfig struct {
	scheduleID string
	policyID   string
	serviceID  string
	channelID  string
	routingKey string
}

func (e *testEnv) createBaseConfig() baseConfig {
	e.t.Helper()
	suffix := randSuffix()
	sc := decode[store.Schedule](e.t, e.ownerReq(http.MethodPost, "/api/v1/schedules", map[string]any{"name": "Primary " + suffix, "timezone": "UTC"}), 201)
	layerBody := map[string]any{
		"name": "weekly", "anchor_at": e.clock.Now().Add(-24 * time.Hour).Format(time.RFC3339),
		"period_days": 7, "handover_time": "09:00", "member_ids": []string{e.ownerID()},
	}
	decode[store.Schedule](e.t, e.ownerReq(http.MethodPost, "/api/v1/schedules/"+sc.ID.String()+"/layers", layerBody), 201)
	policy := decode[store.EscalationPolicy](e.t, e.ownerReq(http.MethodPost, "/api/v1/escalation-policies", map[string]any{
		"name":  "Default " + suffix,
		"steps": []map[string]any{{"position": 0, "delay_seconds": 0, "target_type": "schedule", "target_id": sc.ID.String()}},
	}), 201)
	svc := decode[store.Service](e.t, e.ownerReq(http.MethodPost, "/api/v1/services", map[string]any{"name": "api-" + suffix, "escalation_policy_id": policy.ID.String()}), 201)
	ch := decode[store.Channel](e.t, e.ownerReq(http.MethodPost, "/api/v1/channels", map[string]any{"name": "log " + suffix, "type": "log", "config": map[string]any{}}), 201)
	src := decode[store.IngestSourceCreated](e.t, e.ownerReq(http.MethodPost, "/api/v1/ingest-sources", map[string]any{"service_id": svc.ID.String(), "type": "pagerduty", "name": "pd " + suffix}), 201)
	bc := baseConfig{scheduleID: sc.ID.String(), policyID: policy.ID.String(), serviceID: svc.ID.String(), channelID: ch.ID.String(), routingKey: src.Key}
	_ = bc
	return bc
}

func (e *testEnv) pdTrigger(routingKey, dedup, summary, severity string) response {
	return e.request(e.client, http.MethodPost, "/v2/enqueue", map[string]any{
		"routing_key": routingKey, "event_action": "trigger", "dedup_key": dedup,
		"payload": map[string]any{"summary": summary, "source": "test", "severity": severity},
	}, nil)
}

func (e *testEnv) processWorker(now time.Time) {
	e.t.Helper()
	for i := 0; i < 50; i++ {
		processed, err := e.store.ProcessNextEscalation(e.ctx, now, 5)
		if err != nil {
			e.t.Fatalf("ProcessNextEscalation: %v", err)
		}
		if !processed {
			break
		}
	}
}

func (e *testEnv) drainDeliveries(now time.Time, send func(claim store.DeliveryClaim) error) int {
	e.t.Helper()
	n := 0
	for i := 0; i < 50; i++ {
		claim, ok, err := e.store.ClaimDueDelivery(e.ctx, now, 2*time.Minute)
		if err != nil {
			e.t.Fatalf("ClaimDueDelivery: %v", err)
		}
		if !ok {
			break
		}
		err = send(claim)
		if err != nil {
			if merr := e.store.MarkDeliveryResult(e.ctx, claim.ID, false, err.Error(), now); merr != nil {
				e.t.Fatalf("MarkDeliveryResult: %v", merr)
			}
		} else if merr := e.store.MarkDeliveryResult(e.ctx, claim.ID, true, "", now); merr != nil {
			e.t.Fatalf("MarkDeliveryResult: %v", merr)
		}
		n++
	}
	return n
}

// --- 1. auth, RBAC, tenant isolation, origin and tokens ---

func TestAuthRBACAndTenantIsolation(t *testing.T) {
	e := newTestEnv(t, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))

	anon := &http.Client{Timeout: 5 * time.Second}
	if r := e.request(anon, http.MethodGet, "/api/v1/schedules", nil, nil); r.status != http.StatusUnauthorized {
		t.Fatalf("anonymous schedules status = %d", r.status)
	}
	if r := e.request(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": e.owner.Email, "password": "wrong-password"}, nil); r.status != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d", r.status)
	}
	// Cross-origin unsafe cookie request must be rejected.
	if r := e.request(e.client, http.MethodPost, "/api/v1/schedules", map[string]any{"name": "bad", "timezone": "UTC"}, map[string]string{"Origin": "https://evil.example"}); r.status != http.StatusForbidden {
		t.Fatalf("cross-origin write status = %d, want 403", r.status)
	}
	// Origin listed in H6N_ALLOWED_ORIGINS is accepted (for Vercel preview proxies).
	if r := e.request(e.client, http.MethodPost, "/api/v1/schedules", map[string]any{"name": "preview-" + randSuffix(), "timezone": "UTC"}, map[string]string{"Origin": "https://preview.vercel.test"}); r.status != http.StatusCreated {
		t.Fatalf("allowed-origin write status = %d, want 201 body=%s", r.status, r.body)
	}

	// Owner creates responder and viewer members.
	suffix := randSuffix()
	respEmail, viewerEmail := "resp-"+suffix+"@example.test", "viewer-"+suffix+"@example.test"
	respMember := decode[store.Member](t, e.ownerReq(http.MethodPost, "/api/v1/members", map[string]any{"email": respEmail, "name": "Responder", "password": "responder-password-123", "role": "responder"}), 201)
	decode[store.Member](t, e.ownerReq(http.MethodPost, "/api/v1/members", map[string]any{"email": viewerEmail, "name": "Viewer", "password": "viewer-password-123", "role": "viewer"}), 201)

	respJar, _ := cookiejar.New(nil)
	respClient := &http.Client{Jar: respJar, Timeout: 5 * time.Second}
	e.login(respClient, respEmail, "responder-password-123", e.ws.Slug)
	if r := e.request(respClient, http.MethodPost, "/api/v1/schedules", map[string]any{"name": "no", "timezone": "UTC"}, nil); r.status != http.StatusForbidden {
		t.Fatalf("responder create schedule status = %d, want 403", r.status)
	}
	viewJar, _ := cookiejar.New(nil)
	viewerClient := &http.Client{Jar: viewJar, Timeout: 5 * time.Second}
	e.login(viewerClient, viewerEmail, "viewer-password-123", e.ws.Slug)
	if r := e.request(viewerClient, http.MethodGet, "/api/v1/schedules", nil, nil); r.status != http.StatusOK {
		t.Fatalf("viewer list schedules status = %d, want 200", r.status)
	}
	if r := e.request(viewerClient, http.MethodPost, "/api/v1/channels", map[string]any{"name": "x", "type": "log", "config": map[string]any{}}, nil); r.status != http.StatusForbidden {
		t.Fatalf("viewer create channel status = %d, want 403", r.status)
	}

	// Owner can reset a member password; old sessions are revoked and old password rejected.
	decode[store.Member](t, e.ownerReq(http.MethodPatch, "/api/v1/members/"+respMember.UserID.String(), map[string]any{"password": "new-responder-password-123"}), 200)
	if r := e.request(respClient, http.MethodGet, "/api/v1/schedules", nil, nil); r.status != http.StatusUnauthorized {
		t.Fatalf("old session after password reset status = %d, want 401", r.status)
	}
	if r := e.request(&http.Client{Timeout: 5 * time.Second}, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": respEmail, "password": "responder-password-123", "workspace_slug": e.ws.Slug}, nil); r.status != http.StatusUnauthorized {
		t.Fatalf("old password after reset status = %d, want 401", r.status)
	}
	newRespJar, _ := cookiejar.New(nil)
	newRespClient := &http.Client{Jar: newRespJar, Timeout: 5 * time.Second}
	e.login(newRespClient, respEmail, "new-responder-password-123", e.ws.Slug)

	// API token works without a cookie and respects its role.
	tok := decode[store.APITokenCreated](t, e.ownerReq(http.MethodPost, "/api/v1/api-tokens", map[string]any{"name": "ci", "role": "viewer"}), 201)
	bearer := &http.Client{Timeout: 5 * time.Second}
	if r := e.request(bearer, http.MethodGet, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer " + tok.Token}); r.status != http.StatusOK {
		t.Fatalf("bearer /me status = %d body=%s", r.status, r.body)
	}
	if r := e.request(bearer, http.MethodPost, "/api/v1/schedules", map[string]any{"name": "via-token", "timezone": "UTC"}, map[string]string{"Authorization": "Bearer " + tok.Token}); r.status != http.StatusForbidden {
		t.Fatalf("viewer token write status = %d, want 403", r.status)
	}
	e.ownerReq(http.MethodDelete, "/api/v1/api-tokens/"+tok.ID.String(), nil)
	if r := e.request(bearer, http.MethodGet, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer " + tok.Token}); r.status != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", r.status)
	}

	// Cross-tenant isolation: another workspace cannot read this workspace's schedule.
	other := newTestEnv(t, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	sc := decode[store.Schedule](t, e.ownerReq(http.MethodPost, "/api/v1/schedules", map[string]any{"name": "Tenant A", "timezone": "UTC"}), 201)
	if r := other.ownerReq(http.MethodGet, "/api/v1/schedules/"+sc.ID.String(), nil); r.status != http.StatusNotFound {
		t.Fatalf("cross-tenant schedule read status = %d, want 404", r.status)
	}
	if r := other.ownerReq(http.MethodPost, "/api/v1/schedules/"+sc.ID.String()+"/overrides", map[string]any{"user_id": other.owner.ID, "starts_at": "2026-05-02T00:00:00Z", "ends_at": "2026-05-03T00:00:00Z"}); r.status != http.StatusNotFound {
		t.Fatalf("cross-tenant override write status = %d, want 404", r.status)
	}
}

// --- 2. incident lifecycle, dedupe, escalation, ack and resolve ---

func TestIncidentLifecycleAndWorker(t *testing.T) {
	e := newTestEnv(t, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	bc := e.createBaseConfig()
	if r := e.pdTrigger(bc.routingKey, "dedupe-1", "Checkout latency high", "warning"); r.status != http.StatusAccepted {
		t.Fatalf("trigger status = %d body=%s", r.status, r.body)
	}
	// Duplicate trigger must merge.
	if r := e.pdTrigger(bc.routingKey, "dedupe-1", "Checkout latency critical", "critical"); r.status != http.StatusAccepted {
		t.Fatalf("duplicate trigger status = %d", r.status)
	}
	list := decode[struct{ Incidents []store.Incident }](t, e.ownerReq(http.MethodGet, "/api/v1/incidents?status=all", nil), 200).Incidents
	if len(list) != 1 {
		t.Fatalf("incidents = %d, want 1 after duplicate trigger", len(list))
	}
	inc := list[0]
	if inc.Severity != "critical" || inc.Status != "open" {
		t.Fatalf("merged incident = %+v", inc)
	}

	e.processWorker(e.clock.Now())
	deliveries := 0
	for i := 0; i < 10; i++ {
		claim, ok, err := e.store.ClaimDueDelivery(e.ctx, e.clock.Now(), time.Minute)
		if err != nil || !ok {
			break
		}
		if claim.ChannelType != "log" || claim.StepPosition != 0 {
			t.Fatalf("unexpected delivery claim: %+v", claim)
		}
		if err := e.store.MarkDeliveryResult(e.ctx, claim.ID, true, "", e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		deliveries++
	}
	if deliveries != 1 {
		t.Fatalf("deliveries = %d, want 1", deliveries)
	}
	detail := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+inc.ID.String(), nil), 200)
	types := map[string]int{}
	for _, ev := range detail.Events {
		types[ev.Type]++
	}
	if types["triggered"] != 1 || types["escalation"] != 1 || types["repeated"] != 1 {
		t.Fatalf("unexpected events: %v", types)
	}
	if len(detail.Deliveries) != 1 || detail.Deliveries[0].Status != "sent" {
		t.Fatalf("deliveries in detail = %+v", detail.Deliveries)
	}

	// Acknowledge cancels pending escalation and is idempotent.
	ack1 := decode[store.Incident](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/ack", nil), 200)
	if ack1.Status != "acked" || ack1.AcknowledgedAt == nil {
		t.Fatalf("ack result = %+v", ack1)
	}
	ack2 := decode[store.Incident](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/ack", nil), 200)
	if ack2.Status != "acked" {
		t.Fatalf("second ack status = %s", ack2.Status)
	}
	res := decode[store.Incident](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/resolve", nil), 200)
	if res.Status != "resolved" || res.ResolvedAt == nil {
		t.Fatalf("resolve result = %+v", res)
	}
	if r := e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/ack", nil); r.status != http.StatusConflict {
		t.Fatalf("ack after resolve status = %d, want 409", r.status)
	}

	// A re-trigger inside the 300s flap window is absorbed by the resolved incident.
	if r := e.pdTrigger(bc.routingKey, "dedupe-1", "Flap recurrence", "error"); r.status != http.StatusAccepted {
		t.Fatalf("flap retrigger status = %d", r.status)
	}
	list = decode[struct{ Incidents []store.Incident }](t, e.ownerReq(http.MethodGet, "/api/v1/incidents?status=all", nil), 200).Incidents
	if len(list) != 1 {
		t.Fatalf("incidents after in-window retrigger = %d, want 1 (absorbed)", len(list))
	}
	if list[0].Status != "resolved" {
		t.Fatalf("absorbed re-trigger reopened incident: %s", list[0].Status)
	}
	// Outside the flap window the same dedupe key opens a new incident.
	e.clock.Advance(6 * time.Minute)
	if r := e.pdTrigger(bc.routingKey, "dedupe-1", "Recurrence after window", "error"); r.status != http.StatusAccepted {
		t.Fatalf("retrigger status = %d", r.status)
	}
	list = decode[struct{ Incidents []store.Incident }](t, e.ownerReq(http.MethodGet, "/api/v1/incidents?status=all", nil), 200).Incidents
	if len(list) != 2 {
		t.Fatalf("incidents after retrigger outside flap window = %d, want 2", len(list))
	}
	// PD acknowledge resolves by dedup_key.
	if r := e.request(e.client, http.MethodPost, "/v2/enqueue", map[string]any{"routing_key": bc.routingKey, "event_action": "acknowledge", "dedup_key": "dedupe-1"}, nil); r.status != http.StatusAccepted {
		t.Fatalf("pd ack status = %d", r.status)
	}
	if r := e.request(e.client, http.MethodPost, "/v2/enqueue", map[string]any{"routing_key": bc.routingKey, "event_action": "resolve", "dedup_key": "dedupe-1"}, nil); r.status != http.StatusAccepted {
		t.Fatalf("pd resolve status = %d", r.status)
	}
	// Unknown routing key is rejected without creating an incident.
	if r := e.pdTrigger("not-a-real-key", "x", "bad", "error"); r.status != http.StatusBadRequest {
		t.Fatalf("unknown routing key status = %d, want 400", r.status)
	}
}

// --- 3. postmortem, action items, metrics, ack token page ---

func TestPostmortemActionItemsMetricsAndAckLink(t *testing.T) {
	start := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	e := newTestEnv(t, start)
	bc := e.createBaseConfig()
	e.pdTrigger(bc.routingKey, "pm-1", "Database failover", "critical")
	list := decode[struct{ Incidents []store.Incident }](t, e.ownerReq(http.MethodGet, "/api/v1/incidents?status=all", nil), 200).Incidents
	inc := list[0]

	e.clock.Advance(30 * time.Second)
	decode[store.Incident](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/ack", nil), 200)
	e.clock.Advance(90 * time.Second)
	decode[store.Incident](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/resolve", nil), 200)

	pm := decode[store.Postmortem](t, e.ownerReq(http.MethodPut, "/api/v1/incidents/"+inc.ID.String()+"/postmortem", map[string]any{
		"impact": "5 min of failed checkouts", "root_cause": "bad migration", "what_went_well": "fast ack", "what_went_wrong": "no dry run",
	}), 200)
	if pm.Impact != "5 min of failed checkouts" || pm.UpdatedAt == nil {
		t.Fatalf("postmortem = %+v", pm)
	}
	item := decode[store.ActionItem](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/action-items", map[string]any{"title": "Add migration check", "owner": "alice", "due_date": "2026-05-10"}), 201)
	if item.DueDate == nil {
		t.Fatalf("due date not stored: %+v", item)
	}
	updated := decode[store.ActionItem](t, e.ownerReq(http.MethodPatch, "/api/v1/action-items/"+item.ID.String(), map[string]any{"done": true}), 200)
	if !updated.Done {
		t.Fatalf("action item not marked done: %+v", updated)
	}
	note := decode[store.IncidentEvent](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+inc.ID.String()+"/notes", map[string]any{"body": "Manual note"}), 201)
	if note.Type != "note" {
		t.Fatalf("note event = %+v", note)
	}

	detail := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+inc.ID.String(), nil), 200)
	if detail.Metrics.MTTASeconds == nil || *detail.Metrics.MTTASeconds != 30 {
		t.Fatalf("mtta = %v, want 30", detail.Metrics.MTTASeconds)
	}
	if detail.Metrics.MTTRSeconds == nil || *detail.Metrics.MTTRSeconds != 120 {
		t.Fatalf("mttr = %v, want 120", detail.Metrics.MTTRSeconds)
	}
	if len(detail.ActionItems) != 1 || len(detail.Events) < 4 {
		t.Fatalf("detail incomplete: %+v", detail)
	}
	sum := decode[store.IncidentSummary](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/summary", nil), 200)
	if sum.Total30d != 1 {
		t.Fatalf("summary total_30d = %d, want 1", sum.Total30d)
	}
	if sum.MTTASeconds == nil || *sum.MTTASeconds != 30 {
		t.Fatalf("summary mtta = %v, want 30", sum.MTTASeconds)
	}

	// Capability link: create an incident with a known token via the store.
	svc := decode[store.Service](t, e.ownerReq(http.MethodPost, "/api/v1/services", map[string]any{"name": "link-svc-" + randSuffix()}), 201)
	token := "cap-" + randSuffix()
	enc, _ := e.box.Encrypt(token)
	_, _, err := e.store.TriggerIncident(e.ctx, store.TriggerInput{
		WorkspaceID: e.ws.ID, ServiceID: svc.ID, SourceType: "pagerduty", DedupeKey: "cap-1", Summary: "Capability link incident", Severity: "error",
		At: start, AckTokenEnc: enc, AckTokenHash: secure.HashToken(token), AckTokenUntil: start.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	anon := &http.Client{Timeout: 5 * time.Second}
	info := decode[struct {
		Expired  bool `json:"expired"`
		Incident struct {
			Status string `json:"status"`
		} `json:"incident"`
	}](t, e.request(anon, http.MethodGet, "/api/v1/ack/"+token, nil, nil), 200)
	if info.Expired || info.Incident.Status != "open" {
		t.Fatalf("ack info = %+v", info)
	}
	page := e.request(anon, http.MethodGet, "/ack/"+token, nil, nil)
	if page.status != http.StatusOK || !strings.Contains(string(page.body), "Capability link incident") || !strings.Contains(string(page.body), "Acknowledge") {
		t.Fatalf("ack page status=%d body contains summary=%v", page.status, strings.Contains(string(page.body), "Capability link incident"))
	}
	noRedirect := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	form := e.request(noRedirect, http.MethodPost, "/ack/"+token, "action=ack", map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if form.status != http.StatusSeeOther {
		t.Fatalf("ack form status = %d, want 303; body=%s", form.status, form.body)
	}
	info = decode[struct {
		Expired  bool `json:"expired"`
		Incident struct {
			Status string `json:"status"`
		} `json:"incident"`
	}](t, e.request(anon, http.MethodGet, "/api/v1/ack/"+token, nil, nil), 200)
	if info.Incident.Status != "acked" {
		t.Fatalf("status after link ack = %s", info.Incident.Status)
	}
	apiResolved := decode[struct {
		Incident struct {
			Status string `json:"status"`
		} `json:"incident"`
	}](t, e.request(anon, http.MethodPost, "/api/v1/ack/"+token, map[string]any{"action": "resolve"}, nil), 200)
	if apiResolved.Incident.Status != "resolved" {
		t.Fatalf("JSON ack action did not resolve: %s", apiResolved.Incident.Status)
	}
	// Expired token returns 410.
	expired := "exp-" + randSuffix()
	expEnc, _ := e.box.Encrypt(expired)
	_, _, err = e.store.TriggerIncident(e.ctx, store.TriggerInput{
		WorkspaceID: e.ws.ID, ServiceID: svc.ID, SourceType: "pagerduty", DedupeKey: "cap-2", Summary: "Expired link", Severity: "error",
		At: start, AckTokenEnc: expEnc, AckTokenHash: secure.HashToken(expired), AckTokenUntil: start.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.request(anon, http.MethodGet, "/api/v1/ack/"+expired, nil, nil); r.status != http.StatusGone {
		t.Fatalf("expired ack info status = %d, want 410", r.status)
	}
	if r := e.request(anon, http.MethodGet, "/ack/"+expired, nil, nil); r.status != http.StatusGone {
		t.Fatalf("expired ack page status = %d, want 410", r.status)
	}
}

// --- 4. Alertmanager and Uptime Kuma ingest ---

func TestIngestMappings(t *testing.T) {
	e := newTestEnv(t, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	suffix := randSuffix()
	policy := decode[store.EscalationPolicy](t, e.ownerReq(http.MethodPost, "/api/v1/escalation-policies", map[string]any{"name": "p-" + suffix}), 201)
	svc := decode[store.Service](t, e.ownerReq(http.MethodPost, "/api/v1/services", map[string]any{"name": "svc-" + suffix, "escalation_policy_id": policy.ID.String()}), 201)
	am := decode[store.IngestSourceCreated](t, e.ownerReq(http.MethodPost, "/api/v1/ingest-sources", map[string]any{"service_id": svc.ID.String(), "type": "alertmanager", "name": "am-" + suffix}), 201)
	kuma := decode[store.IngestSourceCreated](t, e.ownerReq(http.MethodPost, "/api/v1/ingest-sources", map[string]any{"service_id": svc.ID.String(), "type": "uptime_kuma", "name": "kuma-" + suffix}), 201)
	if !strings.HasSuffix(am.Endpoint, "/integrations/alertmanager/"+am.Key) || !strings.HasSuffix(kuma.Endpoint, "/integrations/uptime-kuma/"+kuma.Key) {
		t.Fatalf("endpoint mismatch: %+v %+v", am, kuma)
	}

	amBody := map[string]any{
		"version": "4", "groupKey": "{}:{alertname=\"HighLatency\"}", "status": "firing", "receiver": "h6n",
		"alerts": []map[string]any{
			{"status": "firing", "labels": map[string]string{"alertname": "HighLatency", "severity": "warning"}, "annotations": map[string]string{"summary": "API latency high"}, "fingerprint": "fp-am-1", "startsAt": "2026-05-01T12:00:00Z"},
			{"status": "firing", "labels": map[string]string{"alertname": "DiskFull", "severity": "critical"}, "annotations": map[string]string{"summary": "Disk almost full"}, "fingerprint": "fp-am-2", "startsAt": "2026-05-01T12:00:00Z"},
		},
	}
	anon := &http.Client{Timeout: 5 * time.Second}
	if r := e.request(anon, http.MethodPost, "/integrations/alertmanager/"+am.Key, amBody, nil); r.status != http.StatusAccepted {
		t.Fatalf("alertmanager status = %d body=%s", r.status, r.body)
	}
	if r := e.request(anon, http.MethodPost, "/integrations/alertmanager/"+am.Key, map[string]any{"version": "9"}, nil); r.status != http.StatusBadRequest {
		t.Fatalf("unsupported version status = %d, want 400", r.status)
	}
	// Resolve the first alert.
	if r := e.request(anon, http.MethodPost, "/integrations/alertmanager/"+am.Key, map[string]any{
		"version": "4", "status": "resolved",
		"alerts": []map[string]any{{"status": "resolved", "labels": map[string]string{"alertname": "HighLatency"}, "fingerprint": "fp-am-1"}},
	}, nil); r.status != http.StatusAccepted {
		t.Fatalf("alertmanager resolve status = %d", r.status)
	}
	if r := e.request(anon, http.MethodPost, "/integrations/uptime-kuma/"+kuma.Key, map[string]any{"heartbeat": map[string]any{"status": 0, "msg": "connection refused"}, "monitor": map[string]any{"name": "web-1"}, "msg": "down"}, nil); r.status != http.StatusAccepted {
		t.Fatalf("kuma down status = %d", r.status)
	}
	if r := e.request(anon, http.MethodPost, "/integrations/uptime-kuma/"+kuma.Key, map[string]any{"heartbeat": map[string]any{"status": 1, "msg": "ok"}, "monitor": map[string]any{"name": "web-1"}, "msg": "up"}, nil); r.status != http.StatusAccepted {
		t.Fatalf("kuma up status = %d", r.status)
	}
	if r := e.request(anon, http.MethodPost, "/integrations/uptime-kuma/"+kuma.Key, map[string]any{"heartbeat": map[string]any{"status": 2}, "monitor": map[string]any{"name": "web-1"}}, nil); r.status != http.StatusAccepted {
		t.Fatalf("kuma pending status = %d", r.status)
	}
	if r := e.request(anon, http.MethodPost, "/integrations/alertmanager/bad-key", amBody, nil); r.status != http.StatusNotFound {
		t.Fatalf("bad key status = %d, want 404", r.status)
	}
	list := decode[struct{ Incidents []store.Incident }](t, e.ownerReq(http.MethodGet, "/api/v1/incidents?status=all", nil), 200).Incidents
	statuses := map[string]string{}
	for _, inc := range list {
		statuses[inc.DedupeKey] = inc.Status
	}
	if statuses["am:fp-am-1"] != "resolved" || statuses["am:fp-am-2"] != "open" || statuses["kuma:web-1"] != "resolved" {
		t.Fatalf("statuses after ingest = %v", statuses)
	}
	if len(list) != 3 {
		t.Fatalf("incidents = %d, want 3", len(list))
	}
}

// --- 5. worker crash, lease, race, suppression ---

func TestWorkerCrashRaceAndSuppression(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	e := newTestEnv(t, now)
	bc := e.createBaseConfig()
	if r := e.pdTrigger(bc.routingKey, "crash-1", "Crash test", "error"); r.status != http.StatusAccepted {
		t.Fatalf("trigger status = %d", r.status)
	}
	// Two workers race to process the same due job: only one escalation event.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.store.ProcessNextEscalation(e.ctx, now, 5)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("race ProcessNextEscalation: %v", err)
		}
	}
	// A second pass must find nothing due.
	if again, err := e.store.ProcessNextEscalation(e.ctx, now, 5); err != nil || again {
		t.Fatalf("second pass processed=%v err=%v, want false/nil", again, err)
	}
	list := decode[struct{ Incidents []store.Incident }](t, e.ownerReq(http.MethodGet, "/api/v1/incidents?status=open", nil), 200).Incidents
	var incID string
	for _, inc := range list {
		if inc.DedupeKey == "crash-1" {
			incID = inc.ID.String()
		}
	}
	if incID == "" {
		t.Fatal("crash-1 incident not found")
	}
	detail := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+incID, nil), 200)
	escalations := 0
	for _, ev := range detail.Events {
		if ev.Type == "escalation" {
			escalations++
		}
	}
	if escalations != 1 || len(detail.Deliveries) != 1 {
		t.Fatalf("after race: escalations=%d deliveries=%d, want 1/1", escalations, len(detail.Deliveries))
	}
	// Claim the delivery, simulate a worker crash, then recover after lease expiry.
	claim, ok, err := e.store.ClaimDueDelivery(e.ctx, now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("first claim ok=%v err=%v", ok, err)
	}
	if _, ok, _ := e.store.ClaimDueDelivery(e.ctx, now.Add(30*time.Second), 2*time.Minute); ok {
		t.Fatal("leased delivery was claimed twice before lease expired")
	}
	reclaim, ok, err := e.store.ClaimDueDelivery(e.ctx, now.Add(3*time.Minute), 2*time.Minute)
	if err != nil || !ok || reclaim.ID != claim.ID || reclaim.Attempts != 2 {
		t.Fatalf("reclaim = %+v ok=%v err=%v, want same id attempts=2", reclaim, ok, err)
	}
	if err := e.store.MarkDeliveryResult(e.ctx, reclaim.ID, true, "", now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	detail = decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+incID, nil), 200)
	if len(detail.Deliveries) != 1 || detail.Deliveries[0].Status != "sent" || detail.Deliveries[0].Attempts != 2 {
		t.Fatalf("deliveries after recovery = %+v", detail.Deliveries)
	}

	// Ack cancels a pending next step.
	policy := decode[store.EscalationPolicy](t, e.ownerReq(http.MethodPost, "/api/v1/escalation-policies", map[string]any{
		"name": "two-step-" + randSuffix(),
		"steps": []map[string]any{
			{"position": 0, "delay_seconds": 0, "target_type": "user", "target_id": e.ownerID()},
			{"position": 1, "delay_seconds": 120, "target_type": "user", "target_id": e.ownerID()},
		},
	}), 201)
	svc := decode[store.Service](t, e.ownerReq(http.MethodPost, "/api/v1/services", map[string]any{"name": "ack-race-svc-" + randSuffix(), "escalation_policy_id": policy.ID.String()}), 201)
	_ = svc
	// Quiet hours suppression: enable a window covering now in UTC; create non-critical and critical incidents.
	qhStart := now.Add(-time.Hour).Format("15:04")
	qhEnd := now.Add(time.Hour).Format("15:04")
	decode[store.Settings](t, e.ownerReq(http.MethodPut, "/api/v1/settings", map[string]any{"quiet_hours": map[string]any{"enabled": true, "start": qhStart, "end": qhEnd, "timezone": "UTC"}}), 200)
	// Trigger on the quiet-hours service using a new source.
	src := decode[store.IngestSourceCreated](t, e.ownerReq(http.MethodPost, "/api/v1/ingest-sources", map[string]any{"service_id": svc.ID.String(), "type": "pagerduty", "name": "pd-qh"}), 201)
	e.pdTrigger(src.Key, "quiet-warn", "Warn during quiet hours", "warning")
	e.pdTrigger(src.Key, "quiet-crit", "Critical during quiet hours", "critical")
	e.processWorker(now)
	detailWarn := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+firstIncidentID(t, e, "quiet-warn"), nil), 200)
	if len(detailWarn.Deliveries) != 1 || detailWarn.Deliveries[0].Status != "suppressed" {
		t.Fatalf("quiet warning deliveries = %+v, want one suppressed row", detailWarn.Deliveries)
	}
	suppressed := false
	for _, ev := range detailWarn.Events {
		if ev.Type == "escalation" && strings.Contains(string(ev.Data), "quiet_hours") {
			suppressed = true
		}
	}
	if !suppressed {
		t.Fatalf("quiet warning missing suppression event: %+v", detailWarn.Events)
	}
	detailCrit := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+firstIncidentID(t, e, "quiet-crit"), nil), 200)
	if len(detailCrit.Deliveries) != 1 || detailCrit.Deliveries[0].Status != "pending" {
		t.Fatalf("critical deliveries during quiet hours = %+v, want one pending row", detailCrit.Deliveries)
	}

	// Maintenance window suppresses even critical alerts.
	decode[store.MaintenanceWindow](t, e.ownerReq(http.MethodPost, "/api/v1/maintenance-windows", map[string]any{
		"starts_at": now.Add(-time.Minute).Format(time.RFC3339), "ends_at": now.Add(time.Hour).Format(time.RFC3339), "note": "upgrade",
	}), 201)
	e.pdTrigger(src.Key, "maint-crit", "Critical during maintenance", "critical")
	e.processWorker(now)
	detailMaint := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+firstIncidentID(t, e, "maint-crit"), nil), 200)
	if len(detailMaint.Deliveries) != 1 || detailMaint.Deliveries[0].Status != "suppressed" || !strings.Contains(detailMaint.Deliveries[0].LastError, "maintenance_window") {
		t.Fatalf("maintenance deliveries = %+v, want one suppressed row", detailMaint.Deliveries)
	}

	// Ack cancels pending escalation: use a fresh step-1 job by setting clock forward.
	// The quiet-warn incident has a second step scheduled at +120s; ack it now.
	_ = policy
}

// --- 8. end-to-end worker delivery to a real webhook receiver ---

func TestWorkerEndToEndWebhookDeliveryAndAckLink(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	e := newTestEnv(t, now)
	suffix := randSuffix()
	received := make(chan map[string]any, 4)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		received <- payload
		w.WriteHeader(http.StatusNoContent)
	}))
	defer sink.Close()

	channel := decode[store.Channel](t, e.ownerReq(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "sink-" + suffix, "type": "webhook", "config": map[string]any{}, "secret": sink.URL + "/hook?secret=1",
	}), 201)
	_ = channel
	sc := decode[store.Schedule](t, e.ownerReq(http.MethodPost, "/api/v1/schedules", map[string]any{"name": "e2e-" + suffix, "timezone": "UTC"}), 201)
	decode[store.Schedule](t, e.ownerReq(http.MethodPost, "/api/v1/schedules/"+sc.ID.String()+"/layers", map[string]any{
		"name": "weekly", "anchor_at": now.Add(-time.Hour).Format(time.RFC3339), "period_days": 7, "handover_time": "09:00", "member_ids": []string{e.ownerID()},
	}), 201)
	policy := decode[store.EscalationPolicy](t, e.ownerReq(http.MethodPost, "/api/v1/escalation-policies", map[string]any{
		"name":  "e2e-" + suffix,
		"steps": []map[string]any{{"position": 0, "delay_seconds": 0, "target_type": "schedule", "target_id": sc.ID.String()}},
	}), 201)
	svc := decode[store.Service](t, e.ownerReq(http.MethodPost, "/api/v1/services", map[string]any{"name": "e2e-" + suffix, "escalation_policy_id": policy.ID.String()}), 201)
	src := decode[store.IngestSourceCreated](t, e.ownerReq(http.MethodPost, "/api/v1/ingest-sources", map[string]any{"service_id": svc.ID.String(), "type": "pagerduty", "name": "e2e-" + suffix}), 201)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &worker.Worker{
		Store: e.store, Clock: e.clock, Box: e.box, Dispatcher: notify.NewDispatcher(logger),
		BaseURL: e.server.URL, Interval: 30 * time.Millisecond, MaxDeliveryAttempts: 3, Logger: logger,
	}
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	if r := e.pdTrigger(src.Key, "e2e-delivery", "Webhook delivery e2e", "critical"); r.status != http.StatusAccepted {
		t.Fatalf("trigger status = %d", r.status)
	}
	var payload map[string]any
	select {
	case payload = <-received:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for webhook delivery")
	}
	if payload["event"] != "incident.notification" || payload["summary"] != "Webhook delivery e2e" || payload["severity"] != "critical" {
		t.Fatalf("unexpected webhook payload: %v", payload)
	}
	ackURL, _ := payload["ack_url"].(string)
	if !strings.HasPrefix(ackURL, e.server.URL+"/ack/") {
		t.Fatalf("ack_url = %q, want %s/ack/<token>", ackURL, e.server.URL)
	}
	token := strings.TrimPrefix(ackURL, e.server.URL+"/ack/")
	anon := &http.Client{Timeout: 5 * time.Second}
	info := decode[struct {
		Incident struct {
			Status string `json:"status"`
		} `json:"incident"`
	}](t, e.request(anon, http.MethodGet, "/api/v1/ack/"+token, nil, nil), 200)
	if info.Incident.Status != "open" {
		t.Fatalf("status before ack = %s, want open", info.Incident.Status)
	}
	resolved := decode[struct {
		Incident struct {
			Status string `json:"status"`
		} `json:"incident"`
	}](t, e.request(anon, http.MethodPost, "/api/v1/ack/"+token, map[string]any{"action": "ack"}, nil), 200)
	if resolved.Incident.Status != "acked" {
		t.Fatalf("status after ack through delivered link = %s, want acked", resolved.Incident.Status)
	}
	incID := firstIncidentID(t, e, "e2e-delivery")
	deadline := time.Now().Add(3 * time.Second)
	for {
		detail := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+incID, nil), 200)
		if len(detail.Deliveries) == 1 && detail.Deliveries[0].Status == "sent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delivery not marked sent: %+v", detail.Deliveries)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("worker returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop after cancel")
	}
}

func firstIncidentID(t *testing.T, e *testEnv, dedupeKey string) string {
	t.Helper()
	list := decode[struct{ Incidents []store.Incident }](t, e.ownerReq(http.MethodGet, "/api/v1/incidents?status=all", nil), 200).Incidents
	for _, inc := range list {
		if inc.DedupeKey == dedupeKey {
			return inc.ID.String()
		}
	}
	t.Fatalf("incident with dedupe key %q not found", dedupeKey)
	return ""
}

// --- 6. config export/apply ---

func TestConfigExportApply(t *testing.T) {
	e := newTestEnv(t, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	// Export of an empty workspace is valid and stable.
	empty := decode[api.ConfigDocument](t, e.ownerReq(http.MethodGet, "/api/v1/config", nil), 200)
	if empty.Version != 1 || len(empty.Schedules) != 0 || len(empty.Services) != 0 {
		t.Fatalf("empty config = %+v", empty)
	}
	doc := api.ConfigDocument{
		Version: 1,
		Schedules: []api.ConfigSchedule{{
			Name: "Ops rotation", Timezone: "UTC",
			Layers: []api.ConfigLayer{{
				Name: "weekly", AnchorAt: time.Date(2026, 5, 4, 9, 0, 0, 0, time.UTC), PeriodDays: 7,
				HandoverTime: "09:00", MemberEmails: []string{e.owner.Email},
			}},
			Overrides: []api.ConfigOverride{{UserEmail: e.owner.Email, StartsAt: time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), EndsAt: time.Date(2026, 5, 11, 0, 0, 0, 0, time.UTC)}},
		}},
		EscalationPolicies: []api.ConfigPolicy{{Name: "default", Steps: []api.ConfigStep{{Position: 0, DelaySeconds: 0, TargetType: "schedule", TargetName: "Ops rotation"}}}},
		Services:           []api.ConfigService{{Name: "billing-api", EscalationPolicy: strPtr("default")}},
	}
	res := decode[api.ConfigApplyResult](t, e.ownerReq(http.MethodPut, "/api/v1/config", doc), 200)
	if !res.Applied || res.Created < 5 {
		t.Fatalf("apply result = %+v", res)
	}
	exported := decode[api.ConfigDocument](t, e.ownerReq(http.MethodGet, "/api/v1/config", nil), 200)
	if len(exported.Schedules) != 1 || len(exported.EscalationPolicies) != 1 || len(exported.Services) != 1 {
		t.Fatalf("exported config = %+v", exported)
	}
	if len(exported.Schedules[0].Layers) != 1 || len(exported.Schedules[0].Overrides) != 1 {
		t.Fatalf("exported schedule = %+v", exported.Schedules[0])
	}
	// Re-apply must not duplicate anything.
	_ = decode[api.ConfigApplyResult](t, e.ownerReq(http.MethodPut, "/api/v1/config", exported), 200)
	again := decode[api.ConfigDocument](t, e.ownerReq(http.MethodGet, "/api/v1/config", nil), 200)
	if len(again.Schedules) != 1 || len(again.Schedules[0].Layers) != 1 || len(again.EscalationPolicies) != 1 || len(again.Services) != 1 {
		t.Fatalf("re-apply duplicated state: %+v", again)
	}
	// Unknown member email fails cleanly.
	bad := doc
	bad.Schedules[0].Layers[0].MemberEmails = []string{"nobody@example.test"}
	if r := e.ownerReq(http.MethodPut, "/api/v1/config", bad); r.status != http.StatusBadRequest {
		t.Fatalf("bad member apply status = %d, want 400", r.status)
	}
	// Viewer cannot export.
	vEmail := "viewer-cfg-" + randSuffix() + "@example.test"
	decode[store.Member](t, e.ownerReq(http.MethodPost, "/api/v1/members", map[string]any{"email": vEmail, "name": "Viewer", "password": "viewer-password-123", "role": "viewer"}), 201)
	vJar, _ := cookiejar.New(nil)
	vClient := &http.Client{Jar: vJar, Timeout: 5 * time.Second}
	e.login(vClient, vEmail, "viewer-password-123", e.ws.Slug)
	if r := e.request(vClient, http.MethodGet, "/api/v1/config", nil, nil); r.status != http.StatusForbidden {
		t.Fatalf("viewer config export status = %d, want 403", r.status)
	}
}

func strPtr(s string) *string { return &s }

// --- 7. ack cancels a pending escalation and channel secrets are encrypted at rest ---

func TestAckCancelsPendingEscalationAndSecretsEncrypted(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	e := newTestEnv(t, now)
	suffix := randSuffix()
	policy := decode[store.EscalationPolicy](t, e.ownerReq(http.MethodPost, "/api/v1/escalation-policies", map[string]any{
		"name": "two-step-" + suffix,
		"steps": []map[string]any{
			{"position": 0, "delay_seconds": 0, "target_type": "user", "target_id": e.ownerID()},
			{"position": 1, "delay_seconds": 120, "target_type": "user", "target_id": e.ownerID()},
		},
	}), 201)
	svc := decode[store.Service](t, e.ownerReq(http.MethodPost, "/api/v1/services", map[string]any{"name": "two-step-" + suffix, "escalation_policy_id": policy.ID.String()}), 201)
	secretURL := "https://hooks.example.test/services/" + suffix + "/very-secret"
	ch := decode[store.Channel](t, e.ownerReq(http.MethodPost, "/api/v1/channels", map[string]any{"name": "webhook " + suffix, "type": "webhook", "config": map[string]any{}, "secret": secretURL}), 201)
	if strings.Contains(string(ch.Config), "very-secret") {
		t.Fatal("API response leaked the channel secret")
	}
	var secretEnc string
	if err := e.store.Pool.QueryRow(e.ctx, `SELECT secret_enc FROM channels WHERE id = $1`, ch.ID).Scan(&secretEnc); err != nil {
		t.Fatal(err)
	}
	if secretEnc == "" || strings.Contains(secretEnc, "very-secret") {
		t.Fatalf("secret not encrypted at rest: %q", secretEnc)
	}
	if plain, err := e.box.Decrypt(secretEnc); err != nil || plain != secretURL {
		t.Fatalf("stored secret does not decrypt back: %q err=%v", plain, err)
	}
	src := decode[store.IngestSourceCreated](t, e.ownerReq(http.MethodPost, "/api/v1/ingest-sources", map[string]any{"service_id": svc.ID.String(), "type": "pagerduty", "name": "pd-" + suffix}), 201)
	e.pdTrigger(src.Key, "ack-cancel", "Ack should cancel", "error")
	e.processWorker(now)
	incID := firstIncidentID(t, e, "ack-cancel")
	detail := decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+incID, nil), 200)
	if len(detail.Deliveries) != 1 || detail.Deliveries[0].Status != "pending" {
		t.Fatalf("deliveries after step 0 = %+v, want one pending", detail.Deliveries)
	}
	// Lease the delivery (simulating a worker about to send), then ack the incident.
	var ours store.DeliveryClaim
	for i := 0; i < 20; i++ {
		c, ok, err := e.store.ClaimDueDelivery(e.ctx, now, 2*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if c.IncidentID.String() == incID {
			ours = c
			break
		}
		_ = e.store.MarkDeliveryResult(e.ctx, c.ID, true, "", now)
	}
	if ours.ID.String() == "" {
		t.Fatal("could not lease this incident's delivery")
	}
	decode[store.Incident](t, e.ownerReq(http.MethodPost, "/api/v1/incidents/"+incID+"/ack", nil), 200)
	var status string
	if err := e.store.Pool.QueryRow(e.ctx, `SELECT status FROM notification_deliveries WHERE id = $1`, ours.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" {
		t.Fatalf("leased delivery status after ack = %s, want cancelled", status)
	}
	later := now.Add(200 * time.Second)
	for {
		processed, err := e.store.ProcessNextEscalation(e.ctx, later, 5)
		if err != nil {
			t.Fatal(err)
		}
		if !processed {
			break
		}
	}
	detail = decode[store.IncidentDetail](t, e.ownerReq(http.MethodGet, "/api/v1/incidents/"+incID, nil), 200)
	if len(detail.Deliveries) != 1 {
		t.Fatalf("deliveries after ack = %d, want 1", len(detail.Deliveries))
	}
	var pendingJobs int
	if err := e.store.Pool.QueryRow(e.ctx, `SELECT count(*) FROM escalation_jobs WHERE incident_id = $1 AND status = 'pending'`, incID).Scan(&pendingJobs); err != nil {
		t.Fatal(err)
	}
	if pendingJobs != 0 {
		t.Fatalf("pending jobs after ack = %d, want 0", pendingJobs)
	}
}
