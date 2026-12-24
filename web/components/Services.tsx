'use client';

import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import { qk } from '@/lib/queryKeys';
import { useRole, useSession } from '@/lib/session';
import type {
  EscalationPolicy,
  IngestSource,
  IngestSourceCreated,
  IngestType,
  Service,
} from '@/lib/types';
import { SecretRevealDialog, useApiError, useConfirm, useToast } from './overlays';
import {
  Button,
  EmptyState,
  ErrorState,
  FormError,
  INGEST_TYPE_LABEL,
  LocalTime,
  Notice,
  PageHeader,
  Panel,
  ReadOnlyNote,
  SelectField,
  SkeletonRows,
  TextField,
} from './ui';
import { IconKey, IconPencil, IconPlus, IconTrash } from './icons';

interface RevealState {
  mode: 'created' | 'rotated';
  source: IngestSourceCreated;
}

function pagerDutyEnqueueUrl(endpoint: string): string {
  const trimmed = endpoint.replace(/\/+$/, '');
  return /\/v2\/enqueue$/i.test(trimmed) ? trimmed : `${trimmed}/v2/enqueue`;
}

function IngestSetupHint({ source }: { source: IngestSourceCreated }) {
  if (source.type === 'pagerduty') {
    const postUrl = pagerDutyEnqueueUrl(source.endpoint);
    return (
      <div className="reveal-hint">
        <p className="reveal-hint-title">PagerDuty Events API v2 setup</p>
        <p>
          Send events with <code className="mono">POST</code> to <code className="mono">{postUrl}</code>{' '}
          and set <code className="mono">routing_key</code> to the source key above.
        </p>
        {postUrl !== source.endpoint.replace(/\/+$/, '') && (
          <p>
            Built from the base URL <code className="mono">{source.endpoint}</code> plus{' '}
            <code className="mono">/v2/enqueue</code>.
          </p>
        )}
        <p>
          Supported <code className="mono">event_action</code> values: <code className="mono">trigger</code>,{' '}
          <code className="mono">acknowledge</code>, and <code className="mono">resolve</code>.
        </p>
      </div>
    );
  }
  if (source.type === 'alertmanager') {
    return (
      <div className="reveal-hint">
        <p className="reveal-hint-title">Alertmanager webhook setup</p>
        <p>
          Add this endpoint as a webhook receiver in <code className="mono">alertmanager.yml</code>:
        </p>
        <pre className="code-block">{`receivers:
  - name: h6n
    webhook_configs:
      - url: '${source.endpoint}'`}</pre>
      </div>
    );
  }
  return (
    <div className="reveal-hint">
      <p className="reveal-hint-title">Uptime Kuma webhook setup</p>
      <p>
        In Uptime Kuma, create a Webhook notification, paste the endpoint URL above, and enable the
        notification on the monitors that should trigger h6n incidents.
      </p>
    </div>
  );
}

interface SourceFormErrors {
  name?: string;
  type?: string;
  form?: string;
}

function ServiceCard({
  service,
  policies,
  sources,
  sourcesPending,
  canManage,
  onReveal,
}: {
  service: Service;
  policies: EscalationPolicy[];
  sources: IngestSource[];
  sourcesPending: boolean;
  canManage: boolean;
  onReveal: (state: RevealState) => void;
}) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const reportError = useApiError();
  const confirm = useConfirm();
  const { navigate } = useSession();

  const [editingName, setEditingName] = useState(false);
  const [name, setName] = useState(service.name);
  const [nameError, setNameError] = useState<string | null>(null);
  const [showAddSource, setShowAddSource] = useState(false);
  const [sourceName, setSourceName] = useState('');
  const [sourceType, setSourceType] = useState<IngestType>('pagerduty');
  const [sourceErrors, setSourceErrors] = useState<SourceFormErrors>({});

  function updateServiceCache(updated: Service) {
    queryClient.setQueryData<Service[]>(qk.services, (prev) =>
      prev ? prev.map((item) => (item.id === updated.id ? updated : item)) : prev,
    );
    void queryClient.invalidateQueries({ queryKey: qk.services });
  }

  const renameMutation = useMutation({
    mutationFn: (nextName: string) => api.updateService(service.id, { name: nextName }),
    onSuccess: (updated) => {
      updateServiceCache(updated);
      setEditingName(false);
      setNameError(null);
      toast.success('Service renamed.');
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setNameError(errorMessage(error));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteService(service.id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: qk.services });
      void queryClient.invalidateQueries({ queryKey: qk.ingestSources });
      toast.success('Service deleted.');
    },
    onError: (error) => reportError(error),
  });

  const policyMutation = useMutation({
    mutationFn: (policyId: string | null) =>
      api.updateService(service.id, { escalation_policy_id: policyId }),
    onSuccess: (updated) => {
      updateServiceCache(updated);
      toast.success('Escalation policy updated.');
    },
    onError: (error) => {
      reportError(error);
      void queryClient.invalidateQueries({ queryKey: qk.services });
    },
  });

  const addSourceMutation = useMutation({
    mutationFn: (input: { name: string; type: IngestType }) =>
      api.createIngestSource({ service_id: service.id, type: input.type, name: input.name }),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: qk.ingestSources });
      setShowAddSource(false);
      setSourceName('');
      setSourceType('pagerduty');
      setSourceErrors({});
      toast.success('Ingest source created.');
      onReveal({ mode: 'created', source: created });
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setSourceErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  const rotateMutation = useMutation({
    mutationFn: (sourceId: string) => api.rotateIngestSource(sourceId),
    onSuccess: (rotated) => {
      void queryClient.invalidateQueries({ queryKey: qk.ingestSources });
      toast.success('Ingest key rotated.');
      onReveal({ mode: 'rotated', source: rotated });
    },
    onError: (error) => reportError(error),
  });

  const deleteSourceMutation = useMutation({
    mutationFn: (sourceId: string) => api.deleteIngestSource(sourceId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: qk.ingestSources });
      toast.success('Ingest source deleted.');
    },
    onError: (error) => reportError(error),
  });

  function handleRename(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) {
      setNameError('Enter a service name.');
      return;
    }
    if (trimmed.length > 120) {
      setNameError('Use 120 characters or fewer.');
      return;
    }
    renameMutation.mutate(trimmed);
  }

  async function handleDeleteService() {
    const confirmed = await confirm({
      title: `Delete service “${service.name}”?`,
      message:
        'This cannot be undone. Alert senders that still use this service’s ingest sources will stop reaching h6n.',
      confirmLabel: 'Delete service',
      tone: 'danger',
    });
    if (confirmed) deleteMutation.mutate();
  }

  function handleAddSource(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = sourceName.trim();
    if (!trimmed) {
      setSourceErrors({ name: 'Enter a source name.' });
      return;
    }
    if (trimmed.length > 120) {
      setSourceErrors({ name: 'Use 120 characters or fewer.' });
      return;
    }
    setSourceErrors({});
    addSourceMutation.mutate({ name: trimmed, type: sourceType });
  }

  async function handleRotate(source: IngestSource) {
    const confirmed = await confirm({
      title: `Rotate key for “${source.name}”?`,
      message:
        'The current key stops working immediately. After rotating, copy the new key into the sender configuration.',
      confirmLabel: 'Rotate key',
      tone: 'danger',
    });
    if (confirmed) rotateMutation.mutate(source.id);
  }

  async function handleDeleteSource(source: IngestSource) {
    const confirmed = await confirm({
      title: `Delete ingest source “${source.name}”?`,
      message:
        'This cannot be undone. Alerts sent with this source’s key will no longer be accepted. Remove or update the sender configuration.',
      confirmLabel: 'Delete source',
      tone: 'danger',
    });
    if (confirmed) deleteSourceMutation.mutate(source.id);
  }

  const policyKnown =
    !service.escalation_policy_id || policies.some((policy) => policy.id === service.escalation_policy_id);

  return (
    <article className="service-card" aria-labelledby={`service-title-${service.id}`}>
      <header className="service-head">
        <div className="service-title">
          <span className="service-mark" aria-hidden="true" />
          <h3 id={`service-title-${service.id}`}>{service.name}</h3>
        </div>
        {canManage && !editingName && (
          <div className="row-actions">
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setName(service.name);
                setNameError(null);
                setEditingName(true);
              }}
            >
              <IconPencil size={14} /> Rename
            </Button>
            <Button
              size="sm"
              variant="ghost"
              className="btn-danger-text"
              loading={deleteMutation.isPending}
              onClick={() => void handleDeleteService()}
            >
              <IconTrash size={14} /> Delete
            </Button>
          </div>
        )}
      </header>

      {editingName && (
        <form className="sub-form" onSubmit={handleRename} noValidate aria-label={`Rename ${service.name}`}>
          <p className="sub-form-title">Rename service</p>
          <div className="inline-rename">
            <TextField
              id={`service-rename-${service.id}`}
              label="Service name"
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
              <Button variant="ghost" onClick={() => setEditingName(false)}>
                Cancel
              </Button>
            </div>
          </div>
        </form>
      )}

      <div className="service-policy">
        {canManage ? (
          <>
            <label htmlFor={`service-policy-${service.id}`} className="field-label">
              Escalation policy
            </label>
            <select
              id={`service-policy-${service.id}`}
              className="select select-sm service-policy-select"
              value={service.escalation_policy_id ?? ''}
              disabled={policyMutation.isPending}
              aria-busy={policyMutation.isPending || undefined}
              onChange={(event) =>
                policyMutation.mutate(event.target.value === '' ? null : event.target.value)
              }
            >
              <option value="">No escalation policy</option>
              {policies.map((policy) => (
                <option key={policy.id} value={policy.id}>
                  {policy.name}
                  {policy.steps.length === 0 ? ' (no steps)' : ''}
                </option>
              ))}
              {!policyKnown && service.escalation_policy_id && (
                <option value={service.escalation_policy_id}>
                  {service.escalation_policy_name ?? 'Current policy'}
                </option>
              )}
            </select>
            {policies.length === 0 && (
              <p className="field-hint">
                No escalation policies exist yet.{' '}
                <button type="button" className="link-btn inline-link" onClick={() => navigate('escalation')}>
                  Create one under Escalation
                </button>
                .
              </p>
            )}
          </>
        ) : (
          <p className="policy-read">
            <span className="meta-label">Escalation policy</span>{' '}
            {service.escalation_policy_name ?? 'None'}
          </p>
        )}
      </div>

      <div className="sources">
        <div className="sources-head">
          <h4>
            Ingest sources <span className="count mono">{sources.length}</span>
          </h4>
          {canManage && !showAddSource && (
            <Button size="sm" onClick={() => setShowAddSource(true)}>
              <IconPlus size={14} /> Add source
            </Button>
          )}
        </div>

        {showAddSource && (
          <form
            className="sub-form"
            onSubmit={handleAddSource}
            noValidate
            aria-label={`Add ingest source to ${service.name}`}
          >
            <p className="sub-form-title">New ingest source</p>
            <FormError message={sourceErrors.form} />
            <div className="form-grid">
              <TextField
                id={`source-name-${service.id}`}
                label="Source name"
                value={sourceName}
                onChange={(value) => {
                  setSourceName(value);
                  if (sourceErrors.name) setSourceErrors((prev) => ({ ...prev, name: undefined }));
                }}
                error={sourceErrors.name}
                placeholder="Production alerts"
                maxLength={120}
                className="span-2"
                required
              />
              <SelectField
                id={`source-type-${service.id}`}
                label="Source type"
                value={sourceType}
                onChange={(value) => setSourceType(value as IngestType)}
                options={[
                  { value: 'pagerduty', label: 'PagerDuty (Events API v2)' },
                  { value: 'alertmanager', label: 'Prometheus Alertmanager' },
                  { value: 'uptime_kuma', label: 'Uptime Kuma' },
                ]}
                error={sourceErrors.type}
                hint="The key and endpoint are shown once after creation."
                className="span-2"
              />
            </div>
            <div className="form-actions">
              <Button type="submit" variant="primary" loading={addSourceMutation.isPending}>
                {addSourceMutation.isPending ? 'Creating…' : 'Create source'}
              </Button>
              <Button
                variant="ghost"
                onClick={() => {
                  setShowAddSource(false);
                  setSourceErrors({});
                }}
              >
                Cancel
              </Button>
            </div>
          </form>
        )}

        {sourcesPending ? (
          <SkeletonRows rows={1} />
        ) : sources.length === 0 ? (
          !showAddSource && (
            <p className="muted small sources-empty">
              No ingest sources yet.{' '}
              {canManage
                ? 'Add one to get a key and endpoint you can paste into your alerting tool.'
                : 'An owner or admin has not added one yet.'}
            </p>
          )
        ) : (
          <div className="table-wrap">
            <table className="data compact-table table-stack source-table">
              <thead>
                <tr>
                  <th scope="col">Source</th>
                  <th scope="col">Key prefix</th>
                  <th scope="col">Created</th>
                  {canManage && (
                    <th scope="col">
                      <span className="sr-only">Actions</span>
                    </th>
                  )}
                </tr>
              </thead>
              <tbody>
                {sources.map((source) => (
                  <tr key={source.id}>
                    <td className="cell-primary">
                      <span className="cell-strong">{source.name}</span>
                      <span className="cell-sub">
                        {INGEST_TYPE_LABEL[source.type]} · <span className="mono">{source.type}</span>
                      </span>
                    </td>
                    <td data-label="Key prefix">
                      <code className="mono">{source.key_prefix}</code>
                    </td>
                    <td data-label="Created" className="nowrap">
                      <LocalTime iso={source.created_at} />
                    </td>
                    {canManage && (
                      <td className="row-actions-cell">
                        <div className="row-actions">
                          <Button
                            size="sm"
                            variant="ghost"
                            loading={rotateMutation.isPending && rotateMutation.variables === source.id}
                            onClick={() => void handleRotate(source)}
                          >
                            <IconKey size={14} /> Rotate key
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="btn-danger-text"
                            loading={
                              deleteSourceMutation.isPending &&
                              deleteSourceMutation.variables === source.id
                            }
                            onClick={() => void handleDeleteSource(source)}
                          >
                            <IconTrash size={14} /> Delete
                          </Button>
                        </div>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </article>
  );
}

export function Services() {
  const queryClient = useQueryClient();
  const toast = useToast();
  const { canManage, role } = useRole();
  const { navigate } = useSession();

  const servicesQuery = useQuery({ queryKey: qk.services, queryFn: api.services });
  const policiesQuery = useQuery({ queryKey: qk.policies, queryFn: api.policies });
  const sourcesQuery = useQuery({ queryKey: qk.ingestSources, queryFn: api.ingestSources });

  const [showCreate, setShowCreate] = useState(false);
  const [name, setName] = useState('');
  const [policyId, setPolicyId] = useState('');
  const [errors, setErrors] = useState<{ name?: string; policy?: string; form?: string }>({});
  const [reveal, setReveal] = useState<RevealState | null>(null);

  const services = servicesQuery.data ?? [];
  const policies = policiesQuery.data ?? [];
  const sources = sourcesQuery.data ?? [];

  const createMutation = useMutation({
    mutationFn: (input: { name: string; escalation_policy_id: string | null }) => api.createService(input),
    onSuccess: (created) => {
      queryClient.setQueryData<Service[]>(qk.services, (prev) => (prev ? [...prev, created] : [created]));
      void queryClient.invalidateQueries({ queryKey: qk.services });
      toast.success('Service created. Add an ingest source to receive alerts.');
      setShowCreate(false);
      setName('');
      setPolicyId('');
      setErrors({});
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) return;
      setErrors((prev) => ({ ...prev, form: errorMessage(error) }));
    },
  });

  function handleCreate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: { name?: string; policy?: string } = {};
    const trimmed = name.trim();
    if (!trimmed) next.name = 'Enter a service name.';
    else if (trimmed.length > 120) next.name = 'Use 120 characters or fewer.';
    if (policyId && !policies.some((policy) => policy.id === policyId)) {
      next.policy = 'Choose an escalation policy from the list.';
    }
    if (next.name || next.policy) {
      setErrors(next);
      return;
    }
    setErrors({});
    createMutation.mutate({ name: trimmed, escalation_policy_id: policyId === '' ? null : policyId });
  }

  return (
    <>
      <PageHeader
        eyebrow="Ingest"
        title="Services"
        lede="A service groups alerts from one system. It holds ingest sources and decides which escalation policy handles incidents."
      >
        {canManage && !showCreate && (
          <Button variant="primary" size="sm" onClick={() => setShowCreate(true)}>
            <IconPlus size={14} /> New service
          </Button>
        )}
      </PageHeader>

      {!canManage && (
        <ReadOnlyNote role={role} action="create or change services, ingest sources, or policy assignments" />
      )}

      {showCreate && (
        <Panel className="edit-panel">
          <form className="sub-form" onSubmit={handleCreate} noValidate aria-label="Create service">
            <p className="sub-form-title">New service</p>
            <FormError message={errors.form} />
            <div className="form-grid">
              <TextField
                id="service-create-name"
                label="Service name"
                value={name}
                onChange={(value) => {
                  setName(value);
                  if (errors.name) setErrors((prev) => ({ ...prev, name: undefined }));
                }}
                error={errors.name}
                placeholder="payments-api"
                maxLength={120}
                className="span-2"
                required
              />
              <SelectField
                id="service-create-policy"
                label="Escalation policy"
                optional
                value={policyId}
                onChange={(value) => {
                  setPolicyId(value);
                  if (errors.policy) setErrors((prev) => ({ ...prev, policy: undefined }));
                }}
                options={[
                  { value: '', label: 'No escalation policy' },
                  ...policies.map((policy) => ({
                    value: policy.id,
                    label:
                      policy.steps.length === 0 ? `${policy.name} (no steps)` : policy.name,
                  })),
                ]}
                error={errors.policy}
                hint="You can assign or change this later."
                className="span-2"
              />
            </div>
            {policiesQuery.isSuccess && policies.length === 0 && (
              <Notice tone="info">
                <span>No escalation policies exist yet. You can assign one after creating it. </span>
                <Button size="sm" variant="ghost" onClick={() => navigate('escalation')}>
                  Go to Escalation
                </Button>
              </Notice>
            )}
            <div className="form-actions">
              <Button type="submit" variant="primary" loading={createMutation.isPending}>
                {createMutation.isPending ? 'Creating…' : 'Create service'}
              </Button>
              <Button variant="ghost" onClick={() => setShowCreate(false)}>
                Cancel
              </Button>
            </div>
          </form>
        </Panel>
      )}

      {servicesQuery.isPending ? (
        <Panel>
          <SkeletonRows rows={4} />
        </Panel>
      ) : servicesQuery.isError ? (
        <Panel>
          <ErrorState
            title="Could not load services"
            message={errorMessage(servicesQuery.error)}
            onRetry={() => void servicesQuery.refetch()}
          />
        </Panel>
      ) : services.length === 0 ? (
        !showCreate && (
          <Panel>
            <EmptyState
              title="No services yet"
              action={
                canManage ? (
                  <Button size="sm" onClick={() => setShowCreate(true)}>
                    New service
                  </Button>
                ) : undefined
              }
            >
              Create a service for each system you want to monitor, then add an ingest source so
              PagerDuty, Alertmanager, or Uptime Kuma can send alerts to h6n.
            </EmptyState>
          </Panel>
        )
      ) : (
        <>
          {sourcesQuery.isError && (
            <ErrorState
              title="Could not load ingest sources"
              message={errorMessage(sourcesQuery.error)}
              onRetry={() => void sourcesQuery.refetch()}
            />
          )}
          <div className="service-list">
            {services.map((service) => (
              <ServiceCard
                key={service.id}
                service={service}
                policies={policies}
                sources={sources.filter((source) => source.service_id === service.id)}
                sourcesPending={sourcesQuery.isPending}
                canManage={canManage}
                onReveal={setReveal}
              />
            ))}
          </div>
        </>
      )}

      {reveal && (
        <SecretRevealDialog
          open
          onClose={() => setReveal(null)}
          title={reveal.mode === 'created' ? 'Ingest source created' : 'Ingest key rotated'}
          intro={`${reveal.source.name} · ${INGEST_TYPE_LABEL[reveal.source.type]} · ${reveal.source.service_name}`}
          fields={[
            { label: 'Source key', value: reveal.source.key },
            { label: 'Endpoint', value: reveal.source.endpoint },
          ]}
        >
          <IngestSetupHint source={reveal.source} />
        </SecretRevealDialog>
      )}
    </>
  );
}
