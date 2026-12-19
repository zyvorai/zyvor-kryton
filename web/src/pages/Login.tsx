// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useRef, useState } from 'react';
import { setToken, ssoSession, startSso, type SsoSession } from '../api';

type HostFacts = { auth?: string; provider?: string; ready?: string };

export const KEY_HELP_URL = 'https://zyvorai.github.io/zyvor-kryton/docs/USER-GUIDE/#authenticate';

/** Probe the key against a JSON endpoint: 401 means rejected, HTML means wrong URL. */
async function probe(tok: string): Promise<'ok' | 'unauthorized' | 'locked' | 'unreachable'> {
  try {
    const r = await fetch('/api/v1/me', { headers: { Authorization: `Bearer ${tok}`, Accept: 'application/json' } });
    if (r.status === 401 || r.status === 403) return 'unauthorized';
    if (r.status === 429) return 'locked';
    const ct = r.headers.get('content-type') || '';
    if (!r.ok || !ct.includes('application/json')) return 'unreachable';
    return 'ok';
  } catch {
    return 'unreachable';
  }
}

/** What the console says when krytond sends the browser back with ?sso_error=<code>. */
export function ssoErrorMessage(code: string, provider = 'your identity provider'): string {
  switch (code) {
    case 'denied':
      return `Sign-in was cancelled or refused by ${provider}. Try again, or use an API key.`;
    case 'state':
      return 'That sign-in attempt expired or was interrupted. Start again.';
    case 'no_access':
      return 'You signed in, but no Kryton access is assigned to your account. Ask an administrator to add you to a Kryton group.';
    case 'unavailable':
      return `${provider} is not reachable right now. Try again in a minute, or use an API key.`;
    default: // exchange, token
      return `${provider} could not verify your sign-in. Try again; if it keeps failing, ask an administrator to check the SSO settings.`;
  }
}

export default function Login({
  onLogin,
  initialError = '',
  ssoError = '',
}: {
  onLogin: () => void;
  initialError?: string;
  /** Code from ?sso_error=, shown with the provider's name once that is known. */
  ssoError?: string;
}) {
  const [key, setKey] = useState('');
  const [error, setError] = useState(initialError);
  const [busy, setBusy] = useState(false);
  const [reveal, setReveal] = useState(false);
  const [facts, setFacts] = useState<HostFacts | null>(null);
  const [sso, setSso] = useState<SsoSession>({ enabled: false, authenticated: false });
  // SSO-only hides the key field; ?method=key or "Use an API key instead" brings it back for break-glass use.
  const [keyForm, setKeyForm] = useState(() => new URLSearchParams(window.location.search).get('method') === 'key');
  const ssoOnly = sso.enabled && !!sso.ssoOnly && !keyForm;
  const keyRef = useRef<HTMLInputElement>(null);
  const host = window.location.hostname || 'localhost';
  const port = window.location.port || (window.location.protocol === 'https:' ? '443' : '80');
  const provider = sso.providerName && sso.providerName !== 'SSO' ? sso.providerName : '';

  useEffect(() => setError(initialError), [initialError]);
  useEffect(() => {
    if (ssoError) setError(ssoErrorMessage(ssoError, provider || undefined));
  }, [ssoError, provider]);

  useEffect(() => {
    (async () => {
      const [disc, ready, session] = await Promise.all([
        fetch('/api/v1', { headers: { Accept: 'application/json' } })
          .then((r) => r.json())
          .catch(() => null),
        fetch('/readyz', { headers: { Accept: 'application/json' } })
          .then((r) => r.json())
          .catch(() => null),
        ssoSession(),
      ]);
      setSso(session);
      setFacts({ auth: disc?.auth?.mode, provider: ready?.provider || disc?.provider, ready: ready?.status });
    })();
  }, []);

  // Focus the first control once we know which ones exist, unless the user already went somewhere.
  useEffect(() => {
    if (facts === null || document.activeElement !== document.body) return;
    (sso.enabled ? document.getElementById('sso-button') : keyRef.current)?.focus();
  }, [facts, sso.enabled]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const tok = key.trim();
    if (!tok) {
      setError('Paste an API key to continue.');
      keyRef.current?.focus();
      return;
    }
    setBusy(true);
    setError('');
    const result = await probe(tok);
    setBusy(false);
    if (result === 'ok') {
      setToken(tok);
      setKey('');
      onLogin();
      return;
    }
    if (result === 'locked') {
      setError('Too many failed sign-in attempts from this address. Wait a few minutes, then try again.');
      keyRef.current?.focus();
      return;
    }
    setError(result === 'unauthorized' ? 'That API key was not accepted. Check it was copied in full, or that it has not been rotated.' : 'Could not reach Kryton. Check the URL and try again.');
    keyRef.current?.focus();
  }

  useEffect(() => {
    if (keyForm && sso.ssoOnly) keyRef.current?.focus();
  }, [keyForm, sso.ssoOnly]);

  const up = facts?.ready === 'ok' || facts?.ready === 'ready';
  const state = facts === null ? 'checking' : up ? 'ok' : facts.ready ? 'warn' : 'down';
  const pill =
    state === 'checking' ? 'Checking Kryton…' : state === 'ok' ? `Kryton ready${facts?.provider ? ` · ${facts.provider} provider` : ''}` : state === 'warn' ? `Kryton is ${facts?.ready}` : 'Kryton unreachable';

  return (
    <div className="login-shell">
      <a className="skip-link" href="#login-form" onClick={(e) => { e.preventDefault(); (sso.enabled ? document.getElementById('sso-button') : keyRef.current)?.focus(); }}>
        Skip to sign in
      </a>
      <header className="login-head">
        <img src="/mark.svg" alt="" className="login-logo" />
        <p className="login-brand">
          Kryton <span>by Zyvor</span>
        </p>
        <p className={`login-pill login-pill--${state}`} role="status">
          <span className="login-pill-dot" aria-hidden="true" />
          {pill}
        </p>
      </header>
      <main id="main" className="login-main">
        <form id="login-form" className="card login-card" onSubmit={submit} noValidate aria-labelledby="login-title">
          <div className="login-intro">
            <h1 id="login-title">Sign in to Kryton.</h1>
            <p>Linux and Windows machines under one API, for this console, your CI and every Zyvor product.</p>
          </div>
          <div className="login-live" aria-live="assertive" aria-atomic="true">
            {error ? (
              <p className="login-error" id="login-error">
                {error}
              </p>
            ) : null}
          </div>
          {sso.notice ? (
            <p className="login-notice" role="note">
              {sso.notice}
            </p>
          ) : null}
          {sso.enabled ? (
            <>
              <button type="button" id="sso-button" className="primary login-sso" disabled={busy} onClick={() => startSso(sso.loginUrl)}>
                Sign in with {sso.providerName || 'SSO'}
              </button>
              {ssoOnly ? (
                <button type="button" className="login-link" onClick={() => setKeyForm(true)}>
                  Use an API key instead
                </button>
              ) : (
                <p className="login-or" aria-hidden="true">
                  <span>or use an API key</span>
                </p>
              )}
            </>
          ) : null}
          {ssoOnly ? null : (
            <>
            <label className="field" htmlFor="login-key">
              <span>API key</span>
            </label>
            <div className="login-keyrow">
              <input
                id="login-key"
                ref={keyRef}
                className="input-field"
                name="apiKey"
                type={reveal ? 'text' : 'password'}
                spellCheck={false}
                value={key}
                placeholder="kryton_…"
                autoComplete="off"
                autoCapitalize="none"
                disabled={busy}
                aria-invalid={Boolean(error) && !ssoError}
                aria-describedby={error ? 'login-error login-help' : 'login-help'}
                onChange={(e) => {
                  setKey(e.target.value);
                  if (error) setError('');
                }}
              />
              <button type="button" className="login-reveal" aria-pressed={reveal} aria-controls="login-key" onClick={() => setReveal((r) => !r)}>
                {reveal ? 'Hide' : 'Show'}
                <span className="sr-only"> API key</span>
              </button>
            </div>
            <button type="submit" className={sso.enabled ? 'btn-secondary login-submit' : 'primary login-submit'} disabled={busy}>
              {busy ? 'Signing in…' : 'Sign in with API key'}
            </button>
            <p className="login-hint" id="login-help">
              <a href={KEY_HELP_URL} target="_blank" rel="noopener noreferrer">
                Where do I get a key?
              </a>
              <span> The key stays in this tab’s session storage.</span>
            </p>
            </>
          )}
        </form>
        <p className="login-host">
          Connecting to{' '}
          <code>
            {host}:{port}
          </code>
          {facts?.auth ? <> · auth: {facts.auth}</> : null}
        </p>
      </main>
    </div>
  );
}
