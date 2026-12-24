'use client';

import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import { formatDelayHint, formatDuration, pluralize } from '@/lib/format';
import { qk } from '@/lib/queryKeys';
import { useRole } from '@/lib/session';
import type {
  EscalationPolicy,
  EscalationStep,
  EscalationTargetType,
  Member,
  Schedule,
} from '@/lib/types';
import { useApiError, useConfirm, useToast } from './overlays';
import {
  Button,
  EmptyState,
  ErrorState,
  FormError,
  Marker,
  Notice,
  PageHeader,
  Panel,
  ReadOnlyNote,
  SelectField,
  SkeletonRows,
  TextField,
  type SelectOption,
} from './ui';
import {
  IconArrowDown,
  IconArrowLeft,
  IconArrowUp,
  IconPencil,
  IconPlus,
  IconTrash,
  IconX,
} from './icons';

interface StepDraft {
  key: string;
  delay: string;
  targetType: EscalationTargetType;
  targetId: string;
  targetName?: string;
}

let draftCounter = 0;

function nextDraftKey(): string {
  draftCounter += 1;
  return `step-${draftCounter}`;
}

function sortedSteps(steps: EscalationStep[]): EscalationStep[] {
  return [...steps].sort((a, b) => a.position - b.position);
}

function draftsFromSteps(steps: EscalationStep[]): StepDraft[] {
  return sortedSteps(steps).map((step) => ({
    key: nextDraftKey(),
    delay: String(step.delay_seconds),
    targetType: step.target_type,
    targetId: step.target_id,
    targetName: step.target_name,
  }));
}

function signatureOf(steps: EscalationStep[]): string {
  return JSON.stringify(
    sortedSteps(steps).map((step) => [step.position, step.delay_seconds, step.target_type, step.target_id]),
  );
}

/** Local step drafts that reset whenever the saved steps change (same idea as derived state). */
function useStepDrafts(policy: EscalationPolicy) {
  const signature = signatureOf(policy.steps);
  const [state, setState] = useState<{ signature: string; drafts: StepDraft[] }>(() => ({
    signature,
    drafts: draftsFromSteps(policy.steps),
  }));
  const drafts = state.signature === signature ? state.drafts : draftsFromSteps(policy.steps);
  const setDrafts = (next: StepDraft[]) => setState({ signature, drafts: next });
  return [drafts, setDrafts] as const;
}

function targetOptionsFor(
  draft: StepDraft,
  members: Member[],
  schedules: Schedule[],
): SelectOption[] {
  const base: SelectOption[] =
    draft.targetType === 'user'
      ? members.map((member) => ({
          value: member.user_id,
          label: `${member.name} · ${member.email}`,
        }))
      : schedules.map((schedule) => ({ value: schedule.id, label: schedule.name }));

  const placeholder: SelectOption =
    draft.targetType === 'user'
      ? { value: '', label: base.length === 0 ? 'No members available' : 'Choose a user…' }
      : { value: '', label: base.length === 0 ? 'No schedules yet' : 'Choose a schedule…' };

  const options = [placeholder, ...base];
  if (draft.targetId && !base.some((option) => option.value === draft.targetId)) {
    options.push({
      value: draft.targetId,
      label: draft.targetName ? `${draft.targetName} (unavailable)` : 'Unavailable target',
    });
  }
  return options;
}

function stepTargetLabel(
  step: EscalationStep,
  members: Member[],
  schedules: Schedule[],
): string {
  if (step.target_type === 'user') {
    const member = members.find((item) => item.user_id === step.target_id);
    if (member) return `${member.name} (${member.email})`;
    return step.target_name ?? step.target_id;
  }
  const schedule = schedules.find((item) => item.id === step.target_id);
  return schedule?.name ?? step.target_name ?? step.target_id;
}

function PolicyEditor({
  policy,
  members,
  schedules,
  onDeleted,
}: {
  policy: EscalationPolicy;
  members: Member[];
  schedules: Schedule[];
  onDeleted: () => void;
}) {
  const queryClient = useQueryClient();
  const confirm = useConfirm();
  const toast = useToast();
  const reportError = useApiError();
  const { canManage, role } = useRole();

  const [renaming, setRenaming] = useState(false);
  const [name, setName] = useState(policy.name);
  const [nameError, setNameError] = useState<string | null>(null);
  const [drafts, setDrafts] = useStepDrafts(policy);
  const [stepErrors, setStepErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState<string | null>(null);

  function updatePolicyCache(updated: EscalationPolicy) {
    queryClient.setQueryData<EscalationPolicy[]>(qk.policies, (prev) =>
      prev ? prev.map((item) => (item.id === updated.id ? updated : item)) : prev,
    );
    void queryClient.invalidateQueries({ queryKey: qk.policies });
  }

  const renameMutation = useMutation({
    mutationFn: (nextName: string) => api.renamePolicy(policy.id, nextName),
    onSuccess: (updated) => {
      updatePolicyCache(updated);
      setRenaming(false);
      setNameError(null);
      toast.success('Policy renamed.');
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setNameError(errorMessage(error));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deletePolicy(policy.id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: qk.policies });
      void queryClient.invalidateQueries({ queryKey: qk.services });
      onDeleted();
      toast.success('Escalation policy deleted.');
    },
    onError: (error) => reportError(error),
  });

  const putStepsMutation = useMutation({
    mutationFn: (steps: { position: number; delay_seconds: number; target_type: EscalationTargetType; target_id: string }[]) =>
      api.putSteps(policy.id, steps),
    onSuccess: (updated) => {
      updatePolicyCache(updated);
      setStepErrors({});
      setFormError(null);
      toast.success(
        updated.steps.length === 0
          ? 'Steps saved. This policy has no steps, so it will not escalate to anyone.'
          : 'Steps saved.',
      );
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setFormError(errorMessage(error));
    },
  });

  function startRename() {
    setName(policy.name);
    setNameError(null);
    setRenaming(true);
  }

  function handleRename(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) {
      setNameError('Enter a policy name.');
      return;
    }
    if (trimmed.length > 120) {
      setNameError('Use 120 characters or fewer.');
      return;
    }
    renameMutation.mutate(trimmed);
  }

  async function handleDelete() {
    const confirmed = await confirm({
      title: `Delete policy “${policy.name}”?`,
      message:
        'This cannot be undone. If a service uses this policy, reassign the service first or the server will refuse the delete.',
      confirmLabel: 'Delete policy',
      tone: 'danger',
    });
    if (confirmed) deleteMutation.mutate();
  }

  function updateDraft(key: string, patch: Partial<StepDraft>) {
    setDrafts(drafts.map((draft) => (draft.key === key ? { ...draft, ...patch } : draft)));
  }

  function clearStepError(key: string, field: 'delay' | 'target') {
    const errorKey = `${key}:${field}`;
    if (stepErrors[errorKey]) {
      setStepErrors((prev) => {
        const next = { ...prev };
        delete next[errorKey];
        return next;
      });
    }
  }

  function addStep() {
    if (drafts.length >= 20) return;
    setDrafts([...drafts, { key: nextDraftKey(), delay: '0', targetType: 'user', targetId: '' }]);
    setFormError(null);
  }

  function removeStep(key: string) {
    setDrafts(drafts.filter((draft) => draft.key !== key));
    setStepErrors((prev) => {
      const next: Record<string, string> = {};
      for (const [errorKey, message] of Object.entries(prev)) {
        if (!errorKey.startsWith(`${key}:`)) next[errorKey] = message;
      }
      return next;
    });
  }

  function moveStep(index: number, direction: -1 | 1) {
    const target = index + direction;
    if (target < 0 || target >= drafts.length) return;
    const next = [...drafts];
    const current = next[index];
    const swap = next[target];
    if (!current || !swap) return;
    next[index] = swap;
    next[target] = current;
    setDrafts(next);
    setStepErrors({});
  }

  function handleSave() {
    const nextErrors: Record<string, string> = {};
    for (const draft of drafts) {
      const delayText = draft.delay.trim();
      const delayValue = Number(delayText);
      if (
        !/^\d+$/.test(delayText) ||
        !Number.isInteger(delayValue) ||
        delayValue < 0 ||
        delayValue > 86_400
      ) {
        nextErrors[`${draft.key}:delay`] = 'Use a whole number from 0 to 86400.';
      }
      if (!draft.targetId) {
        nextErrors[`${draft.key}:target`] = 'Choose a target for this step.';
      }
    }
    if (Object.keys(nextErrors).length > 0) {
      setStepErrors(nextErrors);
      setFormError('Fix the highlighted steps before saving.');
      return;
    }
    setStepErrors({});
    setFormError(null);
    putStepsMutation.mutate(
      drafts.map((draft, index) => ({
        position: index,
        delay_seconds: Number(draft.delay.trim()),
        target_type: draft.targetType,
        target_id: draft.targetId,
      })),
    );
  }

  const savedSignature = JSON.stringify(
    sortedSteps(policy.steps).map((step) => [String(step.delay_seconds), step.target_type, step.target_id]),
  );
  const draftSignature = JSON.stringify(
    drafts.map((draft) => [draft.delay.trim(), draft.targetType, draft.targetId]),
  );
  const isDirty = savedSignature !== draftSignature;

  return (
    <>
      <div className="detail-head">
        <div className="detail-head-text">
          <p className="eyebrow">Escalation policy</p>
          <div className="detail-title-row">
            <h2 className="detail-title">{policy.name}</h2>
            <span className="tag mono">
              {policy.steps.length} {pluralize(policy.steps.length, 'step')}
            </span>
          </div>
        </div>
        {canManage && !renaming && (
          <div className="detail-actions">
            <Button size="sm" onClick={startRename}>
              <IconPencil size={14} /> Rename
            </Button>
            <Button
              size="sm"
              variant="ghost"
              className="btn-danger-text"
              loading={deleteMutation.isPending}
              onClick={() => void handleDelete()}
            >
              <IconTrash size={14} /> Delete policy
            </Button>
          </div>
        )}
      </div>

      {!canManage && <ReadOnlyNote role={role} action="rename policies or edit escalation steps" />}

      {renaming && (
        <Panel className="edit-panel">
          <form className="sub-form" onSubmit={handleRename} noValidate aria-label="Rename policy">
            <p className="sub-form-title">Rename policy</p>
            <TextField
              id="policy-rename"
              label="Policy name"
              value={name}
              onChange={(value) => {
                setName(value);
                if (nameError) setNameError(null);
              }}
              error={nameError}
              maxLength={120}
              required
            />
            <div className="form-actions">
              <Button type="submit" variant="primary" loading={renameMutation.isPending}>
                {renameMutation.isPending ? 'Saving…' : 'Save name'}
              </Button>
              <Button variant="ghost" onClick={() => setRenaming(false)}>
                Cancel
              </Button>
            </div>
          </form>
        </Panel>
      )}

      <Panel
        title="Steps"
        index="02"
        aside={`${drafts.length} of 20`}
        actions={
          canManage ? (
            <Button size="sm" variant="primary" onClick={addStep} disabled={drafts.length >= 20}>
              <IconPlus size={14} /> Add step
            </Button>
          ) : undefined
        }
      >
        {drafts.length === 0 ? (
          <Notice tone="warn">
            {canManage
              ? 'No steps yet. Without steps, this policy will not notify anyone when a service uses it.'
              : 'No steps configured. This policy will not notify anyone when a service uses it.'}
          </Notice>
        ) : canManage ? (
          <ol className="step-list">
            {drafts.map((draft, index) => {
              const delayError = stepErrors[`${draft.key}:delay`];
              const targetError = stepErrors[`${draft.key}:target`];
              return (
                <li key={draft.key} className="step-row">
                  <span className="step-pos mono" aria-hidden="true">
                    {String(index + 1).padStart(2, '0')}
                  </span>
                  <div className="step-fields">
                    <TextField
                      id={`step-delay-${index}`}
                      label="Delay (seconds)"
                      type="number"
                      inputMode="numeric"
                      min={0}
                      max={86_400}
                      step={1}
                      value={draft.delay}
                      onChange={(value) => {
                        updateDraft(draft.key, { delay: value });
                        clearStepError(draft.key, 'delay');
                      }}
                      error={delayError}
                      hint={formatDelayHint(draft.delay)}
                    />
                    <SelectField
                      id={`step-type-${index}`}
                      label="Target type"
                      value={draft.targetType}
                      onChange={(value) => {
                        const targetType: EscalationTargetType =
                          value === 'schedule' ? 'schedule' : 'user';
                        updateDraft(draft.key, {
                          targetType,
                          targetId: '',
                          targetName: undefined,
                        });
                        clearStepError(draft.key, 'target');
                      }}
                      options={[
                        { value: 'user', label: 'User' },
                        { value: 'schedule', label: 'Schedule' },
                      ]}
                    />
                    <SelectField
                      id={`step-target-${index}`}
                      label="Target"
                      value={draft.targetId}
                      onChange={(value) => {
                        const chosen = targetOptionsFor(draft, members, schedules).find(
                          (option) => option.value === value,
                        );
                        updateDraft(draft.key, {
                          targetId: value,
                          targetName: value ? chosen?.label : undefined,
                        });
                        clearStepError(draft.key, 'target');
                      }}
                      options={targetOptionsFor(draft, members, schedules)}
                      error={targetError}
                      hint={
                        draft.targetType === 'schedule' && schedules.length === 0
                          ? 'No schedules exist yet. Create one under On-call.'
                          : undefined
                      }
                    />
                  </div>
                  <div className="step-controls">
                    <button
                      type="button"
                      className="icon-btn icon-btn-sm"
                      aria-label={`Move step ${index + 1} up`}
                      disabled={index === 0}
                      onClick={() => moveStep(index, -1)}
                    >
                      <IconArrowUp size={14} />
                    </button>
                    <button
                      type="button"
                      className="icon-btn icon-btn-sm"
                      aria-label={`Move step ${index + 1} down`}
                      disabled={index === drafts.length - 1}
                      onClick={() => moveStep(index, 1)}
                    >
                      <IconArrowDown size={14} />
                    </button>
                    <button
                      type="button"
                      className="icon-btn icon-btn-sm"
                      aria-label={`Remove step ${index + 1}`}
                      onClick={() => removeStep(draft.key)}
                    >
                      <IconX size={14} />
                    </button>
                  </div>
                </li>
              );
            })}
          </ol>
        ) : (
          <ol className="step-readonly">
            {sortedSteps(policy.steps).map((step, index) => (
              <li key={step.id ?? `${step.position}-${step.target_id}`} className="step-readonly-row">
                <span className="step-pos mono" aria-hidden="true">
                  {String(index + 1).padStart(2, '0')}
                </span>
                <div>
                  <p className="step-readonly-target">
                    Notify <strong>{stepTargetLabel(step, members, schedules)}</strong>
                  </p>
                  <p className="step-readonly-meta">
                    Target type: <span className="mono">{step.target_type}</span> · Delay:{' '}
                    <span className="mono">
                      {step.delay_seconds}s
                      {step.delay_seconds > 0 ? ` (${formatDuration(step.delay_seconds)})` : ' (immediate)'}
                    </span>
                  </p>
                </div>
              </li>
            ))}
          </ol>
        )}

        {canManage && (
          <>
            <div className="step-save">
              <FormError message={formError} />
              <div className="form-actions">
                <Button
                  variant="primary"
                  loading={putStepsMutation.isPending}
                  disabled={!isDirty}
                  onClick={handleSave}
                >
                  {putStepsMutation.isPending ? 'Saving…' : 'Save steps'}
                </Button>
                <span className="form-actions-note">
                  {isDirty ? 'Unsaved changes' : 'No unsaved changes'}
                </span>
              </div>
              {drafts.length >= 20 && (
                <p className="field-hint">This policy has the maximum of 20 steps.</p>
              )}
            </div>
          </>
        )}
      </Panel>
    </>
  );
}

function CreatePolicyForm({
  onCreated,
  onCancel,
}: {
  onCreated: (policy: EscalationPolicy) => void;
  onCancel: () => void;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState('');
  const [error, setError] = useState<string | null>(null);

  const mutation = useMutation({
    mutationFn: (policyName: string) => api.createPolicy({ name: policyName }),
    onSuccess: (created) => {
      queryClient.setQueryData<EscalationPolicy[]>(qk.policies, (prev) =>
        prev ? [...prev, created] : [created],
      );
      void queryClient.invalidateQueries({ queryKey: qk.policies });
      toast.success('Escalation policy created. Add steps to it next.');
      onCreated(created);
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 401) return;
      setError(errorMessage(err));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) {
      setError('Enter a policy name.');
      return;
    }
    if (trimmed.length > 120) {
      setError('Use 120 characters or fewer.');
      return;
    }
    setError(null);
    mutation.mutate(trimmed);
  }

  return (
    <form className="sub-form" onSubmit={handleSubmit} noValidate aria-label="Create escalation policy">
      <p className="sub-form-title">New policy</p>
      <TextField
        id="policy-create-name"
        label="Policy name"
        value={name}
        onChange={(value) => {
          setName(value);
          if (error) setError(null);
        }}
        error={error}
        placeholder="Platform default"
        maxLength={120}
        required
      />
      <div className="form-actions">
        <Button type="submit" variant="primary" loading={mutation.isPending}>
          {mutation.isPending ? 'Creating…' : 'Create policy'}
        </Button>
        <Button variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

export function Escalation() {
  const { canManage } = useRole();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);

  const policiesQuery = useQuery({ queryKey: qk.policies, queryFn: api.policies });
  const membersQuery = useQuery({ queryKey: qk.members, queryFn: api.members });
  const schedulesQuery = useQuery({ queryKey: qk.schedules, queryFn: api.schedules });

  const policies = policiesQuery.data ?? [];
  const members = membersQuery.data ?? [];
  const schedules = schedulesQuery.data ?? [];
  const selectedPolicy = selectedId ? (policies.find((policy) => policy.id === selectedId) ?? null) : null;

  return (
    <>
      <PageHeader
        eyebrow="Escalation"
        title="Escalation policies"
        lede="Steps decide who gets notified and in what order. Assign a policy to each service under Services."
      />

      <div className={`split ${selectedId ? 'has-selection' : ''}`}>
        <div className="split-list">
          <Panel
            title="All policies"
            index="01"
            aside={policiesQuery.isSuccess ? String(policies.length) : undefined}
            actions={
              canManage && !showCreate ? (
                <Button size="sm" variant="primary" onClick={() => setShowCreate(true)}>
                  <IconPlus size={14} /> New policy
                </Button>
              ) : undefined
            }
          >
            {showCreate && (
              <CreatePolicyForm
                onCancel={() => setShowCreate(false)}
                onCreated={(created) => {
                  setShowCreate(false);
                  setSelectedId(created.id);
                }}
              />
            )}

            {policiesQuery.isPending ? (
              <SkeletonRows rows={3} />
            ) : policiesQuery.isError ? (
              <ErrorState
                title="Could not load escalation policies"
                message={errorMessage(policiesQuery.error)}
                onRetry={() => void policiesQuery.refetch()}
              />
            ) : policies.length === 0 ? (
              !showCreate && (
                <EmptyState
                  title="No escalation policies yet"
                  action={
                    canManage ? (
                      <Button size="sm" onClick={() => setShowCreate(true)}>
                        New policy
                      </Button>
                    ) : undefined
                  }
                >
                  {canManage
                    ? 'Create a policy, then add steps that notify users or schedules when an alert fires.'
                    : 'An owner or admin has not created an escalation policy yet.'}
                </EmptyState>
              )
            ) : (
              <ul className="pick-list">
                {policies.map((policy) => (
                  <li key={policy.id}>
                    <button
                      type="button"
                      className={`pick-item ${selectedId === policy.id ? 'is-selected' : ''}`}
                      aria-pressed={selectedId === policy.id}
                      onClick={() => setSelectedId(policy.id)}
                    >
                      <span className="pick-name">{policy.name}</span>
                      <span className="pick-meta">
                        {policy.steps.length === 0 ? (
                          <span className="pick-warn">
                            <Marker shape="triangle" /> No steps
                          </span>
                        ) : (
                          <span>
                            {policy.steps.length} {pluralize(policy.steps.length, 'step')}
                          </span>
                        )}
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </Panel>
        </div>

        <div className="split-detail">
          {selectedPolicy ? (
            <>
              <button
                type="button"
                className="btn btn-ghost btn-sm back-btn"
                onClick={() => setSelectedId(null)}
              >
                <IconArrowLeft size={14} /> All policies
              </button>
              <div className="detail-stack">
                <PolicyEditor
                  key={selectedPolicy.id}
                  policy={selectedPolicy}
                  members={members}
                  schedules={schedules}
                  onDeleted={() => setSelectedId(null)}
                />
              </div>
            </>
          ) : (
            <Panel className="split-placeholder">
              <EmptyState title="Select a policy">
                Choose an escalation policy to edit its steps, or create a new one.
              </EmptyState>
            </Panel>
          )}
        </div>
      </div>
    </>
  );
}
