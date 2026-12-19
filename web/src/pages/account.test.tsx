// @vitest-environment jsdom
// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Account menu, SSO-only sign-in, login notice and provider sign-out.

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Login from './Login';
import AccountMenu from '../components/AccountMenu';
import { ssoSession, ssoSignOut } from '../api';
import { methodLabel, until } from '../lib/format';

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

let me: Record<string, unknown> | null = null;
vi.mock('../state', () => ({ useApp: () => ({ me }) }));

function host(session: Record<string, unknown>) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      if (url === '/api/v1/auth/sso/session') return json(200, session);
      if (url === '/api/v1') return json(200, { auth: { mode: 'apikey' }, provider: 'demo' });
      if (url === '/readyz') return json(200, { status: 'ok', provider: 'demo' });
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
  window.history.replaceState(null, '', '/');
});

describe('sign-in extras', () => {
  const sso = { enabled: true, providerName: 'Veyron', loginUrl: '/api/v1/auth/sso/login', authenticated: false };

  it('SSO-only hides the key field until "Use an API key instead" is chosen', async () => {
    host({ ...sso, ssoOnly: true });
    render(<Login onLogin={() => {}} />);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Sign in with Veyron' })).toBeTruthy());
    expect(screen.queryByLabelText('API key')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Use an API key instead' }));
    expect(screen.getByLabelText('API key')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Sign in with API key' })).toBeTruthy();
  });

  it('?method=key shows the key field even in SSO-only mode', async () => {
    window.history.replaceState(null, '', '/?method=key');
    host({ ...sso, ssoOnly: true });
    render(<Login onLogin={() => {}} />);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Sign in with Veyron' })).toBeTruthy());
    expect(screen.getByLabelText('API key')).toBeTruthy();
  });

  it('keeps the key field when SSO-only is off', async () => {
    host(sso);
    render(<Login onLogin={() => {}} />);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Sign in with Veyron' })).toBeTruthy());
    expect(screen.getByLabelText('API key')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Use an API key instead' })).toBeNull();
  });

  it('says so when the address is locked out after too many wrong keys (429), not "unreachable"', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string) => {
        if (url === '/api/v1/auth/sso/session') return json(200, { enabled: false, authenticated: false });
        if (url === '/api/v1') return json(200, { auth: { mode: 'apikey' }, provider: 'demo' });
        if (url === '/readyz') return json(200, { status: 'ok', provider: 'demo' });
        return json(429, { error: { code: 'TOO_MANY_FAILED_ATTEMPTS' } });
      }),
    );
    render(<Login onLogin={() => {}} />);
    fireEvent.change(screen.getByLabelText('API key'), { target: { value: 'k' } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with API key' }));
    expect((await screen.findByText(/Too many failed sign-in attempts/)).textContent).toContain('Wait a few minutes');
  });

  it('shows the notice as text, never as markup', async () => {
    host({ enabled: false, authenticated: false, notice: 'Authorised use only. <b>bold</b>' });
    render(<Login onLogin={() => {}} />);
    const note = await screen.findByRole('note');
    expect(note.textContent).toBe('Authorised use only. <b>bold</b>');
    expect(note.querySelector('b')).toBeNull();
  });
});

describe('account menu', () => {
  it('shows identity, role, method and session end, closes on Escape and signs out', async () => {
    const end = new Date(Date.now() + 7 * 3600_000 + 5 * 60_000).toISOString();
    me = { name: 'sso:alice', role: 'operator', projects: ['*'], grants: { lab: 'admin' }, method: 'sso', expiresAt: end };
    const out = vi.fn();
    render(<AccountMenu onSignOut={out} />);
    const trigger = screen.getByRole('button', { name: 'Account: sso:alice' });
    expect(trigger.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(trigger);
    expect(trigger.getAttribute('aria-expanded')).toBe('true');
    const panel = screen.getByRole('group', { name: 'Account' });
    expect(panel.textContent).toContain('sso:alice');
    expect(panel.textContent).toContain('operator');
    expect(panel.textContent).toContain('Single sign-on');
    expect(panel.textContent).toMatch(/ends in 7h \d+m/);
    expect(panel.textContent).toContain('lab');
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('group', { name: 'Account' })).toBeNull();
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));
    expect(out).toHaveBeenCalled();
  });

  it('Sign out works with a plain click event, even when focus never reached the button, and closes the menu', () => {
    me = { name: 'ci', role: 'viewer', projects: ['p'], method: 'apikey' };
    const out = vi.fn();
    render(<AccountMenu onSignOut={out} />);
    const trigger = screen.getByRole('button', { name: 'Account: ci' });
    trigger.focus();
    fireEvent.click(trigger);
    const btn = screen.getByRole('button', { name: 'Sign out' });
    // Safari and synthetic clicks: focus leaves the trigger for nowhere (relatedTarget null) before the click lands.
    fireEvent.blur(trigger, { relatedTarget: null });
    expect(screen.getByRole('group', { name: 'Account' })).toBeTruthy();
    act(() => btn.click()); // element.click(): no pointer or mouse events at all
    expect(out).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('group', { name: 'Account' })).toBeNull();
  });

  it('Sign out is a real button: focusable, and a click (what Enter and Space produce) is all it needs', () => {
    me = { name: 'ci', role: 'viewer', projects: ['p'], method: 'apikey' };
    const out = vi.fn();
    render(<AccountMenu onSignOut={out} />);
    fireEvent.click(screen.getByRole('button', { name: 'Account: ci' }));
    const btn = screen.getByRole('button', { name: 'Sign out' }) as HTMLButtonElement;
    btn.focus();
    expect(document.activeElement).toBe(btn);
    expect(btn.type).toBe('button');
    act(() => btn.click());
    expect(out).toHaveBeenCalledTimes(1);
  });

  it('closes when focus moves outside the menu', () => {
    me = { name: 'ci', role: 'viewer', projects: ['p'], method: 'apikey' };
    render(<><AccountMenu onSignOut={() => {}} /><button type="button">elsewhere</button></>);
    fireEvent.click(screen.getByRole('button', { name: 'Account: ci' }));
    fireEvent.blur(screen.getByRole('button', { name: 'Sign out' }), { relatedTarget: screen.getByRole('button', { name: 'elsewhere' }) });
    expect(screen.queryByRole('group', { name: 'Account' })).toBeNull();
  });

  it('an API key session has no expiry line', () => {
    me = { name: 'ci', role: 'viewer', projects: ['p'], method: 'apikey' };
    render(<AccountMenu onSignOut={() => {}} />);
    fireEvent.click(screen.getByRole('button', { name: 'Account: ci' }));
    expect(screen.getByRole('group', { name: 'Account' }).textContent).toContain('API key');
    expect(screen.queryByText('Session')).toBeNull();
  });
});

describe('helpers and provider sign-out', () => {
  it('until and methodLabel', () => {
    const now = Date.parse('2026-01-01T00:00:00Z');
    expect(until('2026-01-01T07:12:30Z', now)).toBe('7h 12m');
    expect(until('2026-01-01T00:45:00Z', now)).toBe('45m');
    expect(until('2026-01-01T00:00:20Z', now)).toBe('under a minute');
    expect(until('2025-12-31T23:00:00Z', now)).toBe('ended');
    expect(until('2026-01-03T05:00:00Z', now)).toBe('2d 5h');
    expect(until('nonsense', now)).toBe('');
    expect(methodLabel('sso')).toBe('Single sign-on');
    expect(methodLabel(undefined)).toBe('—');
  });

  it('sign-out returns the provider logout URL when krytond sends one, and ignores non-http(s) URLs', async () => {
    for (const [reply, want] of [
      [json(200, { redirectUrl: 'https://idp.example.test/logout?client_id=kryton' }), 'https://idp.example.test/logout?client_id=kryton'],
      [json(200, { redirectUrl: 'javascript:alert(1)' }), undefined],
      [new Response(null, { status: 204 }), undefined],
    ] as const) {
      vi.stubGlobal(
        'fetch',
        vi.fn(async (url: string) => (url === '/api/v1/auth/sso/session' ? json(200, { enabled: true, authenticated: true, csrfToken: 'c' }) : reply.clone())),
      );
      await ssoSession();
      expect(await ssoSignOut()).toBe(want);
    }
  });
});
