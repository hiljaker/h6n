'use client';

import { useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { api, errorMessage } from '@/lib/api';
import { formatDuration, pluralize } from '@/lib/format';
import { useIncidentAction } from '@/lib/incidentHooks';
import { qk } from '@/lib/queryKeys';
import { useRole, useSession } from '@/lib/session';
import type { Incident, IncidentSummary, Schedule } from '@/lib/types';
import { IconRefresh } from './icons';
import {
  Button,
  EmptyState,
  ErrorState,
  LocalTime,
  Marker,
  PageHeader,
  Panel,
  SeverityBadge,
  Skeleton,
  SkeletonRows,
  StatusBadge,
} from './ui';

async function fetchActiveIncidents(): Promise<Incident[]> {
  const [open, acked] = await Promise.all([api.incidents('open', 50), api.incidents('acked', 50)]);
  return [...open, ...acked].sort(
    (a, b) => new Date(b.triggered_at).getTime() - new Date(a.triggered_at).getTime(),
  );
}

interface StatCard {
  key: string;
  label: string;
  value: string;
  note: string;
  empty?: boolean;
  accent?: 'signal' | 'warn';
}

function buildStats(summary: IncidentSummary): StatCard[] {
  return [
    {
      key: 'open',
      label: 'Open',
      value: String(summary.open),
      note: 'Waiting for acknowledgement',
      accent: summary.open > 0 ? 'signal' : undefined,
    },
    {
      key: 'acked',
      label: 'Acknowledged',
      value: String(summary.acknowledged),
      note: 'Acknowledged, not resolved',
      accent: summary.acknowledged > 0 ? 'warn' : undefined,
    },
    {
      key: 'resolved_24h',
      label: 'Resolved · 24h',
      value: String(summary.resolved_24h),
      note: 'Last 24 hours',
    },
    {
      key: 'total_30d',
      label: 'Total · 30d',
      value: String(summary.total_30d),
      note: 'Last 30 days',
    },
    summary.mtta_seconds === null
      ? {
          key: 'mtta',
          label: 'MTTA',
          value: 'Not enough data',
          note: 'Mean time to acknowledge',
          empty: true,
        }
      : {
          key: 'mtta',
          label: 'MTTA',
          value: formatDuration(summary.mtta_seconds),
          note: 'Mean time to acknowledge',
        },
    summary.mttr_seconds === null
      ? {
          key: 'mttr',
          label: 'MTTR',
          value: 'Not enough data',
          note: 'Mean time to resolve',
          empty: true,
        }
      : {
          key: 'mttr',
          label: 'MTTR',
          value: formatDuration(summary.mttr_seconds),
          note: 'Mean time to resolve',
        },
  ];
}

function OnCallNowItem({ schedule }: { schedule: Schedule }) {
  const query = useQuery({
    queryKey: qk.oncall(schedule.id, 'now'),
    queryFn: () => api.oncall(schedule.id),
    staleTime: 15_000,
  });

  return (
    <li className="oncall-item">
      <div className="oncall-head">
        <p className="oncall-schedule">{schedule.name}</p>
        <p className="oncall-zone mono">{schedule.timezone}</p>
      </div>
      {query.isPending ? (
        <SkeletonRows rows={1} />
      ) : query.isError ? (
        <div className="inline-error" role="alert">
          <span>{errorMessage(query.error)}</span>
          <Button size="sm" variant="ghost" onClick={() => void query.refetch()}>
            Retry
          </Button>
        </div>
      ) : query.data.entries.length === 0 ? (
        <p className="oncall-none">
          <Marker shape="triangle" />
          <span>No one is on call for this schedule right now.</span>
        </p>
      ) : (
        <ul className="oncall-entries">
          {query.data.entries.map((entry, index) => (
            <li
              key={`${entry.user_id}-${entry.source}-${entry.layer_id ?? index}`}
              className="oncall-entry"
            >
              <span
                className={`oncall-marker ${entry.source === 'override' ? 'is-override' : 'is-layer'}`}
              >
                <Marker shape={entry.source === 'override' ? 'diamond' : 'circle'} />
              </span>
              <span className="oncall-person">
                <span className="oncall-name">{entry.name}</span>
                <span className="oncall-email mono">{entry.email}</span>
              </span>
              <span className={`source-tag ${entry.source === 'override' ? 'source-override' : ''}`}>
                {entry.source === 'override' ? 'Override' : (entry.layer_name ?? 'Layer')}
              </span>
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

export function Overview({ onOpenIncident }: { onOpenIncident: (incidentId: string) => void }) {
  const queryClient = useQueryClient();
  const { navigate } = useSession();
  const { canRespond } = useRole();
  const [manualRefreshing, setManualRefreshing] = useState(false);

  const summaryQuery = useQuery({ queryKey: qk.incidentSummary, queryFn: api.incidentSummary });
  const activeQuery = useQuery({ queryKey: qk.incidentsActive, queryFn: fetchActiveIncidents });
  const schedulesQuery = useQuery({ queryKey: qk.schedules, queryFn: api.schedules });
  const servicesQuery = useQuery({ queryKey: qk.services, queryFn: api.services });
  const channelsQuery = useQuery({ queryKey: qk.channels, queryFn: api.channels });

  const ack = useIncidentAction('ack');
  const resolve = useIncidentAction('resolve');

  const showOnboarding =
    servicesQuery.isSuccess &&
    channelsQuery.isSuccess &&
    servicesQuery.data.length === 0 &&
    channelsQuery.data.length === 0;

  async function handleRefresh() {
    setManualRefreshing(true);
    try {
      await Promise.all([
        summaryQuery.refetch(),
        activeQuery.refetch(),
        schedulesQuery.refetch(),
        servicesQuery.refetch(),
        channelsQuery.refetch(),
        queryClient.invalidateQueries({ queryKey: qk.oncallAll }),
      ]);
    } finally {
      setManualRefreshing(false);
    }
  }

  const activeIncidents = activeQuery.data ?? [];
  const schedules = schedulesQuery.data ?? [];

  return (
    <>
      <PageHeader
        eyebrow="Signal room"
        title="Overview"
        lede="What is firing, who is on call, and how the last 30 days look."
      >
        <Button size="sm" onClick={() => void handleRefresh()} loading={manualRefreshing}>
          <IconRefresh size={14} /> Refresh
        </Button>
      </PageHeader>

      {showOnboarding && (
        <section className="onboard" aria-labelledby="onboard-title">
          <div className="onboard-head">
            <p className="eyebrow">Start here</p>
            <h2 id="onboard-title">Add a source and a channel</h2>
            <p>
              h6n needs an ingest source to receive alerts and a notification channel to reach people.
              Both take a minute to set up.
            </p>
          </div>
          <div className="onboard-steps">
            <div className="onboard-step">
              <span className="step-num mono" aria-hidden="true">
                01
              </span>
              <div className="onboard-step-body">
                <h3>Add a source</h3>
                <p>
                  Create a service under Services, then add a PagerDuty, Alertmanager, or Uptime Kuma
                  source. You get a key and endpoint once.
                </p>
                <Button variant="primary" size="sm" onClick={() => navigate('services')}>
                  Go to Services
                </Button>
              </div>
            </div>
            <div className="onboard-step">
              <span className="step-num mono" aria-hidden="true">
                02
              </span>
              <div className="onboard-step-body">
                <h3>Add a channel</h3>
                <p>
                  Connect Telegram, SMTP email, Slack, Discord, a webhook, or the server log under
                  Channels.
                </p>
                <Button size="sm" onClick={() => navigate('channels')}>
                  Go to Channels
                </Button>
              </div>
            </div>
          </div>
        </section>
      )}

      <section aria-labelledby="summary-heading" className="summary-section">
        <h2 id="summary-heading" className="sr-only">
          Incident summary
        </h2>
        {summaryQuery.isPending ? (
          <div className="stats-grid" role="status">
            <span className="sr-only">Loading incident summary</span>
            {Array.from({ length: 6 }).map((_, index) => (
              <div key={index} className="stat-card" aria-hidden="true">
                <Skeleton width="45%" height={10} />
                <Skeleton width="60%" height={26} />
                <Skeleton width="80%" height={10} />
              </div>
            ))}
          </div>
        ) : summaryQuery.isError ? (
          <ErrorState
            title="Could not load the incident summary"
            message={errorMessage(summaryQuery.error)}
            onRetry={() => void summaryQuery.refetch()}
          />
        ) : (
          <div className="stats-grid">
            {buildStats(summaryQuery.data).map((stat) => (
              <article
                key={stat.key}
                className={`stat-card ${stat.accent ? `stat-accent-${stat.accent}` : ''}`}
              >
                <p className="stat-label">{stat.label}</p>
                <p className={`stat-value ${stat.empty ? 'is-empty' : ''}`}>{stat.value}</p>
                <p className="stat-note">{stat.note}</p>
              </article>
            ))}
          </div>
        )}
      </section>

      <div className="overview-grid">
        <Panel
          title="Active incidents"
          index="01"
          aside={
            activeQuery.isSuccess
              ? `${activeIncidents.length} ${pluralize(activeIncidents.length, 'incident')}`
              : undefined
          }
        >
          {activeQuery.isPending ? (
            <SkeletonRows rows={3} />
          ) : activeQuery.isError ? (
            <ErrorState
              title="Could not load active incidents"
              message={errorMessage(activeQuery.error)}
              onRetry={() => void activeQuery.refetch()}
            />
          ) : activeIncidents.length === 0 ? (
            <EmptyState title="No active incidents">
              Open and acknowledged incidents appear here as soon as an ingest source triggers one.
            </EmptyState>
          ) : (
            <ul className="active-list">
              {activeIncidents.map((incident) => {
                const isAcking = ack.isPending && ack.variables === incident.id;
                const isResolving = resolve.isPending && resolve.variables === incident.id;
                const busy = ack.isPending || resolve.isPending;
                return (
                  <li key={incident.id} className="active-row">
                    <div className="active-main">
                      <div className="active-tags">
                        <SeverityBadge severity={incident.severity} />
                        <StatusBadge status={incident.status} />
                      </div>
                      <button
                        type="button"
                        className="link-btn active-summary"
                        onClick={() => onOpenIncident(incident.id)}
                      >
                        {incident.summary}
                      </button>
                      <p className="active-meta">
                        <span>{incident.service_name}</span>
                        <span aria-hidden="true" className="dot-sep">
                          ·
                        </span>
                        <span className="mono">{incident.source_type}</span>
                        <span aria-hidden="true" className="dot-sep">
                          ·
                        </span>
                        <span>
                          Triggered <LocalTime iso={incident.triggered_at} relative />
                        </span>
                      </p>
                    </div>
                    {canRespond && (
                      <div className="active-actions">
                        {incident.status === 'open' && (
                          <Button
                            size="sm"
                            variant="primary"
                            loading={isAcking}
                            disabled={busy}
                            onClick={() => ack.mutate(incident.id)}
                          >
                            Acknowledge
                          </Button>
                        )}
                        <Button
                          size="sm"
                          loading={isResolving}
                          disabled={busy}
                          onClick={() => resolve.mutate(incident.id)}
                        >
                          Resolve
                        </Button>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </Panel>

        <Panel
          title="Who is on call now"
          index="02"
          aside={
            schedulesQuery.isSuccess
              ? `${schedules.length} ${pluralize(schedules.length, 'schedule')}`
              : undefined
          }
          actions={
            <Button size="sm" variant="ghost" onClick={() => navigate('schedules')}>
              Open schedules
            </Button>
          }
        >
          {schedulesQuery.isPending ? (
            <SkeletonRows rows={2} />
          ) : schedulesQuery.isError ? (
            <ErrorState
              title="Could not load schedules"
              message={errorMessage(schedulesQuery.error)}
              onRetry={() => void schedulesQuery.refetch()}
            />
          ) : schedules.length === 0 ? (
            <EmptyState
              title="No schedules yet"
              action={
                <Button size="sm" onClick={() => navigate('schedules')}>
                  Create a schedule
                </Button>
              }
            >
              Add a rotation so escalation policies have someone to reach.
            </EmptyState>
          ) : (
            <ul className="oncall-list">
              {schedules.map((schedule) => (
                <OnCallNowItem key={schedule.id} schedule={schedule} />
              ))}
            </ul>
          )}
        </Panel>
      </div>
    </>
  );
}
