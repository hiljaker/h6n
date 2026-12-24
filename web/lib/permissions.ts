import type { Role } from './types';

export const ROLES: readonly Role[] = ['owner', 'admin', 'responder', 'viewer'];

export const ROLE_LABELS: Record<Role, string> = {
  owner: 'Owner',
  admin: 'Admin',
  responder: 'Responder',
  viewer: 'Viewer',
};

export const ROLE_HINTS: Record<Role, string> = {
  owner: 'Full access, including members, API tokens, and workspace configuration.',
  admin: 'Manages schedules, escalation, services, channels, members, and settings.',
  responder: 'Can acknowledge and resolve incidents, add notes, and edit postmortems.',
  viewer: 'Read-only access to the workspace.',
};

export function canManage(role: Role): boolean {
  return role === 'owner' || role === 'admin';
}

export function canRespond(role: Role): boolean {
  return role === 'owner' || role === 'admin' || role === 'responder';
}
