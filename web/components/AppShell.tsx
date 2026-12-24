'use client';

import { useState, type MouseEvent } from 'react';
import { initials, type View } from '@/lib/session';
import type { Me } from '@/lib/types';
import { Channels } from './Channels';
import { Escalation } from './Escalation';
import { Incidents } from './Incidents';
import { Overview } from './Overview';
import { Schedules } from './Schedules';
import { Services } from './Services';
import { Settings } from './Settings';
import { Button, RoleTag } from './ui';
import { IconLogout } from './icons';

const NAV: { view: View; label: string }[] = [
  { view: 'overview', label: 'Overview' },
  { view: 'incidents', label: 'Incidents' },
  { view: 'schedules', label: 'On-call' },
  { view: 'escalation', label: 'Escalation' },
  { view: 'services', label: 'Services' },
  { view: 'channels', label: 'Channels' },
  { view: 'settings', label: 'Settings' },
];

export function AppShell({
  me,
  view,
  onNavigate,
  onSignOut,
  selectedIncidentId,
  onSelectIncident,
}: {
  me: Me;
  view: View;
  onNavigate: (view: View) => void;
  onSignOut: () => Promise<void>;
  selectedIncidentId: string | null;
  onSelectIncident: (incidentId: string | null) => void;
}) {
  const [signingOut, setSigningOut] = useState(false);
  const { workspace, user, role } = me;

  function handleNav(event: MouseEvent<HTMLAnchorElement>, next: View) {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
    event.preventDefault();
    onNavigate(next);
  }

  async function handleSignOut() {
    setSigningOut(true);
    try {
      await onSignOut();
    } finally {
      setSigningOut(false);
    }
  }

  return (
    <div className="shell">
      <a className="skip-link" href="#main-content">
        Skip to main content
      </a>

      <header className="topbar">
        <div className="topbar-inner">
          <a href="#overview" className="brand" onClick={(event) => handleNav(event, 'overview')}>
            <span className="brand-lamp" aria-hidden="true" />
            <span className="brand-word">h6n</span>
          </a>
          <span className="topbar-sep" aria-hidden="true">
            /
          </span>
          <p className="workspace-name" title={`${workspace.name} (${workspace.slug})`}>
            {workspace.name}
          </p>
          <div className="topbar-user">
            <span className="user-chip" title={`${user.name} · ${user.email}`}>
              <span className="avatar" aria-hidden="true">
                {initials(user.name)}
              </span>
              <span className="user-name">{user.name}</span>
              <RoleTag role={role} />
            </span>
            <Button variant="ghost" size="sm" loading={signingOut} onClick={() => void handleSignOut()}>
              <IconLogout size={15} /> Sign out
            </Button>
          </div>
        </div>

        <nav className="nav" aria-label="Primary">
          <div className="nav-inner">
            {NAV.map((item) => {
              const active = view === item.view;
              return (
                <a
                  key={item.view}
                  href={`#${item.view}`}
                  className={`nav-link ${active ? 'is-active' : ''}`}
                  aria-current={active ? 'page' : undefined}
                  onClick={(event) => handleNav(event, item.view)}
                >
                  {item.label}
                </a>
              );
            })}
          </div>
        </nav>
      </header>

      <main id="main-content" className="main" tabIndex={-1}>
        <div className="main-inner">
          {view === 'overview' && (
            <Overview
              onOpenIncident={(incidentId) => {
                onSelectIncident(incidentId);
                onNavigate('incidents');
              }}
            />
          )}
          {view === 'incidents' && (
            <Incidents
              selectedIncidentId={selectedIncidentId}
              onSelectIncident={onSelectIncident}
            />
          )}
          {view === 'schedules' && <Schedules />}
          {view === 'escalation' && <Escalation />}
          {view === 'services' && <Services />}
          {view === 'channels' && <Channels />}
          {view === 'settings' && <Settings />}
        </div>
      </main>

      <footer className="app-foot">
        <div className="app-foot-inner">
          <span className="mono">h6n</span>
          <span className="mono">Apache-2.0 · Self-hosted</span>
        </div>
      </footer>
    </div>
  );
}
