// Formatting helpers. All timestamps are rendered in the browser's local timezone
// unless a function name says otherwise.

export const BROWSER_TIMEZONE: string = (() => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
})();

const DATE_TIME_OPTS: Intl.DateTimeFormatOptions = {
  day: '2-digit',
  month: 'short',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
};

const dateTimeFmt = new Intl.DateTimeFormat('en-GB', DATE_TIME_OPTS);
const dateTimeZoneFmt = new Intl.DateTimeFormat('en-GB', { ...DATE_TIME_OPTS, timeZoneName: 'short' });
const dateOnlyFmt = new Intl.DateTimeFormat('en-GB', {
  day: '2-digit',
  month: 'short',
  year: 'numeric',
  timeZone: 'UTC',
});
const timeFmt = new Intl.DateTimeFormat('en-GB', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
});

function toDate(value: string | null | undefined): Date | null {
  if (!value) return null;
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

export function formatDateTime(iso: string | null | undefined): string {
  const date = toDate(iso);
  return date ? dateTimeFmt.format(date) : '—';
}

export function formatDateTimeWithZone(iso: string | null | undefined): string {
  const date = toDate(iso);
  return date ? dateTimeZoneFmt.format(date) : '—';
}

export function formatTime(iso: string | null | undefined): string {
  const date = toDate(iso);
  return date ? timeFmt.format(date) : '—';
}

/** Formats an instant in a specific IANA timezone (for schedule-zone hints). */
export function formatDateTimeInZone(iso: string | null | undefined, timeZone: string): string {
  const date = toDate(iso);
  if (!date) return '—';
  try {
    return new Intl.DateTimeFormat('en-GB', { ...DATE_TIME_OPTS, timeZoneName: 'short', timeZone }).format(date);
  } catch {
    return dateTimeZoneFmt.format(date);
  }
}

/** Formats a calendar date (YYYY-MM-DD) without timezone drift. */
export function formatDateOnly(value: string | null | undefined): string {
  if (!value) return '—';
  const match = /^(\d{4})-(\d{2})-(\d{2})/.exec(value);
  if (match) {
    const date = new Date(Date.UTC(Number(match[1]), Number(match[2]) - 1, Number(match[3])));
    if (!Number.isNaN(date.getTime())) return dateOnlyFmt.format(date);
  }
  const date = toDate(value);
  return date ? dateOnlyFmt.format(date) : '—';
}

/** Compact relative time such as "4m ago" or "in 2h". */
export function formatRelative(iso: string | null | undefined, now: number = Date.now()): string {
  const date = toDate(iso);
  if (!date) return '—';
  const diffSeconds = Math.round((now - date.getTime()) / 1000);
  const abs = Math.abs(diffSeconds);
  if (abs < 45) return diffSeconds >= 0 ? 'just now' : 'in a moment';

  let label: string;
  if (abs < 3600) {
    label = `${Math.max(1, Math.round(abs / 60))}m`;
  } else if (abs < 86_400) {
    const hours = Math.floor(abs / 3600);
    const minutes = Math.round((abs % 3600) / 60);
    label = minutes > 0 && hours < 6 ? `${hours}h ${minutes}m` : `${hours}h`;
  } else if (abs < 86_400 * 30) {
    const days = Math.floor(abs / 86_400);
    const hours = Math.round((abs % 86_400) / 3600);
    label = hours > 0 && days < 3 ? `${days}d ${hours}h` : `${days}d`;
  } else {
    label = `${Math.round(abs / (86_400 * 30))}mo`;
  }
  return diffSeconds >= 0 ? `${label} ago` : `in ${label}`;
}

/** Duration from seconds, e.g. "1m 42s", "2h 05m", "3d 4h". Returns an em dash for missing values. */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return '—';
  const total = Math.round(seconds);
  if (total < 60) return `${total}s`;
  const minutes = Math.floor(total / 60);
  const restSeconds = total % 60;
  if (minutes < 60) return restSeconds > 0 ? `${minutes}m ${restSeconds}s` : `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  const restMinutes = minutes % 60;
  if (hours < 24) return restMinutes > 0 ? `${hours}h ${restMinutes}m` : `${hours}h`;
  const days = Math.floor(hours / 24);
  const restHours = hours % 24;
  return restHours > 0 ? `${days}d ${restHours}h` : `${days}d`;
}

export function secondsBetween(
  startIso: string | null | undefined,
  endIso: string | null | undefined,
): number | null {
  const start = toDate(startIso);
  const end = toDate(endIso);
  if (!start || !end || end.getTime() < start.getTime()) return null;
  return Math.round((end.getTime() - start.getTime()) / 1000);
}

export function pluralize(count: number, singular: string, plural?: string): string {
  return count === 1 ? singular : (plural ?? `${singular}s`);
}

export function humanizeToken(token: string): string {
  const spaced = token.replace(/[_-]+/g, ' ').trim();
  if (!spaced) return token;
  return spaced.charAt(0).toUpperCase() + spaced.slice(1);
}

export function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value);
    return url.protocol === 'http:' || url.protocol === 'https:';
  } catch {
    return false;
  }
}

/** Local calendar date as YYYY-MM-DD, for comparing due dates. */
export function todayLocalDate(): string {
  const now = new Date();
  const month = String(now.getMonth() + 1).padStart(2, '0');
  const day = String(now.getDate()).padStart(2, '0');
  return `${now.getFullYear()}-${month}-${day}`;
}

/** Formats a delay in seconds for escalation step hints. */
export function formatDelayHint(value: string): string {
  if (value.trim() === '') return 'Enter 0 to 86400 seconds.';
  const seconds = Number(value);
  if (!Number.isInteger(seconds) || seconds < 0 || seconds > 86_400) return 'Use a whole number from 0 to 86400.';
  if (seconds === 0) return '0 seconds: notifies immediately.';
  return `Wait ${formatDuration(seconds)} before notifying.`;
}
