'use client';

import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import { pluralize } from '@/lib/format';
import { qk } from '@/lib/queryKeys';
import { useRole } from '@/lib/session';
import { isValidTimeZone } from '@/lib/time';
import type { Schedule } from '@/lib/types';
import { useToast } from './overlays';
import { ScheduleDetail } from './ScheduleDetail';
import {
  Button,
  EmptyState,
  ErrorState,
  FormError,
  PageHeader,
  Panel,
  SkeletonRows,
  TextField,
  TimezoneField,
} from './ui';
import { IconArrowLeft, IconPlus } from './icons';

function CreateScheduleForm({
  onCreated,
  onCancel,
}: {
  onCreated: (schedule: Schedule) => void;
  onCancel: () => void;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState('');
  const [timezone, setTimezone] = useState('');
  const [errors, setErrors] = useState<{ name?: string; timezone?: string; form?: string }>({});

  const mutation = useMutation({
    mutationFn: (input: { name: string; timezone: string }) => api.createSchedule(input),
    onSuccess: (created) => {
      queryClient.setQueryData(qk.schedule(created.id), created);
      queryClient.setQueryData<Schedule[]>(qk.schedules, (prev) =>
        prev ? [...prev, created] : [created],
      );
      void queryClient.invalidateQueries({ queryKey: qk.schedules });
      toast.success('Schedule created. Add a layer to start the rotation.');
      onCreated(created);
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: { name?: string; timezone?: string } = {};
    const trimmedName = name.trim();
    if (!trimmedName) next.name = 'Enter a schedule name.';
    else if (trimmedName.length > 120) next.name = 'Use 120 characters or fewer.';
    const trimmedZone = timezone.trim();
    if (!trimmedZone) next.timezone = 'Enter an IANA timezone.';
    else if (!isValidTimeZone(trimmedZone)) {
      next.timezone = 'Use an IANA timezone name such as Europe/Berlin.';
    }
    if (next.name || next.timezone) {
      setErrors(next);
      return;
    }
    setErrors({});
    mutation.mutate({ name: trimmedName, timezone: trimmedZone });
  }

  return (
    <form className="sub-form" onSubmit={handleSubmit} noValidate aria-label="Create schedule">
      <p className="sub-form-title">New schedule</p>
      <FormError message={errors.form} />
      <TextField
        id="schedule-create-name"
        label="Schedule name"
        value={name}
        onChange={(value) => {
          setName(value);
          if (errors.name) setErrors((prev) => ({ ...prev, name: undefined }));
        }}
        error={errors.name}
        placeholder="Platform primary"
        maxLength={120}
        required
      />
      <TimezoneField
        id="schedule-create-tz"
        value={timezone}
        onChange={(value) => {
          setTimezone(value);
          if (errors.timezone) setErrors((prev) => ({ ...prev, timezone: undefined }));
        }}
        error={errors.timezone}
        hint="IANA timezone name for rotation handovers, for example Europe/Berlin or America/New_York."
      />
      <div className="form-actions">
        <Button type="submit" variant="primary" loading={mutation.isPending}>
          {mutation.isPending ? 'Creating…' : 'Create schedule'}
        </Button>
        <Button variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

export function Schedules() {
  const { canManage } = useRole();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);

  const query = useQuery({ queryKey: qk.schedules, queryFn: api.schedules });
  const schedules = query.data ?? [];

  return (
    <>
      <PageHeader
        eyebrow="On-call"
        title="Schedules"
        lede="Rotation layers decide who is on call. Overrides cover swaps and gaps."
      />

      <div className={`split ${selectedId ? 'has-selection' : ''}`}>
        <div className="split-list">
          <Panel
            title="All schedules"
            index="01"
            aside={query.isSuccess ? String(schedules.length) : undefined}
            actions={
              canManage && !showCreate ? (
                <Button size="sm" variant="primary" onClick={() => setShowCreate(true)}>
                  <IconPlus size={14} /> New schedule
                </Button>
              ) : undefined
            }
          >
            {showCreate && (
              <CreateScheduleForm
                onCancel={() => setShowCreate(false)}
                onCreated={(created) => {
                  setShowCreate(false);
                  setSelectedId(created.id);
                }}
              />
            )}

            {query.isPending ? (
              <SkeletonRows rows={3} />
            ) : query.isError ? (
              <ErrorState
                title="Could not load schedules"
                message={errorMessage(query.error)}
                onRetry={() => void query.refetch()}
              />
            ) : schedules.length === 0 ? (
              !showCreate && (
                <EmptyState
                  title="No schedules yet"
                  action={
                    canManage ? (
                      <Button size="sm" onClick={() => setShowCreate(true)}>
                        New schedule
                      </Button>
                    ) : undefined
                  }
                >
                  {canManage
                    ? 'Create a schedule, then add a rotation layer with the people who take turns.'
                    : 'An owner or admin has not created a schedule yet.'}
                </EmptyState>
              )
            ) : (
              <ul className="pick-list">
                {schedules.map((schedule) => (
                  <li key={schedule.id}>
                    <button
                      type="button"
                      className={`pick-item ${selectedId === schedule.id ? 'is-selected' : ''}`}
                      aria-pressed={selectedId === schedule.id}
                      onClick={() => setSelectedId(schedule.id)}
                    >
                      <span className="pick-name">{schedule.name}</span>
                      <span className="pick-meta">
                        <span className="mono">{schedule.timezone}</span>
                        <span>
                          {schedule.layers.length} {pluralize(schedule.layers.length, 'layer')} ·{' '}
                          {schedule.overrides.length}{' '}
                          {pluralize(schedule.overrides.length, 'override')}
                        </span>
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </Panel>
        </div>

        <div className="split-detail">
          {selectedId ? (
            <>
              <button type="button" className="btn btn-ghost btn-sm back-btn" onClick={() => setSelectedId(null)}>
                <IconArrowLeft size={14} /> All schedules
              </button>
              <ScheduleDetail
                key={selectedId}
                scheduleId={selectedId}
                onDeleted={() => setSelectedId(null)}
              />
            </>
          ) : (
            <Panel className="split-placeholder">
              <EmptyState title="Select a schedule">
                Choose a schedule to edit its layers, preview who is on call, or manage overrides.
              </EmptyState>
            </Panel>
          )}
        </div>
      </div>
    </>
  );
}
