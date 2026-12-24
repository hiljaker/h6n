'use client';

import { useState, type FormEvent } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import {
  BROWSER_TIMEZONE,
  formatDateTime,
  formatDateTimeInZone,
  formatDateTimeWithZone,
  pluralize,
} from '@/lib/format';
import { qk } from '@/lib/queryKeys';
import { useApplySchedule } from '@/lib/scheduleHooks';
import { useSession } from '@/lib/session';
import {
  HH_MM_PATTERN,
  isoToLocalInput,
  localInputFromNow,
  localInputToIso,
} from '@/lib/time';
import type { LayerInput, Member, Schedule, ScheduleLayer } from '@/lib/types';
import { useToast } from './overlays';
import {
  Button,
  ErrorState,
  FormError,
  LocalTime,
  Marker,
  Notice,
  SelectField,
  SkeletonRows,
  TextField,
} from './ui';
import { IconArrowDown, IconArrowUp, IconX } from './icons';

interface MemberOption {
  user_id: string;
  name: string;
  email: string;
}

interface LayerErrors {
  name?: string;
  anchor?: string;
  period?: string;
  handover?: string;
  members?: string;
  form?: string;
}

export function LayerForm({
  schedule,
  members,
  mode,
  onCancel,
  onDone,
}: {
  schedule: Schedule;
  members: Member[];
  mode: { type: 'add' } | { type: 'edit'; layer: ScheduleLayer };
  onCancel: () => void;
  onDone: () => void;
}) {
  const applySchedule = useApplySchedule(schedule.id);
  const toast = useToast();
  const { navigate } = useSession();
  const editing = mode.type === 'edit';
  const layer = editing ? mode.layer : null;

  const [name, setName] = useState(layer?.name ?? '');
  const [anchorInput, setAnchorInput] = useState(
    layer ? isoToLocalInput(layer.anchor_at) : localInputFromNow(),
  );
  const [periodDays, setPeriodDays] = useState(layer ? String(layer.period_days) : '7');
  const [handover, setHandover] = useState(layer?.handover_time ?? '09:00');
  const [selected, setSelected] = useState<MemberOption[]>(() =>
    layer
      ? [...layer.members]
          .sort((a, b) => a.position - b.position)
          .map((member) => ({ user_id: member.user_id, name: member.name, email: member.email }))
      : [],
  );
  const [pick, setPick] = useState('');
  const [errors, setErrors] = useState<LayerErrors>({});

  const allMembers: MemberOption[] = [];
  for (const member of members) {
    allMembers.push({ user_id: member.user_id, name: member.name, email: member.email });
  }
  for (const member of layer?.members ?? []) {
    if (!allMembers.some((item) => item.user_id === member.user_id)) {
      allMembers.push({ user_id: member.user_id, name: member.name, email: member.email });
    }
  }
  const available = allMembers.filter(
    (member) => !selected.some((item) => item.user_id === member.user_id),
  );

  const anchorIso = localInputToIso(anchorInput);

  const mutation = useMutation({
    mutationFn: (input: LayerInput) =>
      editing && layer
        ? api.updateLayer(schedule.id, layer.id, input)
        : api.addLayer(schedule.id, input),
    onSuccess: (updated) => {
      applySchedule(updated);
      toast.success(editing ? 'Layer saved.' : 'Layer added.');
      onDone();
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function handleAddMember() {
    const member = available.find((item) => item.user_id === pick);
    if (!member) return;
    setSelected((prev) => [...prev, member]);
    setPick('');
    if (errors.members) setErrors((prev) => ({ ...prev, members: undefined }));
  }

  function moveMember(index: number, direction: -1 | 1) {
    setSelected((prev) => {
      const target = index + direction;
      if (target < 0 || target >= prev.length) return prev;
      const next = [...prev];
      const current = next[index];
      const swap = next[target];
      if (!current || !swap) return prev;
      next[index] = swap;
      next[target] = current;
      return next;
    });
  }

  function removeMember(userId: string) {
    setSelected((prev) => prev.filter((item) => item.user_id !== userId));
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: LayerErrors = {};
    const trimmedName = name.trim();
    if (!trimmedName) next.name = 'Enter a layer name.';
    else if (trimmedName.length > 120) next.name = 'Use 120 characters or fewer.';

    const parsedAnchor = localInputToIso(anchorInput);
    if (!anchorInput.trim()) next.anchor = 'Choose the anchor date and time.';
    else if (!parsedAnchor) next.anchor = 'Enter a valid anchor date and time.';

    const periodNumber = Number(periodDays);
    if (
      !/^\d+$/.test(periodDays.trim()) ||
      !Number.isInteger(periodNumber) ||
      periodNumber < 1 ||
      periodNumber > 366
    ) {
      next.period = 'Enter a whole number of days from 1 to 366.';
    }
    if (!HH_MM_PATTERN.test(handover)) next.handover = 'Enter a handover time as HH:MM.';
    if (selected.length === 0) next.members = 'Add at least one member to the rotation.';

    if (Object.keys(next).length > 0 || !parsedAnchor) {
      setErrors(next);
      return;
    }
    setErrors({});
    mutation.mutate({
      name: trimmedName,
      anchor_at: parsedAnchor,
      period_days: periodNumber,
      handover_time: handover,
      member_ids: selected.map((member) => member.user_id),
    });
  }

  return (
    <form
      className="sub-form"
      onSubmit={handleSubmit}
      noValidate
      aria-label={editing ? `Edit layer ${layer?.name ?? ''}` : 'Add rotation layer'}
    >
      <p className="sub-form-title">{editing ? 'Edit layer' : 'New layer'}</p>
      <FormError message={errors.form} />
      <div className="form-grid">
        <TextField
          id="layer-name"
          label="Layer name"
          value={name}
          onChange={(value) => {
            setName(value);
            if (errors.name) setErrors((prev) => ({ ...prev, name: undefined }));
          }}
          error={errors.name}
          placeholder="Primary"
          maxLength={120}
          className="span-2"
          required
        />
        <TextField
          id="layer-anchor"
          label="Anchor date and time"
          type="datetime-local"
          value={anchorInput}
          onChange={(value) => {
            setAnchorInput(value);
            if (errors.anchor) setErrors((prev) => ({ ...prev, anchor: undefined }));
          }}
          error={errors.anchor}
          hint={
            anchorIso ? (
              <>
                Interpreted in your browser timezone ({BROWSER_TIMEZONE}):{' '}
                <span className="mono">{formatDateTime(anchorIso)}</span>. Rotation day 0 is this
                instant&apos;s date in {schedule.timezone}:{' '}
                <span className="mono">{formatDateTimeInZone(anchorIso, schedule.timezone)}</span>.
              </>
            ) : (
              <>Choose any instant inside the first rotation period. Interpreted in your browser timezone ({BROWSER_TIMEZONE}).</>
            )
          }
          required
        />
        <TextField
          id="layer-period"
          label="Period (days)"
          type="number"
          inputMode="numeric"
          min={1}
          max={366}
          step={1}
          value={periodDays}
          onChange={(value) => {
            setPeriodDays(value);
            if (errors.period) setErrors((prev) => ({ ...prev, period: undefined }));
          }}
          error={errors.period}
          hint="1 to 366 days."
          required
        />
        <TextField
          id="layer-handover"
          label="Handover time (HH:MM)"
          type="time"
          step={60}
          value={handover}
          onChange={(value) => {
            setHandover(value);
            if (errors.handover) setErrors((prev) => ({ ...prev, handover: undefined }));
          }}
          error={errors.handover}
          hint={`Wall-clock handover time in ${schedule.timezone}.`}
          required
        />

        <fieldset className="member-picker span-2">
          <legend className="field-label">Members in rotation order</legend>
          {selected.length === 0 ? (
            <p className="field-hint">No members added yet. The first member is first in the rotation.</p>
          ) : (
            <ol className="picked-list">
              {selected.map((member, index) => (
                <li key={member.user_id} className="picked-item">
                  <span className="chip-index mono" aria-hidden="true">
                    {index + 1}
                  </span>
                  <span className="picked-name">
                    {member.name} <span className="mono muted">{member.email}</span>
                  </span>
                  <span className="picked-actions">
                    <button
                      type="button"
                      className="icon-btn icon-btn-sm"
                      aria-label={`Move ${member.name} up`}
                      disabled={index === 0}
                      onClick={() => moveMember(index, -1)}
                    >
                      <IconArrowUp size={14} />
                    </button>
                    <button
                      type="button"
                      className="icon-btn icon-btn-sm"
                      aria-label={`Move ${member.name} down`}
                      disabled={index === selected.length - 1}
                      onClick={() => moveMember(index, 1)}
                    >
                      <IconArrowDown size={14} />
                    </button>
                    <button
                      type="button"
                      className="icon-btn icon-btn-sm"
                      aria-label={`Remove ${member.name} from the rotation`}
                      onClick={() => removeMember(member.user_id)}
                    >
                      <IconX size={14} />
                    </button>
                  </span>
                </li>
              ))}
            </ol>
          )}

          {allMembers.length === 0 ? (
            <Notice tone="warn">
              <span>No workspace members are available yet. Add people in Settings first. </span>
              <Button size="sm" variant="ghost" onClick={() => navigate('settings')}>
                Go to Settings
              </Button>
            </Notice>
          ) : (
            <div className="picker-add">
              <SelectField
                id="layer-member-add"
                label="Add member"
                value={pick}
                onChange={setPick}
                options={[
                  {
                    value: '',
                    label: available.length === 0 ? 'All members are already added' : 'Choose a member…',
                  },
                  ...available.map((member) => ({
                    value: member.user_id,
                    label: `${member.name} · ${member.email}`,
                  })),
                ]}
                disabled={available.length === 0}
              />
              <Button onClick={handleAddMember} disabled={!pick} className="picker-add-btn">
                Add to rotation
              </Button>
            </div>
          )}
          {errors.members && (
            <p className="field-error" role="alert">
              <Marker shape="square" />
              <span>{errors.members}</span>
            </p>
          )}
        </fieldset>
      </div>

      <div className="form-actions">
        <Button type="submit" variant="primary" loading={mutation.isPending}>
          {mutation.isPending ? 'Saving…' : editing ? 'Save layer' : 'Add layer'}
        </Button>
        <Button variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

interface OverrideErrors {
  user?: string;
  starts?: string;
  ends?: string;
  form?: string;
}

export function OverrideForm({
  schedule,
  members,
  onCancel,
  onDone,
}: {
  schedule: Schedule;
  members: Member[];
  onCancel: () => void;
  onDone: () => void;
}) {
  const applySchedule = useApplySchedule(schedule.id);
  const toast = useToast();
  const [userId, setUserId] = useState('');
  const [startInput, setStartInput] = useState(() => localInputFromNow());
  const [endInput, setEndInput] = useState(() => localInputFromNow(24 * 60));
  const [errors, setErrors] = useState<OverrideErrors>({});

  const startIso = localInputToIso(startInput);
  const endIso = localInputToIso(endInput);

  const mutation = useMutation({
    mutationFn: (input: { user_id: string; starts_at: string; ends_at: string }) =>
      api.addOverride(schedule.id, input),
    onSuccess: (updated) => {
      applySchedule(updated);
      toast.success('Override added.');
      onDone();
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: OverrideErrors = {};
    if (!userId) next.user = 'Choose the person who covers this window.';
    const parsedStart = localInputToIso(startInput);
    const parsedEnd = localInputToIso(endInput);
    if (!parsedStart) next.starts = 'Enter a valid start date and time.';
    if (!parsedEnd) next.ends = 'Enter a valid end date and time.';
    if (parsedStart && parsedEnd && new Date(parsedEnd).getTime() <= new Date(parsedStart).getTime()) {
      next.ends = 'The end must be after the start.';
    }
    if (Object.keys(next).length > 0 || !parsedStart || !parsedEnd) {
      setErrors(next);
      return;
    }
    setErrors({});
    mutation.mutate({ user_id: userId, starts_at: parsedStart, ends_at: parsedEnd });
  }

  return (
    <form className="sub-form" onSubmit={handleSubmit} noValidate aria-label="Add override">
      <p className="sub-form-title">New override</p>
      <FormError message={errors.form} />
      <div className="form-grid">
        <SelectField
          id="override-member"
          label="Member"
          value={userId}
          onChange={(value) => {
            setUserId(value);
            if (errors.user) setErrors((prev) => ({ ...prev, user: undefined }));
          }}
          options={[
            { value: '', label: members.length === 0 ? 'No members available' : 'Choose a member…' },
            ...members.map((member) => ({
              value: member.user_id,
              label: `${member.name} · ${member.email}`,
            })),
          ]}
          error={errors.user}
          className="span-2"
          required
        />
        <TextField
          id="override-start"
          label="Starts"
          type="datetime-local"
          value={startInput}
          onChange={(value) => {
            setStartInput(value);
            if (errors.starts || errors.ends) setErrors((prev) => ({ ...prev, starts: undefined, ends: undefined }));
          }}
          error={errors.starts}
          hint={
            startIso ? (
              <>
                <span className="mono">{formatDateTime(startIso)}</span> in {BROWSER_TIMEZONE}
              </>
            ) : (
              'Browser timezone.'
            )
          }
          required
        />
        <TextField
          id="override-end"
          label="Ends"
          type="datetime-local"
          value={endInput}
          onChange={(value) => {
            setEndInput(value);
            if (errors.ends) setErrors((prev) => ({ ...prev, ends: undefined }));
          }}
          error={errors.ends}
          hint={
            endIso ? (
              <>
                <span className="mono">{formatDateTime(endIso)}</span> in {BROWSER_TIMEZONE}
              </>
            ) : (
              'Browser timezone.'
            )
          }
          required
        />
      </div>
      <p className="convert-note">
        Times are interpreted in your browser timezone ({BROWSER_TIMEZONE}) and converted to UTC
        before saving.
      </p>
      <div className="form-actions">
        <Button type="submit" variant="primary" loading={mutation.isPending}>
          {mutation.isPending ? 'Saving…' : 'Add override'}
        </Button>
        <Button variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

export function OnCallPreview({ schedule }: { schedule: Schedule }) {
  const [atInput, setAtInput] = useState(() => localInputFromNow());
  const atIso = localInputToIso(atInput);

  const query = useQuery({
    queryKey: qk.oncall(schedule.id, atIso ?? 'invalid'),
    queryFn: () => api.oncall(schedule.id, atIso ?? undefined),
    enabled: atIso !== null,
  });

  return (
    <div className="preview">
      <div className="preview-controls">
        <TextField
          id="oncall-preview-at"
          label="Preview date and time"
          type="datetime-local"
          value={atInput}
          onChange={setAtInput}
          error={atInput.trim() !== '' && atIso === null ? 'Enter a valid date and time.' : null}
          hint={`Times are interpreted in your browser timezone (${BROWSER_TIMEZONE}).`}
        />
        <Button onClick={() => setAtInput(localInputFromNow())} className="preview-now-btn">
          Use now
        </Button>
      </div>
      {atIso && (
        <p className="convert-note mono">
          {formatDateTimeWithZone(atIso)} · {BROWSER_TIMEZONE} · UTC {atIso}
        </p>
      )}

      {atIso === null ? (
        <p className="muted small">Enter a valid date and time to preview who is on call.</p>
      ) : query.isPending ? (
        <SkeletonRows rows={2} />
      ) : query.isError ? (
        <ErrorState
          title="Could not resolve on-call"
          message={errorMessage(query.error)}
          onRetry={() => void query.refetch()}
        />
      ) : (
        <div aria-live="polite">
          <p className="preview-at">
            On call at <LocalTime iso={query.data.at} /> ({BROWSER_TIMEZONE})
          </p>
          {query.data.entries.length === 0 ? (
            <p className="oncall-none">
              <Marker shape="triangle" />
              <span>No one is on call at this time. Add a layer or an override that covers it.</span>
            </p>
          ) : (
            <ol className="oncall-entries preview-entries">
              {query.data.entries.map((entry, index) => (
                <li
                  key={`${entry.user_id}-${entry.source}-${entry.layer_id ?? index}`}
                  className="oncall-entry"
                >
                  <span className="chip-index mono" aria-hidden="true">
                    {index + 1}
                  </span>
                  <span className="oncall-person">
                    <span className="oncall-name">{entry.name}</span>
                    <span className="oncall-email mono">{entry.email}</span>
                  </span>
                  <span className={`source-tag ${entry.source === 'override' ? 'source-override' : ''}`}>
                    {entry.source === 'override'
                      ? 'Override'
                      : `Layer: ${entry.layer_name ?? 'rotation'}`}
                  </span>
                </li>
              ))}
            </ol>
          )}
          {query.data.entries.length > 0 && (
            <p className="field-hint preview-foot">
              {query.data.entries.length} {pluralize(query.data.entries.length, 'person', 'people')} on
              call, ordered by escalation priority.
            </p>
          )}
        </div>
      )}
    </div>
  );
}
