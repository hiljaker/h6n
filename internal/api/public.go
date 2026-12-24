package api

import (
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/store"
)

const ackPageTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>h6n · {{.Heading}}</title>
<style>
  :root { color-scheme: light; --paper:#f4f1ea; --ink:#151515; --muted:#5b564c; --line:#d5cec0; --signal:#cf4429; --verified:#1f6f54; --amber:#9a6a14; }
  * { box-sizing: border-box; }
  body { margin:0; min-height:100vh; background:var(--paper); color:var(--ink); font: 16px/1.5 ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif; display:flex; flex-direction:column; }
  header { border-bottom:1px solid var(--line); padding:18px 20px; display:flex; justify-content:space-between; align-items:baseline; gap:12px; }
  .brand { font: 600 18px/1 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; letter-spacing:-0.03em; }
  .brand span { color:var(--signal); }
  .ws { color:var(--muted); font-size:13px; text-align:right; }
  main { flex:1; width:100%; max-width:600px; margin:0 auto; padding:28px 20px 48px; }
  .kicker { font: 600 11px/1 ui-monospace, monospace; letter-spacing:.14em; text-transform:uppercase; color:var(--muted); margin:0 0 12px; }
  h1 { font-size: clamp(28px, 7vw, 38px); line-height:1.1; letter-spacing:-.02em; margin:0 0 14px; font-weight:650; overflow-wrap:anywhere; }
  .meta { display:grid; grid-template-columns: max-content 1fr; gap:6px 14px; margin:22px 0; padding:16px 0; border-top:1px solid var(--ink); border-bottom:1px solid var(--line); font-size:14px; }
  .meta dt { color:var(--muted); }
  .meta dd { margin:0; font-variant-numeric: tabular-nums; overflow-wrap:anywhere; }
  .status { display:inline-flex; align-items:center; gap:8px; font:600 12px/1 ui-monospace, monospace; letter-spacing:.08em; text-transform:uppercase; padding:7px 10px; border:1px solid currentColor; border-radius:3px; }
  .status::before { content:""; width:8px; height:8px; background:currentColor; display:inline-block; }
  .open { color:var(--signal); } .acked { color:var(--amber); } .resolved { color:var(--verified); }
  .actions { display:flex; flex-direction:column; gap:12px; margin-top:24px; }
  button { appearance:none; border:1px solid var(--ink); background:var(--ink); color:var(--paper); font: 600 16px/1 ui-sans-serif, system-ui, sans-serif; padding:16px 18px; min-height:52px; border-radius:4px; cursor:pointer; text-align:left; display:flex; justify-content:space-between; align-items:center; transition: transform .12s ease, background .12s ease; }
  button:hover { background:#2b2a27; }
  button:active { transform: translateY(1px); }
  button.secondary { background:transparent; color:var(--ink); }
  button.secondary:hover { background:#ece7dc; }
  button:focus-visible { outline:3px solid var(--signal); outline-offset:3px; }
  button[disabled] { opacity:.45; cursor:not-allowed; }
  .note { color:var(--muted); font-size:13px; margin-top:20px; }
  .resolved-box { border:1px solid var(--verified); padding:18px; border-radius:4px; margin-top:24px; }
  .resolved-box strong { display:block; margin-bottom:4px; }
  footer { padding:18px 20px; border-top:1px solid var(--line); color:var(--muted); font-size:12px; font-family: ui-monospace, monospace; display:flex; justify-content:space-between; gap:12px; flex-wrap:wrap; }
  @media (prefers-reduced-motion: reduce) { * { transition:none!important; } }
</style>
</head>
<body>
<header>
  <div class="brand">h6n<span>.</span></div>
  <div class="ws">{{.Workspace}}</div>
</header>
<main>
  <p class="kicker">{{ if .Expired }}Link unavailable{{ else }}Incident · {{.Severity}}{{ end }}</p>
  {{ if .Error}}
    <h1>{{.Heading}}</h1>
    <p class="note">{{.Error}}</p>
  {{ else }}
    <h1>{{.Summary}}</h1>
    <span class="status {{.StatusClass}}">{{.Status}}</span>
    <dl class="meta">
      <dt>Service</dt><dd>{{.Service}}</dd>
      <dt>Triggered</dt><dd>{{.TriggeredAt}}</dd>
      {{ if .AckedAt }}<dt>Acknowledged</dt><dd>{{.AckedAt}}</dd>{{ end }}
      {{ if .ResolvedAt }}<dt>Resolved</dt><dd>{{.ResolvedAt}}</dd>{{ end }}
    </dl>
    {{ if .Expired }}
      <p class="note">This link has expired or was revoked. Open h6n to handle the incident.</p>
    {{ else if eq .Status "resolved" }}
      <div class="resolved-box"><strong>Resolved</strong>The incident is closed. No further action is needed.</div>
    {{ else }}
      <form method="post" action="/ack/{{.Token}}" class="actions">
        {{ if eq .Status "open" }}
          <button type="submit" name="action" value="ack">Acknowledge <span aria-hidden="true">→</span></button>
        {{ end }}
        <button type="submit" name="action" value="resolve" class="secondary">Resolve incident <span aria-hidden="true">→</span></button>
      </form>
      <p class="note">You are acting through a time-limited link. Acknowledge stops further escalation for this incident.</p>
    {{ end }}
  {{ end }}
</main>
<footer>
  <span>h6n · on-call without the overhead</span>
  <span>{{.Now}}</span>
</footer>
</body>
</html>`

type ackView struct {
	Heading     string
	Error       string
	Expired     bool
	Token       string
	Workspace   string
	Summary     string
	Severity    string
	Status      string
	StatusClass string
	Service     string
	TriggeredAt string
	AckedAt     string
	ResolvedAt  string
	Now         string
}

var parsedAckPage = template.Must(template.New("ack").Parse(ackPageTemplate))

func (s *Server) loadAck(c *gin.Context) (store.AckRecord, bool) {
	raw := c.Param("token")
	if raw == "" || len(raw) > 200 {
		return store.AckRecord{}, false
	}
	rec, err := s.Store.LookupAckToken(c.Request.Context(), secure.HashToken(raw))
	if err != nil {
		return store.AckRecord{}, false
	}
	return rec, true
}

func ackInfoPayload(rec store.AckRecord) gin.H {
	inc := rec.Incident
	return gin.H{
		"workspace_name": rec.WorkspaceName,
		"expired":        false,
		"incident": gin.H{
			"id": inc.ID, "summary": inc.Summary, "severity": inc.Severity, "status": inc.Status,
			"service_name": inc.ServiceName, "triggered_at": inc.TriggeredAt,
			"acknowledged_at": inc.AcknowledgedAt, "resolved_at": inc.ResolvedAt,
		},
	}
}

func (s *Server) handleAckInfo(c *gin.Context) {
	rec, ok := s.loadAck(c)
	if !ok {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "acknowledge link not found")
		return
	}
	now := s.Clock.Now()
	expired := rec.RevokedAt != nil || !now.Before(rec.ExpiresAt)
	if expired {
		respondError(c, http.StatusGone, "LINK_EXPIRED", "this link has expired or was revoked")
		return
	}
	c.JSON(http.StatusOK, ackInfoPayload(rec))
}

// handleAckAction accepts a JSON capability action (ack or resolve) for a token.
func (s *Server) handleAckAction(c *gin.Context) {
	rec, ok := s.loadAck(c)
	if !ok {
		respondError(c, http.StatusNotFound, "NOT_FOUND", "acknowledge link not found")
		return
	}
	now := s.Clock.Now()
	if rec.RevokedAt != nil || !now.Before(rec.ExpiresAt) {
		respondError(c, http.StatusGone, "LINK_EXPIRED", "this link has expired or was revoked")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if !bindJSON(c, &req) {
		return
	}
	actorID := rec.TokenID.String()
	switch req.Action {
	case "ack":
		if _, _, err := s.Store.AcknowledgeIncident(c.Request.Context(), rec.WorkspaceID, rec.IncidentID, "ack_link", actorID, now); err != nil {
			if errors.Is(err, store.ErrConflict) {
				respondError(c, http.StatusConflict, "INCIDENT_RESOLVED", "resolved incidents cannot be acknowledged")
				return
			}
			s.fail(c, err)
			return
		}
	case "resolve":
		if _, _, err := s.Store.ResolveIncident(c.Request.Context(), rec.WorkspaceID, rec.IncidentID, "ack_link", actorID, now); err != nil {
			s.fail(c, err)
			return
		}
	default:
		respondBadRequest(c, "action must be ack or resolve")
		return
	}
	inc, err := s.Store.GetIncident(c.Request.Context(), rec.WorkspaceID, rec.IncidentID)
	if err != nil {
		s.fail(c, err)
		return
	}
	rec.Incident = inc
	c.JSON(http.StatusOK, ackInfoPayload(rec))
}

func (s *Server) renderAck(c *gin.Context, httpStatus int, view ackView) {
	var b strings.Builder
	if err := parsedAckPage.Execute(&b, view); err != nil {
		respondError(c, http.StatusInternalServerError, "INTERNAL", "could not render page")
		return
	}
	c.Data(httpStatus, "text/html; charset=utf-8", []byte(b.String()))
}

func (s *Server) ackViewFromRecord(rec store.AckRecord, token string, now time.Time) ackView {
	inc := rec.Incident
	expired := rec.RevokedAt != nil || !now.Before(rec.ExpiresAt)
	status := inc.Status
	statusClass := "open"
	switch status {
	case "acked":
		statusClass = "acked"
	case "resolved":
		statusClass = "resolved"
	}
	v := ackView{
		Heading: "Incident", Token: token, Expired: expired, Workspace: rec.WorkspaceName,
		Summary: inc.Summary, Severity: strings.ToUpper(inc.Severity), Status: status, StatusClass: statusClass,
		Service: inc.ServiceName, TriggeredAt: inc.TriggeredAt.UTC().Format("02 Jan 2006 · 15:04 UTC"),
		Now: now.UTC().Format("2006-01-02 15:04 UTC"),
	}
	if inc.AcknowledgedAt != nil {
		v.AckedAt = inc.AcknowledgedAt.UTC().Format("02 Jan 2006 · 15:04 UTC")
	}
	if inc.ResolvedAt != nil {
		v.ResolvedAt = inc.ResolvedAt.UTC().Format("02 Jan 2006 · 15:04 UTC")
	}
	if expired {
		v.Heading = "Link expired"
	}
	return v
}

func (s *Server) handleAckPage(c *gin.Context) {
	rec, ok := s.loadAck(c)
	if !ok {
		s.renderAck(c, http.StatusNotFound, ackView{Heading: "Link not found", Error: "This acknowledge link is not valid. It may have been removed or mistyped.", Workspace: "h6n", Now: s.Clock.Now().UTC().Format("2006-01-02 15:04 UTC")})
		return
	}
	now := s.Clock.Now()
	v := s.ackViewFromRecord(rec, c.Param("token"), now)
	status := http.StatusOK
	if v.Expired {
		status = http.StatusGone
	}
	s.renderAck(c, status, v)
}

func (s *Server) handleAckPageSubmit(c *gin.Context) {
	rec, ok := s.loadAck(c)
	if !ok {
		s.renderAck(c, http.StatusNotFound, ackView{Heading: "Link not found", Error: "This acknowledge link is not valid.", Workspace: "h6n", Now: s.Clock.Now().UTC().Format("2006-01-02 15:04 UTC")})
		return
	}
	now := s.Clock.Now()
	if rec.RevokedAt != nil || !now.Before(rec.ExpiresAt) {
		s.renderAck(c, http.StatusGone, s.ackViewFromRecord(rec, c.Param("token"), now))
		return
	}
	action := c.PostForm("action")
	actorID := rec.TokenID.String()
	switch action {
	case "ack":
		_, _, err := s.Store.AcknowledgeIncident(c.Request.Context(), rec.WorkspaceID, rec.IncidentID, "ack_link", actorID, now)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			s.fail(c, err)
			return
		}
	case "resolve":
		_, _, err := s.Store.ResolveIncident(c.Request.Context(), rec.WorkspaceID, rec.IncidentID, "ack_link", actorID, now)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			s.fail(c, err)
			return
		}
	default:
		respondError(c, http.StatusBadRequest, "VALIDATION", "action must be ack or resolve")
		return
	}
	c.Redirect(http.StatusSeeOther, "/ack/"+c.Param("token")+"?done=1")
}
