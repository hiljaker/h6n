package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
)

func (s *Server) lookupSource(ctx context.Context, key string) (store.IngestLookup, bool) {
	if key == "" || len(key) > 128 {
		return store.IngestLookup{}, false
	}
	src, err := s.Store.LookupIngestSourceByHash(ctx, secure.HashToken(key))
	if err != nil {
		return store.IngestLookup{}, false
	}
	return src, true
}

func (s *Server) sourceRateOK(src store.IngestLookup) bool {
	rate := s.Cfg.IngestRatePerMin
	if rate <= 0 {
		return true
	}
	return s.limiter.Allow("ingest:"+src.SourceID.String(), rate, rate, s.Clock.Now())
}

// triggerFromIngest creates or updates an incident and the initial capability token.
func (s *Server) triggerFromIngest(ctx context.Context, src store.IngestLookup, dedupeKey, summary, severity string, payload []byte) (store.Incident, bool, error) {
	now := s.Clock.Now().UTC()
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = "Alert received"
	}
	if len([]rune(summary)) > 1000 {
		summary = string([]rune(summary)[:1000])
	}
	severity = normalizeSeverity(severity)
	token, err := secure.RandomToken(24)
	if err != nil {
		return store.Incident{}, false, err
	}
	tokenEnc, err := s.Box.Encrypt(token)
	if err != nil {
		return store.Incident{}, false, err
	}
	sourceID := src.SourceID
	in := store.TriggerInput{
		WorkspaceID: src.WorkspaceID, ServiceID: src.ServiceID, SourceID: &sourceID,
		SourceType: src.Type, DedupeKey: truncate(dedupeKey, 255), Summary: summary, Severity: severity,
		Payload: json.RawMessage(payload), At: now,
		AckTokenEnc: tokenEnc, AckTokenHash: secure.HashToken(token), AckTokenUntil: now.Add(7 * 24 * time.Hour),
	}
	inc, created, err := s.Store.TriggerIncident(ctx, in)
	if err != nil {
		return store.Incident{}, false, err
	}
	if created && s.Metrics != nil {
		s.Metrics.IncidentsTriggered.Inc()
	}
	return inc, created, nil
}

func normalizeSeverity(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical", "error", "warning", "info":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return "error"
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func hashKey(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// --- PagerDuty Events API v2 compatible ---

type pdPayload struct {
	Summary       string         `json:"summary"`
	Source        string         `json:"source"`
	Severity      string         `json:"severity"`
	Timestamp     string         `json:"timestamp"`
	Component     string         `json:"component"`
	Group         string         `json:"group"`
	Class         string         `json:"class"`
	CustomDetails map[string]any `json:"custom_details"`
}

type pdEvent struct {
	RoutingKey  string     `json:"routing_key"`
	EventAction string     `json:"event_action"`
	DedupKey    string     `json:"dedup_key"`
	Payload     *pdPayload `json:"payload"`
}

func (s *Server) handlePDEnqueue(c *gin.Context) {
	var ev pdEvent
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(&ev); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			respondError(c, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body is too large")
			return
		}
		respondError(c, http.StatusBadRequest, "VALIDATION", "invalid JSON body")
		return
	}
	if strings.TrimSpace(ev.RoutingKey) == "" {
		respondError(c, http.StatusBadRequest, "VALIDATION", "routing_key is required")
		return
	}
	src, ok := s.lookupSource(c.Request.Context(), ev.RoutingKey)
	if !ok || src.Type != "pagerduty" {
		respondError(c, http.StatusBadRequest, "INVALID_ROUTING_KEY", "unknown routing_key")
		return
	}
	if !s.sourceRateOK(src) {
		c.Header("Retry-After", "60")
		respondError(c, http.StatusTooManyRequests, "RATE_LIMITED", "too many events for this integration key")
		return
	}
	ctx := c.Request.Context()
	switch ev.EventAction {
	case "trigger":
		if ev.Payload == nil {
			respondError(c, http.StatusBadRequest, "VALIDATION", "payload is required for trigger events")
			return
		}
		summary := strings.TrimSpace(ev.Payload.Summary)
		if summary == "" {
			respondError(c, http.StatusBadRequest, "VALIDATION", "payload.summary is required")
			return
		}
		dedup := strings.TrimSpace(ev.DedupKey)
		if dedup == "" {
			dedup = "auto:" + hashKey(ev.Payload.Source, ev.Payload.Component, summary)
		}
		if len(dedup) > 255 {
			respondError(c, http.StatusBadRequest, "VALIDATION", "dedup_key must be at most 255 characters")
			return
		}
		raw, _ := json.Marshal(ev.Payload)
		if _, _, err := s.triggerFromIngest(ctx, src, dedup, summary, ev.Payload.Severity, raw); err != nil {
			s.fail(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "success", "message": "Event processed", "dedup_key": dedup})
	case "acknowledge", "resolve":
		dedup := strings.TrimSpace(ev.DedupKey)
		if dedup == "" {
			respondError(c, http.StatusBadRequest, "VALIDATION", "dedup_key is required for acknowledge and resolve events")
			return
		}
		incID, err := s.Store.FindActiveIncident(ctx, src.WorkspaceID, src.ServiceID, dedup)
		if err == nil {
			if ev.EventAction == "acknowledge" {
				_, _, err = s.Store.AcknowledgeIncident(ctx, src.WorkspaceID, incID, "ingest", "pagerduty", s.Clock.Now())
			} else {
				_, _, err = s.Store.ResolveIncident(ctx, src.WorkspaceID, incID, "ingest", "pagerduty", s.Clock.Now())
			}
			if err != nil && !errors.Is(err, store.ErrConflict) {
				s.fail(c, err)
				return
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			s.fail(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "success", "message": "Event processed", "dedup_key": dedup})
	default:
		respondError(c, http.StatusBadRequest, "VALIDATION", "event_action must be trigger, acknowledge, or resolve")
	}
}

// --- Alertmanager webhook v4 ---

type amAlert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL"`
	Fingerprint  string            `json:"fingerprint"`
}

type amPayload struct {
	Version           string            `json:"version"`
	GroupKey          string            `json:"groupKey"`
	TruncatedAlerts   int               `json:"truncatedAlerts"`
	Status            string            `json:"status"`
	Receiver          string            `json:"receiver"`
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	Alerts            []amAlert         `json:"alerts"`
}

func alertLabelsKey(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+labels[k])
	}
	return strings.Join(parts, ",")
}

func (s *Server) handleAlertmanager(c *gin.Context) {
	src, ok := s.lookupSource(c.Request.Context(), c.Param("key"))
	if !ok || src.Type != "alertmanager" {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "unknown integration key")
		return
	}
	if !s.sourceRateOK(src) {
		respondError(c, http.StatusTooManyRequests, "RATE_LIMITED", "too many events for this integration key")
		return
	}
	var payload amPayload
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(&payload); err != nil {
		respondError(c, http.StatusBadRequest, "VALIDATION", "invalid Alertmanager payload")
		return
	}
	if payload.Version != "" && payload.Version != "4" {
		respondError(c, http.StatusBadRequest, "VALIDATION", "unsupported Alertmanager webhook version")
		return
	}
	if len(payload.Alerts) == 0 {
		c.JSON(http.StatusAccepted, gin.H{"status": "ok", "processed": 0})
		return
	}
	if len(payload.Alerts) > 100 {
		respondError(c, http.StatusBadRequest, "VALIDATION", "too many alerts in one payload")
		return
	}
	ctx := c.Request.Context()
	processed := 0
	for _, al := range payload.Alerts {
		fp := strings.TrimSpace(al.Fingerprint)
		if fp == "" {
			fp = hashKey(alertLabelsKey(al.Labels))[:32]
		}
		dedup := "am:" + fp
		switch al.Status {
		case "firing":
			summary := strings.TrimSpace(al.Annotations["summary"])
			if summary == "" {
				summary = strings.TrimSpace(al.Labels["alertname"])
			}
			if summary == "" {
				summary = "Alertmanager alert firing"
			}
			severity := al.Labels["severity"]
			raw, _ := json.Marshal(al)
			if _, _, err := s.triggerFromIngest(ctx, src, dedup, summary, severity, raw); err != nil {
				s.fail(c, err)
				return
			}
			processed++
		case "resolved":
			incID, err := s.Store.FindActiveIncident(ctx, src.WorkspaceID, src.ServiceID, dedup)
			if err == nil {
				if _, _, err := s.Store.ResolveIncident(ctx, src.WorkspaceID, incID, "ingest", "alertmanager", s.Clock.Now()); err != nil && !errors.Is(err, store.ErrConflict) {
					s.fail(c, err)
					return
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				s.fail(c, err)
				return
			}
			processed++
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "ok", "processed": processed})
}

// --- Uptime Kuma webhook ---

type kumaPayload struct {
	Heartbeat struct {
		Status int    `json:"status"`
		Msg    string `json:"msg"`
	} `json:"heartbeat"`
	Monitor struct {
		Name string `json:"name"`
	} `json:"monitor"`
	Msg string `json:"msg"`
}

func (s *Server) handleUptimeKuma(c *gin.Context) {
	src, ok := s.lookupSource(c.Request.Context(), c.Param("key"))
	if !ok || src.Type != "uptime_kuma" {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "unknown integration key")
		return
	}
	if !s.sourceRateOK(src) {
		respondError(c, http.StatusTooManyRequests, "RATE_LIMITED", "too many events for this integration key")
		return
	}
	var payload kumaPayload
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(&payload); err != nil {
		respondError(c, http.StatusBadRequest, "VALIDATION", "invalid Uptime Kuma payload")
		return
	}
	name := strings.TrimSpace(payload.Monitor.Name)
	if name == "" {
		respondError(c, http.StatusBadRequest, "VALIDATION", "monitor.name is required")
		return
	}
	dedup := "kuma:" + name
	ctx := c.Request.Context()
	switch payload.Heartbeat.Status {
	case 0: // down
		summary := name + " is down"
		if msg := strings.TrimSpace(payload.Msg); msg != "" {
			summary += ": " + msg
		}
		raw, _ := json.Marshal(payload)
		if _, _, err := s.triggerFromIngest(ctx, src, dedup, summary, "error", raw); err != nil {
			s.fail(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "ok"})
	case 1: // up
		incID, err := s.Store.FindActiveIncident(ctx, src.WorkspaceID, src.ServiceID, dedup)
		if err == nil {
			if _, _, err := s.Store.ResolveIncident(ctx, src.WorkspaceID, incID, "ingest", "uptime_kuma", s.Clock.Now()); err != nil && !errors.Is(err, store.ErrConflict) {
				s.fail(c, err)
				return
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			s.fail(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "ok"})
	default:
		c.JSON(http.StatusAccepted, gin.H{"status": "ignored"})
	}
}

var _ = fmt.Sprintf
var _ = io.EOF
var _ = uuid.Nil
