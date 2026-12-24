'use client';

import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api, errorMessage } from '@/lib/api';
import { formatDuration, formatRelative, secondsBetween } from '@/lib/format';
import { qk } from '@/lib/queryKeys';
import { useRole, useSession } from '@/lib/session';
import type { Incident, IncidentStatusFilter } from '@/lib/types';
import { IconRefresh } from './icons';
import { IncidentDrawer } from './IncidentDrawer';
import {
  Button,
  EmptyState,
  ErrorState,
  LocalTime,
  PageHeader,
  Panel,
  SeverityBadge,
  SkeletonRows,
  StatusBadge,
} from './ui';

const FILTERS: { value: IncidentStatusFilter; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'open', label: 'Open' },
  { value: 'acked', label: 'Acked' },
  { value: 'resolved', label: 'Resolved' },
];

const LIST_LIMIT = 100;

function AckDuration({ incident }: { incident: Incident }) {
  const seconds = secondsBetween(incident.triggered_at, incident.acknowledged_at);
  if (seconds === null) return <span className="muted">—</span>;
  return <span className="mono">{formatDuration(seconds)}</span>;
}

function ResolveDuration({ incident }: { incident: Incident }) {
  const seconds = secondsBetween(incident.triggered_at, incident.resolved_at);
  if (seconds === null) return <span className="muted">—</span>;
  return <span className="mono">{formatDuration(seconds)}</span>;
}

export function Incidents({
  selectedIncidentId,
  onSelectIncident,
}: {
  selectedIncidentId: string | null;
  onSelectIncident: (incidentId: string | null) => void;
}) {
  const { navigate } = useSession();
  const { canRespond } = useRole();
  const [filter, setFilter] = useState<IncidentStatusFilter>('all');

  const query = useQuery({
    queryKey: qk.incidentsList(filter, LIST_LIMIT),
    queryFn: () => api.incidents(filter, LIST_LIMIT),
  });

  const incidents = query.data ?? [];

  return (
    <>
      <PageHeader
        eyebrow="Ledger"
        title="Incidents"
        lede="Every trigger, acknowledgement, and resolution recorded in this workspace."
      >
        <Button size="sm" onClick={() => void query.refetch()} loading={query.isFetching}>
          <IconRefresh size={14} /> Refresh
        </Button>
      </PageHeader>

      <div className="toolbar">
        <div className="segmented" role="group" aria-label="Filter incidents by status">
          {FILTERS.map((item) => (
            <button
              key={item.value}
              type="button"
              className={`seg-btn ${filter === item.value ? 'is-active' : ''}`}
              aria-pressed={filter === item.value}
              onClick={() => setFilter(item.value)}
            >
              {item.label}
            </button>
          ))}
        </div>
        {query.isSuccess && (
          <p className="toolbar-meta mono" aria-live="polite">
            {incidents.length} {incidents.length === 1 ? 'incident' : 'incidents'}
            {filter === 'all' ? '' : ` · ${filter}`}
          </p>
        )}
      </div>

      {!canRespond && (
        <p className="readonly-note">
          <span>
            Your role does not include incident actions. You can read incidents, timelines, and
            postmortems.
          </span>
        </p>
      )}

      <Panel flush>
        {query.isPending ? (
          <div className="panel-pad">
            <SkeletonRows rows={5} />
          </div>
        ) : query.isError ? (
          <div className="panel-pad">
            <ErrorState
              title="Could not load incidents"
              message={errorMessage(query.error)}
              onRetry={() => void query.refetch()}
            />
          </div>
        ) : incidents.length === 0 ? (
          filter !== 'all' ? (
            <EmptyState
              title="No incidents match this filter"
              action={
                <Button size="sm" onClick={() => setFilter('all')}>
                  Show all incidents
                </Button>
              }
            >
              Nothing is in the {filter === 'acked' ? 'acknowledged' : filter} state right now.
            </EmptyState>
          ) : (
            <EmptyState
              title="No incidents yet"
              action={
                <Button size="sm" onClick={() => navigate('services')}>
                  Go to Services
                </Button>
              }
            >
              Incidents appear here once a service receives an alert from one of its ingest sources.
            </EmptyState>
          )
        ) : (
          <>
            {/* Desktop table */}
            <div className="table-wrap incident-table-wrap">
              <table className="data incident-table">
                <caption className="sr-only">
                  Incidents{filter === 'all' ? '' : ` filtered by ${filter}`}. Select a summary to open
                  details.
                </caption>
                <thead>
                  <tr>
                    <th scope="col">Severity</th>
                    <th scope="col">Incident</th>
                    <th scope="col">Status</th>
                    <th scope="col">Triggered</th>
                    <th scope="col">MTTA</th>
                    <th scope="col">MTTR</th>
                  </tr>
                </thead>
                <tbody>
                  {incidents.map((incident) => (
                    <tr
                      key={incident.id}
                      className={selectedIncidentId === incident.id ? 'is-selected' : undefined}
                    >
                      <td>
                        <SeverityBadge severity={incident.severity} />
                      </td>
                      <td className="incident-cell">
                        <button
                          type="button"
                          className="link-btn incident-summary-btn"
                          onClick={() => onSelectIncident(incident.id)}
                        >
                          {incident.summary}
                        </button>
                        <span className="cell-sub">
                          {incident.service_name}
                          <span aria-hidden="true"> · </span>
                          <span className="mono">{incident.source_type}</span>
                        </span>
                      </td>
                      <td>
                        <StatusBadge status={incident.status} />
                      </td>
                      <td>
                        <span className="time-cell">
                          <LocalTime iso={incident.triggered_at} />
                          <span className="time-rel">{formatRelative(incident.triggered_at)}</span>
                        </span>
                      </td>
                      <td className="nowrap">
                        <AckDuration incident={incident} />
                      </td>
                      <td className="nowrap">
                        <ResolveDuration incident={incident} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            {/* Mobile cards */}
            <ul className="incident-cards">
              {incidents.map((incident) => (
                <li key={incident.id}>
                  <button
                    type="button"
                    className={`incident-card ${selectedIncidentId === incident.id ? 'is-selected' : ''}`}
                    onClick={() => onSelectIncident(incident.id)}
                  >
                    <span className="ic-top">
                      <SeverityBadge severity={incident.severity} />
                      <StatusBadge status={incident.status} />
                    </span>
                    <span className="ic-summary">{incident.summary}</span>
                    <span className="ic-meta">
                      <span>
                        {incident.service_name} · <span className="mono">{incident.source_type}</span>
                      </span>
                      <span className="ic-time">
                        Triggered <LocalTime iso={incident.triggered_at} /> ·{' '}
                        {formatRelative(incident.triggered_at)}
                      </span>
                    </span>
                    <span className="ic-metrics">
                      <span>
                        MTTA <AckDuration incident={incident} />
                      </span>
                      <span>
                        MTTR <ResolveDuration incident={incident} />
                      </span>
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          </>
        )}
      </Panel>

      <p className="table-note">
        MTTA is the time from trigger to acknowledgement. MTTR is the time from trigger to resolution.
        A dash means the incident has not reached that state yet.
      </p>

      {selectedIncidentId && (
        <IncidentDrawer incidentId={selectedIncidentId} onClose={() => onSelectIncident(null)} />
      )}
    </>
  );
}
