'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import { QueryClient, QueryClientProvider, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage, setUnauthorizedHandler } from '@/lib/api';
import { qk } from '@/lib/queryKeys';
import { SessionProvider, type View } from '@/lib/session';
import type { Me } from '@/lib/types';
import { AppShell } from './AppShell';
import { Login } from './Login';
import { ConfirmProvider, ToastProvider } from './overlays';
import { Button } from './ui';

const VIEW_TITLES: Record<View, string> = {
  overview: 'Overview',
  incidents: 'Incidents',
  schedules: 'On-call',
  escalation: 'Escalation',
  services: 'Services',
  channels: 'Channels',
  settings: 'Settings',
};

function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 10_000,
        refetchOnWindowFocus: true,
        retry: (failureCount, error) => {
          // Do not retry client errors; retry network and server failures once.
          if (error instanceof ApiError && error.status >= 400 && error.status < 500) return false;
          return failureCount < 1;
        },
      },
      mutations: { retry: false },
    },
  });
}

export function App() {
  const [queryClient] = useState(createQueryClient);
  return (
    <QueryClientProvider client={queryClient}>
      <ToastProvider>
        <ConfirmProvider>
          <AuthGate />
        </ConfirmProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

function BootScreen() {
  return (
    <div className="boot" role="status">
      <p className="boot-brand">
        <span className="brand-lamp" aria-hidden="true" />
        <span>h6n</span>
      </p>
      <p className="boot-text">Checking your session…</p>
    </div>
  );
}

function BootError({
  message,
  onRetry,
  retrying,
}: {
  message: string;
  onRetry: () => void;
  retrying: boolean;
}) {
  return (
    <div className="boot">
      <div className="boot-card">
        <p className="boot-brand">
          <span className="brand-lamp" aria-hidden="true" />
          <span>h6n</span>
        </p>
        <h1>Cannot reach the h6n server</h1>
        <p className="boot-error" role="alert">
          {message}
        </p>
        <Button variant="primary" loading={retrying} onClick={onRetry}>
          Retry
        </Button>
        <p className="boot-hint">
          Check that the h6n server is running, and check its logs for errors, then retry.
        </p>
      </div>
    </div>
  );
}

function AuthGate() {
  const queryClient = useQueryClient();
  const [notice, setNotice] = useState<string | null>(null);

  const meQuery = useQuery<Me | null>({
    queryKey: qk.me,
    queryFn: () => api.me(),
    retry: false,
    staleTime: 30_000,
  });

  // Any 401 from an authenticated endpoint clears the session and returns to login.
  useEffect(() => {
    setUnauthorizedHandler(() => {
      queryClient.setQueryData<Me | null>(qk.me, null);
      queryClient.removeQueries({ predicate: (query) => query.queryKey[0] !== 'me' });
      setNotice('Your session ended. Sign in again.');
    });
    return () => setUnauthorizedHandler(null);
  }, [queryClient]);

  const handleSignedIn = useCallback(
    (me: Me) => {
      queryClient.setQueryData<Me | null>(qk.me, me);
      setNotice(null);
    },
    [queryClient],
  );

  const signOut = useCallback(async () => {
    let uncertain = false;
    try {
      await api.logout();
    } catch (error) {
      uncertain = !(error instanceof ApiError) || error.status === 0 || error.status >= 500;
    }
    // Keep the observed "me" query alive so the auth gate re-renders into the login screen.
    queryClient.removeQueries({ predicate: (query) => query.queryKey[0] !== 'me' });
    queryClient.setQueryData<Me | null>(qk.me, null);
    setNotice(
      uncertain
        ? 'Signed out in this browser. The server could not confirm the sign-out, so the session may still be active there.'
        : 'You are signed out.',
    );
  }, [queryClient]);

  if (meQuery.isPending) return <BootScreen />;

  if (meQuery.data) {
    return (
      <AuthenticatedApp
        key={`${meQuery.data.workspace.id}:${meQuery.data.user.id}`}
        me={meQuery.data}
        onSignOut={signOut}
      />
    );
  }

  if (meQuery.isError && !(meQuery.error instanceof ApiError && meQuery.error.status === 401)) {
    return (
      <BootError
        message={errorMessage(meQuery.error)}
        onRetry={() => void meQuery.refetch()}
        retrying={meQuery.isFetching}
      />
    );
  }

  return <Login notice={notice} onSignedIn={handleSignedIn} />;
}

function AuthenticatedApp({ me, onSignOut }: { me: Me; onSignOut: () => Promise<void> }) {
  // Single SPA route: the active view lives in React state only. Leaving browser
  // history to Next.js avoids fighting the App Router over history.state.
  const [view, setView] = useState<View>('overview');
  const viewRef = useRef<View>('overview');
  const [selectedIncidentId, setSelectedIncidentId] = useState<string | null>(null);

  useEffect(() => {
    document.title = `${VIEW_TITLES[view]} · h6n`;
  }, [view]);

  const navigate = useCallback((next: View) => {
    const changed = viewRef.current !== next;
    viewRef.current = next;
    setView(next);
    if (next !== 'incidents') setSelectedIncidentId(null);
    window.scrollTo({ top: 0, behavior: 'auto' });
    if (changed) {
      // Move focus to the new view's main landmark so keyboard and screen reader
      // users land in the content instead of on the old, unmounted control.
      // Skip when a dialog (for example the incident drawer) opens with the view.
      window.requestAnimationFrame(() => {
        if (document.querySelector('[role="dialog"]')) return;
        document.getElementById('main-content')?.focus({ preventScroll: true });
      });
    }
  }, []);

  return (
    <SessionProvider me={me} navigate={navigate}>
      <AppShell
        me={me}
        view={view}
        onNavigate={navigate}
        onSignOut={onSignOut}
        selectedIncidentId={selectedIncidentId}
        onSelectIncident={setSelectedIncidentId}
      />
    </SessionProvider>
  );
}
