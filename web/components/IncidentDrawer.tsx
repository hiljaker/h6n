'use client';

import { useState, type FormEvent, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import {
  formatDateOnly,
  formatDateTime,
  formatDateTimeWithZone,
  formatDuration,
  humanizeToken,
  pluralize,
  secondsBetween,
  todayLocalDate,
} from '@/lib/format';
import { useIncidentAction } from '@/lib/incidentHooks';
import { qk } from '@/lib/queryKeys';
import { useRole } from '@/lib/session';
import type {
  ActionItem,
  IncidentDetail,
  IncidentEvent,
  PostmortemInput,
  Role,
} from '@/lib/types';
import { SideSheet, useApiError, useConfirm, useToast } from './overlays';
import {
  Button,
  DeliveryBadge,
  ErrorState,
  FormError,
  LocalTime,
  Marker,
  ReadOnlyNote,
  SeverityBadge,
  SkeletonRows,
  StatusBadge,
  TextAreaField,
  TextField,
  type MarkerShape,
} from './ui';
import { IconX } from './icons';

// ---------------------------------------------------------------------------
// Event helpers
// ---------------------------------------------------------------------------

type EventTone = 'signal' | 'warn' | 'ok' | 'ink' | 'muted';

const EVENT_META: Record<string, { label: string; shape: MarkerShape; tone: EventTone }> = {
  triggered: { label: 'Triggered', shape: 'square', tone: 'signal' },
  acked: { label: 'Acknowledged', shape: 'diamond', tone: 'warn' },
  acknowledged: { label: 'Acknowledged', shape: 'diamond', tone: 'warn' },
  resolved: { label: 'Resolved', shape: 'circle', tone: 'ok' },
  note: { label: 'Note', shape: 'ring', tone: 'ink' },
  notification_sent: { label: 'Notification sent', shape: 'circle', tone: 'ok' },
  notification_failed: { label: 'Notification failed', shape: 'square', tone: 'signal' },
  escalated: { label: 'Escalated', shape: 'triangle', tone: 'warn' },
};

function eventMeta(type: string): { label: string; shape: MarkerShape; tone: EventTone } {
  const known = EVENT_META[type.toLowerCase()];
  if (known) return known;
  return { label: humanizeToken(type), shape: 'ring', tone: 'muted' };
}

const TEXT_KEYS = ['body', 'note', 'text', 'message'];

function pickEventText(data: Record<string, unknown>): string | null {
  for (const key of TEXT_KEYS) {
    const value = data[key];
    if (typeof value === 'string' && value.trim().length > 0) return value;
  }
  return null;
}

function EventBody({ event }: { event: IncidentEvent }) {
  const data = event.data ?? {};
  const text = pickEventText(data);
  const primitives = Object.entries(data).filter(
    ([key, value]) =>
      !(text !== null && TEXT_KEYS.includes(key)) &&
      (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean'),
  );
  const complex = Object.entries(data).filter(([, value]) => typeof value === 'object' && value !== null);
  return (
    <>
      {text !== null && <p className="timeline-note">{text}</p>}
      {primitives.length > 0 && (
        <dl className="event-data">
          {primitives.map(([key, value]) => (
            <div key={key}>
              <dt>{humanizeToken(key)}</dt>
              <dd>{String(value)}</dd>
            </div>
          ))}
        </dl>
      )}
      {text === null && primitives.length === 0 && complex.length > 0 && (
        <pre className="code-block">{JSON.stringify(Object.fromEntries(complex), null, 2)}</pre>
      )}
    </>
  );
}

function SectionHeading({
  id,
  num,
  title,
  aside,
}: {
  id: string;
  num: string;
  title: string;
  aside?: ReactNode;
}) {
  return (
    <div className="section-head">
      <h3 id={id} className="section-title">
        <span className="section-num" aria-hidden="true">
          {num}
        </span>
        {title}
      </h3>
      {aside && <span className="section-aside">{aside}</span>}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Header actions
// ---------------------------------------------------------------------------

function DrawerActions({
  detail,
  canRespond,
  role,
}: {
  detail: IncidentDetail;
  canRespond: boolean;
  role: Role;
}) {
  const ack = useIncidentAction('ack');
  const resolve = useIncidentAction('resolve');

  if (!canRespond) {
    return <ReadOnlyNote role={role} action="acknowledge, resolve, or annotate incidents" />;
  }
  if (detail.status === 'resolved') {
    return (
      <p className="drawer-resolved">
        <Marker shape="circle" />
        <span>
          Resolved <LocalTime iso={detail.resolved_at} relative />
        </span>
      </p>
    );
  }
  const busy = ack.isPending || resolve.isPending;
  return (
    <div className="drawer-actions">
      {detail.status === 'open' && (
        <Button
          variant="primary"
          loading={ack.isPending}
          disabled={busy}
          onClick={() => ack.mutate(detail.id)}
        >
          Acknowledge
        </Button>
      )}
      <Button loading={resolve.isPending} disabled={busy} onClick={() => resolve.mutate(detail.id)}>
        Resolve
      </Button>
    </div>
  );
}

// ---------------------------------------------------------------------------
// 01 Details
// ---------------------------------------------------------------------------

function DetailValue({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="meta-item">
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}

function DetailsSection({ detail }: { detail: IncidentDetail }) {
  const mtta = detail.metrics?.mtta_seconds ?? secondsBetween(detail.triggered_at, detail.acknowledged_at);
  const mttr = detail.metrics?.mttr_seconds ?? secondsBetween(detail.triggered_at, detail.resolved_at);
  return (
    <section className="drawer-section" aria-labelledby="incident-details-heading">
      <SectionHeading id="incident-details-heading" num="01" title="Details" />
      <dl className="meta-grid">
        <DetailValue label="Service">{detail.service_name}</DetailValue>
        <DetailValue label="Source">
          <span className="mono">{detail.source_type}</span>
        </DetailValue>
        <DetailValue label="Triggered">
          <LocalTime iso={detail.triggered_at} relative />
        </DetailValue>
        <DetailValue label="Last seen">
          <LocalTime iso={detail.last_seen_at} relative />
        </DetailValue>
        <DetailValue label="Acknowledged">
          <LocalTime iso={detail.acknowledged_at} relative />
        </DetailValue>
        <DetailValue label="Resolved">
          <LocalTime iso={detail.resolved_at} relative />
        </DetailValue>
        <DetailValue label="MTTA">
          {mtta === null || mtta === undefined ? (
            <span className="muted">—</span>
          ) : (
            <span className="mono">{formatDuration(mtta)}</span>
          )}
        </DetailValue>
        <DetailValue label="MTTR">
          {mttr === null || mttr === undefined ? (
            <span className="muted">—</span>
          ) : (
            <span className="mono">{formatDuration(mttr)}</span>
          )}
        </DetailValue>
        <div className="meta-item meta-span">
          <dt>Dedupe key</dt>
          <dd>
            <code className="mono wrap-anywhere">{detail.dedupe_key}</code>
          </dd>
        </div>
      </dl>
    </section>
  );
}

// ---------------------------------------------------------------------------
// 02 Timeline + notes
// ---------------------------------------------------------------------------

function TimelineSection({
  detail,
  canRespond,
  role,
}: {
  detail: IncidentDetail;
  canRespond: boolean;
  role: Role;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const [note, setNote] = useState('');
  const [noteError, setNoteError] = useState<string | null>(null);

  const events = [...detail.events].sort(
    (a, b) => new Date(a.created_at).getTime() - new Date(b.created_at).getTime() || a.id - b.id,
  );

  const addNote = useMutation({
    mutationFn: (body: string) => api.addNote(detail.id, body),
    onSuccess: () => {
      setNote('');
      setNoteError(null);
      toast.success('Note added to the timeline.');
      void queryClient.invalidateQueries({ queryKey: qk.incident(detail.id) });
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setNoteError(errorMessage(error));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = note.trim();
    if (!trimmed) {
      setNoteError('Write a note before adding it.');
      return;
    }
    if (trimmed.length > 4000) {
      setNoteError('Notes can be at most 4000 characters.');
      return;
    }
    setNoteError(null);
    addNote.mutate(trimmed);
  }

  return (
    <section className="drawer-section" aria-labelledby="incident-timeline-heading">
      <SectionHeading
        id="incident-timeline-heading"
        num="02"
        title="Timeline"
        aside={`${events.length} ${pluralize(events.length, 'event')}`}
      />
      {events.length === 0 ? (
        <p className="muted small">No timeline events recorded.</p>
      ) : (
        <ol className="timeline">
          {events.map((event) => {
            const meta = eventMeta(event.type);
            return (
              <li key={event.id} className="timeline-item">
                <span className={`timeline-marker tl-${meta.tone}`} aria-hidden="true">
                  <Marker shape={meta.shape} />
                </span>
                <div className="timeline-main">
                  <p className="timeline-head">
                    <span className="timeline-type">{meta.label}</span>
                    <time
                      className="mono timeline-time"
                      dateTime={event.created_at}
                      title={formatDateTimeWithZone(event.created_at)}
                    >
                      {formatDateTime(event.created_at)}
                    </time>
                  </p>
                  <EventBody event={event} />
                </div>
              </li>
            );
          })}
        </ol>
      )}

      {canRespond ? (
        <form className="inline-form" onSubmit={handleSubmit} noValidate>
          <TextAreaField
            id="incident-note"
            label="Add note"
            value={note}
            onChange={(value) => {
              setNote(value);
              if (noteError) setNoteError(null);
            }}
            error={noteError}
            hint="Notes appear on the timeline with the current time. Up to 4000 characters."
            rows={3}
            maxLength={4000}
            placeholder="What did you check? What changed?"
          />
          <div className="form-actions">
            <Button type="submit" variant="primary" loading={addNote.isPending}>
              {addNote.isPending ? 'Adding note…' : 'Add note'}
            </Button>
          </div>
        </form>
      ) : (
        <ReadOnlyNote role={role} action="add notes to incidents" />
      )}
    </section>
  );
}

// ---------------------------------------------------------------------------
// 03 Delivery attempts
// ---------------------------------------------------------------------------

function DeliveriesSection({ detail }: { detail: IncidentDetail }) {
  const deliveries = detail.deliveries;
  return (
    <section className="drawer-section" aria-labelledby="incident-deliveries-heading">
      <SectionHeading
        id="incident-deliveries-heading"
        num="03"
        title="Delivery attempts"
        aside={`${deliveries.length} ${pluralize(deliveries.length, 'attempt')}`}
      />
      {deliveries.length === 0 ? (
        <p className="muted small">No delivery attempts recorded for this incident.</p>
      ) : (
        <div className="table-wrap">
          <table className="data compact-table">
            <thead>
              <tr>
                <th scope="col">Channel</th>
                <th scope="col">Step</th>
                <th scope="col">Status</th>
                <th scope="col">Attempts</th>
                <th scope="col">Error</th>
                <th scope="col">Time</th>
              </tr>
            </thead>
            <tbody>
              {deliveries.map((delivery) => (
                <tr key={delivery.id}>
                  <td>
                    <span className="cell-strong">{delivery.channel_name}</span>
                    <span className="cell-sub mono">{delivery.channel_type}</span>
                  </td>
                  <td className="nowrap mono">Step {delivery.step_position + 1}</td>
                  <td>
                    <DeliveryBadge status={delivery.status} />
                  </td>
                  <td className="mono">{delivery.attempts}</td>
                  <td className="delivery-error">
                    {delivery.last_error ? (
                      <code className="mono wrap-anywhere">{delivery.last_error}</code>
                    ) : (
                      <span className="muted">—</span>
                    )}
                  </td>
                  <td className="nowrap">
                    <LocalTime iso={delivery.sent_at ?? delivery.created_at} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

// ---------------------------------------------------------------------------
// 04 Postmortem
// ---------------------------------------------------------------------------

const PM_FIELDS: { key: keyof PostmortemInput; label: string; placeholder: string }[] = [
  {
    key: 'impact',
    label: 'Impact',
    placeholder: 'What did users or systems experience? Who was affected, and for how long?',
  },
  {
    key: 'root_cause',
    label: 'Root cause',
    placeholder: 'What failed, and what made it possible?',
  },
  {
    key: 'what_went_well',
    label: 'What went well',
    placeholder: 'What helped detect, diagnose, or recover quickly?',
  },
  {
    key: 'what_went_wrong',
    label: 'What went wrong',
    placeholder: 'Where did response slow down or go sideways?',
  },
];

function PostmortemSection({
  detail,
  canEdit,
  role,
}: {
  detail: IncidentDetail;
  canEdit: boolean;
  role: Role;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const postmortem = detail.postmortem;
  const [values, setValues] = useState<PostmortemInput>({
    impact: postmortem.impact ?? '',
    root_cause: postmortem.root_cause ?? '',
    what_went_well: postmortem.what_went_well ?? '',
    what_went_wrong: postmortem.what_went_wrong ?? '',
  });
  const [formError, setFormError] = useState<string | null>(null);

  const save = useMutation({
    mutationFn: (input: PostmortemInput) => api.putPostmortem(detail.id, input),
    onSuccess: (updated) => {
      queryClient.setQueryData<IncidentDetail>(qk.incident(detail.id), (prev) =>
        prev ? { ...prev, postmortem: updated } : prev,
      );
      void queryClient.invalidateQueries({ queryKey: qk.incident(detail.id) });
      toast.success('Postmortem saved.');
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setFormError(errorMessage(error));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setFormError(null);
    save.mutate(values);
  }

  const savedLabel = postmortem.updated_at
    ? `Last saved ${formatDateTime(postmortem.updated_at)}`
    : 'Not saved yet';

  return (
    <section className="drawer-section" aria-labelledby="incident-postmortem-heading">
      <SectionHeading
        id="incident-postmortem-heading"
        num="04"
        title="Postmortem"
        aside={canEdit ? savedLabel : undefined}
      />
      {canEdit ? (
        <form className="form" onSubmit={handleSubmit} noValidate>
          <FormError message={formError} />
          {PM_FIELDS.map((field) => (
            <TextAreaField
              key={field.key}
              id={`pm-${field.key}`}
              label={field.label}
              value={values[field.key]}
              onChange={(value) => setValues((prev) => ({ ...prev, [field.key]: value }))}
              rows={3}
              placeholder={field.placeholder}
            />
          ))}
          <div className="form-actions">
            <Button type="submit" variant="primary" loading={save.isPending}>
              {save.isPending ? 'Saving…' : 'Save postmortem'}
            </Button>
            <span className="form-actions-note">{savedLabel}</span>
          </div>
        </form>
      ) : (
        <>
          <dl className="pm-read">
            {PM_FIELDS.map((field) => (
              <div key={field.key}>
                <dt>{field.label}</dt>
                <dd>{postmortem[field.key].trim() ? postmortem[field.key] : '—'}</dd>
              </div>
            ))}
          </dl>
          <ReadOnlyNote role={role} action="edit the postmortem" />
        </>
      )}
    </section>
  );
}

// ---------------------------------------------------------------------------
// 05 Action items
// ---------------------------------------------------------------------------

function ActionItemsSection({
  detail,
  canEdit,
  role,
}: {
  detail: IncidentDetail;
  canEdit: boolean;
  role: Role;
}) {
  const queryClient = useQueryClient();
  const confirm = useConfirm();
  const toast = useToast();
  const reportError = useApiError();
  const incidentId = detail.id;
  const items = detail.action_items;

  const [title, setTitle] = useState('');
  const [owner, setOwner] = useState('');
  const [dueDate, setDueDate] = useState('');
  const [errors, setErrors] = useState<{ title?: string; owner?: string; form?: string }>({});

  const incidentKey = qk.incident(incidentId);
  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: incidentKey });
  };

  function patchItemInCache(itemId: string, patch: Partial<ActionItem>) {
    queryClient.setQueryData<IncidentDetail>(incidentKey, (prev) =>
      prev
        ? {
            ...prev,
            action_items: prev.action_items.map((item) =>
              item.id === itemId ? { ...item, ...patch } : item,
            ),
          }
        : prev,
    );
  }

  const addItem = useMutation({
    mutationFn: (input: { title: string; owner?: string; due_date?: string }) =>
      api.createActionItem(incidentId, input),
    onSuccess: (created) => {
      queryClient.setQueryData<IncidentDetail>(incidentKey, (prev) =>
        prev ? { ...prev, action_items: [...prev.action_items, created] } : prev,
      );
      setTitle('');
      setOwner('');
      setDueDate('');
      setErrors({});
      toast.success('Action item added.');
      invalidate();
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  const toggleItem = useMutation({
    mutationFn: ({ itemId, done }: { itemId: string; done: boolean }) =>
      api.updateActionItem(itemId, { done }),
    onMutate: ({ itemId, done }) => {
      patchItemInCache(itemId, { done });
    },
    onError: (error, { itemId, done }) => {
      patchItemInCache(itemId, { done: !done });
      reportError(error);
    },
    onSettled: invalidate,
  });

  const deleteItem = useMutation({
    mutationFn: (itemId: string) => api.deleteActionItem(itemId),
    onSuccess: (_data, itemId) => {
      queryClient.setQueryData<IncidentDetail>(incidentKey, (prev) =>
        prev ? { ...prev, action_items: prev.action_items.filter((item) => item.id !== itemId) } : prev,
      );
      toast.success('Action item deleted.');
    },
    onError: (error) => reportError(error),
    onSettled: invalidate,
  });

  function handleAdd(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: { title?: string; owner?: string } = {};
    const trimmedTitle = title.trim();
    if (!trimmedTitle) next.title = 'Enter a title for the action item.';
    else if (trimmedTitle.length > 240) next.title = 'Use 240 characters or fewer.';
    const trimmedOwner = owner.trim();
    if (trimmedOwner.length > 120) next.owner = 'Use 120 characters or fewer.';
    if (next.title || next.owner) {
      setErrors(next);
      return;
    }
    setErrors({});
    addItem.mutate({
      title: trimmedTitle,
      ...(trimmedOwner ? { owner: trimmedOwner } : {}),
      ...(dueDate ? { due_date: dueDate } : {}),
    });
  }

  async function handleDelete(item: ActionItem) {
    const confirmed = await confirm({
      title: `Delete action item “${item.title}”?`,
      message: 'The action item is removed from this postmortem. This cannot be undone.',
      confirmLabel: 'Delete item',
      tone: 'danger',
    });
    if (confirmed) deleteItem.mutate(item.id);
  }

  const today = todayLocalDate();

  return (
    <section className="drawer-section" aria-labelledby="incident-actions-heading">
      <SectionHeading
        id="incident-actions-heading"
        num="05"
        title="Action items"
        aside={
          items.length > 0
            ? `${items.filter((item) => item.done).length} of ${items.length} done`
            : undefined
        }
      />
      {items.length === 0 ? (
        <p className="muted small">No action items yet.</p>
      ) : (
        <ul className="action-list">
          {items.map((item) => {
            const isOverdue = !item.done && Boolean(item.due_date) && (item.due_date ?? '') < today;
            const isDeleting = deleteItem.isPending && deleteItem.variables === item.id;
            const isToggling = toggleItem.isPending && toggleItem.variables?.itemId === item.id;
            return (
              <li key={item.id} className={`action-item ${item.done ? 'is-done' : ''}`}>
                <label className="action-check">
                  <input
                    type="checkbox"
                    checked={item.done}
                    disabled={!canEdit || isDeleting || isToggling}
                    onChange={(event) =>
                      toggleItem.mutate({ itemId: item.id, done: event.target.checked })
                    }
                    aria-label={`${item.done ? 'Mark as not done' : 'Mark as done'}: ${item.title}`}
                  />
                </label>
                <div className="action-body">
                  <p className="action-title">{item.title}</p>
                  <p className="action-meta">
                    <span>Owner: {item.owner?.trim() ? item.owner : 'None'}</span>
                    <span aria-hidden="true" className="dot-sep">
                      ·
                    </span>
                    <span>
                      Due: {item.due_date ? formatDateOnly(item.due_date) : 'None'}
                      {isOverdue && (
                        <>
                          {' '}
                          <span className="overdue">
                            <Marker shape="triangle" /> Overdue
                          </span>
                        </>
                      )}
                    </span>
                  </p>
                </div>
                {canEdit && (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="btn-danger-text"
                    loading={isDeleting}
                    onClick={() => void handleDelete(item)}
                  >
                    Delete
                  </Button>
                )}
              </li>
            );
          })}
        </ul>
      )}

      {canEdit ? (
        <form className="action-form" onSubmit={handleAdd} noValidate>
          <FormError message={errors.form} />
          <TextField
            id="action-title"
            label="New action item"
            value={title}
            onChange={(value) => {
              setTitle(value);
              if (errors.title || errors.form) setErrors((prev) => ({ ...prev, title: undefined, form: undefined }));
            }}
            error={errors.title}
            placeholder="Add a runbook check for the failing queue"
            maxLength={240}
            className="action-form-title"
          />
          <TextField
            id="action-owner"
            label="Owner"
            optional
            value={owner}
            onChange={setOwner}
            error={errors.owner}
            placeholder="Name or team"
            maxLength={120}
          />
          <TextField
            id="action-due"
            label="Due date"
            optional
            type="date"
            value={dueDate}
            onChange={setDueDate}
          />
          <div className="action-form-submit">
            <Button type="submit" variant="primary" loading={addItem.isPending}>
              {addItem.isPending ? 'Adding…' : 'Add item'}
            </Button>
          </div>
        </form>
      ) : (
        <ReadOnlyNote role={role} action="manage action items" />
      )}
    </section>
  );
}

// ---------------------------------------------------------------------------
// Drawer
// ---------------------------------------------------------------------------

export function IncidentDrawer({
  incidentId,
  onClose,
}: {
  incidentId: string;
  onClose: () => void;
}) {
  const { canRespond, role } = useRole();
  const query = useQuery({
    queryKey: qk.incident(incidentId),
    queryFn: () => api.incident(incidentId),
  });
  const detail = query.data;
  const postmortemKey = detail
    ? `${detail.id}:${detail.postmortem.updated_at ?? 'unsaved'}`
    : 'loading';

  return (
    <SideSheet open onClose={onClose} labelledBy="incident-drawer-title">
      <header className="drawer-head">
        <div className="drawer-head-row">
          <p className="eyebrow">
            <span className="lamp lamp-signal" aria-hidden="true" />
            Incident <span className="mono">#{incidentId.slice(0, 8)}</span>
          </p>
          <button
            type="button"
            className="icon-btn"
            aria-label="Close incident details"
            onClick={onClose}
          >
            <IconX size={18} />
          </button>
        </div>
        {detail ? (
          <>
            <div className="drawer-badges">
              <SeverityBadge severity={detail.severity} />
              <StatusBadge status={detail.status} />
              <span className="mono drawer-service">{detail.service_name}</span>
            </div>
            <h2 id="incident-drawer-title" className="drawer-title">
              {detail.summary}
            </h2>
            <DrawerActions detail={detail} canRespond={canRespond} role={role} />
          </>
        ) : (
          <h2 id="incident-drawer-title" className="drawer-title">
            {query.isError ? 'Incident unavailable' : 'Loading incident…'}
          </h2>
        )}
      </header>

      <div className="drawer-body">
        {query.isPending ? (
          <SkeletonRows rows={6} />
        ) : query.isError ? (
          <ErrorState
            title="Could not load this incident"
            message={errorMessage(query.error)}
            onRetry={() => void query.refetch()}
          />
        ) : detail ? (
          <>
            <DetailsSection detail={detail} />
            <TimelineSection detail={detail} canRespond={canRespond} role={role} />
            <DeliveriesSection detail={detail} />
            <PostmortemSection key={postmortemKey} detail={detail} canEdit={canRespond} role={role} />
            <ActionItemsSection detail={detail} canEdit={canRespond} role={role} />
            {detail.raw_payload && (
              <section className="drawer-section" aria-labelledby="incident-raw-heading">
                <h3 id="incident-raw-heading" className="section-title">
                  <span className="section-num" aria-hidden="true">
                    06
                  </span>
                  Raw payload
                </h3>
                <pre className="code-block">{JSON.stringify(detail.raw_payload, null, 2)}</pre>
              </section>
            )}
          </>
        ) : null}
      </div>
    </SideSheet>
  );
}
