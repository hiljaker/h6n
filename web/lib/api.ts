import type {
  ActionItem,
  ActionItemInput,
  ApiToken,
  ApiTokenCreated,
  Channel,
  ChannelInput,
  ChannelTestResult,
  ChannelUpdate,
  ConfigApplyResult,
  ConfigDocument,
  EscalationPolicy,
  EscalationStepInput,
  Incident,
  IncidentDetail,
  IncidentEvent,
  IncidentStatusFilter,
  IncidentSummary,
  IngestSource,
  IngestSourceCreated,
  IngestType,
  LayerInput,
  Me,
  Member,
  OnCall,
  OverrideInput,
  Postmortem,
  PostmortemInput,
  Role,
  Schedule,
  Service,
  ServiceInput,
  Settings,
} from './types';

const API_BASE = '/api/v1';

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly requestId?: string;

  constructor(message: string, status: number, code: string, requestId?: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.requestId = requestId;
  }
}

type UnauthorizedHandler = () => void;

let unauthorizedHandler: UnauthorizedHandler | null = null;

/** Registered once by the app root so any 401 on an authenticated call returns to login. */
export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler;
}

function notifyUnauthorized(): void {
  unauthorizedHandler?.();
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

interface ErrorPayload {
  code: string;
  message: string;
  request_id?: string;
}

function parseErrorEnvelope(data: unknown): ErrorPayload | null {
  if (!isRecord(data) || !isRecord(data.error)) return null;
  const { code, message, request_id } = data.error;
  if (typeof code !== 'string' || typeof message !== 'string') return null;
  return {
    code,
    message,
    request_id: typeof request_id === 'string' ? request_id : undefined,
  };
}

function fallbackError(status: number): ErrorPayload {
  switch (status) {
    case 400:
      return { code: 'BAD_REQUEST', message: 'The server rejected the request. Check the values and try again.' };
    case 401:
      return { code: 'UNAUTHENTICATED', message: 'Your session has ended. Sign in again.' };
    case 403:
      return { code: 'FORBIDDEN', message: 'Your role does not allow this action.' };
    case 404:
      return { code: 'NOT_FOUND', message: 'The requested item was not found. It may have been deleted.' };
    case 409:
      return { code: 'CONFLICT', message: 'That change conflicts with the current state. Refresh and try again.' };
    case 429:
      return { code: 'RATE_LIMITED', message: 'Too many requests. Wait a moment and try again.' };
    default:
      if (status >= 500) {
        return {
          code: 'SERVER_ERROR',
          message: `The server hit an error (HTTP ${status}). Try again or check the server logs.`,
        };
      }
      return { code: 'REQUEST_FAILED', message: `The request failed (HTTP ${status}).` };
  }
}

interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  body?: unknown;
  skipAuthReset?: boolean;
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { method = 'GET', body, skipAuthReset = false } = options;
  const headers: Record<string, string> = { Accept: 'application/json' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';

  let res: Response;
  try {
    res = await fetch(`${API_BASE}${path}`, {
      method,
      credentials: 'include',
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      cache: 'no-store',
    });
  } catch {
    throw new ApiError(
      'Cannot reach the h6n server. Check that it is running and try again.',
      0,
      'NETWORK',
    );
  }

  if (res.status === 204) return undefined as T;

  const text = await res.text();
  let data: unknown;
  if (text.length > 0) {
    try {
      data = JSON.parse(text) as unknown;
    } catch {
      data = undefined;
    }
  }

  if (!res.ok) {
    const parsed = parseErrorEnvelope(data) ?? fallbackError(res.status);
    if (res.status === 401 && !skipAuthReset) notifyUnauthorized();
    throw new ApiError(parsed.message, res.status, parsed.code, parsed.request_id);
  }

  if (text.length > 0 && data === undefined) {
    throw new ApiError('The server returned an unreadable response.', res.status, 'BAD_RESPONSE');
  }

  return data as T;
}

/** Human-readable message for any thrown value, including the API error envelope. */
export function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error && error.message) return error.message;
  return 'The request failed. Try again.';
}

export function isUnauthorized(error: unknown): boolean {
  return error instanceof ApiError && error.status === 401;
}

export interface LoginInput {
  email: string;
  password: string;
  workspace_slug?: string;
}

export interface EscalationStepBody {
  steps: EscalationStepInput[];
}

export const api = {
  // Auth
  login: (input: LoginInput): Promise<Me> =>
    request<Me>('/auth/login', { method: 'POST', body: input, skipAuthReset: true }),
  logout: (): Promise<void> => request<void>('/auth/logout', { method: 'POST' }),
  me: (): Promise<Me> => request<Me>('/me', { skipAuthReset: true }),

  // Members
  members: async (): Promise<Member[]> => {
    const data = await request<{ members: Member[] }>('/members');
    return Array.isArray(data.members) ? data.members : [];
  },
  createMember: (input: { email: string; name: string; password: string; role: Role }): Promise<Member> =>
    request<Member>('/members', { method: 'POST', body: input }),
  updateMemberRole: (memberId: string, role: Role): Promise<Member> =>
    request<Member>(`/members/${encodeURIComponent(memberId)}`, { method: 'PATCH', body: { role } }),
  removeMember: (memberId: string): Promise<void> =>
    request<void>(`/members/${encodeURIComponent(memberId)}`, { method: 'DELETE' }),

  // Settings
  settings: (): Promise<Settings> => request<Settings>('/settings'),
  putSettings: (settings: Settings): Promise<Settings> =>
    request<Settings>('/settings', { method: 'PUT', body: settings }),

  // Channels
  channels: async (): Promise<Channel[]> => {
    const data = await request<{ channels: Channel[] }>('/channels');
    return Array.isArray(data.channels) ? data.channels : [];
  },
  createChannel: (input: ChannelInput): Promise<Channel> =>
    request<Channel>('/channels', { method: 'POST', body: input }),
  updateChannel: (channelId: string, input: ChannelUpdate): Promise<Channel> =>
    request<Channel>(`/channels/${encodeURIComponent(channelId)}`, { method: 'PATCH', body: input }),
  deleteChannel: (channelId: string): Promise<void> =>
    request<void>(`/channels/${encodeURIComponent(channelId)}`, { method: 'DELETE' }),
  testChannel: (channelId: string): Promise<ChannelTestResult> =>
    request<ChannelTestResult>(`/channels/${encodeURIComponent(channelId)}/test`, { method: 'POST' }),

  // Schedules
  schedules: async (): Promise<Schedule[]> => {
    const data = await request<{ schedules: Schedule[] }>('/schedules');
    return Array.isArray(data.schedules) ? data.schedules : [];
  },
  schedule: (scheduleId: string): Promise<Schedule> =>
    request<Schedule>(`/schedules/${encodeURIComponent(scheduleId)}`),
  createSchedule: (input: { name: string; timezone: string }): Promise<Schedule> =>
    request<Schedule>('/schedules', { method: 'POST', body: input }),
  updateSchedule: (scheduleId: string, input: { name?: string; timezone?: string }): Promise<Schedule> =>
    request<Schedule>(`/schedules/${encodeURIComponent(scheduleId)}`, { method: 'PATCH', body: input }),
  deleteSchedule: (scheduleId: string): Promise<void> =>
    request<void>(`/schedules/${encodeURIComponent(scheduleId)}`, { method: 'DELETE' }),
  addLayer: (scheduleId: string, input: LayerInput): Promise<Schedule> =>
    request<Schedule>(`/schedules/${encodeURIComponent(scheduleId)}/layers`, { method: 'POST', body: input }),
  updateLayer: (scheduleId: string, layerId: string, input: LayerInput): Promise<Schedule> =>
    request<Schedule>(
      `/schedules/${encodeURIComponent(scheduleId)}/layers/${encodeURIComponent(layerId)}`,
      { method: 'PATCH', body: input },
    ),
  deleteLayer: (scheduleId: string, layerId: string): Promise<Schedule> =>
    request<Schedule>(
      `/schedules/${encodeURIComponent(scheduleId)}/layers/${encodeURIComponent(layerId)}`,
      { method: 'DELETE' },
    ),
  addOverride: (scheduleId: string, input: OverrideInput): Promise<Schedule> =>
    request<Schedule>(`/schedules/${encodeURIComponent(scheduleId)}/overrides`, { method: 'POST', body: input }),
  deleteOverride: (scheduleId: string, overrideId: string): Promise<Schedule> =>
    request<Schedule>(
      `/schedules/${encodeURIComponent(scheduleId)}/overrides/${encodeURIComponent(overrideId)}`,
      { method: 'DELETE' },
    ),
  oncall: (scheduleId: string, at?: string): Promise<OnCall> => {
    const query = at ? `?at=${encodeURIComponent(at)}` : '';
    return request<OnCall>(`/schedules/${encodeURIComponent(scheduleId)}/oncall${query}`);
  },

  // Escalation policies
  policies: async (): Promise<EscalationPolicy[]> => {
    const data = await request<{ escalation_policies: EscalationPolicy[] }>('/escalation-policies');
    return Array.isArray(data.escalation_policies) ? data.escalation_policies : [];
  },
  createPolicy: (input: { name: string }): Promise<EscalationPolicy> =>
    request<EscalationPolicy>('/escalation-policies', { method: 'POST', body: input }),
  renamePolicy: (policyId: string, name: string): Promise<EscalationPolicy> =>
    request<EscalationPolicy>(`/escalation-policies/${encodeURIComponent(policyId)}`, {
      method: 'PATCH',
      body: { name },
    }),
  deletePolicy: (policyId: string): Promise<void> =>
    request<void>(`/escalation-policies/${encodeURIComponent(policyId)}`, { method: 'DELETE' }),
  putSteps: (policyId: string, steps: EscalationStepInput[]): Promise<EscalationPolicy> =>
    request<EscalationPolicy>(`/escalation-policies/${encodeURIComponent(policyId)}/steps`, {
      method: 'PUT',
      body: { steps },
    }),

  // Services
  services: async (): Promise<Service[]> => {
    const data = await request<{ services: Service[] }>('/services');
    return Array.isArray(data.services) ? data.services : [];
  },
  createService: (input: { name: string; escalation_policy_id?: string | null }): Promise<Service> =>
    request<Service>('/services', { method: 'POST', body: input }),
  updateService: (serviceId: string, input: ServiceInput): Promise<Service> =>
    request<Service>(`/services/${encodeURIComponent(serviceId)}`, { method: 'PATCH', body: input }),
  deleteService: (serviceId: string): Promise<void> =>
    request<void>(`/services/${encodeURIComponent(serviceId)}`, { method: 'DELETE' }),

  // Ingest sources
  ingestSources: async (): Promise<IngestSource[]> => {
    const data = await request<{ ingest_sources: IngestSource[] }>('/ingest-sources');
    return Array.isArray(data.ingest_sources) ? data.ingest_sources : [];
  },
  createIngestSource: (input: { service_id: string; type: IngestType; name: string }): Promise<IngestSourceCreated> =>
    request<IngestSourceCreated>('/ingest-sources', { method: 'POST', body: input }),
  deleteIngestSource: (sourceId: string): Promise<void> =>
    request<void>(`/ingest-sources/${encodeURIComponent(sourceId)}`, { method: 'DELETE' }),
  rotateIngestSource: (sourceId: string): Promise<IngestSourceCreated> =>
    request<IngestSourceCreated>(`/ingest-sources/${encodeURIComponent(sourceId)}/rotate`, { method: 'POST' }),

  // Incidents
  incidents: async (status: IncidentStatusFilter = 'all', limit = 50): Promise<Incident[]> => {
    const query = `?status=${encodeURIComponent(status)}&limit=${limit}`;
    const data = await request<{ incidents: Incident[] }>(`/incidents${query}`);
    return Array.isArray(data.incidents) ? data.incidents : [];
  },
  incidentSummary: (): Promise<IncidentSummary> => request<IncidentSummary>('/incidents/summary'),
  incident: (incidentId: string): Promise<IncidentDetail> =>
    request<IncidentDetail>(`/incidents/${encodeURIComponent(incidentId)}`),
  ackIncident: (incidentId: string): Promise<Incident> =>
    request<Incident>(`/incidents/${encodeURIComponent(incidentId)}/ack`, { method: 'POST' }),
  resolveIncident: (incidentId: string): Promise<Incident> =>
    request<Incident>(`/incidents/${encodeURIComponent(incidentId)}/resolve`, { method: 'POST' }),
  addNote: (incidentId: string, body: string): Promise<IncidentEvent> =>
    request<IncidentEvent>(`/incidents/${encodeURIComponent(incidentId)}/notes`, {
      method: 'POST',
      body: { body },
    }),
  putPostmortem: (incidentId: string, input: PostmortemInput): Promise<Postmortem> =>
    request<Postmortem>(`/incidents/${encodeURIComponent(incidentId)}/postmortem`, {
      method: 'PUT',
      body: input,
    }),
  createActionItem: (
    incidentId: string,
    input: { title: string; owner?: string; due_date?: string },
  ): Promise<ActionItem> =>
    request<ActionItem>(`/incidents/${encodeURIComponent(incidentId)}/action-items`, {
      method: 'POST',
      body: input,
    }),
  updateActionItem: (actionItemId: string, input: ActionItemInput): Promise<ActionItem> =>
    request<ActionItem>(`/action-items/${encodeURIComponent(actionItemId)}`, { method: 'PATCH', body: input }),
  deleteActionItem: (actionItemId: string): Promise<void> =>
    request<void>(`/action-items/${encodeURIComponent(actionItemId)}`, { method: 'DELETE' }),

  // API tokens
  tokens: async (): Promise<ApiToken[]> => {
    const data = await request<{ api_tokens: ApiToken[] }>('/api-tokens');
    return Array.isArray(data.api_tokens) ? data.api_tokens : [];
  },
  createToken: (input: { name: string; role: Role }): Promise<ApiTokenCreated> =>
    request<ApiTokenCreated>('/api-tokens', { method: 'POST', body: input }),
  revokeToken: (tokenId: string): Promise<void> =>
    request<void>(`/api-tokens/${encodeURIComponent(tokenId)}`, { method: 'DELETE' }),

  // Declarative config
  getConfig: (): Promise<ConfigDocument> => request<ConfigDocument>('/config'),
  putConfig: (document: ConfigDocument): Promise<ConfigApplyResult> =>
    request<ConfigApplyResult>('/config', { method: 'PUT', body: document }),
};
