// Types mirror api/openapi.yaml. Optional/nullable fields follow the schema exactly.

export type Role = 'owner' | 'admin' | 'responder' | 'viewer';
export type ChannelType = 'telegram' | 'smtp' | 'slack' | 'discord' | 'webhook' | 'log';
export type IngestType = 'pagerduty' | 'alertmanager' | 'uptime_kuma';
export type Severity = 'critical' | 'error' | 'warning' | 'info';
export type IncidentStatus = 'open' | 'acked' | 'resolved';
export type IncidentStatusFilter = 'all' | IncidentStatus;
export type EscalationTargetType = 'user' | 'schedule';
export type DeliveryStatus = 'pending' | 'sending' | 'sent' | 'failed' | 'cancelled' | 'suppressed';

export interface User {
  id: string;
  email: string;
  name: string;
}

export interface Workspace {
  id: string;
  name: string;
  slug: string;
}

export interface Me {
  user: User;
  workspace: Workspace;
  role: Role;
}

export interface Member {
  user_id: string;
  email: string;
  name: string;
  role: Role;
  created_at: string;
}

export interface QuietHours {
  enabled: boolean;
  start: string;
  end: string;
  timezone: string;
}

export interface Settings {
  quiet_hours: QuietHours;
}

export interface Channel {
  id: string;
  name: string;
  type: ChannelType;
  is_enabled: boolean;
  config: Record<string, unknown>;
  created_at: string;
}

export interface ChannelInput {
  name: string;
  type: ChannelType;
  is_enabled: boolean;
  config: Record<string, unknown>;
  secret?: string;
}

export interface ChannelUpdate {
  name?: string;
  is_enabled?: boolean;
  config?: Record<string, unknown>;
  secret?: string;
}

export interface ChannelTestResult {
  ok: boolean;
  detail: string;
}

export interface ScheduleMember {
  user_id: string;
  email: string;
  name: string;
  position: number;
}

export interface ScheduleLayer {
  id: string;
  name: string;
  position: number;
  anchor_at: string;
  period_days: number;
  handover_time: string;
  members: ScheduleMember[];
}

export interface ScheduleOverride {
  id: string;
  user_id: string;
  email: string;
  name: string;
  starts_at: string;
  ends_at: string;
}

export interface Schedule {
  id: string;
  name: string;
  timezone: string;
  created_at: string;
  layers: ScheduleLayer[];
  overrides: ScheduleOverride[];
}

export interface LayerInput {
  name: string;
  anchor_at: string;
  period_days: number;
  handover_time: string;
  member_ids: string[];
}

export interface OverrideInput {
  user_id: string;
  starts_at: string;
  ends_at: string;
}

export interface OnCallEntry {
  user_id: string;
  email: string;
  name: string;
  source: 'override' | 'layer';
  layer_id?: string | null;
  layer_name?: string | null;
}

export interface OnCall {
  at: string;
  entries: OnCallEntry[];
}

export interface EscalationStepInput {
  position: number;
  delay_seconds: number;
  target_type: EscalationTargetType;
  target_id: string;
}

export interface EscalationStep extends EscalationStepInput {
  id?: string;
  target_name?: string;
}

export interface EscalationPolicy {
  id: string;
  name: string;
  steps: EscalationStep[];
}

export interface Service {
  id: string;
  name: string;
  escalation_policy_id?: string | null;
  escalation_policy_name?: string | null;
  created_at: string;
}

export interface ServiceInput {
  name?: string;
  escalation_policy_id?: string | null;
}

export interface IngestSource {
  id: string;
  service_id: string;
  service_name: string;
  type: IngestType;
  name: string;
  key_prefix: string;
  created_at: string;
}

export interface IngestSourceCreated extends IngestSource {
  key: string;
  endpoint: string;
}

export interface Incident {
  id: string;
  service_id: string;
  service_name: string;
  source_type: IngestType;
  dedupe_key: string;
  summary: string;
  severity: Severity;
  status: IncidentStatus;
  triggered_at: string;
  last_seen_at: string;
  acknowledged_at?: string | null;
  resolved_at?: string | null;
}

export interface IncidentEvent {
  id: number;
  type: string;
  data?: Record<string, unknown>;
  created_at: string;
}

export interface Delivery {
  id: string;
  channel_id: string;
  channel_name: string;
  channel_type: ChannelType;
  step_position: number;
  status: DeliveryStatus;
  attempts: number;
  last_error?: string | null;
  created_at: string;
  sent_at?: string | null;
}

export interface Postmortem {
  impact: string;
  root_cause: string;
  what_went_well: string;
  what_went_wrong: string;
  updated_at: string | null;
}

export interface PostmortemInput {
  impact: string;
  root_cause: string;
  what_went_well: string;
  what_went_wrong: string;
}

export interface ActionItem {
  id: string;
  incident_id: string;
  title: string;
  owner?: string | null;
  due_date?: string | null;
  done: boolean;
  created_at: string;
}

export interface ActionItemInput {
  title?: string;
  owner?: string | null;
  due_date?: string | null;
  done?: boolean;
}

export interface IncidentMetrics {
  mtta_seconds?: number | null;
  mttr_seconds?: number | null;
}

export interface IncidentDetail extends Incident {
  events: IncidentEvent[];
  deliveries: Delivery[];
  postmortem: Postmortem;
  action_items: ActionItem[];
  metrics: IncidentMetrics;
  raw_payload?: Record<string, unknown> | null;
}

export interface IncidentSummary {
  open: number;
  acknowledged: number;
  resolved_24h: number;
  total_30d: number;
  mtta_seconds: number | null;
  mttr_seconds: number | null;
}

export interface ApiToken {
  id: string;
  name: string;
  role: Role;
  token_prefix: string;
  created_at: string;
  last_used_at?: string | null;
  revoked_at?: string | null;
}

export interface ApiTokenCreated extends ApiToken {
  token: string;
}

export interface ConfigDocument {
  version: number;
  schedules: Record<string, unknown>[];
  escalation_policies: Record<string, unknown>[];
  services: Record<string, unknown>[];
  channels?: Record<string, unknown>[];
}

export interface ConfigApplyResult {
  applied: boolean;
  created: number;
  updated: number;
  warnings: string[];
}

export interface ApiErrorEnvelope {
  error: {
    code: string;
    message: string;
    request_id?: string;
  };
}
