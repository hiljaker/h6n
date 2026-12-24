'use client';

import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import { HH_MM_PATTERN, isValidTimeZone } from '@/lib/time';
import { pluralize } from '@/lib/format';
import { ROLES, ROLE_HINTS, ROLE_LABELS } from '@/lib/permissions';
import { qk } from '@/lib/queryKeys';
import { useRole, useSession } from '@/lib/session';
import type {
  ApiToken,
  ApiTokenCreated,
  ConfigApplyResult,
  ConfigDocument,
  Member,
  QuietHours,
  Role,
  Settings as WorkspaceSettings,
} from '@/lib/types';
import { Dialog, useApiError, useConfirm, useToast } from './overlays';
import {
  Button,
  CheckboxField,
  CopyButton,
  EmptyState,
  ErrorState,
  FormError,
  LocalTime,
  Marker,
  PageHeader,
  Panel,
  ReadOnlyNote,
  RoleTag,
  SelectField,
  SkeletonRows,
  TextAreaField,
  TextField,
  TimezoneField,
} from './ui';
import { IconDownload, IconLock, IconPlus, IconTrash } from './icons';

const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function RestrictedPanel({ index, title, text }: { index: string; title: string; text: string }) {
  return (
    <Panel title={title} index={index}>
      <p className="restricted-note">
        <IconLock size={14} />
        <span>{text}</span>
      </p>
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// 01 Quiet hours
// ---------------------------------------------------------------------------

function quietSignature(quiet: QuietHours): string {
  return JSON.stringify([quiet.enabled, quiet.start, quiet.end, quiet.timezone]);
}

function QuietHoursForm({ initial }: { initial: QuietHours }) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const [enabled, setEnabled] = useState(initial.enabled);
  const [start, setStart] = useState(initial.start);
  const [end, setEnd] = useState(initial.end);
  const [timezone, setTimezone] = useState(initial.timezone);
  const [errors, setErrors] = useState<{
    start?: string;
    end?: string;
    timezone?: string;
    form?: string;
  }>({});

  const mutation = useMutation({
    mutationFn: (settings: WorkspaceSettings) => api.putSettings(settings),
    onSuccess: (saved) => {
      queryClient.setQueryData(qk.settings, saved);
      void queryClient.invalidateQueries({ queryKey: qk.settings });
      toast.success('Quiet hours saved.');
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: { start?: string; end?: string; timezone?: string } = {};
    if (!HH_MM_PATTERN.test(start)) next.start = 'Enter a start time as HH:MM.';
    if (!HH_MM_PATTERN.test(end)) next.end = 'Enter an end time as HH:MM.';
    const zone = timezone.trim();
    if (!zone) next.timezone = 'Enter an IANA timezone.';
    else if (!isValidTimeZone(zone)) {
      next.timezone = 'Use an IANA timezone name such as Europe/Berlin.';
    }
    if (next.start || next.end || next.timezone) {
      setErrors(next);
      return;
    }
    setErrors({});
    mutation.mutate({ quiet_hours: { enabled, start, end, timezone: zone } });
  }

  return (
    <form className="form" onSubmit={handleSubmit} noValidate aria-label="Quiet hours settings">
      <FormError message={errors.form} />
      <CheckboxField
        id="quiet-enabled"
        label="Enable quiet hours"
        checked={enabled}
        onChange={setEnabled}
        hint="When enabled, quiet hours use the start, end, and timezone below."
      />
      <div className="form-grid">
        <TextField
          id="quiet-start"
          label="Start (HH:MM)"
          type="time"
          step={60}
          value={start}
          onChange={(value) => {
            setStart(value);
            if (errors.start) setErrors((prev) => ({ ...prev, start: undefined }));
          }}
          error={errors.start}
          hint="24-hour clock."
          required
        />
        <TextField
          id="quiet-end"
          label="End (HH:MM)"
          type="time"
          step={60}
          value={end}
          onChange={(value) => {
            setEnd(value);
            if (errors.end) setErrors((prev) => ({ ...prev, end: undefined }));
          }}
          error={errors.end}
          hint="24-hour clock. May wrap past midnight."
          required
        />
        <div className="span-2">
          <TimezoneField
            id="quiet-timezone"
            value={timezone}
            onChange={(value) => {
              setTimezone(value);
              if (errors.timezone) setErrors((prev) => ({ ...prev, timezone: undefined }));
            }}
            error={errors.timezone}
            hint="IANA timezone in which the quiet hours window is evaluated."
          />
        </div>
      </div>
      <div className="form-actions">
        <Button type="submit" variant="primary" loading={mutation.isPending}>
          {mutation.isPending ? 'Saving…' : 'Save quiet hours'}
        </Button>
      </div>
    </form>
  );
}

function QuietHoursSection({ canManage, role }: { canManage: boolean; role: Role }) {
  const query = useQuery({ queryKey: qk.settings, queryFn: api.settings });
  return (
    <Panel title="Quiet hours" index="01">
      {query.isPending ? (
        <SkeletonRows rows={2} />
      ) : query.isError ? (
        <ErrorState
          title="Could not load workspace settings"
          message={errorMessage(query.error)}
          onRetry={() => void query.refetch()}
        />
      ) : canManage ? (
        <QuietHoursForm key={quietSignature(query.data.quiet_hours)} initial={query.data.quiet_hours} />
      ) : (
        <>
          <dl className="meta-grid">
            <div className="meta-item">
              <dt>Status</dt>
              <dd>
                <span className="badge status-badge status-resolved">
                  <Marker shape={query.data.quiet_hours.enabled ? 'circle' : 'dash'} />
                  <span>{query.data.quiet_hours.enabled ? 'Enabled' : 'Disabled'}</span>
                </span>
              </dd>
            </div>
            <div className="meta-item">
              <dt>Timezone</dt>
              <dd className="mono">{query.data.quiet_hours.timezone}</dd>
            </div>
            <div className="meta-item">
              <dt>Start</dt>
              <dd className="mono">{query.data.quiet_hours.start}</dd>
            </div>
            <div className="meta-item">
              <dt>End</dt>
              <dd className="mono">{query.data.quiet_hours.end}</dd>
            </div>
          </dl>
          <ReadOnlyNote role={role} action="change quiet hours" />
        </>
      )}
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// 02 Members
// ---------------------------------------------------------------------------

function AddMemberDialog({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<Role>('responder');
  const [errors, setErrors] = useState<{
    name?: string;
    email?: string;
    password?: string;
    role?: string;
    form?: string;
  }>({});

  const mutation = useMutation({
    mutationFn: (input: { name: string; email: string; password: string; role: Role }) =>
      api.createMember(input),
    onSuccess: (created) => {
      queryClient.setQueryData<Member[]>(qk.members, (prev) => (prev ? [...prev, created] : [created]));
      void queryClient.invalidateQueries({ queryKey: qk.members });
      toast.success('Member added.');
      onClose();
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: { name?: string; email?: string; password?: string; role?: string } = {};
    const trimmedName = name.trim();
    const trimmedEmail = email.trim();
    if (!trimmedName) next.name = 'Enter the member’s name.';
    else if (trimmedName.length > 120) next.name = 'Use 120 characters or fewer.';
    if (!trimmedEmail) next.email = 'Enter an email address.';
    else if (!EMAIL_PATTERN.test(trimmedEmail)) next.email = 'Enter a valid email address.';
    if (password.length < 12) next.password = 'Use at least 12 characters.';
    else if (password.length > 200) next.password = 'Use 200 characters or fewer.';
    if (!ROLES.includes(role)) next.role = 'Choose a role.';
    if (Object.keys(next).length > 0) {
      setErrors(next);
      return;
    }
    setErrors({});
    mutation.mutate({ name: trimmedName, email: trimmedEmail, password, role });
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title="Add member"
      description="Creates a local account that can sign in to this workspace right away."
      size="md"
    >
      <form className="form" onSubmit={handleSubmit} noValidate>
        <FormError message={errors.form} />
        <TextField
          id="member-name"
          label="Name"
          value={name}
          onChange={(value) => {
            setName(value);
            if (errors.name) setErrors((prev) => ({ ...prev, name: undefined }));
          }}
          error={errors.name}
          autoComplete="off"
          maxLength={120}
          required
        />
        <TextField
          id="member-email"
          label="Email"
          type="email"
          value={email}
          onChange={(value) => {
            setEmail(value);
            if (errors.email) setErrors((prev) => ({ ...prev, email: undefined }));
          }}
          error={errors.email}
          autoComplete="off"
          inputMode="email"
          required
        />
        <TextField
          id="member-password"
          label="Initial password"
          type="password"
          value={password}
          onChange={(value) => {
            setPassword(value);
            if (errors.password) setErrors((prev) => ({ ...prev, password: undefined }));
          }}
          error={errors.password}
          autoComplete="new-password"
          minLength={12}
          maxLength={200}
          hint="At least 12 characters. Share it with the person through a private channel."
          required
        />
        <SelectField
          id="member-role"
          label="Role"
          value={role}
          onChange={(value) => {
            setRole(value as Role);
            if (errors.role) setErrors((prev) => ({ ...prev, role: undefined }));
          }}
          options={ROLES.map((item) => ({ value: item, label: ROLE_LABELS[item] }))}
          error={errors.role}
          hint={ROLE_HINTS[role]}
        />
        <div className="form-actions">
          <Button type="submit" variant="primary" loading={mutation.isPending}>
            {mutation.isPending ? 'Adding…' : 'Add member'}
          </Button>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

function MembersSection({
  canManage,
  role,
  currentUserId,
}: {
  canManage: boolean;
  role: Role;
  currentUserId: string;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const reportError = useApiError();
  const confirm = useConfirm();
  const [showAdd, setShowAdd] = useState(false);

  const membersQuery = useQuery({ queryKey: qk.members, queryFn: api.members });
  const members = membersQuery.data ?? [];

  const roleMutation = useMutation({
    mutationFn: (input: { memberId: string; role: Role }) =>
      api.updateMemberRole(input.memberId, input.role),
    onSuccess: (updated) => {
      queryClient.setQueryData<Member[]>(qk.members, (prev) =>
        prev ? prev.map((item) => (item.user_id === updated.user_id ? updated : item)) : prev,
      );
      void queryClient.invalidateQueries({ queryKey: qk.members });
      toast.success(`${updated.name} is now ${ROLE_LABELS[updated.role].toLowerCase()}.`);
    },
    onError: (error) => {
      reportError(error);
      void queryClient.invalidateQueries({ queryKey: qk.members });
    },
  });

  const removeMutation = useMutation({
    mutationFn: (memberId: string) => api.removeMember(memberId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: qk.members });
      toast.success('Member removed.');
    },
    onError: (error) => reportError(error),
  });

  async function handleRemove(member: Member) {
    const confirmed = await confirm({
      title: `Remove ${member.name}?`,
      message: `${member.email} will lose access to this workspace immediately. The last owner cannot be removed.`,
      confirmLabel: 'Remove member',
      tone: 'danger',
    });
    if (confirmed) removeMutation.mutate(member.user_id);
  }

  return (
    <Panel
      title="Members"
      index="02"
      aside={membersQuery.isSuccess ? `${members.length} ${pluralize(members.length, 'member')}` : undefined}
      actions={
        canManage && !showAdd ? (
          <Button size="sm" variant="primary" onClick={() => setShowAdd(true)}>
            <IconPlus size={14} /> Add member
          </Button>
        ) : undefined
      }
    >
      {!canManage && (
        <ReadOnlyNote role={role} action="add members, change roles, or remove members" />
      )}

      {membersQuery.isPending ? (
        <SkeletonRows rows={3} />
      ) : membersQuery.isError ? (
        <ErrorState
          title="Could not load workspace members"
          message={errorMessage(membersQuery.error)}
          onRetry={() => void membersQuery.refetch()}
        />
      ) : members.length === 0 ? (
        <EmptyState title="No members found">This workspace has no member records.</EmptyState>
      ) : (
        <div className="table-wrap">
          <table className="data table-stack members-table">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Email</th>
                <th scope="col">Role</th>
                <th scope="col">Added</th>
                {canManage && (
                  <th scope="col">
                    <span className="sr-only">Actions</span>
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              {members.map((member) => {
                const isSelf = member.user_id === currentUserId;
                const isChanging =
                  roleMutation.isPending && roleMutation.variables?.memberId === member.user_id;
                const isRemoving =
                  removeMutation.isPending && removeMutation.variables === member.user_id;
                return (
                  <tr key={member.user_id}>
                    <td className="cell-primary">
                      <span className="cell-strong">{member.name}</span>
                      {isSelf && <span className="you-tag">You</span>}
                    </td>
                    <td data-label="Email">
                      <span className="mono wrap-anywhere">{member.email}</span>
                    </td>
                    <td data-label="Role">
                      {canManage ? (
                        <>
                          <label htmlFor={`member-role-select-${member.user_id}`} className="sr-only">
                            Role for {member.name}
                          </label>
                          <select
                            id={`member-role-select-${member.user_id}`}
                            className="select select-sm role-select"
                            value={member.role}
                            disabled={isChanging}
                            aria-busy={isChanging || undefined}
                            onChange={(event) =>
                              roleMutation.mutate({
                                memberId: member.user_id,
                                role: event.target.value as Role,
                              })
                            }
                          >
                            {ROLES.map((item) => (
                              <option key={item} value={item}>
                                {ROLE_LABELS[item]}
                              </option>
                            ))}
                          </select>
                        </>
                      ) : (
                        <RoleTag role={member.role} />
                      )}
                    </td>
                    <td data-label="Added" className="nowrap">
                      <LocalTime iso={member.created_at} />
                    </td>
                    {canManage && (
                      <td className="row-actions-cell">
                        <Button
                          size="sm"
                          variant="ghost"
                          className="btn-danger-text"
                          loading={isRemoving}
                          onClick={() => void handleRemove(member)}
                        >
                          <IconTrash size={14} /> Remove
                        </Button>
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <p className="field-hint members-hint">
        Owner: full access. Admin: manages schedules, escalation, services, channels, members, and
        settings. Responder: works incidents. Viewer: read-only.
      </p>

      {showAdd && <AddMemberDialog onClose={() => setShowAdd(false)} />}
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// 03 API tokens
// ---------------------------------------------------------------------------

function TokensSection() {
  const queryClient = useQueryClient();
  const toast = useToast();
  const reportError = useApiError();
  const confirm = useConfirm();

  const query = useQuery({ queryKey: qk.tokens, queryFn: api.tokens });
  const tokens = query.data ?? [];

  const [showCreate, setShowCreate] = useState(false);
  const [revealed, setRevealed] = useState<{ name: string; token: string } | null>(null);

  const revokeMutation = useMutation({
    mutationFn: (tokenId: string) => api.revokeToken(tokenId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: qk.tokens });
      toast.success('API token revoked.');
    },
    onError: (error) => reportError(error),
  });

  async function handleRevoke(token: ApiToken) {
    const confirmed = await confirm({
      title: `Revoke token “${token.name}”?`,
      message:
        'Clients using this token lose access immediately. This cannot be undone, but you can create a new token.',
      confirmLabel: 'Revoke token',
      tone: 'danger',
    });
    if (confirmed) revokeMutation.mutate(token.id);
  }

  return (
    <Panel
      title="API tokens"
      index="03"
      aside={query.isSuccess ? `${tokens.length} ${pluralize(tokens.length, 'token')}` : undefined}
      actions={
        !showCreate ? (
          <Button size="sm" variant="primary" onClick={() => setShowCreate(true)}>
            <IconPlus size={14} /> Create token
          </Button>
        ) : undefined
      }
    >
      <p className="panel-lead">
        API tokens authenticate requests with the header <code className="mono">Authorization: Bearer &lt;token&gt;</code>{' '}
        against <code className="mono">/api/v1</code>. Treat tokens like passwords.
      </p>

      {revealed && (
        <div className="secret-panel" role="status">
          <div className="secret-panel-head">
            <p className="secret-panel-title">
              <Marker shape="square" />
              <span>New API token: {revealed.name}</span>
            </p>
            <Button size="sm" variant="ghost" onClick={() => setRevealed(null)}>
              Dismiss
            </Button>
          </div>
          <p className="secret-panel-text">
            Copy this token now. It is shown once and cannot be retrieved after you dismiss this
            panel.
          </p>
          <div className="secret-value-row">
            <code className="reveal-value">{revealed.token}</code>
            <CopyButton value={revealed.token} label="Copy token" size="md" />
          </div>
        </div>
      )}

      {query.isPending ? (
        <SkeletonRows rows={3} />
      ) : query.isError ? (
        <ErrorState
          title="Could not load API tokens"
          message={errorMessage(query.error)}
          onRetry={() => void query.refetch()}
        />
      ) : tokens.length === 0 ? (
        <EmptyState title="No API tokens yet">
          Create a token for scripts or integrations that call the h6n API.
        </EmptyState>
      ) : (
        <div className="table-wrap">
          <table className="data table-stack tokens-table">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Role</th>
                <th scope="col">Prefix</th>
                <th scope="col">Created</th>
                <th scope="col">Last used</th>
                <th scope="col">Status</th>
                <th scope="col">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {tokens.map((token) => {
                const revoked = Boolean(token.revoked_at);
                return (
                  <tr key={token.id} className={revoked ? 'is-muted' : undefined}>
                    <td className="cell-primary">
                      <span className="cell-strong">{token.name}</span>
                    </td>
                    <td data-label="Role">
                      <RoleTag role={token.role} />
                    </td>
                    <td data-label="Prefix">
                      <code className="mono">{token.token_prefix}…</code>
                    </td>
                    <td data-label="Created" className="nowrap">
                      <LocalTime iso={token.created_at} />
                    </td>
                    <td data-label="Last used" className="nowrap">
                      {token.last_used_at ? <LocalTime iso={token.last_used_at} /> : <span className="muted">Never</span>}
                    </td>
                    <td data-label="Status">
                      <span className={`badge token-state ${revoked ? 'state-revoked' : 'state-active'}`}>
                        <Marker shape={revoked ? 'dash' : 'circle'} />
                        <span>{revoked ? 'Revoked' : 'Active'}</span>
                      </span>
                    </td>
                    <td className="row-actions-cell">
                      {!revoked && (
                        <Button
                          size="sm"
                          variant="ghost"
                          className="btn-danger-text"
                          loading={revokeMutation.isPending && revokeMutation.variables === token.id}
                          onClick={() => void handleRevoke(token)}
                        >
                          Revoke
                        </Button>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {showCreate && (
        <CreateTokenDialog
          onClose={() => setShowCreate(false)}
          onCreated={(created) => {
            queryClient.setQueryData<ApiToken[]>(qk.tokens, (prev) => (prev ? [...prev, created] : [created]));
            void queryClient.invalidateQueries({ queryKey: qk.tokens });
            setRevealed({ name: created.name, token: created.token });
            setShowCreate(false);
          }}
        />
      )}
    </Panel>
  );
}

function CreateTokenDialog({
  onClose,
  onCreated,
}: {
  onClose: () => void;
  onCreated: (created: ApiTokenCreated) => void;
}) {
  const [name, setName] = useState('');
  const [role, setRole] = useState<Role>('responder');
  const [errors, setErrors] = useState<{ name?: string; role?: string; form?: string }>({});

  const mutation = useMutation({
    mutationFn: (input: { name: string; role: Role }) => api.createToken(input),
    onSuccess: (created) => {
      onCreated(created);
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: { name?: string; role?: string } = {};
    const trimmed = name.trim();
    if (!trimmed) next.name = 'Enter a token name.';
    else if (trimmed.length > 120) next.name = 'Use 120 characters or fewer.';
    if (!ROLES.includes(role)) next.role = 'Choose a role.';
    if (next.name || next.role) {
      setErrors(next);
      return;
    }
    setErrors({});
    mutation.mutate({ name: trimmed, role });
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title="Create API token"
      description="The token secret is shown once after creation. Use a name that says where the token is used."
      size="md"
    >
      <form className="form" onSubmit={handleSubmit} noValidate>
        <FormError message={errors.form} />
        <TextField
          id="token-name"
          label="Token name"
          value={name}
          onChange={(value) => {
            setName(value);
            if (errors.name) setErrors((prev) => ({ ...prev, name: undefined }));
          }}
          error={errors.name}
          placeholder="CI export script"
          hint="Up to 120 characters."
          maxLength={120}
          required
        />
        <SelectField
          id="token-role"
          label="Role"
          value={role}
          onChange={(value) => {
            setRole(value as Role);
            if (errors.role) setErrors((prev) => ({ ...prev, role: undefined }));
          }}
          options={ROLES.map((item) => ({ value: item, label: ROLE_LABELS[item] }))}
          error={errors.role}
          hint={ROLE_HINTS[role]}
        />
        <div className="form-actions">
          <Button type="submit" variant="primary" loading={mutation.isPending}>
            {mutation.isPending ? 'Creating…' : 'Create token'}
          </Button>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// 04 Declarative configuration
// ---------------------------------------------------------------------------

const CONFIG_EXAMPLE = `{
  "version": 1,
  "schedules": [
    {
      "name": "Platform primary",
      "timezone": "Europe/Berlin",
      "layers": [
        {
          "name": "Primary",
          "anchor_at": "2026-01-05T08:00:00Z",
          "period_days": 7,
          "handover_time": "09:00",
          "member_emails": ["ana@example.com"]
        }
      ],
      "overrides": []
    }
  ],
  "escalation_policies": [
    {
      "name": "Platform default",
      "steps": [
        {
          "position": 0,
          "delay_seconds": 0,
          "target_type": "schedule",
          "target_name": "Platform primary"
        }
      ]
    }
  ],
  "services": [
    { "name": "payments-api", "escalation_policy": "Platform default" }
  ],
  "channels": []
}`;

function parseConfigText(text: string): { doc: ConfigDocument | null; error: string | null } {
  if (!text.trim()) return { doc: null, error: 'Paste a configuration document first.' };
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch (error) {
    return {
      doc: null,
      error: `Invalid JSON: ${error instanceof Error ? error.message : 'could not parse the document.'}`,
    };
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    return { doc: null, error: 'The configuration must be a JSON object.' };
  }
  const record = parsed as Record<string, unknown>;
  if (typeof record['version'] !== 'number' || !Number.isInteger(record['version'])) {
    return { doc: null, error: '"version" must be a whole number, for example 1.' };
  }
  const arrayKeys = ['schedules', 'escalation_policies', 'services'] as const;
  for (const key of arrayKeys) {
    const value = record[key];
    if (!Array.isArray(value)) {
      return { doc: null, error: `"${key}" must be an array.` };
    }
    if (value.some((item) => typeof item !== 'object' || item === null || Array.isArray(item))) {
      return { doc: null, error: `Every entry in "${key}" must be an object.` };
    }
  }
  let channels: Record<string, unknown>[] | undefined;
  if (record['channels'] !== undefined) {
    const value = record['channels'];
    if (!Array.isArray(value)) {
      return { doc: null, error: '"channels" must be an array when present.' };
    }
    if (value.some((item) => typeof item !== 'object' || item === null || Array.isArray(item))) {
      return { doc: null, error: 'Every entry in "channels" must be an object.' };
    }
    channels = value as Record<string, unknown>[];
  }
  return {
    doc: {
      version: record['version'],
      schedules: record['schedules'] as Record<string, unknown>[],
      escalation_policies: record['escalation_policies'] as Record<string, unknown>[],
      services: record['services'] as Record<string, unknown>[],
      ...(channels ? { channels } : {}),
    },
    error: null,
  };
}

function downloadTextFile(filename: string, text: string): void {
  const blob = new Blob([text], { type: 'application/json' });
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.rel = 'noopener';
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function ConfigSection() {
  const queryClient = useQueryClient();
  const toast = useToast();

  const [text, setText] = useState('');
  const [parseError, setParseError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [result, setResult] = useState<ConfigApplyResult | null>(null);
  const [exporting, setExporting] = useState(false);
  const [applying, setApplying] = useState(false);

  async function handleExport() {
    setExporting(true);
    setFormError(null);
    try {
      const doc = await api.getConfig();
      const pretty = `${JSON.stringify(doc, null, 2)}\n`;
      downloadTextFile('h6n-config.json', pretty);
      setText(pretty);
      setParseError(null);
      toast.success('Configuration exported and loaded into the editor.');
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) return;
      setFormError(errorMessage(error));
    } finally {
      setExporting(false);
    }
  }

  async function handleApply() {
    const { doc, error } = parseConfigText(text);
    if (error || !doc) {
      setParseError(error ?? 'The configuration could not be read.');
      setFormError(null);
      return;
    }
    setParseError(null);
    setFormError(null);
    setApplying(true);
    try {
      const applied = await api.putConfig(doc);
      setResult(applied);
      toast.success(applied.applied ? 'Configuration applied.' : 'Configuration returned without applying.');
      void queryClient.invalidateQueries({ queryKey: qk.schedules });
      void queryClient.invalidateQueries({ queryKey: qk.oncallAll });
      void queryClient.invalidateQueries({ queryKey: qk.policies });
      void queryClient.invalidateQueries({ queryKey: qk.services });
      void queryClient.invalidateQueries({ queryKey: qk.channels });
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) return;
      setFormError(errorMessage(error));
    } finally {
      setApplying(false);
    }
  }

  return (
    <Panel title="Declarative configuration" index="04">
      <p className="panel-lead">
        Export the workspace as JSON, edit it, and apply it back. Applying is idempotent by name:
        matching schedules, escalation policies, services, and channels are updated, and new ones
        are created. Secrets are never included in exports.
      </p>

      <div className="config-actions">
        <Button onClick={() => void handleExport()} loading={exporting}>
          <IconDownload size={14} /> {exporting ? 'Exporting…' : 'Export config JSON'}
        </Button>
      </div>

      <FormError message={formError} />

      <TextAreaField
        id="config-json"
        label="Configuration JSON"
        value={text}
        onChange={(value) => {
          setText(value);
          if (parseError) setParseError(null);
        }}
        error={parseError}
        rows={14}
        placeholder={CONFIG_EXAMPLE}
        hint="Paste a full configuration document, or export the current one first."
        spellCheck={false}
      />

      <div className="form-actions">
        <Button
          variant="primary"
          loading={applying}
          disabled={!text.trim()}
          onClick={() => void handleApply()}
        >
          {applying ? 'Applying…' : 'Apply configuration'}
        </Button>
      </div>

      {result && (
        <div
          className={`config-result ${result.applied ? '' : 'is-warn'}`}
          role="status"
          aria-live="polite"
        >
          <p className="config-result-title">
            <Marker shape={result.applied ? 'circle' : 'triangle'} />
            <span>{result.applied ? 'Configuration applied' : 'Configuration not applied'}</span>
          </p>
          <p className="config-result-stats mono">
            Created: {result.created} · Updated: {result.updated} · Warnings:{' '}
            {result.warnings.length}
          </p>
          {result.warnings.length > 0 && (
            <ul className="warning-list">
              {result.warnings.map((warning, index) => (
                <li key={`${index}-${warning}`}>
                  <Marker shape="triangle" />
                  <span>{warning}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      <details className="config-example">
        <summary>Example document</summary>
        <p className="field-hint">
          Shows the accepted shape. Replace names, emails, and timestamps with your own values.
        </p>
        <pre className="code-block">{CONFIG_EXAMPLE}</pre>
      </details>
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// Settings page
// ---------------------------------------------------------------------------

export function Settings() {
  const { me } = useSession();
  const { canManage, role } = useRole();

  return (
    <>
      <PageHeader
        eyebrow="Workspace"
        title="Settings"
        lede="Quiet hours, people, API tokens, and declarative configuration for this workspace."
      />
      <div className="settings-stack">
        <QuietHoursSection canManage={canManage} role={role} />
        <MembersSection canManage={canManage} role={role} currentUserId={me.user.id} />
        {canManage ? (
          <TokensSection />
        ) : (
          <RestrictedPanel
            index="03"
            title="API tokens"
            text="Only owners and admins can view or manage API tokens."
          />
        )}
        {canManage ? (
          <ConfigSection />
        ) : (
          <RestrictedPanel
            index="04"
            title="Declarative configuration"
            text="Only owners and admins can export or apply declarative configuration."
          />
        )}
      </div>
    </>
  );
}
