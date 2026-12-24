// Package seed creates a deterministic demo workspace for local evaluation.
package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
)

// DemoEmail and DemoPassword are the local demo credentials.
const (
	DemoSlug  = "demo"
	DemoEmail = "demo@h6n.local"
	// #nosec G101 -- documented credential for the local demo workspace only; never used for production bootstrap.
	DemoPassword = "h6n-demo-password"
)

// Result describes what the seed created.
type Result struct {
	AlreadySeeded bool
	WorkspaceSlug string
	LoginEmail    string
	LoginPassword string
	RoutingKey    string
	Endpoint      string
}

// Demo creates a workspace with three members, a schedule, an escalation
// policy, a service, a PagerDuty-style source, a log channel, and one open demo
// incident. It is safe to call once per database.
func Demo(ctx context.Context, st *store.Store, box *secure.SecretBox, baseURL, password string, now time.Time) (Result, error) {
	res := Result{WorkspaceSlug: DemoSlug, LoginEmail: DemoEmail, LoginPassword: password}
	if password == "" {
		password = DemoPassword
		res.LoginPassword = password
	}
	if _, err := st.WorkspaceBySlug(ctx, DemoSlug); err == nil {
		res.AlreadySeeded = true
		return res, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return res, err
	}
	hash, err := secure.HashPassword(password)
	if err != nil {
		return res, err
	}
	ws, owner, err := st.CreateWorkspaceWithOwner(ctx, "h6n demo", DemoSlug, DemoEmail, "Demo Owner", hash)
	if err != nil {
		return res, err
	}
	alice, err := st.CreateMember(ctx, ws.ID, "alice@h6n.local", "Alice Chen", hash, store.RoleResponder)
	if err != nil {
		return res, err
	}
	bob, err := st.CreateMember(ctx, ws.ID, "bob@h6n.local", "Bob Martins", hash, store.RoleResponder)
	if err != nil {
		return res, err
	}
	if _, err := st.CreateChannel(ctx, ws.ID, "Delivery log (demo)", "log", true, json.RawMessage(`{}`), ""); err != nil {
		return res, err
	}
	sc, err := st.CreateSchedule(ctx, ws.ID, "Primary on-call", "Europe/Berlin")
	if err != nil {
		return res, err
	}
	// Anchor on a Monday 09:00 Berlin time so weekly handovers line up.
	anchor := time.Date(2026, 1, 5, 9, 0, 0, 0, time.FixedZone("CET", 3600))
	sc, err = st.AddLayer(ctx, ws.ID, sc.ID, "Weekly rotation", anchor, 7, "09:00", []uuid.UUID{owner.ID, alice.UserID, bob.UserID})
	if err != nil {
		return res, err
	}
	policy, err := st.CreatePolicy(ctx, ws.ID, "Default escalation", []store.StepInput{
		{Position: 0, DelaySeconds: 0, TargetType: "schedule", TargetID: sc.ID},
	})
	if err != nil {
		return res, err
	}
	svc, err := st.CreateService(ctx, ws.ID, "checkout-api", &policy.ID)
	if err != nil {
		return res, err
	}
	key, err := secure.SourceKey()
	if err != nil {
		return res, err
	}
	if _, err := st.CreateIngestSource(ctx, ws.ID, svc.ID, "pagerduty", "Checkout monitoring", key[:8], secure.HashToken(key)); err != nil {
		return res, err
	}
	res.RoutingKey = key
	res.Endpoint = baseURL + "/v2/enqueue"

	// One open incident so the dashboard has something to show immediately.
	token, err := secure.RandomToken(24)
	if err != nil {
		return res, err
	}
	enc, err := box.Encrypt(token)
	if err != nil {
		return res, err
	}
	srcID := uuid.Nil
	_ = srcID
	_, _, err = st.TriggerIncident(ctx, store.TriggerInput{
		WorkspaceID: ws.ID, ServiceID: svc.ID, SourceType: "pagerduty",
		DedupeKey: "demo:checkout-latency", Summary: "Checkout API latency above 2s", Severity: "error",
		Payload: json.RawMessage(`{"source":"demo-seed","note":"synthetic demo incident"}`), At: now,
		AckTokenEnc: enc, AckTokenHash: secure.HashToken(token), AckTokenUntil: now.Add(7 * 24 * time.Hour),
	})
	if err != nil {
		return res, fmt.Errorf("seed demo incident: %w", err)
	}
	return res, nil
}
