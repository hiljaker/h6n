import type { IncidentStatusFilter } from './types';

export const qk = {
  me: ['me'] as const,
  members: ['members'] as const,
  settings: ['settings'] as const,
  channels: ['channels'] as const,
  schedules: ['schedules'] as const,
  schedule: (scheduleId: string) => ['schedule', scheduleId] as const,
  oncallAll: ['oncall'] as const,
  oncall: (scheduleId: string, at: string) => ['oncall', scheduleId, at] as const,
  policies: ['policies'] as const,
  services: ['services'] as const,
  ingestSources: ['ingest-sources'] as const,
  incidents: ['incidents'] as const,
  incidentsList: (status: IncidentStatusFilter, limit: number) => ['incidents', 'list', status, limit] as const,
  incidentsActive: ['incidents', 'active'] as const,
  incident: (incidentId: string) => ['incident', incidentId] as const,
  incidentSummary: ['incident-summary'] as const,
  tokens: ['tokens'] as const,
};
