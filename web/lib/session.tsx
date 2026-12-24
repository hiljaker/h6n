'use client';

import { createContext, useContext, type ReactNode } from 'react';
import { canManage, canRespond } from './permissions';
import type { Me, Role } from './types';

export const VIEWS = [
  'overview',
  'incidents',
  'schedules',
  'escalation',
  'services',
  'channels',
  'settings',
] as const;

export type View = (typeof VIEWS)[number];

interface SessionValue {
  me: Me;
  navigate: (view: View) => void;
}

const SessionContext = createContext<SessionValue | null>(null);

export function SessionProvider({
  me,
  navigate,
  children,
}: {
  me: Me;
  navigate: (view: View) => void;
  children: ReactNode;
}) {
  return <SessionContext.Provider value={{ me, navigate }}>{children}</SessionContext.Provider>;
}

export function useSession(): SessionValue {
  const value = useContext(SessionContext);
  if (!value) throw new Error('useSession must be used inside SessionProvider');
  return value;
}

export interface RoleCapabilities {
  role: Role;
  canManage: boolean;
  canRespond: boolean;
}

export function useRole(): RoleCapabilities {
  const { me } = useSession();
  return { role: me.role, canManage: canManage(me.role), canRespond: canRespond(me.role) };
}

export function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return '?';
  const first = parts[0]?.charAt(0) ?? '';
  const last = parts.length > 1 ? (parts[parts.length - 1]?.charAt(0) ?? '') : '';
  return (first + last).toUpperCase() || '?';
}
