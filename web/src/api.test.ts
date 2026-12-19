// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, AUTH_REQUIRED, clearToken, ensureAuth, errorMessage, openAccess, setToken, setUnauthorizedHandler, ssoSession, ssoSignOut, token, UNREACHABLE } from './api';

class MemStorage {
  private m = new Map<string, string>();
  getItem(k: string) {
    return this.m.has(k) ? this.m.get(k)! : null;
  }
  setItem(k: string, v: string) {
    this.m.set(k, v);
  }
  removeItem(k: string) {
    this.m.delete(k);
  }
}

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  vi.stubGlobal('sessionStorage', new MemStorage());
});
afterEach(() => {
  vi.unstubAllGlobals();
});

describe('token storage', () => {
  it('stores and clears the session token', () => {
    setToken('kryton_abc');
    expect(token()).toBe('kryton_abc');
    clearToken();
    expect(token()).toBe('');
  });
});

describe('ensureAuth', () => {
  it('adopts a lab bootstrap token', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json(200, { autoAuth: true, token: 'lab' })));
    expect(await ensureAuth()).toBe(true);
    expect(token()).toBe('lab');
  });
  it('does not auto-auth after an explicit sign out', async () => {
    const f = vi.fn(async () => json(200, { autoAuth: true, token: 'lab' }));
    vi.stubGlobal('fetch', f);
    clearToken();
    expect(await ensureAuth()).toBe(false);
    expect(f).not.toHaveBeenCalled();
  });
});

describe('api', () => {
  it('sends the bearer token and parses JSON', async () => {
    setToken('t1');
    const f = vi.fn(async (_p: string, init?: RequestInit) => {
      expect(new Headers(init?.headers).get('Authorization')).toBe('Bearer t1');
      return json(200, { ok: true });
    });
    vi.stubGlobal('fetch', f);
    expect(await api('/api/v1/me')).toEqual({ ok: true });
  });
  it('surfaces API error message and hint', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json(409, { error: { message: 'exists', hint: 'pick another name', code: 'CONFLICT' } })));
    await expect(api('/api/v1/machines', { method: 'POST', body: '{}' })).rejects.toThrow('exists — pick another name');
  });
  it('calls the unauthorized handler on a persistent 401', async () => {
    const handler = vi.fn();
    setUnauthorizedHandler(handler);
    clearToken();
    vi.stubGlobal('fetch', vi.fn(async () => json(401, {})));
    await expect(api('/api/v1/me')).rejects.toThrow(AUTH_REQUIRED);
    expect(handler).toHaveBeenCalledOnce();
  });
  it('returns null for 204', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 204 })));
    expect(await api('/api/v1/machines/x', { method: 'DELETE' })).toBeNull();
  });
  it('falls back to a status message', () => {
    expect(errorMessage(500, null).message).toBe('Request failed (500)');
  });
});

describe('openAccess', () => {
  it('never probes a protected endpoint when a key is required (no 401 in the console)', async () => {
    const f = vi.fn(async () => json(200, { auth: { mode: 'apikey' } }));
    vi.stubGlobal('fetch', f);
    expect(await openAccess()).toBe(false);
    expect(f.mock.calls.map((c) => (c as unknown[])[0])).toEqual(['/api/v1']);
  });
  it('is open when authentication is disabled', async () => {
    vi.stubGlobal('fetch', vi.fn(async (u: string) => (u === '/api/v1' ? json(200, { auth: { mode: 'disabled' } }) : json(200, { name: 'anon' }))));
    expect(await openAccess()).toBe(true);
  });
});

describe('network failures', () => {
  it('turns a failed fetch into a readable error', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('Failed to fetch'); }));
    await expect(api('/api/v1/machines')).rejects.toThrow(UNREACHABLE);
  });
});

describe('single sign-on session', () => {
  it('learns the CSRF token from the session endpoint and sends it on API calls, never an Authorization header', async () => {
    const seen: Headers[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === '/api/v1/auth/sso/session') return json(200, { enabled: true, providerName: 'Veyron', authenticated: true, name: 'sso:alice', csrfToken: 'csrf-1' });
        seen.push(new Headers(init?.headers));
        return json(200, {});
      }),
    );
    const s = await ssoSession();
    expect(s).toMatchObject({ enabled: true, authenticated: true, providerName: 'Veyron' });
    await api('/api/v1/machines/actions', { method: 'POST', body: '{}' });
    expect(seen[0].get('X-Kryton-CSRF')).toBe('csrf-1');
    expect(seen[0].get('Authorization')).toBeNull();
  });

  it('an API key in the tab wins over the cookie session', async () => {
    const seen: Headers[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === '/api/v1/auth/sso/session') return json(200, { enabled: true, authenticated: true, csrfToken: 'csrf-2' });
        seen.push(new Headers(init?.headers));
        return json(200, {});
      }),
    );
    await ssoSession();
    setToken('kryton_key');
    await api('/api/v1/me');
    expect(seen[0].get('Authorization')).toBe('Bearer kryton_key');
    expect(seen[0].get('X-Kryton-CSRF')).toBeNull();
  });

  it('treats a missing or broken endpoint as SSO off', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('<html>', { status: 200, headers: { 'Content-Type': 'text/html' } })));
    expect(await ssoSession()).toEqual({ enabled: false, authenticated: false });
    vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('offline'); }));
    expect(await ssoSession()).toEqual({ enabled: false, authenticated: false });
  });

  it('sign-out posts to the logout route and forgets the CSRF token', async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        calls.push((init?.method || 'GET') + ' ' + url);
        if (url === '/api/v1/auth/sso/session') return json(200, { enabled: true, authenticated: true, csrfToken: 'c' });
        return new Response(null, { status: 204 });
      }),
    );
    await ssoSession();
    await ssoSignOut();
    expect(calls).toContain('POST /api/v1/auth/sso/logout');
  });
});
