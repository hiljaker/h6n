'use client';

import {
  useEffect,
  useId,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from 'react';
import {
  BROWSER_TIMEZONE,
  formatDateTime,
  formatDateTimeWithZone,
  formatRelative,
} from '@/lib/format';
import { getTimeZoneOptions } from '@/lib/time';
import type {
  ChannelType,
  DeliveryStatus,
  IncidentStatus,
  IngestType,
  Role,
  Severity,
} from '@/lib/types';
import { IconLock, IconX } from './icons';

// ---------------------------------------------------------------------------
// Labels
// ---------------------------------------------------------------------------

export const INCIDENT_STATUS_LABEL: Record<IncidentStatus, string> = {
  open: 'Open',
  acked: 'Acknowledged',
  resolved: 'Resolved',
};

export const SEVERITY_LABEL: Record<Severity, string> = {
  critical: 'Critical',
  error: 'Error',
  warning: 'Warning',
  info: 'Info',
};

export const DELIVERY_STATUS_LABEL: Record<DeliveryStatus, string> = {
  pending: 'Pending',
  sending: 'Sending',
  sent: 'Sent',
  failed: 'Failed',
  cancelled: 'Cancelled',
  suppressed: 'Suppressed',
};

export const CHANNEL_TYPE_LABEL: Record<ChannelType, string> = {
  telegram: 'Telegram',
  smtp: 'SMTP email',
  slack: 'Slack',
  discord: 'Discord',
  webhook: 'Webhook',
  log: 'Server log',
};

export const INGEST_TYPE_LABEL: Record<IngestType, string> = {
  pagerduty: 'PagerDuty',
  alertmanager: 'Alertmanager',
  uptime_kuma: 'Uptime Kuma',
};

// ---------------------------------------------------------------------------
// Buttons and layout primitives
// ---------------------------------------------------------------------------

type ButtonVariant = 'primary' | 'secondary' | 'danger' | 'danger-solid' | 'ghost';

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: 'md' | 'sm';
  loading?: boolean;
}

export function Button({
  variant = 'secondary',
  size = 'md',
  loading = false,
  disabled,
  className,
  children,
  type = 'button',
  ...rest
}: ButtonProps) {
  const classes = [
    'btn',
    `btn-${variant}`,
    size === 'sm' ? 'btn-sm' : '',
    loading ? 'is-loading' : '',
    className ?? '',
  ]
    .filter(Boolean)
    .join(' ');
  return (
    <button
      type={type}
      className={classes}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      {...rest}
    >
      {loading && <span className="btn-pulse" aria-hidden="true" />}
      {children}
    </button>
  );
}

export function Panel({
  title,
  index,
  aside,
  actions,
  children,
  className,
  flush = false,
}: {
  title?: string;
  index?: string;
  aside?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  flush?: boolean;
}) {
  const headingId = useId();
  const hasHead = Boolean(title || actions);
  return (
    <section
      className={['panel', className ?? ''].filter(Boolean).join(' ')}
      aria-labelledby={title ? headingId : undefined}
    >
      {hasHead && (
        <header className="panel-head">
          <div className="panel-head-title">
            {index && (
              <span className="panel-index" aria-hidden="true">
                {index}
              </span>
            )}
            {title && (
              <h2 id={headingId} className="panel-title">
                {title}
              </h2>
            )}
            {aside && <span className="panel-aside">{aside}</span>}
          </div>
          {actions && <div className="panel-actions">{actions}</div>}
        </header>
      )}
      <div className={flush ? 'panel-body panel-body-flush' : 'panel-body'}>{children}</div>
    </section>
  );
}

export function PageHeader({
  eyebrow,
  title,
  lede,
  children,
}: {
  eyebrow?: string;
  title: string;
  lede?: string;
  children?: ReactNode;
}) {
  return (
    <header className="page-head">
      <div className="page-head-text">
        {eyebrow && <p className="eyebrow">{eyebrow}</p>}
        <h1>{title}</h1>
        {lede && <p className="lede">{lede}</p>}
      </div>
      {children && <div className="page-actions">{children}</div>}
    </header>
  );
}

// ---------------------------------------------------------------------------
// Status markers: every status is a text label plus a distinct shape.
// ---------------------------------------------------------------------------

export type MarkerShape =
  | 'square'
  | 'diamond'
  | 'circle'
  | 'triangle'
  | 'ring'
  | 'dash'
  | 'bars';

export function Marker({ shape, className }: { shape: MarkerShape; className?: string }) {
  return (
    <svg
      className={['marker-svg', className ?? ''].filter(Boolean).join(' ')}
      width="10"
      height="10"
      viewBox="0 0 10 10"
      aria-hidden="true"
      focusable="false"
    >
      {shape === 'square' && <rect x="1.5" y="1.5" width="7" height="7" fill="currentColor" />}
      {shape === 'diamond' && <path d="M5 0.8 9.2 5 5 9.2 0.8 5Z" fill="currentColor" />}
      {shape === 'circle' && <circle cx="5" cy="5" r="3.6" fill="currentColor" />}
      {shape === 'triangle' && <path d="M5 1 9.3 8.8H0.7Z" fill="currentColor" />}
      {shape === 'ring' && (
        <circle cx="5" cy="5" r="3.1" fill="none" stroke="currentColor" strokeWidth="1.7" />
      )}
      {shape === 'dash' && <rect x="1" y="4.2" width="8" height="1.6" fill="currentColor" />}
      {shape === 'bars' && (
        <>
          <rect x="1.4" y="1.4" width="2.8" height="7.2" fill="currentColor" />
          <rect x="5.8" y="1.4" width="2.8" height="7.2" fill="currentColor" />
        </>
      )}
    </svg>
  );
}

const STATUS_SHAPE: Record<IncidentStatus, MarkerShape> = {
  open: 'square',
  acked: 'diamond',
  resolved: 'circle',
};

export function StatusBadge({ status }: { status: IncidentStatus }) {
  return (
    <span className={`badge status-badge status-${status}`}>
      <Marker shape={STATUS_SHAPE[status]} />
      <span>{INCIDENT_STATUS_LABEL[status]}</span>
    </span>
  );
}

const SEVERITY_SHAPE: Record<Severity, MarkerShape> = {
  critical: 'bars',
  error: 'diamond',
  warning: 'triangle',
  info: 'ring',
};

export function SeverityBadge({ severity }: { severity: Severity }) {
  return (
    <span className={`sev sev-${severity}`}>
      <Marker shape={SEVERITY_SHAPE[severity]} />
      <span>{SEVERITY_LABEL[severity]}</span>
    </span>
  );
}

const DELIVERY_SHAPE: Record<DeliveryStatus, MarkerShape> = {
  pending: 'ring',
  sending: 'ring',
  sent: 'circle',
  failed: 'square',
  cancelled: 'dash',
  suppressed: 'diamond',
};

export function DeliveryBadge({ status }: { status: DeliveryStatus }) {
  return (
    <span className={`badge delivery-badge delivery-${status}`}>
      <Marker shape={DELIVERY_SHAPE[status]} />
      <span>{DELIVERY_STATUS_LABEL[status]}</span>
    </span>
  );
}

export function RoleTag({ role }: { role: Role }) {
  return <span className={`role-tag role-${role}`}>{role}</span>;
}

// ---------------------------------------------------------------------------
// Form fields
// ---------------------------------------------------------------------------

function describedBy(id: string, hint: ReactNode, error: string | null | undefined): string | undefined {
  const ids = [hint ? `${id}-hint` : null, error ? `${id}-error` : null].filter(Boolean);
  return ids.length > 0 ? ids.join(' ') : undefined;
}

function FieldError({ id, message }: { id: string; message: string }) {
  return (
    <p id={`${id}-error`} className="field-error">
      <Marker shape="square" />
      <span>{message}</span>
    </p>
  );
}

function FieldLabel({
  id,
  label,
  optional,
}: {
  id: string;
  label: string;
  optional?: boolean;
}) {
  return (
    <label htmlFor={id} className="field-label">
      {label}
      {optional && <span className="field-optional"> Optional</span>}
    </label>
  );
}

export interface TextFieldProps
  extends Omit<InputHTMLAttributes<HTMLInputElement>, 'id' | 'value' | 'onChange' | 'className'> {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  hint?: ReactNode;
  error?: string | null;
  optional?: boolean;
  className?: string;
  inputClassName?: string;
}

export function TextField({
  id,
  label,
  value,
  onChange,
  hint,
  error,
  optional,
  className,
  inputClassName,
  ...rest
}: TextFieldProps) {
  return (
    <div className={['field', className ?? ''].filter(Boolean).join(' ')}>
      <FieldLabel id={id} label={label} optional={optional} />
      <input
        {...rest}
        id={id}
        className={['input', inputClassName ?? ''].filter(Boolean).join(' ')}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy(id, hint, error)}
      />
      {hint && (
        <p id={`${id}-hint`} className="field-hint">
          {hint}
        </p>
      )}
      {error && <FieldError id={id} message={error} />}
    </div>
  );
}

export interface TextAreaFieldProps
  extends Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, 'id' | 'value' | 'onChange' | 'className'> {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  hint?: ReactNode;
  error?: string | null;
  optional?: boolean;
  className?: string;
}

export function TextAreaField({
  id,
  label,
  value,
  onChange,
  hint,
  error,
  optional,
  className,
  rows = 3,
  ...rest
}: TextAreaFieldProps) {
  return (
    <div className={['field', className ?? ''].filter(Boolean).join(' ')}>
      <FieldLabel id={id} label={label} optional={optional} />
      <textarea
        {...rest}
        id={id}
        rows={rows}
        className="textarea"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy(id, hint, error)}
      />
      {hint && (
        <p id={`${id}-hint`} className="field-hint">
          {hint}
        </p>
      )}
      {error && <FieldError id={id} message={error} />}
    </div>
  );
}

export interface SelectOption {
  value: string;
  label: string;
  disabled?: boolean;
}

export interface SelectFieldProps
  extends Omit<SelectHTMLAttributes<HTMLSelectElement>, 'id' | 'value' | 'onChange' | 'children'> {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  options: SelectOption[];
  hint?: ReactNode;
  error?: string | null;
  optional?: boolean;
  className?: string;
}

export function SelectField({
  id,
  label,
  value,
  onChange,
  options,
  hint,
  error,
  optional,
  className,
  ...rest
}: SelectFieldProps) {
  return (
    <div className={['field', className ?? ''].filter(Boolean).join(' ')}>
      <FieldLabel id={id} label={label} optional={optional} />
      <select
        {...rest}
        id={id}
        className="select"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy(id, hint, error)}
      >
        {options.map((option) => (
          <option key={option.value} value={option.value} disabled={option.disabled}>
            {option.label}
          </option>
        ))}
      </select>
      {hint && (
        <p id={`${id}-hint`} className="field-hint">
          {hint}
        </p>
      )}
      {error && <FieldError id={id} message={error} />}
    </div>
  );
}

export function CheckboxField({
  id,
  label,
  checked,
  onChange,
  hint,
  disabled,
}: {
  id: string;
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  hint?: ReactNode;
  disabled?: boolean;
}) {
  return (
    <div className="check-field">
      <label htmlFor={id} className="check-label">
        <input
          id={id}
          type="checkbox"
          checked={checked}
          disabled={disabled}
          onChange={(event) => onChange(event.target.checked)}
          aria-describedby={hint ? `${id}-hint` : undefined}
        />
        <span>{label}</span>
      </label>
      {hint && (
        <p id={`${id}-hint`} className="field-hint">
          {hint}
        </p>
      )}
    </div>
  );
}

export function TimezoneField({
  id,
  label = 'Timezone',
  value,
  onChange,
  error,
  hint,
}: {
  id: string;
  label?: string;
  value: string;
  onChange: (value: string) => void;
  error?: string | null;
  hint?: ReactNode;
}) {
  const zones = getTimeZoneOptions();
  return (
    <div className="field">
      <FieldLabel id={id} label={label} />
      <div className="input-row">
        <input
          id={id}
          className="input mono"
          list={`${id}-zones`}
          value={value}
          onChange={(event) => onChange(event.target.value)}
          placeholder="Europe/Berlin"
          autoComplete="off"
          spellCheck={false}
          required
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy(id, hint, error)}
        />
        <Button
          size="sm"
          onClick={() => onChange(BROWSER_TIMEZONE)}
          title={`Set to your browser timezone (${BROWSER_TIMEZONE})`}
        >
          Use browser zone
        </Button>
      </div>
      <datalist id={`${id}-zones`}>
        {zones.map((zone) => (
          <option key={zone} value={zone} />
        ))}
      </datalist>
      {hint && (
        <p id={`${id}-hint`} className="field-hint">
          {hint}
        </p>
      )}
      {error && <FieldError id={id} message={error} />}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Feedback blocks
// ---------------------------------------------------------------------------

export function FormError({ message }: { message?: string | null }) {
  if (!message) return null;
  return (
    <div className="banner banner-error" role="alert">
      <Marker shape="square" />
      <span>{message}</span>
    </div>
  );
}

export function Notice({
  tone = 'info',
  children,
}: {
  tone?: 'info' | 'warn' | 'ok' | 'error';
  children: ReactNode;
}) {
  const shape: MarkerShape =
    tone === 'warn' ? 'triangle' : tone === 'ok' ? 'circle' : tone === 'error' ? 'square' : 'ring';
  return (
    <div className={`banner banner-${tone}`}>
      <Marker shape={shape} />
      <div className="banner-text">{children}</div>
    </div>
  );
}

export function ReadOnlyNote({ role, action }: { role: Role; action?: string }) {
  return (
    <p className="readonly-note">
      <IconLock size={14} />
      <span>
        Read-only. Your role ({role}) cannot {action ?? 'make changes here'}. Ask an owner or admin to
        make this change.
      </span>
    </p>
  );
}

export function EmptyState({
  title,
  children,
  action,
}: {
  title: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="empty">
      <p className="empty-title">{title}</p>
      {children && <div className="empty-text">{children}</div>}
      {action && <div className="empty-action">{action}</div>}
    </div>
  );
}

export function ErrorState({
  message,
  onRetry,
  title = 'Could not load this data',
}: {
  message: string;
  onRetry?: () => void;
  title?: string;
}) {
  return (
    <div className="error-state" role="alert">
      <div className="error-state-text">
        <p className="error-state-title">
          <Marker shape="square" />
          <span>{title}</span>
        </p>
        <p className="error-state-msg">{message}</p>
      </div>
      {onRetry && (
        <Button size="sm" onClick={onRetry}>
          Retry
        </Button>
      )}
    </div>
  );
}

export function Skeleton({ width = '100%', height = 14 }: { width?: string | number; height?: number }) {
  return <span className="skel" style={{ width, height }} aria-hidden="true" />;
}

export function SkeletonRows({ rows = 3 }: { rows?: number }) {
  return (
    <div className="loading-block" role="status">
      <span className="sr-only">Loading</span>
      <div className="skel-rows" aria-hidden="true">
        {Array.from({ length: rows }).map((_, index) => (
          <div key={index} className="skel-row">
            <Skeleton width="26%" height={12} />
            <Skeleton width="52%" height={12} />
          </div>
        ))}
      </div>
    </div>
  );
}

export function LocalTime({
  iso,
  relative = false,
}: {
  iso: string | null | undefined;
  relative?: boolean;
}) {
  if (!iso) return <span className="muted">—</span>;
  const full = formatDateTimeWithZone(iso);
  if (relative) {
    return (
      <span className="time-cell">
        <time className="mono" dateTime={iso} title={full}>
          {formatDateTime(iso)}
        </time>
        <span className="time-rel">{formatRelative(iso)}</span>
      </span>
    );
  }
  return (
    <time className="mono" dateTime={iso} title={full}>
      {formatDateTime(iso)}
    </time>
  );
}

// ---------------------------------------------------------------------------
// Clipboard
// ---------------------------------------------------------------------------

async function copyTextToClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fall through to the legacy path.
  }
  try {
    const area = document.createElement('textarea');
    area.value = text;
    area.setAttribute('readonly', '');
    area.style.position = 'fixed';
    area.style.top = '0';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(area);
    return ok;
  } catch {
    return false;
  }
}

export function CopyButton({
  value,
  label = 'Copy',
  size = 'sm',
  autoFocus = false,
}: {
  value: string;
  label?: string;
  size?: 'md' | 'sm';
  autoFocus?: boolean;
}) {
  const [state, setState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const timerRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    },
    [],
  );

  async function handleCopy() {
    const ok = await copyTextToClipboard(value);
    setState(ok ? 'copied' : 'failed');
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => setState('idle'), 2200);
  }

  return (
    <Button
      size={size}
      onClick={handleCopy}
      aria-live="polite"
      data-autofocus={autoFocus ? '' : undefined}
      title={state === 'failed' ? 'Copy failed. Select the value and copy it manually.' : undefined}
    >
      {state === 'copied' ? 'Copied' : state === 'failed' ? 'Copy failed' : label}
    </Button>
  );
}

export function CloseButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button type="button" className="icon-btn" aria-label={label} onClick={onClick}>
      <IconX size={16} />
    </button>
  );
}
