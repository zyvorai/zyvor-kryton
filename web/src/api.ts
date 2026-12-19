// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

const TOKEN_KEY = 'kryton.token';
const SIGNED_OUT_KEY = 'kryton.signedOut';

export class ApiError extends Error {
  code?: string;
  hint?: string;
  requestId?: string;
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

export const AUTH_REQUIRED = 'Authentication required';

let onUnauthorized: () => void = () => {};
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn;
}

function storage(): Storage | null {
  try {
    return globalThis.sessionStorage ?? null;
  } catch {
    return null;
  }
}

export function token(): string {
  return storage()?.getItem(TOKEN_KEY) || '';
}

export function setToken(tok: string) {
  const s = storage();
  if (!s) return;
  s.setItem(TOKEN_KEY, tok);
  s.removeItem(SIGNED_OUT_KEY);
}

export function clearToken() {
  const s = storage();
  if (!s) return;
  s.removeItem(TOKEN_KEY);
  s.setItem(SIGNED_OUT_KEY, '1');
}

export function authHeaders(extra: Record<string, string> = {}): Record<string, string> {
  const h: Record<string, string> = { Accept: 'application/json', ...extra };
  const t = token();
  if (t) h.Authorization = 'Bearer ' + t;
  else if (csrfToken) h[CSRF_HEADER] = csrfToken;
  return h;
}

// —— Single sign-on (OIDC). The browser holds an HttpOnly session cookie; the only thing script sees
// is the CSRF token, which must accompany writes. An API key in this tab always wins over the cookie. ——
const CSRF_HEADER = 'X-Kryton-CSRF';
const SSO_RETURN_KEY = 'kryton.ssoReturn';
let csrfToken = '';
let ssoOn = false;

export type SsoSession = {
  enabled: boolean;
  providerName?: string;
  loginUrl?: string;
  authenticated: boolean;
  name?: string;
  /** Hide the API key field on the sign-in screen (the server still accepts keys). */
  ssoOnly?: boolean;
  /** Plain-text notice for the sign-in screen. */
  notice?: string;
};

/** Whether SSO is configured and whether this browser already has a session. Never throws. */
export async function ssoSession(): Promise<SsoSession> {
  try {
    const res = await fetch('/api/v1/auth/sso/session', { headers: { Accept: 'application/json' }, credentials: 'same-origin' });
    if (!res.ok || !(res.headers.get('content-type') || '').includes('application/json')) return { enabled: false, authenticated: false };
    const b = (await res.json()) as SsoSession & { csrfToken?: string };
    ssoOn = !!b.enabled;
    csrfToken = b.authenticated && b.csrfToken ? b.csrfToken : '';
    return { enabled: !!b.enabled, providerName: b.providerName, loginUrl: b.loginUrl, authenticated: !!b.authenticated, name: b.name, ssoOnly: !!b.ssoOnly, notice: b.notice || undefined };
  } catch {
    return { enabled: false, authenticated: false };
  }
}

/** Leave for the identity provider. The page in the URL hash survives the round trip via session storage. */
export function startSso(loginUrl = '/api/v1/auth/sso/login') {
  try {
    storage()?.setItem(SSO_RETURN_KEY, window.location.hash);
  } catch {
    /* storage unavailable: sign-in still works, the page is just not restored */
  }
  window.location.assign(loginUrl + '?return=' + encodeURIComponent('/'));
}

/** Put back the page that was open before the redirect to the identity provider. */
export function restoreSsoReturn() {
  const s = storage();
  const h = s?.getItem(SSO_RETURN_KEY);
  if (h === null || h === undefined) return;
  s?.removeItem(SSO_RETURN_KEY);
  if (h && !window.location.hash) window.location.hash = h;
}

/**
 * End the cookie session (a no-op when there is none). Resolves to the identity provider's logout URL when
 * krytond asks the browser to end the provider session too (KRYTON_OIDC_IDP_LOGOUT); the caller navigates there.
 */
export async function ssoSignOut(): Promise<string | undefined> {
  csrfToken = '';
  if (!ssoOn) await ssoSession(); // learn whether SSO exists at all (a key user may also hold a cookie)
  csrfToken = '';
  if (!ssoOn) return undefined;
  try {
    const res = await fetch('/api/v1/auth/sso/logout', { method: 'POST', credentials: 'same-origin' });
    if (res.status === 200 && (res.headers.get('content-type') || '').includes('application/json')) {
      const url = ((await res.json()) as { redirectUrl?: string }).redirectUrl;
      if (url && /^https?:\/\//i.test(url)) return url;
    }
  } catch {
    /* the cookie expires on its own */
  }
  return undefined;
}

/** Lab hosts can hand out a token without a prompt (KRYTON_LAB_AUTO_AUTH). */
export async function ensureAuth(): Promise<boolean> {
  if (token()) return true;
  if (storage()?.getItem(SIGNED_OUT_KEY) === '1') return false;
  try {
    const res = await fetch('/api/v1/lab/bootstrap', { headers: { Accept: 'application/json' } });
    if (!res.ok) return false;
    const b = (await res.json()) as { autoAuth?: boolean; token?: string };
    if (b.autoAuth && b.token) {
      storage()?.setItem(TOKEN_KEY, b.token);
      return true;
    }
  } catch {
    /* lab bootstrap is optional */
  }
  return false;
}

/**
 * True when krytond runs with KRYTON_AUTH_MODE=disabled and answers without a key.
 * The public discovery document names the auth mode, which avoids probing a protected endpoint
 * (that logged a 401 console error on every page load before sign-in).
 */
export async function openAccess(): Promise<boolean> {
  if (storage()?.getItem(SIGNED_OUT_KEY) === '1') return false;
  try {
    const disc = await fetch('/api/v1', { headers: { Accept: 'application/json' } });
    if (!disc.ok || !(disc.headers.get('content-type') || '').includes('application/json')) return false;
    const mode = ((await disc.json()) as { auth?: { mode?: string } })?.auth?.mode;
    // A key is required, so there is nothing to probe. Other modes (disabled, proxy) may answer without one.
    if (mode === 'apikey') return false;
    const res = await fetch('/api/v1/me', { headers: { Accept: 'application/json' } });
    return res.ok && (res.headers.get('content-type') || '').includes('application/json');
  } catch {
    return false;
  }
}

export const UNREACHABLE = 'Cannot reach Kryton. Check your network connection and try again.';

export function errorMessage(status: number, body: unknown): ApiError {
  const err = (body as { error?: { message?: string; hint?: string; code?: string; requestId?: string } } | null)?.error || {};
  const msg = err.message || `Request failed (${status})`;
  const e = new ApiError(msg + (err.hint ? ` — ${err.hint}` : ''), status);
  e.code = err.code;
  e.hint = err.hint;
  e.requestId = err.requestId;
  return e;
}

export async function api<T = unknown>(path: string, opts: RequestInit = {}): Promise<T> {
  const run = () => {
    const headers = new Headers(opts.headers || {});
    headers.set('Accept', 'application/json');
    if (opts.body) headers.set('Content-Type', 'application/json');
    const t = token();
    if (t) headers.set('Authorization', 'Bearer ' + t);
    else if (csrfToken) headers.set(CSRF_HEADER, csrfToken);
    return fetch(path, { ...opts, headers });
  };
  let res: Response;
  try {
    res = await run();
  } catch (e) {
    if ((e as Error)?.name === 'AbortError') throw e;
    throw new ApiError(UNREACHABLE, 0);
  }
  if (res.status === 401) {
    if (await ensureAuth()) res = await run();
    if (res.status === 401) {
      onUnauthorized();
      throw new ApiError(AUTH_REQUIRED, 401);
    }
  }
  if (res.status === 204) return null as T;
  let body: unknown = null;
  try {
    body = await res.json();
  } catch {
    /* empty or non-JSON body */
  }
  if (!res.ok) throw errorMessage(res.status, body);
  return body as T;
}

/** Authenticated fetch for non-JSON bodies (logs, downloads, uploads). Throws an ApiError on non-2xx. */
export async function apiFetch(path: string, opts: RequestInit = {}): Promise<Response> {
  const headers = new Headers(opts.headers || {});
  const t = token();
  if (t) headers.set('Authorization', 'Bearer ' + t);
  else if (csrfToken) headers.set(CSRF_HEADER, csrfToken);
  const res = await fetch(path, { ...opts, headers });
  if (res.status === 401) {
    onUnauthorized();
    throw new ApiError(AUTH_REQUIRED, 401);
  }
  if (!res.ok) {
    let body: unknown = null;
    try {
      body = await res.json();
    } catch {
      /* non-JSON error body */
    }
    throw errorMessage(res.status, body);
  }
  return res;
}

/** Endpoints that return a useful JSON report even on non-2xx (tests, doctor). */
export async function apiReport<T = unknown>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: authHeaders(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  return (await res.json()) as T;
}

export const q = encodeURIComponent;
