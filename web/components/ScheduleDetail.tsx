'use client';

import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import {
  formatDateTimeInZone,
  pluralize,
} from '@/lib/format';
import { qk } from '@/lib/queryKeys';
import { useApplySchedule } from '@/lib/scheduleHooks';
import { useRole } from '@/lib/session';
import { isValidTimeZone } from '@/lib/time';
import type { Member, Schedule, ScheduleLayer, ScheduleOverride } from '@/lib/types';
import { useApiError, useConfirm, useToast } from './overlays';
import { LayerForm, OnCallPreview, OverrideForm } from './ScheduleForms';
import {
  Button,
  EmptyState,
  ErrorState,
  FormError,
  LocalTime,
  Panel,
  ReadOnlyNote,
  SkeletonRows,
  TextField,
  TimezoneField,
} from './ui';
import { IconPencil, IconPlus, IconTrash } from './icons';

type ApplySchedule = (updated: Schedule) => void;

interface EditErrors {
  name?: string;
  timezone?: string;
  form?: string;
}

function ScheduleHeader({
  schedule,
  canManage,
  role,
  applySchedule,
  onDeleted,
}: {
  schedule: Schedule;
  canManage: boolean;
  role: 'owner' | 'admin' | 'responder' | 'viewer';
  applySchedule: ApplySchedule;
  onDeleted: () => void;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const reportError = useApiError();
  const confirm = useConfirm();

  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(schedule.name);
  const [timezone, setTimezone] = useState(schedule.timezone);
  const [errors, setErrors] = useState<EditErrors>({});

  const updateMutation = useMutation({
    mutationFn: (input: { name: string; timezone: string }) =>
      api.updateSchedule(schedule.id, input),
    onSuccess: (updated) => {
      applySchedule(updated);
      void queryClient.invalidateQueries({ queryKey: qk.policies });
      setEditing(false);
      toast.success('Schedule saved.');
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteSchedule(schedule.id),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: qk.schedule(schedule.id) });
      void queryClient.invalidateQueries({ queryKey: qk.schedules });
      void queryClient.invalidateQueries({ queryKey: qk.oncallAll });
      void queryClient.invalidateQueries({ queryKey: qk.policies });
      toast.success('Schedule deleted.');
      onDeleted();
    },
    onError: (error) => reportError(error),
  });

  function startEdit() {
    setName(schedule.name);
    setTimezone(schedule.timezone);
    setErrors({});
    setEditing(true);
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: EditErrors = {};
    const trimmedName = name.trim();
    if (!trimmedName) next.name = 'Enter a schedule name.';
    else if (trimmedName.length > 120) next.name = 'Use 120 characters or fewer.';
    if (!timezone.trim()) next.timezone = 'Enter an IANA timezone.';
    else if (!isValidTimeZone(timezone)) {
      next.timezone = 'Use an IANA timezone name such as Europe/Berlin.';
    }
    if (Object.keys(next).length > 0) {
      setErrors(next);
      return;
    }
    setErrors({});
    updateMutation.mutate({ name: trimmedName, timezone: timezone.trim() });
  }

  async function handleDelete() {
    const confirmed = await confirm({
      title: `Delete schedule “${schedule.name}”?`,
      message:
        'This cannot be undone. If an escalation step targets this schedule, change that step first or the server will refuse the delete.',
      confirmLabel: 'Delete schedule',
      tone: 'danger',
    });
    if (confirmed) deleteMutation.mutate();
  }

  return (
    <>
      <div className="detail-head">
        <div className="detail-head-text">
          <p className="eyebrow">Schedule</p>
          <div className="detail-title-row">
            <h2 className="detail-title">{schedule.name}</h2>
            <span className="tag mono">{schedule.timezone}</span>
          </div>
        </div>
        {canManage && !editing && (
          <div className="detail-actions">
            <Button size="sm" onClick={startEdit}>
              <IconPencil size={14} /> Edit
            </Button>
            <Button
              size="sm"
              variant="ghost"
              className="btn-danger-text"
              loading={deleteMutation.isPending}
              onClick={() => void handleDelete()}
            >
              <IconTrash size={14} /> Delete schedule
            </Button>
          </div>
        )}
      </div>

      {!canManage && <ReadOnlyNote role={role} action="edit this schedule, its layers, or overrides" />}

      {editing && (
        <Panel className="edit-panel">
          <form className="sub-form" onSubmit={handleSubmit} noValidate aria-label="Edit schedule">
            <p className="sub-form-title">Edit schedule</p>
            <FormError message={errors.form} />
            <div className="form-grid">
              <TextField
                id="schedule-edit-name"
                label="Schedule name"
                value={name}
                onChange={(value) => {
                  setName(value);
                  if (errors.name) setErrors((prev) => ({ ...prev, name: undefined }));
                }}
                error={errors.name}
                maxLength={120}
                className="span-2"
                required
              />
              <div className="span-2">
                <TimezoneField
                  id="schedule-edit-tz"
                  value={timezone}
                  onChange={(value) => {
                    setTimezone(value);
                    if (errors.timezone) setErrors((prev) => ({ ...prev, timezone: undefined }));
                  }}
                  error={errors.timezone}
                  hint="IANA timezone name, for example Europe/Berlin. Layer handover times and rotation days are evaluated in this zone."
                />
              </div>
            </div>
            <div className="form-actions">
              <Button type="submit" variant="primary" loading={updateMutation.isPending}>
                {updateMutation.isPending ? 'Saving…' : 'Save changes'}
              </Button>
              <Button variant="ghost" onClick={() => setEditing(false)}>
                Cancel
              </Button>
            </div>
          </form>
        </Panel>
      )}
    </>
  );
}

function LayersSection({
  schedule,
  members,
  canManage,
  applySchedule,
}: {
  schedule: Schedule;
  members: Member[];
  canManage: boolean;
  applySchedule: ApplySchedule;
}) {
  const toast = useToast();
  const reportError = useApiError();
  const confirm = useConfirm();
  const [formMode, setFormMode] = useState<
    { type: 'add' } | { type: 'edit'; layer: ScheduleLayer } | null
  >(null);

  const deleteMutation = useMutation({
    mutationFn: (layerId: string) => api.deleteLayer(schedule.id, layerId),
    onSuccess: (updated, layerId) => {
      applySchedule(updated);
      setFormMode((current) =>
        current && current.type === 'edit' && current.layer.id === layerId ? null : current,
      );
      toast.success('Layer deleted.');
    },
    onError: (error) => reportError(error),
  });

  const layers = [...schedule.layers].sort((a, b) => a.position - b.position);

  async function handleDeleteLayer(layer: ScheduleLayer) {
    const confirmed = await confirm({
      title: `Delete layer “${layer.name}”?`,
      message:
        'Members in this layer stop being scheduled by it. Overrides on this schedule are not changed.',
      confirmLabel: 'Delete layer',
      tone: 'danger',
    });
    if (confirmed) deleteMutation.mutate(layer.id);
  }

  return (
    <Panel
      title="Layers"
      index="01"
      aside={`${layers.length} ${pluralize(layers.length, 'layer')}`}
      actions={
        canManage && formMode === null ? (
          <Button size="sm" variant="primary" onClick={() => setFormMode({ type: 'add' })}>
            <IconPlus size={14} /> Add layer
          </Button>
        ) : undefined
      }
    >
      {formMode && (
        <LayerForm
          key={formMode.type === 'add' ? 'add' : formMode.layer.id}
          schedule={schedule}
          members={members}
          mode={formMode}
          onCancel={() => setFormMode(null)}
          onDone={() => setFormMode(null)}
        />
      )}

      {layers.length === 0 ? (
        !formMode && (
          <EmptyState
            title="No layers yet"
            action={
              canManage ? (
                <Button size="sm" onClick={() => setFormMode({ type: 'add' })}>
                  Add layer
                </Button>
              ) : undefined
            }
          >
            A layer sets who is on call, the rotation period, and the handover time. Layers are
            evaluated from the first added to the last.
          </EmptyState>
        )
      ) : (
        <div className="layer-list">
          {layers.map((layer) => (
            <article key={layer.id} className="layer-card">
              <header className="layer-head">
                <div className="layer-title">
                  <span className="layer-pos mono" aria-hidden="true">
                    {String(layer.position + 1).padStart(2, '0')}
                  </span>
                  <h4>{layer.name}</h4>
                </div>
                {canManage && (
                  <div className="row-actions">
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => setFormMode({ type: 'edit', layer })}
                    >
                      <IconPencil size={14} /> Edit
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="btn-danger-text"
                      loading={deleteMutation.isPending && deleteMutation.variables === layer.id}
                      onClick={() => void handleDeleteLayer(layer)}
                    >
                      <IconTrash size={14} /> Delete
                    </Button>
                  </div>
                )}
              </header>
              <dl className="layer-facts">
                <div>
                  <dt>Period</dt>
                  <dd>
                    {layer.period_days} {pluralize(layer.period_days, 'day')}
                  </dd>
                </div>
                <div>
                  <dt>Handover</dt>
                  <dd>
                    <span className="mono">{layer.handover_time}</span>{' '}
                    <span className="muted">({schedule.timezone})</span>
                  </dd>
                </div>
                <div>
                  <dt>Anchor (your time)</dt>
                  <dd>
                    <LocalTime iso={layer.anchor_at} />
                  </dd>
                </div>
              </dl>
              <p className="layer-zone">
                Anchor in {schedule.timezone}:{' '}
                <span className="mono">
                  {formatDateTimeInZone(layer.anchor_at, schedule.timezone)}
                </span>
              </p>
              <div className="layer-members">
                <p className="field-label">Members, in rotation order</p>
                <ol className="picked-list member-view">
                  {[...layer.members]
                    .sort((a, b) => a.position - b.position)
                    .map((member, index) => (
                      <li key={member.user_id} className="picked-item">
                        <span className="chip-index mono" aria-hidden="true">
                          {index + 1}
                        </span>
                        <span className="picked-name">
                          {member.name} <span className="mono muted">{member.email}</span>
                        </span>
                      </li>
                    ))}
                </ol>
              </div>
            </article>
          ))}
        </div>
      )}
    </Panel>
  );
}

function OverridesSection({
  schedule,
  members,
  canManage,
  applySchedule,
}: {
  schedule: Schedule;
  members: Member[];
  canManage: boolean;
  applySchedule: ApplySchedule;
}) {
  const toast = useToast();
  const reportError = useApiError();
  const confirm = useConfirm();
  const [showForm, setShowForm] = useState(false);

  const deleteMutation = useMutation({
    mutationFn: (overrideId: string) => api.deleteOverride(schedule.id, overrideId),
    onSuccess: (updated) => {
      applySchedule(updated);
      toast.success('Override removed.');
    },
    onError: (error) => reportError(error),
  });

  const overrides = [...schedule.overrides].sort(
    (a, b) => new Date(a.starts_at).getTime() - new Date(b.starts_at).getTime(),
  );

  async function handleDelete(override: ScheduleOverride) {
    const confirmed = await confirm({
      title: `Remove override for ${override.name}?`,
      message: 'The schedule falls back to its rotation layers for this window.',
      confirmLabel: 'Remove override',
      tone: 'danger',
    });
    if (confirmed) deleteMutation.mutate(override.id);
  }

  return (
    <Panel
      title="Overrides"
      index="03"
      aside={`${overrides.length} ${pluralize(overrides.length, 'override')}`}
      actions={
        canManage && !showForm ? (
          <Button size="sm" onClick={() => setShowForm(true)}>
            <IconPlus size={14} /> Add override
          </Button>
        ) : undefined
      }
    >
      {showForm && (
        <OverrideForm
          schedule={schedule}
          members={members}
          onCancel={() => setShowForm(false)}
          onDone={() => setShowForm(false)}
        />
      )}

      {overrides.length === 0 ? (
        !showForm && (
          <EmptyState
            title="No overrides"
            action={
              canManage ? (
                <Button size="sm" onClick={() => setShowForm(true)}>
                  Add override
                </Button>
              ) : undefined
            }
          >
            Overrides cover swaps, holidays, or gaps. They take priority over rotation layers for the
            chosen window.
          </EmptyState>
        )
      ) : (
        <ul className="override-list">
          {overrides.map((override) => (
            <li key={override.id} className="override-item">
              <div className="override-main">
                <p className="override-person">
                  <span className="override-name">{override.name}</span>{' '}
                  <span className="mono muted">{override.email}</span>
                </p>
                <p className="override-time mono">
                  <LocalTime iso={override.starts_at} /> <span className="muted">to</span>{' '}
                  <LocalTime iso={override.ends_at} />
                </p>
              </div>
              {canManage && (
                <Button
                  size="sm"
                  variant="ghost"
                  className="btn-danger-text"
                  loading={deleteMutation.isPending && deleteMutation.variables === override.id}
                  onClick={() => void handleDelete(override)}
                >
                  <IconTrash size={14} /> Delete
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

export function ScheduleDetail({
  scheduleId,
  onDeleted,
}: {
  scheduleId: string;
  onDeleted: () => void;
}) {
  const { canManage, role } = useRole();
  const applySchedule = useApplySchedule(scheduleId);
  const query = useQuery({
    queryKey: qk.schedule(scheduleId),
    queryFn: () => api.schedule(scheduleId),
  });
  const membersQuery = useQuery({
    queryKey: qk.members,
    queryFn: api.members,
    enabled: canManage,
  });
  const members = membersQuery.data ?? [];

  if (query.isPending) {
    return (
      <Panel>
        <SkeletonRows rows={5} />
      </Panel>
    );
  }
  if (query.isError || !query.data) {
    return (
      <Panel>
        <ErrorState
          title="Could not load this schedule"
          message={query.isError ? errorMessage(query.error) : 'The schedule was not found.'}
          onRetry={() => void query.refetch()}
        />
      </Panel>
    );
  }

  const schedule = query.data;

  return (
    <div className="detail-stack">
      <ScheduleHeader
        schedule={schedule}
        canManage={canManage}
        role={role}
        applySchedule={applySchedule}
        onDeleted={onDeleted}
      />
      {canManage && membersQuery.isError && (
        <ErrorState
          title="Could not load workspace members"
          message={errorMessage(membersQuery.error)}
          onRetry={() => void membersQuery.refetch()}
        />
      )}
      <LayersSection
        schedule={schedule}
        members={members}
        canManage={canManage}
        applySchedule={applySchedule}
      />
      <Panel title="On-call preview" index="02">
        <OnCallPreview schedule={schedule} />
      </Panel>
      <OverridesSection
        schedule={schedule}
        members={members}
        canManage={canManage}
        applySchedule={applySchedule}
      />
    </div>
  );
}
