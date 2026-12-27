// Package api implements the h6n HTTP surface.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/hiljaker/h6n/internal/clock"
	"github.com/hiljaker/h6n/internal/config"
	"github.com/hiljaker/h6n/internal/metrics"
	"github.com/hiljaker/h6n/internal/notify"
	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
	"github.com/hiljaker/h6n/internal/webui"
)

// Server wires HTTP handlers to the store and notification dispatcher.
type Server struct {
	Cfg        config.Config
	Store      *store.Store
	Box        *secure.SecretBox
	Clock      clock.Clock
	Logger     *slog.Logger
	Dispatcher *notify.Dispatcher
	Metrics    *metrics.Metrics
	Engine     *gin.Engine
	limiter    *rateLimiter
}

// New builds the HTTP server and routes.
func New(cfg config.Config, st *store.Store, box *secure.SecretBox, clk clock.Clock, logger *slog.Logger, dispatcher *notify.Dispatcher, m *metrics.Metrics) *Server {
	if m == nil {
		m = metrics.New()
	}
	s := &Server{
		Cfg: cfg, Store: st, Box: box, Clock: clk, Logger: logger, Dispatcher: dispatcher, Metrics: m,
		limiter: newRateLimiter(),
	}
	if cfg.Env != "development" && cfg.Env != "test" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.TestMode)
	}
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	if cfg.TrustProxy {
		_ = r.SetTrustedProxies([]string{"0.0.0.0/0", "::/0"})
	}
	r.UseRawPath = false
	r.Use(s.requestID(), s.recovery(), s.securityHeaders(), s.accessLog())
	s.Engine = r
	s.routes()
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler { return s.Engine }

const ctxIdentity = "h6n_identity"

// audit records an audit event and logs failures without failing the request.
func (s *Server) audit(c *gin.Context, action, entityType, entityID string, data any) {
	id := identityFrom(c)
	ws := uuid.Nil
	actorType, actorID := "system", ""
	if id != nil {
		ws = id.WorkspaceID
		actorType, actorID = id.ActorType, id.ActorID
	}
	if ws == uuid.Nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
	defer cancel()
	if err := s.Store.Audit(ctx, ws, actorType, actorID, action, entityType, entityID, data); err != nil {
		s.Logger.Error("audit write failed", "action", action, "error", err, "request_id", requestIDFrom(c))
	}
}

func identityFrom(c *gin.Context) *store.Identity {
	v, ok := c.Get(ctxIdentity)
	if !ok {
		return nil
	}
	id, _ := v.(*store.Identity)
	return id
}

func (s *Server) routes() {
	r := s.Engine
	r.GET("/healthz", s.handleHealthz)
	r.GET("/readyz", s.handleReadyz)
	r.GET("/metrics", gin.WrapH(promhttp.HandlerFor(s.Metrics.Registry, promhttp.HandlerOpts{})))

	// Public capability page (HTML + form POST).
	public := r.Group("")
	public.Use(s.bodyLimit(1<<20), s.originGuard())
	public.GET("/ack/:token", s.handleAckPage)
	public.POST("/ack/:token", s.limiterMiddleware("ack", 60, 60), s.handleAckPageSubmit)

	// Ingest endpoints authenticate with per-source keys in the body or path.
	ing := r.Group("")
	ing.Use(s.bodyLimit(256 << 10))
	ing.POST("/v2/enqueue", s.handlePDEnqueue)
	ing.POST("/integrations/alertmanager/:key", s.handleAlertmanager)
	ing.POST("/integrations/uptime-kuma/:key", s.handleUptimeKuma)

	v1 := r.Group("/api/v1")
	v1.Use(s.bodyLimit(1<<20), s.originGuard())
	v1.POST("/auth/login", s.limiterMiddleware("login", 10, 10), s.handleLogin)
	v1.POST("/auth/logout", s.handleLogout)
	v1.GET("/ack/:token", s.handleAckInfo)
	v1.POST("/ack/:token", s.limiterMiddleware("ack", 60, 60), s.handleAckAction)
	v1.GET("/ack/:token/", s.handleAckInfo)

	read := v1.Group("")
	read.Use(s.requireAuth(store.RoleViewer))
	{
		read.GET("/me", s.handleMe)
		read.GET("/members", s.handleListMembers)
		read.GET("/settings", s.handleGetSettings)
		read.GET("/maintenance-windows", s.handleListMaintenance)
		read.GET("/channels", s.handleListChannels)
		read.GET("/schedules", s.handleListSchedules)
		read.GET("/schedules/:scheduleId", s.handleGetSchedule)
		read.GET("/schedules/:scheduleId/oncall", s.handleOnCall)
		read.GET("/escalation-policies", s.handleListPolicies)
		read.GET("/services", s.handleListServices)
		read.GET("/ingest-sources", s.handleListSources)
		read.GET("/incidents", s.handleListIncidents)
		read.GET("/incidents/summary", s.handleIncidentSummary)
		read.GET("/incidents/:incidentId", s.handleGetIncident)
		read.GET("/audit-events", s.requireRole(store.RoleAdmin), s.handleListAudit)
		read.GET("/config", s.requireRole(store.RoleAdmin), s.handleExportConfig)
	}

	responder := v1.Group("")
	responder.Use(s.requireAuth(store.RoleResponder))
	{
		responder.POST("/incidents/:incidentId/ack", s.handleAckIncident)
		responder.POST("/incidents/:incidentId/resolve", s.handleResolveIncident)
		responder.POST("/incidents/:incidentId/notes", s.handleAddNote)
		responder.PUT("/incidents/:incidentId/postmortem", s.handlePutPostmortem)
		responder.POST("/incidents/:incidentId/action-items", s.handleAddActionItem)
		responder.PATCH("/action-items/:actionItemId", s.handleUpdateActionItem)
		responder.DELETE("/action-items/:actionItemId", s.handleDeleteActionItem)
	}

	admin := v1.Group("")
	admin.Use(s.requireAuth(store.RoleAdmin))
	{
		admin.POST("/members", s.handleCreateMember)
		admin.PATCH("/members/:memberId", s.handleUpdateMember)
		admin.DELETE("/members/:memberId", s.handleRemoveMember)
		admin.PUT("/settings", s.handlePutSettings)
		admin.POST("/maintenance-windows", s.handleCreateMaintenance)
		admin.DELETE("/maintenance-windows/:windowId", s.handleDeleteMaintenance)
		admin.POST("/channels", s.handleCreateChannel)
		admin.PATCH("/channels/:channelId", s.handleUpdateChannel)
		admin.DELETE("/channels/:channelId", s.handleDeleteChannel)
		admin.POST("/channels/:channelId/test", s.handleTestChannel)
		admin.POST("/schedules", s.handleCreateSchedule)
		admin.PATCH("/schedules/:scheduleId", s.handleUpdateSchedule)
		admin.DELETE("/schedules/:scheduleId", s.handleDeleteSchedule)
		admin.POST("/schedules/:scheduleId/layers", s.handleAddLayer)
		admin.PATCH("/schedules/:scheduleId/layers/:layerId", s.handleUpdateLayer)
		admin.DELETE("/schedules/:scheduleId/layers/:layerId", s.handleDeleteLayer)
		admin.POST("/schedules/:scheduleId/overrides", s.handleAddOverride)
		admin.DELETE("/schedules/:scheduleId/overrides/:overrideId", s.handleDeleteOverride)
		admin.POST("/escalation-policies", s.handleCreatePolicy)
		admin.PATCH("/escalation-policies/:policyId", s.handleUpdatePolicy)
		admin.DELETE("/escalation-policies/:policyId", s.handleDeletePolicy)
		admin.PUT("/escalation-policies/:policyId/steps", s.handlePutSteps)
		admin.POST("/services", s.handleCreateService)
		admin.PATCH("/services/:serviceId", s.handleUpdateService)
		admin.DELETE("/services/:serviceId", s.handleDeleteService)
		admin.POST("/ingest-sources", s.handleCreateSource)
		admin.DELETE("/ingest-sources/:sourceId", s.handleDeleteSource)
		admin.POST("/ingest-sources/:sourceId/rotate", s.handleRotateSource)
		admin.GET("/api-tokens", s.handleListTokens)
		admin.POST("/api-tokens", s.handleCreateToken)
		admin.DELETE("/api-tokens/:tokenId", s.handleRevokeToken)
		admin.PUT("/config", s.handleApplyConfig)
	}

	// Static dashboard (embedded Next.js export). API and ingest routes are
	// matched before this fallback because Gin prioritizes static prefixes.
	r.NoRoute(s.serveWeb)
}

func (s *Server) serveWeb(c *gin.Context) {
	if strings.HasPrefix(c.Request.URL.Path, "/api/") || c.Request.Method != http.MethodGet {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "route not found")
		return
	}
	if strings.HasPrefix(c.Request.URL.Path, "/integrations/") || strings.HasPrefix(c.Request.URL.Path, "/v2/") {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "route not found")
		return
	}
	webui.Serve(c.Writer, c.Request)
}

func (s *Server) handleHealthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) handleReadyz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	if err := s.Store.Pool.Ping(ctx); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable", "database": "error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ready", "database": "ready"})
}

// --- middleware ---

var reqIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s *Server) requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		rid := c.GetHeader("X-Request-ID")
		if !reqIDPattern.MatchString(rid) {
			b := make([]byte, 12)
			if _, err := rand.Read(b); err == nil {
				rid = "req_" + hex.EncodeToString(b)
			} else {
				rid = fmt.Sprintf("req_%d", time.Now().UnixNano())
			}
		}
		c.Set("request_id", rid)
		c.Header("X-Request-ID", rid)
		c.Next()
	}
}

func requestIDFrom(c *gin.Context) string {
	if v, ok := c.Get("request_id"); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func (s *Server) recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				s.Logger.Error("panic recovered", "panic", fmt.Sprint(rec), "request_id", requestIDFrom(c), "path", redactPath(c.Request.URL.Path))
				if !c.Writer.Written() {
					respondError(c, http.StatusInternalServerError, "INTERNAL", "internal server error")
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}

func (s *Server) securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
		if strings.HasPrefix(s.Cfg.BaseURL, "https://") {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Next()
	}
}

// redactPath hides capability tokens embedded in URL paths from logs.
func redactPath(p string) string {
	switch {
	case strings.HasPrefix(p, "/ack/"):
		return "/ack/[redacted]"
	case strings.HasPrefix(p, "/api/v1/ack/"):
		return "/api/v1/ack/[redacted]"
	case strings.HasPrefix(p, "/integrations/alertmanager/"):
		return "/integrations/alertmanager/[redacted]"
	case strings.HasPrefix(p, "/integrations/uptime-kuma/"):
		return "/integrations/uptime-kuma/[redacted]"
	default:
		return p
	}
}

func (s *Server) accessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		status := c.Writer.Status()
		dur := time.Since(start)
		if s.Metrics != nil {
			s.Metrics.HTTPRequests.WithLabelValues(c.Request.Method, route, fmt.Sprintf("%d", status)).Inc()
			s.Metrics.HTTPDuration.WithLabelValues(c.Request.Method, route).Observe(dur.Seconds())
		}
		if route == "/metrics" || route == "/healthz" || route == "/readyz" {
			return
		}
		attrs := []any{
			"request_id", requestIDFrom(c), "method", c.Request.Method, "path", redactPath(c.Request.URL.Path),
			"route", route, "status", status, "duration_ms", dur.Milliseconds(), "client_ip", c.ClientIP(),
		}
		if status >= 500 {
			s.Logger.Error("http request", attrs...)
		} else {
			s.Logger.Info("http request", attrs...)
		}
	}
}

func (s *Server) bodyLimit(max int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, max)
		}
		c.Next()
	}
}

func (s *Server) originGuard() gin.HandlerFunc {
	baseOrigin, ok := config.NormalizeOrigin(s.Cfg.BaseURL)
	if !ok {
		baseOrigin = strings.TrimRight(s.Cfg.BaseURL, "/")
	}
	allowed := make(map[string]bool, len(s.Cfg.AllowedOrigins))
	for _, origin := range s.Cfg.AllowedOrigins {
		allowed[origin] = true
	}
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		origin := strings.TrimSpace(c.GetHeader("Origin"))
		if origin == "" {
			c.Next()
			return
		}
		normalized, ok := config.NormalizeOrigin(origin)
		if !ok {
			respondError(c, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "request origin is not allowed")
			c.Abort()
			return
		}
		reqOrigin := "http://" + c.Request.Host
		if c.Request.TLS != nil || strings.HasPrefix(s.Cfg.BaseURL, "https://") {
			reqOrigin = "https://" + c.Request.Host
		}
		reqNorm, reqOK := config.NormalizeOrigin(reqOrigin)
		matchesRequestHost := reqOK && normalized == reqNorm
		if normalized != baseOrigin && !matchesRequestHost && !allowed[normalized] {
			respondError(c, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "request origin is not allowed")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (s *Server) limiterMiddleware(prefix string, perMinute, burst int) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := prefix + ":" + c.ClientIP()
		if !s.limiter.Allow(key, perMinute, burst, s.Clock.Now()) {
			c.Header("Retry-After", "60")
			respondError(c, http.StatusTooManyRequests, "RATE_LIMITED", "too many requests, try again later")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (s *Server) requireAuth(minRole string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := s.authenticate(c)
		if err != nil {
			c.Header("WWW-Authenticate", "Bearer")
			respondError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
			c.Abort()
			return
		}
		if store.RoleRank(id.Role) < store.RoleRank(minRole) {
			respondError(c, http.StatusForbidden, "FORBIDDEN", "insufficient role for this action")
			c.Abort()
			return
		}
		c.Set(ctxIdentity, id)
		c.Next()
	}
}

func (s *Server) requireRole(minRole string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := identityFrom(c)
		if id == nil || store.RoleRank(id.Role) < store.RoleRank(minRole) {
			respondError(c, http.StatusForbidden, "FORBIDDEN", "insufficient role for this action")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (s *Server) authenticate(c *gin.Context) (*store.Identity, error) {
	if h := c.GetHeader("Authorization"); strings.HasPrefix(h, "Bearer ") {
		token := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		if !strings.HasPrefix(token, "h6n_") {
			return nil, store.ErrNotFound
		}
		id, err := s.Store.LookupAPIToken(c.Request.Context(), secure.HashToken(token), s.Clock.Now())
		if err != nil {
			return nil, err
		}
		return &id, nil
	}
	if cookie, err := c.Cookie("h6n_session"); err == nil && cookie != "" {
		id, err := s.Store.SessionIdentity(c.Request.Context(), secure.HashToken(cookie), s.Clock.Now())
		if err != nil {
			return nil, err
		}
		return &id, nil
	}
	return nil, store.ErrNotFound
}

// --- response helpers ---

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

func respondError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, errorBody{Error: errorDetail{Code: code, Message: message, RequestID: requestIDFrom(c)}})
}

func respondBadRequest(c *gin.Context, message string) {
	respondError(c, http.StatusBadRequest, "VALIDATION", message)
}

// fail maps domain errors to HTTP responses and logs unexpected errors.
func (s *Server) fail(c *gin.Context, err error) {
	var maxErr *http.MaxBytesError
	switch {
	case err == nil:
		return
	case errors.As(err, &maxErr):
		respondError(c, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body is too large")
	case errors.Is(err, store.ErrNotFound):
		respondError(c, http.StatusNotFound, "NOT_FOUND", "resource not found")
	case errors.Is(err, store.ErrInvalid):
		msg := strings.TrimPrefix(err.Error(), "invalid input: ")
		respondError(c, http.StatusBadRequest, "VALIDATION", msg)
	case errors.Is(err, store.ErrWorkspaceRequired):
		respondError(c, http.StatusBadRequest, "WORKSPACE_REQUIRED", "workspace_slug is required when the account belongs to multiple workspaces")
	case errors.Is(err, store.ErrLastOwner):
		respondError(c, http.StatusConflict, "LAST_OWNER", "workspace must keep at least one owner")
	case errors.Is(err, store.ErrConflict):
		respondError(c, http.StatusConflict, "CONFLICT", "resource already exists or conflicts with existing state")
	default:
		s.Logger.Error("request failed", "error", err, "request_id", requestIDFrom(c), "path", redactPath(c.Request.URL.Path))
		respondError(c, http.StatusInternalServerError, "INTERNAL", "internal server error")
	}
}

// bindJSON decodes a single strict JSON object into dst.
func bindJSON(c *gin.Context, dst any) bool {
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			respondError(c, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body is too large")
			return false
		}
		respondBadRequest(c, "invalid JSON body: "+decodeErrMessage(err))
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		respondBadRequest(c, "request body must contain a single JSON object")
		return false
	}
	return true
}

func decodeErrMessage(err error) string {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return "malformed JSON"
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return "unexpected end of JSON"
	}
	return err.Error()
}

func parseUUIDParam(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		respondBadRequest(c, name+" must be a valid UUID")
		return uuid.Nil, false
	}
	return id, true
}

// --- rate limiter ---

type bucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: make(map[string]*bucket)}
}

// Allow implements a token bucket: perMinute refill rate with the given burst.
func (l *rateLimiter) Allow(key string, perMinute, burst int, now time.Time) bool {
	if perMinute <= 0 {
		return true
	}
	if burst <= 0 {
		burst = perMinute
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 4096 {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 15*time.Minute {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: float64(burst), last: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * float64(perMinute) / 60.0
		if b.tokens > float64(burst) {
			b.tokens = float64(burst)
		}
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}

var _ = http.StatusOK
