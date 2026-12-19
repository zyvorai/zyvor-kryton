// @vitest-environment jsdom
// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Sign-in screen: API key form, optional SSO button, error wording, accessibility hooks.

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Login, { KEY_HELP_URL, ssoErrorMessage } from './Login';

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function host(opts: { sso?: boolean; me?: number; provider?: string; ready?: string } = {}) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      if (url === '/api/v1/auth/sso/session') {
        return json(200, opts.sso ? { enabled: true, providerName: opts.provider ?? 'Veyron', loginUrl: '/api/v1/auth/sso/login', authenticated: false } : { enabled: false, authenticated: false });
      }
      if (url === '/api/v1') return json(200, { auth: { mode: 'apikey' }, provider: 'demo' });
      if (url === '/readyz') return json(200, { status: opts.ready ?? 'ok', provider: 'demo' });
      if (url === '/api/v1/me') return json(opts.me ?? 200, { name: 'k' });
      throw new Error('unexpected ' + url);
    }),
  );
}

beforeEach(() => {
  vi.stubGlobal('sessionStorage', { getItem: () => null, setItem: () => {}, removeItem: () => {} });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('sign-in screen', () => {
  it('shows the product, a labelled key field, a skip link and the help link', async () => {
    host();
    render(<Login onLogin={() => {}} />);
    expect(screen.getByRole('heading', { level: 1, name: 'Sign in to Kryton.' })).toBeTruthy();
    expect(screen.getByLabelText('API key')).toBeTruthy();
    expect(screen.getByRole('main')).toBeTruthy();
    expect(screen.getByText('Skip to sign in').getAttribute('href')).toBe('#login-form');
    const help = screen.getByRole('link', { name: 'Where do I get a key?' });
    expect(help.getAttribute('href')).toBe(KEY_HELP_URL);
    expect(help.getAttribute('rel')).toContain('noopener');
    await waitFor(() => expect(screen.getByRole('status').textContent).toContain('Kryton ready'));
    expect(screen.getByRole('status').textContent).toContain('demo provider');
  });

  it('has no SSO button unless the server says OIDC is configured', async () => {
    host({ sso: false });
    render(<Login onLogin={() => {}} />);
    await waitFor(() => expect(screen.getByRole('status').textContent).toContain('ready'));
    expect(screen.queryByRole('button', { name: /Sign in with Veyron/ })).toBeNull();
    expect(screen.getByRole('button', { name: 'Sign in with API key' }).className).toContain('primary');
  });

  it('shows "Sign in with <provider>" when SSO is configured and keeps the key form', async () => {
    host({ sso: true });
    render(<Login onLogin={() => {}} />);
    const btn = await screen.findByRole('button', { name: 'Sign in with Veyron' });
    expect(btn).toBeTruthy();
    expect(screen.getByLabelText('API key')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Sign in with API key' }).className).not.toContain('primary');
  });

  it('toggles key visibility with a named, pressed-state button', () => {
    host();
    render(<Login onLogin={() => {}} />);
    const input = screen.getByLabelText('API key') as HTMLInputElement;
    expect(input.type).toBe('password');
    const toggle = screen.getByRole('button', { name: /Show\s*API key/ });
    expect(toggle.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(toggle);
    expect(input.type).toBe('text');
    expect(screen.getByRole('button', { name: /Hide\s*API key/ }).getAttribute('aria-pressed')).toBe('true');
  });

  it('announces a rejected key in a live region and links it to the field', async () => {
    host({ me: 401 });
    render(<Login onLogin={() => {}} />);
    fireEvent.change(screen.getByLabelText('API key'), { target: { value: 'kryton_wrong' } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with API key' }));
    const err = await screen.findByText(/That API key was not accepted/);
    expect(err.closest('[aria-live="assertive"]')).not.toBeNull();
    expect(screen.getByLabelText('API key').getAttribute('aria-describedby')).toContain(err.id);
    expect(screen.getByLabelText('API key').getAttribute('aria-invalid')).toBe('true');
  });

  it('asks for a key instead of calling the server when the field is empty', async () => {
    host();
    render(<Login onLogin={() => {}} />);
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with API key' }));
    expect(await screen.findByText('Paste an API key to continue.')).toBeTruthy();
    expect((fetch as unknown as ReturnType<typeof vi.fn>).mock.calls.some((c) => c[0] === '/api/v1/me')).toBe(false);
  });

  it('shows the expiry message handed in by the app (return-to-page behaviour is kept there)', () => {
    host();
    render(<Login onLogin={() => {}} initialError="Your session expired or the key was revoked. Sign in again to pick up where you left off." />);
    expect(screen.getByText(/session expired/)).toBeTruthy();
  });

  it('turns an sso_error code into a plain-language message with the provider name', async () => {
    host({ sso: true });
    render(<Login onLogin={() => {}} ssoError="no_access" />);
    expect(await screen.findByText(/no Kryton access is assigned/)).toBeTruthy();
    expect(ssoErrorMessage('denied', 'Veyron')).toContain('Veyron');
    expect(ssoErrorMessage('exchange', 'Veyron')).toContain('could not verify');
    expect(ssoErrorMessage('unavailable')).toContain('your identity provider');
    expect(ssoErrorMessage('state')).toContain('expired');
  });

  it('signs in with a valid key', async () => {
    host({ me: 200 });
    const onLogin = vi.fn();
    render(<Login onLogin={onLogin} />);
    fireEvent.change(screen.getByLabelText('API key'), { target: { value: 'kryton_ok' } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with API key' }));
    await waitFor(() => expect(onLogin).toHaveBeenCalled());
  });
});
