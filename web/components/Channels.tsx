'use client';

import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import { isHttpUrl } from '@/lib/format';
import { qk } from '@/lib/queryKeys';
import { useRole } from '@/lib/session';
import type { Channel, ChannelInput, ChannelType, ChannelUpdate } from '@/lib/types';
import { Dialog, useApiError, useConfirm, useToast } from './overlays';
import {
  Button,
  CHANNEL_TYPE_LABEL,
  CheckboxField,
  EmptyState,
  ErrorState,
  FormError,
  Marker,
  PageHeader,
  Panel,
  ReadOnlyNote,
  SelectField,
  SkeletonRows,
  TextField,
} from './ui';
import { IconPencil, IconPlus, IconSend, IconTrash } from './icons';

const CHANNEL_TYPES: ChannelType[] = ['telegram', 'smtp', 'slack', 'discord', 'webhook', 'log'];

interface SecretMeta {
  label: string;
  placeholder: string;
  hint: string;
  requiredMessage: string;
}

const SECRET_META: Record<ChannelType, SecretMeta | null> = {
  telegram: {
    label: 'Bot token',
    placeholder: '123456789:ABCdef…',
    hint: 'Token from @BotFather. Stored as a secret and never displayed again.',
    requiredMessage: 'Enter the Telegram bot token.',
  },
  smtp: {
    label: 'SMTP password',
    placeholder: 'Password for the SMTP user',
    hint: 'Stored as a secret and never displayed again.',
    requiredMessage: 'Enter the SMTP password.',
  },
  slack: {
    label: 'Webhook URL',
    placeholder: 'https://hooks.slack.com/services/…',
    hint: 'Incoming webhook URL. Stored as a secret and never displayed again.',
    requiredMessage: 'Enter the Slack webhook URL.',
  },
  discord: {
    label: 'Webhook URL',
    placeholder: 'https://discord.com/api/webhooks/…',
    hint: 'Discord channel webhook URL. Stored as a secret and never displayed again.',
    requiredMessage: 'Enter the Discord webhook URL.',
  },
  webhook: {
    label: 'Endpoint URL',
    placeholder: 'https://example.com/hooks/h6n',
    hint: 'h6n sends notifications to this URL. Stored as a secret and never displayed again.',
    requiredMessage: 'Enter the webhook URL.',
  },
  log: null,
};

function configSummary(channel: Channel): string[] {
  const config = channel.config;
  const text = (key: string): string | null => {
    const value = config[key];
    return typeof value === 'string' && value.trim() !== '' ? value : null;
  };
  switch (channel.type) {
    case 'telegram':
      return [`Chat ID: ${text('chat_id') ?? '—'}`, 'Bot token stored, never shown'];
    case 'smtp': {
      const portValue = config['port'];
      const port =
        typeof portValue === 'number' || typeof portValue === 'string' ? String(portValue) : '—';
      return [
        `Server: ${text('host') ?? '—'}:${port}`,
        `From: ${text('from') ?? '—'}  To: ${text('to') ?? '—'}`,
        `Username: ${text('username') ?? '—'} · TLS: ${config['tls'] === false ? 'off' : 'on'}`,
      ];
    }
    case 'slack':
    case 'discord':
      return ['Webhook URL stored, never shown'];
    case 'webhook':
      return ['Endpoint URL stored, never shown'];
    case 'log':
      return ['Writes notifications to the server log'];
  }
}

interface ChannelFormErrors {
  name?: string;
  chatId?: string;
  smtpHost?: string;
  smtpPort?: string;
  smtpUsername?: string;
  smtpFrom?: string;
  smtpTo?: string;
  secret?: string;
  form?: string;
}

type ChannelSubmit =
  | { mode: 'create'; input: ChannelInput }
  | { mode: 'edit'; channelId: string; input: ChannelUpdate };

function upsertChannel(list: Channel[] | undefined, saved: Channel): Channel[] {
  if (!list) return [saved];
  return list.some((item) => item.id === saved.id)
    ? list.map((item) => (item.id === saved.id ? saved : item))
    : [...list, saved];
}

function ChannelDialog({
  channel,
  onClose,
  onSaved,
}: {
  channel: Channel | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const editing = channel !== null;
  const config = channel?.config ?? {};
  const configString = (key: string, fallback = ''): string => {
    const value = config[key];
    return typeof value === 'string' ? value : fallback;
  };

  const [name, setName] = useState(channel?.name ?? '');
  const [type, setType] = useState<ChannelType>(channel?.type ?? 'telegram');
  const [isEnabled, setIsEnabled] = useState(channel?.is_enabled ?? true);
  const [chatId, setChatId] = useState(() => configString('chat_id'));
  const [smtpHost, setSmtpHost] = useState(() => configString('host'));
  const [smtpPort, setSmtpPort] = useState(() => {
    const value = config['port'];
    return typeof value === 'number' || typeof value === 'string' ? String(value) : '587';
  });
  const [smtpUsername, setSmtpUsername] = useState(() => configString('username'));
  const [smtpFrom, setSmtpFrom] = useState(() => configString('from'));
  const [smtpTo, setSmtpTo] = useState(() => configString('to'));
  const [smtpTls, setSmtpTls] = useState(() =>
    typeof config['tls'] === 'boolean' ? (config['tls'] as boolean) : true,
  );
  const [secret, setSecret] = useState('');
  const [errors, setErrors] = useState<ChannelFormErrors>({});

  const secretMeta = SECRET_META[type];

  const mutation = useMutation({
    mutationFn: (payload: ChannelSubmit) =>
      payload.mode === 'create'
        ? api.createChannel(payload.input)
        : api.updateChannel(payload.channelId, payload.input),
    onSuccess: (saved, payload) => {
      queryClient.setQueryData<Channel[]>(qk.channels, (prev) => upsertChannel(prev, saved));
      void queryClient.invalidateQueries({ queryKey: qk.channels });
      toast.success(payload.mode === 'create' ? 'Channel created.' : 'Channel saved.');
      onSaved();
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function clearError(key: keyof ChannelFormErrors) {
    if (errors[key] || errors.form) {
      setErrors((prev) => ({ ...prev, [key]: undefined, form: undefined }));
    }
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: ChannelFormErrors = {};
    const trimmedName = name.trim();
    if (!trimmedName) next.name = 'Enter a channel name.';
    else if (trimmedName.length > 120) next.name = 'Use 120 characters or fewer.';

    let channelConfig: Record<string, unknown> = {};
    if (type === 'telegram') {
      const trimmedChat = chatId.trim();
      if (!trimmedChat) next.chatId = 'Enter the Telegram chat ID.';
      channelConfig = { chat_id: trimmedChat };
    } else if (type === 'smtp') {
      const host = smtpHost.trim();
      const username = smtpUsername.trim();
      const from = smtpFrom.trim();
      const to = smtpTo.trim();
      const portText = smtpPort.trim();
      const portNumber = Number(portText);
      if (!host) next.smtpHost = 'Enter the SMTP host.';
      if (!/^\d+$/.test(portText) || !Number.isInteger(portNumber) || portNumber < 1 || portNumber > 65_535) {
        next.smtpPort = 'Enter a port from 1 to 65535.';
      }
      if (!username) next.smtpUsername = 'Enter the SMTP username.';
      if (!from) next.smtpFrom = 'Enter the sender address.';
      if (!to) next.smtpTo = 'Enter at least one recipient.';
      channelConfig = { host, port: portNumber, username, from, to, tls: smtpTls };
    }

    const secretValue = type === 'smtp' ? secret : secret.trim();
    const hasSecret = secretValue.trim().length > 0;
    if (secretMeta) {
      if (!hasSecret && !editing) next.secret = secretMeta.requiredMessage;
      else if (
        hasSecret &&
        (type === 'slack' || type === 'discord' || type === 'webhook') &&
        !isHttpUrl(secretValue)
      ) {
        next.secret = 'Enter a full http:// or https:// URL.';
      }
    }

    if (Object.keys(next).length > 0) {
      setErrors(next);
      return;
    }
    setErrors({});

    const shared = {
      name: trimmedName,
      is_enabled: isEnabled,
      config: channelConfig,
      ...(secretMeta && hasSecret ? { secret: secretValue } : {}),
    };
    if (editing && channel) {
      mutation.mutate({ mode: 'edit', channelId: channel.id, input: shared });
    } else {
      mutation.mutate({ mode: 'create', input: { ...shared, type } });
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={editing ? `Edit channel: ${channel?.name ?? ''}` : 'New channel'}
      description={
        editing
          ? 'Stored secrets are never shown. Leave the secret blank to keep the current one.'
          : 'Choose a channel type and fill in its settings. Secrets are stored write-only.'
      }
      size="md"
    >
      <form className="form" onSubmit={handleSubmit} noValidate>
        <FormError message={errors.form} />

        <TextField
          id="channel-name"
          label="Channel name"
          value={name}
          onChange={(value) => {
            setName(value);
            clearError('name');
          }}
          error={errors.name}
          placeholder="Platform alerts"
          maxLength={120}
          required
        />

        <SelectField
          id="channel-type"
          label="Channel type"
          value={type}
          onChange={(value) => {
            setType(value as ChannelType);
            setSecret('');
            setErrors({});
          }}
          options={CHANNEL_TYPES.map((item) => ({ value: item, label: CHANNEL_TYPE_LABEL[item] }))}
          disabled={editing}
          hint={editing ? 'The channel type cannot be changed after creation.' : undefined}
        />

        {type === 'telegram' && (
          <TextField
            id="channel-chat-id"
            label="Chat ID"
            value={chatId}
            onChange={(value) => {
              setChatId(value);
              clearError('chatId');
            }}
            error={errors.chatId}
            placeholder="-1001234567890 or @channelname"
            hint="Numeric chat ID or @channelusername where the bot posts messages."
            inputClassName="mono"
            spellCheck={false}
            required
          />
        )}

        {type === 'smtp' && (
          <div className="form-grid">
            <TextField
              id="channel-smtp-host"
              label="SMTP host"
              value={smtpHost}
              onChange={(value) => {
                setSmtpHost(value);
                clearError('smtpHost');
              }}
              error={errors.smtpHost}
              placeholder="smtp.example.com"
              inputClassName="mono"
              spellCheck={false}
              className="span-2"
              required
            />
            <TextField
              id="channel-smtp-port"
              label="Port"
              type="number"
              inputMode="numeric"
              min={1}
              max={65_535}
              value={smtpPort}
              onChange={(value) => {
                setSmtpPort(value);
                clearError('smtpPort');
              }}
              error={errors.smtpPort}
              inputClassName="mono"
              required
            />
            <TextField
              id="channel-smtp-username"
              label="Username"
              value={smtpUsername}
              onChange={(value) => {
                setSmtpUsername(value);
                clearError('smtpUsername');
              }}
              error={errors.smtpUsername}
              autoComplete="off"
              spellCheck={false}
              required
            />
            <TextField
              id="channel-smtp-from"
              label="From address"
              value={smtpFrom}
              onChange={(value) => {
                setSmtpFrom(value);
                clearError('smtpFrom');
              }}
              error={errors.smtpFrom}
              placeholder="h6n@example.com"
              inputClassName="mono"
              spellCheck={false}
              required
            />
            <TextField
              id="channel-smtp-to"
              label="To address"
              value={smtpTo}
              onChange={(value) => {
                setSmtpTo(value);
                clearError('smtpTo');
              }}
              error={errors.smtpTo}
              placeholder="oncall@example.com"
              hint="Recipient address, or a comma-separated list if your mail server accepts one."
              inputClassName="mono"
              spellCheck={false}
              required
            />
            <div className="span-2">
              <CheckboxField
                id="channel-smtp-tls"
                label="Use TLS"
                checked={smtpTls}
                onChange={setSmtpTls}
                hint="Turn off only for a local relay that does not offer TLS."
              />
            </div>
          </div>
        )}

        {secretMeta && (
          <TextField
            id="channel-secret"
            label={secretMeta.label}
            type="password"
            value={secret}
            onChange={(value) => {
              setSecret(value);
              clearError('secret');
            }}
            error={errors.secret}
            hint={
              editing
                ? `Leave blank to keep the current secret. ${secretMeta.hint}`
                : secretMeta.hint
            }
            placeholder={editing ? 'Leave blank to keep the current secret' : secretMeta.placeholder}
            autoComplete="new-password"
            spellCheck={false}
            required={!editing}
          />
        )}

        {type === 'log' && (
          <p className="field-hint">
            Log channels write notifications to the h6n server log. No further configuration is
            needed.
          </p>
        )}

        <CheckboxField
          id="channel-enabled"
          label="Enabled"
          checked={isEnabled}
          onChange={setIsEnabled}
          hint="Disabled channels stay configured but are not used for notifications."
        />

        <div className="form-actions">
          <Button type="submit" variant="primary" loading={mutation.isPending}>
            {mutation.isPending ? 'Saving…' : editing ? 'Save channel' : 'Create channel'}
          </Button>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

interface TestResult {
  state: 'ok' | 'failed';
  text: string;
}

export function Channels() {
  const queryClient = useQueryClient();
  const toast = useToast();
  const reportError = useApiError();
  const confirm = useConfirm();
  const { canManage, role } = useRole();

  const channelsQuery = useQuery({ queryKey: qk.channels, queryFn: api.channels });
  const channels = channelsQuery.data ?? [];

  const [dialog, setDialog] = useState<{ channel: Channel | null } | null>(null);
  const [testResults, setTestResults] = useState<Record<string, TestResult>>({});

  const toggleMutation = useMutation({
    mutationFn: (input: { id: string; is_enabled: boolean }) =>
      api.updateChannel(input.id, { is_enabled: input.is_enabled }),
    onMutate: async (input) => {
      await queryClient.cancelQueries({ queryKey: qk.channels });
      const previous = queryClient.getQueryData<Channel[]>(qk.channels);
      queryClient.setQueryData<Channel[]>(qk.channels, (list) =>
        list?.map((item) => (item.id === input.id ? { ...item, is_enabled: input.is_enabled } : item)),
      );
      return { previous };
    },
    onSuccess: (updated) => {
      toast.success(updated.is_enabled ? 'Channel enabled.' : 'Channel disabled.');
    },
    onError: (error, _input, context) => {
      if (context?.previous) queryClient.setQueryData(qk.channels, context.previous);
      reportError(error);
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: qk.channels });
    },
  });

  const testMutation = useMutation({
    mutationFn: (channelId: string) => api.testChannel(channelId),
    onSuccess: (result, channelId) => {
      const detail = result.detail.trim();
      setTestResults((prev) => ({
        ...prev,
        [channelId]: {
          state: result.ok ? 'ok' : 'failed',
          text:
            detail ||
            (result.ok
              ? 'Test notification sent.'
              : 'Test notification failed without a detail message.'),
        },
      }));
    },
    onError: (error, channelId) => {
      if (error instanceof ApiError && error.status === 401) return;
      setTestResults((prev) => ({
        ...prev,
        [channelId]: { state: 'failed', text: errorMessage(error) },
      }));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (channelId: string) => api.deleteChannel(channelId),
    onSuccess: (_data, channelId) => {
      void queryClient.invalidateQueries({ queryKey: qk.channels });
      setTestResults((prev) => {
        const next = { ...prev };
        delete next[channelId];
        return next;
      });
      toast.success('Channel deleted.');
    },
    onError: (error) => reportError(error),
  });

  async function handleDelete(channel: Channel) {
    const confirmed = await confirm({
      title: `Delete channel “${channel.name}”?`,
      message:
        'This cannot be undone. Notifications routed to this channel will not be delivered.',
      confirmLabel: 'Delete channel',
      tone: 'danger',
    });
    if (confirmed) deleteMutation.mutate(channel.id);
  }

  function handleTest(channel: Channel) {
    setTestResults((prev) => {
      if (!(channel.id in prev)) return prev;
      const next = { ...prev };
      delete next[channel.id];
      return next;
    });
    testMutation.mutate(channel.id);
  }

  return (
    <>
      <PageHeader
        eyebrow="Notifications"
        title="Channels"
        lede="Where notifications go when an escalation step needs to reach someone."
      >
        {canManage && (
          <Button variant="primary" size="sm" onClick={() => setDialog({ channel: null })}>
            <IconPlus size={14} /> Add channel
          </Button>
        )}
      </PageHeader>

      {!canManage && (
        <ReadOnlyNote role={role} action="add, edit, test, or delete channels" />
      )}

      {channelsQuery.isPending ? (
        <Panel>
          <SkeletonRows rows={4} />
        </Panel>
      ) : channelsQuery.isError ? (
        <Panel>
          <ErrorState
            title="Could not load channels"
            message={errorMessage(channelsQuery.error)}
            onRetry={() => void channelsQuery.refetch()}
          />
        </Panel>
      ) : channels.length === 0 ? (
        <Panel>
          <EmptyState
            title="No channels yet"
            action={
              canManage ? (
                <Button size="sm" onClick={() => setDialog({ channel: null })}>
                  Add channel
                </Button>
              ) : undefined
            }
          >
            Add at least one channel so escalation policies have a way to reach people. Telegram,
            SMTP email, Slack, Discord, a webhook, and the server log are supported.
          </EmptyState>
        </Panel>
      ) : (
        <div className="channel-list">
          {channels.map((channel) => {
            const result = testResults[channel.id];
            const isTesting = testMutation.isPending && testMutation.variables === channel.id;
            const isToggling =
              toggleMutation.isPending && toggleMutation.variables?.id === channel.id;
            const isDeleting = deleteMutation.isPending && deleteMutation.variables === channel.id;
            return (
              <article
                key={channel.id}
                className={`channel-card ${channel.is_enabled ? '' : 'is-disabled'}`}
                aria-labelledby={`channel-title-${channel.id}`}
              >
                <header className="channel-head">
                  <div className="channel-title-wrap">
                    <span
                      className={`channel-lamp ${channel.is_enabled ? 'is-on' : 'is-off'}`}
                      aria-hidden="true"
                    />
                    <h2 id={`channel-title-${channel.id}`} className="channel-title">
                      {channel.name}
                    </h2>
                    <span className="tag mono">{channel.type}</span>
                    <span
                      className={`badge channel-state ${
                        channel.is_enabled ? 'state-enabled' : 'state-disabled'
                      }`}
                    >
                      <Marker shape={channel.is_enabled ? 'circle' : 'dash'} />
                      <span>{channel.is_enabled ? 'Enabled' : 'Disabled'}</span>
                    </span>
                  </div>
                  {canManage && (
                    <label className="switch">
                      <input
                        type="checkbox"
                        role="switch"
                        checked={channel.is_enabled}
                        disabled={isToggling}
                        aria-label={`Enable ${channel.name}`}
                        onChange={(event) =>
                          toggleMutation.mutate({
                            id: channel.id,
                            is_enabled: event.target.checked,
                          })
                        }
                      />
                      <span className="switch-track" aria-hidden="true">
                        <span className="switch-thumb" />
                      </span>
                      <span className="switch-label" aria-hidden="true">
                        {channel.is_enabled ? 'On' : 'Off'}
                      </span>
                    </label>
                  )}
                </header>

                <div className="channel-body">
                  <ul className="channel-config">
                    {configSummary(channel).map((line) => (
                      <li key={line} className="mono">
                        {line}
                      </li>
                    ))}
                  </ul>

                  {canManage && (
                    <div className="channel-actions">
                      <Button size="sm" loading={isTesting} onClick={() => handleTest(channel)}>
                        <IconSend size={14} /> Test
                      </Button>
                      <Button size="sm" onClick={() => setDialog({ channel })}>
                        <IconPencil size={14} /> Edit
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        className="btn-danger-text"
                        loading={isDeleting}
                        onClick={() => void handleDelete(channel)}
                      >
                        <IconTrash size={14} /> Delete
                      </Button>
                    </div>
                  )}

                  <div className="test-result-slot" aria-live="polite">
                    {result && (
                      <p className={`test-result test-${result.state}`}>
                        <Marker shape={result.state === 'ok' ? 'circle' : 'square'} />
                        <span>
                          <strong>{result.state === 'ok' ? 'Test passed:' : 'Test failed:'}</strong>{' '}
                          {result.text}
                        </span>
                      </p>
                    )}
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      )}

      {dialog && (
        <ChannelDialog
          key={dialog.channel ? dialog.channel.id : 'new'}
          channel={dialog.channel}
          onClose={() => setDialog(null)}
          onSaved={() => setDialog(null)}
        />
      )}
    </>
  );
}
