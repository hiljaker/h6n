'use client';

import { useState, type FormEvent } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { ApiError, api, errorMessage } from '@/lib/api';
import { qk } from '@/lib/queryKeys';
import type { Me } from '@/lib/types';
import { Button, FormError, TextField } from './ui';

const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function loginErrorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 401) {
      const message = error.message.trim();
      if (message && !/^unauthori[sz]ed$/i.test(message)) return message;
      return 'Email or password is incorrect. Check your details and try again.';
    }
    if (error.status === 429) {
      return 'Too many sign-in attempts. Wait a few minutes and try again.';
    }
    if (error.status >= 500) {
      return 'The server could not complete sign-in. Try again, and check the server logs if the problem continues.';
    }
    return error.message;
  }
  return errorMessage(error);
}

export function Login({
  notice,
  onSignedIn,
}: {
  notice: string | null;
  onSignedIn: (me: Me) => void;
}) {
  const queryClient = useQueryClient();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [workspaceSlug, setWorkspaceSlug] = useState('');
  const [fieldErrors, setFieldErrors] = useState<{ email?: string; password?: string }>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const nextErrors: { email?: string; password?: string } = {};
    const trimmedEmail = email.trim();
    if (!trimmedEmail) nextErrors.email = 'Enter your email address.';
    else if (!EMAIL_PATTERN.test(trimmedEmail)) nextErrors.email = 'Enter a valid email address.';
    if (!password) nextErrors.password = 'Enter your password.';
    setFieldErrors(nextErrors);
    if (nextErrors.email || nextErrors.password) {
      setFormError(null);
      return;
    }

    setPending(true);
    setFormError(null);
    try {
      const slug = workspaceSlug.trim();
      await api.login({
        email: trimmedEmail,
        password,
        ...(slug ? { workspace_slug: slug } : {}),
      });
      // Confirm the session and load the full identity before entering the app.
      const me = await api.me();
      queryClient.setQueryData(qk.me, me);
      void queryClient.invalidateQueries();
      onSignedIn(me);
    } catch (error) {
      setFormError(loginErrorMessage(error));
    } finally {
      setPending(false);
    }
  }

  return (
    <div className="login">
      <section className="login-brand" aria-label="About h6n">
        <div className="login-brand-top">
          <p className="login-wordmark">
            <span className="brand-lamp" aria-hidden="true" />
            <span>h6n</span>
          </p>
          <p className="login-tagline">On-call, escalation, and postmortems for small teams.</p>
          <p className="login-copy">
            One small service for rotations, alert intake, and the notes you write afterwards. It runs
            on your server and keeps your data there.
          </p>
        </div>
        <ol className="login-flow" aria-label="How h6n handles an incident">
          <li>
            <span className="flow-num" aria-hidden="true">
              01
            </span>
            <span>An alert arrives from PagerDuty, Alertmanager, or Uptime Kuma.</span>
          </li>
          <li>
            <span className="flow-num" aria-hidden="true">
              02
            </span>
            <span>Escalation reaches the on-call person through your channels.</span>
          </li>
          <li>
            <span className="flow-num" aria-hidden="true">
              03
            </span>
            <span>Acknowledge, resolve, then record the postmortem and action items.</span>
          </li>
        </ol>
        <p className="login-meta">Apache-2.0 licensed · Self-hosted</p>
      </section>

      <section className="login-panel" aria-labelledby="login-title">
        <div className="login-form-wrap">
          <p className="eyebrow">Workspace access</p>
          <h1 id="login-title">Sign in</h1>
          <p className="lede">Use the account created for you in this workspace.</p>

          <div className="login-notice-slot" aria-live="polite">
            {notice && <div className="banner banner-info">{notice}</div>}
          </div>

          <form className="form" onSubmit={handleSubmit} noValidate>
            <FormError message={formError} />

            <TextField
              id="login-email"
              label="Email"
              type="email"
              value={email}
              onChange={(value) => {
                setEmail(value);
                if (fieldErrors.email) setFieldErrors((prev) => ({ ...prev, email: undefined }));
              }}
              error={fieldErrors.email}
              autoComplete="email"
              inputMode="email"
              placeholder="you@example.com"
              required
            />

            <TextField
              id="login-password"
              label="Password"
              type="password"
              value={password}
              onChange={(value) => {
                setPassword(value);
                if (fieldErrors.password) setFieldErrors((prev) => ({ ...prev, password: undefined }));
              }}
              error={fieldErrors.password}
              autoComplete="current-password"
              required
            />

            <TextField
              id="login-workspace"
              label="Workspace slug"
              optional
              value={workspaceSlug}
              onChange={setWorkspaceSlug}
              autoComplete="organization"
              placeholder="acme"
              spellCheck={false}
              hint="Only needed when your account belongs to more than one workspace."
            />

            <Button type="submit" variant="primary" className="btn-block" loading={pending}>
              {pending ? 'Signing in…' : 'Sign in'}
            </Button>
          </form>

          <p className="login-foot">
            Access is managed by an owner or admin of your workspace. There is no public sign-up.
          </p>
        </div>
      </section>
    </div>
  );
}
