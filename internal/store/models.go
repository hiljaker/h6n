package store

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Role values.
const (
	RoleOwner     = "owner"
	RoleAdmin     = "admin"
	RoleResponder = "responder"
	RoleViewer    = "viewer"
)

// User is a workspace member record.
type User struct {
	ID           uuid.UUID `json:"id" db:"id"`
	Email        string    `json:"email" db:"email"`
	Name         string    `json:"name" db:"name"`
	PasswordHash string    `json:"-" db:"password_hash"`
	CreatedAt    time.Time `json:"created_at" db:"created_at"`
}

// Member is a user with a workspace role.
type Member struct {
	UserID    uuid.UUID `json:"user_id" db:"user_id"`
	Email     string    `json:"email" db:"email"`
	Name      string    `json:"name" db:"name"`
	Role      string    `json:"role" db:"role"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

// Workspace is the tenant boundary.
type Workspace struct {
	ID        uuid.UUID `json:"id" db:"id"`
	Name      string    `json:"name" db:"name"`
	Slug      string    `json:"slug" db:"slug"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

// Membership is a user's view of one workspace.
type Membership struct {
	Workspace Workspace
	Role      string
}

// Identity is the authenticated caller context for a request.
type Identity struct {
	User        User
	WorkspaceID uuid.UUID
	Role        string
	TokenID     *uuid.UUID
	ActorType   string // user or api_token
	ActorID     string
}

// ChannelRecord is a channel row including its encrypted secret.
type ChannelRecord struct {
	ID          uuid.UUID       `db:"id"`
	WorkspaceID uuid.UUID       `db:"workspace_id"`
	Name        string          `db:"name"`
	Type        string          `db:"type"`
	IsEnabled   bool            `db:"is_enabled"`
	Config      json.RawMessage `db:"config"`
	SecretEnc   string          `db:"secret_enc"`
	CreatedAt   time.Time       `db:"created_at"`
}

// Channel is the API-safe channel representation (no secret).
type Channel struct {
	ID        uuid.UUID       `json:"id"`
	Name      string          `json:"name"`
	Type      string          `json:"type"`
	IsEnabled bool            `json:"is_enabled"`
	Config    json.RawMessage `json:"config"`
	CreatedAt time.Time       `json:"created_at"`
}

// Schedule is a rotation schedule with layers and overrides.
type Schedule struct {
	ID        uuid.UUID          `json:"id" db:"id"`
	Name      string             `json:"name" db:"name"`
	Timezone  string             `json:"timezone" db:"timezone"`
	CreatedAt time.Time          `json:"created_at" db:"created_at"`
	Layers    []ScheduleLayer    `json:"layers"`
	Overrides []ScheduleOverride `json:"overrides"`
}

// ScheduleLayer is one rotation layer.
type ScheduleLayer struct {
	ID           uuid.UUID        `json:"id"`
	Name         string           `json:"name"`
	Position     int              `json:"position"`
	AnchorAt     time.Time        `json:"anchor_at"`
	PeriodDays   int              `json:"period_days"`
	HandoverTime string           `json:"handover_time"`
	Members      []ScheduleMember `json:"members"`
}

// ScheduleMember is an ordered rotation member.
type ScheduleMember struct {
	UserID   uuid.UUID `json:"user_id"`
	Email    string    `json:"email"`
	Name     string    `json:"name"`
	Position int       `json:"position"`
}

// ScheduleOverride is a temporary coverage replacement.
type ScheduleOverride struct {
	ID       uuid.UUID `json:"id"`
	UserID   uuid.UUID `json:"user_id"`
	Email    string    `json:"email"`
	Name     string    `json:"name"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

// EscalationStep is one step in an escalation policy.
type EscalationStep struct {
	ID           uuid.UUID `json:"id" db:"id"`
	Position     int       `json:"position" db:"position"`
	DelaySeconds int       `json:"delay_seconds" db:"delay_seconds"`
	TargetType   string    `json:"target_type" db:"target_type"`
	TargetID     uuid.UUID `json:"target_id" db:"target_id"`
	TargetName   string    `json:"target_name" db:"target_name"`
}

// EscalationPolicy groups ordered steps.
type EscalationPolicy struct {
	ID    uuid.UUID        `json:"id" db:"id"`
	Name  string           `json:"name" db:"name"`
	Steps []EscalationStep `json:"steps"`
}

// Service is a monitored component with an optional escalation policy.
type Service struct {
	ID                   uuid.UUID  `json:"id" db:"id"`
	Name                 string     `json:"name" db:"name"`
	EscalationPolicyID   *uuid.UUID `json:"escalation_policy_id" db:"escalation_policy_id"`
	EscalationPolicyName *string    `json:"escalation_policy_name" db:"escalation_policy_name"`
	CreatedAt            time.Time  `json:"created_at" db:"created_at"`
}

// IngestSource is an endpoint credential for alert ingestion.
type IngestSource struct {
	ID          uuid.UUID `json:"id" db:"id"`
	ServiceID   uuid.UUID `json:"service_id" db:"service_id"`
	ServiceName string    `json:"service_name" db:"service_name"`
	Type        string    `json:"type" db:"type"`
	Name        string    `json:"name" db:"name"`
	KeyPrefix   string    `json:"key_prefix" db:"key_prefix"`
	CreatedAt   time.Time `json:"created_at" db:"created_at"`
}

// IngestSourceCreated adds the one-time key and endpoint.
type IngestSourceCreated struct {
	IngestSource
	Key      string `json:"key"`
	Endpoint string `json:"endpoint"`
}

// Incident is an alert lifecycle record.
type Incident struct {
	ID             uuid.UUID       `json:"id" db:"id"`
	ServiceID      uuid.UUID       `json:"service_id" db:"service_id"`
	ServiceName    string          `json:"service_name" db:"service_name"`
	SourceType     string          `json:"source_type" db:"source_type"`
	DedupeKey      string          `json:"dedupe_key" db:"dedupe_key"`
	Summary        string          `json:"summary" db:"summary"`
	Severity       string          `json:"severity" db:"severity"`
	Status         string          `json:"status" db:"status"`
	Payload        json.RawMessage `json:"payload,omitempty" db:"payload"`
	TriggeredAt    time.Time       `json:"triggered_at" db:"triggered_at"`
	LastSeenAt     time.Time       `json:"last_seen_at" db:"last_seen_at"`
	AcknowledgedAt *time.Time      `json:"acknowledged_at,omitempty" db:"acknowledged_at"`
	AcknowledgedBy string          `json:"-" db:"acknowledged_by"`
	ResolvedAt     *time.Time      `json:"resolved_at,omitempty" db:"resolved_at"`
	CreatedAt      time.Time       `json:"-" db:"created_at"`
	UpdatedAt      time.Time       `json:"-" db:"updated_at"`
}

// IncidentEvent is one timeline entry.
type IncidentEvent struct {
	ID        int64           `json:"id" db:"id"`
	Type      string          `json:"type" db:"type"`
	Data      json.RawMessage `json:"data" db:"data"`
	CreatedAt time.Time       `json:"created_at" db:"created_at"`
}

// Delivery is one notification attempt log entry.
type Delivery struct {
	ID           uuid.UUID  `json:"id" db:"id"`
	ChannelID    uuid.UUID  `json:"channel_id" db:"channel_id"`
	ChannelName  string     `json:"channel_name" db:"channel_name"`
	ChannelType  string     `json:"channel_type" db:"channel_type"`
	StepPosition int        `json:"step_position" db:"step_position"`
	Status       string     `json:"status" db:"status"`
	Attempts     int        `json:"attempts" db:"attempts"`
	LastError    string     `json:"last_error,omitempty" db:"last_error"`
	CreatedAt    time.Time  `json:"created_at" db:"created_at"`
	SentAt       *time.Time `json:"sent_at,omitempty" db:"sent_at"`
}

// Postmortem is the editable postmortem draft.
type Postmortem struct {
	Impact        string     `json:"impact" db:"postmortem_impact"`
	RootCause     string     `json:"root_cause" db:"postmortem_root_cause"`
	WhatWentWell  string     `json:"what_went_well" db:"postmortem_what_went_well"`
	WhatWentWrong string     `json:"what_went_wrong" db:"postmortem_what_went_wrong"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty" db:"postmortem_updated_at"`
}

// ActionItem is a postmortem follow-up.
type ActionItem struct {
	ID         uuid.UUID  `json:"id" db:"id"`
	IncidentID uuid.UUID  `json:"incident_id" db:"incident_id"`
	Title      string     `json:"title" db:"title"`
	Owner      string     `json:"owner,omitempty" db:"owner"`
	DueDate    *time.Time `json:"due_date,omitempty" db:"due_date"`
	Done       bool       `json:"done" db:"done"`
	CreatedAt  time.Time  `json:"created_at" db:"created_at"`
}

// IncidentMetrics holds derived timings.
type IncidentMetrics struct {
	MTTASeconds *int `json:"mtta_seconds"`
	MTTRSeconds *int `json:"mttr_seconds"`
}

// IncidentDetail aggregates everything shown on the detail view.
type IncidentDetail struct {
	Incident
	Events      []IncidentEvent `json:"events"`
	Deliveries  []Delivery      `json:"deliveries"`
	Postmortem  Postmortem      `json:"postmortem"`
	ActionItems []ActionItem    `json:"action_items"`
	Metrics     IncidentMetrics `json:"metrics"`
	RawPayload  json.RawMessage `json:"raw_payload,omitempty"`
}

// IncidentSummary is the workspace overview.
type IncidentSummary struct {
	Open         int    `json:"open" db:"open"`
	Acknowledged int    `json:"acknowledged" db:"acknowledged"`
	Resolved24h  int    `json:"resolved_24h" db:"resolved_24h"`
	Total30d     int    `json:"total_30d" db:"total_30d"`
	MTTASeconds  *int64 `json:"mtta_seconds" db:"mtta_seconds"`
	MTTRSeconds  *int64 `json:"mttr_seconds" db:"mttr_seconds"`
}

// APIToken is the API-safe token record.
type APIToken struct {
	ID          uuid.UUID  `json:"id" db:"id"`
	Name        string     `json:"name" db:"name"`
	Role        string     `json:"role" db:"role"`
	TokenPrefix string     `json:"token_prefix" db:"token_prefix"`
	CreatedAt   time.Time  `json:"created_at" db:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty" db:"last_used_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty" db:"revoked_at"`
}

// APITokenCreated includes the one-time secret.
type APITokenCreated struct {
	APIToken
	Token string `json:"token"`
}

// QuietHours suppresses non-critical notifications inside a local time window.
type QuietHours struct {
	Enabled  bool   `json:"enabled"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

// Settings is the workspace settings document.
type Settings struct {
	QuietHours QuietHours `json:"quiet_hours"`
}

// MaintenanceWindow suppresses outbound notifications.
type MaintenanceWindow struct {
	ID        uuid.UUID `json:"id" db:"id"`
	StartsAt  time.Time `json:"starts_at" db:"starts_at"`
	EndsAt    time.Time `json:"ends_at" db:"ends_at"`
	Note      string    `json:"note" db:"note"`
	CreatedBy string    `json:"created_by" db:"created_by"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

// AuditEntry is one audit log record.
type AuditEntry struct {
	ID         int64           `json:"id" db:"id"`
	ActorType  string          `json:"actor_type" db:"actor_type"`
	ActorID    string          `json:"actor_id" db:"actor_id"`
	Action     string          `json:"action" db:"action"`
	EntityType string          `json:"entity_type" db:"entity_type"`
	EntityID   string          `json:"entity_id" db:"entity_id"`
	Data       json.RawMessage `json:"data" db:"data"`
	CreatedAt  time.Time       `json:"created_at" db:"created_at"`
}

// AckRecord is the data needed to render or act on a capability link.
type AckRecord struct {
	TokenID       uuid.UUID
	WorkspaceID   uuid.UUID
	WorkspaceName string
	IncidentID    uuid.UUID
	ExpiresAt     time.Time
	RevokedAt     *time.Time
	Incident      Incident
	TokenEnc      string
}

// EscalationJob is a due escalation step.
type EscalationJob struct {
	ID           uuid.UUID
	WorkspaceID  uuid.UUID
	IncidentID   uuid.UUID
	StepPosition int
	Round        int
	RunAt        time.Time
}

// DeliveryClaim is a notification delivery leased by a worker.
type DeliveryClaim struct {
	ID                uuid.UUID       `db:"id"`
	WorkspaceID       uuid.UUID       `db:"workspace_id"`
	IncidentID        uuid.UUID       `db:"incident_id"`
	ChannelID         uuid.UUID       `db:"channel_id"`
	StepPosition      int             `db:"step_position"`
	Round             int             `db:"round"`
	IdempotencyKey    string          `db:"idempotency_key"`
	Attempts          int             `db:"attempts"`
	MaxAttempts       int             `db:"max_attempts"`
	Payload           json.RawMessage `db:"payload"`
	ChannelName       string          `db:"channel_name"`
	ChannelType       string          `db:"channel_type"`
	ChannelConfig     json.RawMessage `db:"channel_config"`
	ChannelSecretEnc  string          `db:"channel_secret_enc"`
	IncidentSummary   string          `db:"incident_summary"`
	IncidentSeverity  string          `db:"incident_severity"`
	IncidentStatus    string          `db:"incident_status"`
	IncidentTriggered time.Time       `db:"incident_triggered_at"`
	ServiceName       string          `db:"service_name"`
	WorkspaceName     string          `db:"workspace_name"`
}
