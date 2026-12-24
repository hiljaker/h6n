// Package worker runs the durable escalation and notification loops.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/hiljaker/h6n/internal/clock"
	"github.com/hiljaker/h6n/internal/metrics"
	"github.com/hiljaker/h6n/internal/notify"
	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
)

// Worker processes due escalation steps and notification deliveries.
type Worker struct {
	Store               *store.Store
	Clock               clock.Clock
	Box                 *secure.SecretBox
	Dispatcher          *notify.Dispatcher
	BaseURL             string
	Interval            time.Duration
	MaxDeliveryAttempts int
	Logger              *slog.Logger
	Metrics             *metrics.Metrics
}

type deliveryMeta struct {
	StepPosition int    `json:"step_position"`
	Round        int    `json:"round"`
	TargetName   string `json:"target_name"`
	TargetEmail  string `json:"target_email"`
}

// Run blocks until ctx is canceled. Each tick drains due escalations, then
// attempts deliveries, then sleeps for Interval.
func (w *Worker) Run(ctx context.Context) error {
	if w.Interval <= 0 {
		w.Interval = 2 * time.Second
	}
	w.Logger.Info("worker started", "interval", w.Interval.String())
	ticker := time.NewTicker(w.Interval)
	defer ticker.Stop()
	lastPurge := time.Time{}
	for {
		w.tick(ctx)
		if now := w.Clock.Now(); now.Sub(lastPurge) > time.Hour {
			lastPurge = now
			if err := w.Store.PurgeExpiredSessions(ctx, now); err != nil && ctx.Err() == nil {
				w.Logger.Warn("purge sessions failed", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			w.Logger.Info("worker stopped")
			return nil
		case <-ticker.C:
		}
	}
}

func (w *Worker) tick(ctx context.Context) {
	now := w.Clock.Now()
	for i := 0; i < 200; i++ {
		processed, err := w.Store.ProcessNextEscalation(ctx, now, w.MaxDeliveryAttempts)
		if err != nil {
			if ctx.Err() == nil {
				w.Logger.Error("escalation processing failed", "error", err)
			}
			return
		}
		if !processed {
			break
		}
		if w.Metrics != nil {
			w.Metrics.Escalations.Inc()
		}
	}
	for i := 0; i < 100; i++ {
		claim, ok, err := w.Store.ClaimDueDelivery(ctx, now, 2*time.Minute)
		if err != nil {
			if ctx.Err() == nil {
				w.Logger.Error("claim delivery failed", "error", err)
			}
			return
		}
		if !ok {
			break
		}
		w.deliver(ctx, claim)
	}
}

func (w *Worker) deliver(ctx context.Context, c store.DeliveryClaim) {
	log := w.Logger.With("delivery_id", c.ID.String(), "incident_id", c.IncidentID.String(), "channel", c.ChannelName, "attempt", c.Attempts)
	result := func(name string) {
		if w.Metrics != nil {
			w.Metrics.Deliveries.WithLabelValues(c.ChannelType, name).Inc()
		}
	}
	secret, err := w.Box.Decrypt(c.ChannelSecretEnc)
	if err != nil {
		log.Error("channel secret decrypt failed", "error", err)
		w.markFailed(ctx, c.ID, "channel secret cannot be decrypted")
		result("failed")
		return
	}
	if status, err := w.Store.IncidentStatus(ctx, c.WorkspaceID, c.IncidentID); err != nil || status != "open" {
		if err == nil {
			if cerr := w.Store.CancelSendingDelivery(ctx, c.ID, w.Clock.Now()); cerr != nil {
				log.Warn("cancel delivery failed", "error", cerr)
			}
			log.Info("delivery canceled; incident is no longer open", "incident_status", status)
			result("canceled")
		} else {
			log.Warn("could not verify incident status before delivery", "error", err)
		}
		return
	}
	ackURL := ""
	if enc, err := w.Store.AckTokenEnc(ctx, c.WorkspaceID, c.IncidentID); err == nil {
		if token, err := w.Box.Decrypt(enc); err != nil {
			log.Warn("ack token decrypt failed", "error", err)
		} else if token != "" {
			ackURL = strings.TrimRight(w.BaseURL, "/") + "/ack/" + token
		}
	}
	var meta deliveryMeta
	_ = json.Unmarshal(c.Payload, &meta)
	msg := notify.Message{
		ChannelName: c.ChannelName,
		ChannelType: c.ChannelType,
		Config:      c.ChannelConfig,
		Secret:      secret,
		Workspace:   c.WorkspaceName,
		Service:     c.ServiceName,
		Summary:     c.IncidentSummary,
		Severity:    c.IncidentSeverity,
		Status:      c.IncidentStatus,
		TriggeredAt: c.IncidentTriggered,
		TargetName:  meta.TargetName,
		TargetEmail: meta.TargetEmail,
		AckURL:      ackURL,
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := w.Dispatcher.Send(sendCtx, msg); err != nil {
		if ctx.Err() != nil {
			// Shutting down: release the lease without burning an attempt.
			relCtx, relCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer relCancel()
			if rerr := w.Store.ReleaseDelivery(relCtx, c.ID, w.Clock.Now()); rerr != nil {
				log.Warn("release delivery failed", "error", rerr)
			}
			return
		}
		log.Warn("delivery failed", "error", err, "attempt", c.Attempts)
		w.markFailed(ctx, c.ID, err.Error())
		result("failed")
		return
	}
	if err := w.Store.MarkDeliveryResult(ctx, c.ID, true, "", w.Clock.Now()); err != nil && ctx.Err() == nil {
		log.Error("mark delivery sent failed", "error", err)
		return
	}
	result("sent")
	log.Info("notification sent")
}

func (w *Worker) markFailed(ctx context.Context, id uuid.UUID, reason string) {
	deadlineCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := w.Store.MarkDeliveryResult(deadlineCtx, id, false, reason, w.Clock.Now()); err != nil && !errors.Is(err, context.Canceled) {
		w.Logger.Warn("mark delivery failed", "error", err)
	}
}
