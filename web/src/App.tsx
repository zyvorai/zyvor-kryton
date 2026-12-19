// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useCallback, useEffect, useRef, useState } from 'react';
import { AUTH_REQUIRED, clearToken, ensureAuth, openAccess, restoreSsoReturn, setUnauthorizedHandler, ssoSession, ssoSignOut, token } from './api';
import { AppProvider, PAGES, useApp, type Page } from './state';
import { shortcutFor } from './lib/shortcuts';
import { CommandPalette, ShortcutHelp } from './components/CommandPalette';
import Nav from './components/Nav';
import Toasts from './components/Toasts';
import ConfirmDialog from './components/ConfirmDialog';
import Login from './pages/Login';
import Overview from './pages/Overview';
import Machines from './pages/Machines';
import Fleet from './pages/Fleet';
import Images from './pages/Images';
import Jobs from './pages/Jobs';
import Activity from './pages/Activity';
import SettingsPage from './pages/Settings';
import CreateMachine from './pages/CreateMachine';
import MachineDetail from './pages/MachineDetail';
import { currentTheme, applyTheme, type Theme } from './theme';
import { Component, type ErrorInfo, type ReactNode } from 'react';
import { ConnectingMark, StatusPage } from './components/art';
import { unknownRoute } from './lib/viz';

type Gate = 'checking' | 'login' | 'app';

const EXPIRED = 'Your session expired or the key was revoked. Sign in again to pick up where you left off.';

const PAGE_TITLES: Record<Page, string> = {
  overview: 'Overview',
  machines: 'Machines',
  fleet: 'Fleet',
  images: 'Images',
  jobs: 'Jobs',
  activity: 'Activity',
  settings: 'Settings',
};

export default function App() {
  const [gate, setGate] = useState<Gate>('checking');
  const [loginError, setLoginError] = useState('');
  const [ssoError, setSsoError] = useState('');
  const [session, setSession] = useState(0);
  const [theme, setTheme] = useState<Theme>(currentTheme);
  const gateRef = useRef<Gate>('checking');
  gateRef.current = gate;

  const toLogin = useCallback((msg = '') => {
    setLoginError(msg);
    setSsoError('');
    setGate('login');
  }, []);

  useEffect(() => {
    // A 401 while signed in means the key expired or was revoked; the page stays in the URL hash, so signing in resumes it.
    // Several requests fail together; only the first one picks the message.
    setUnauthorizedHandler(() => {
      if (gateRef.current === 'login') return;
      toLogin(gateRef.current === 'app' ? EXPIRED : 'That API key was not accepted.');
    });
    (async () => {
      // krytond sends the browser back to /?sso_error=<code> when single sign-on fails.
      const params = new URLSearchParams(window.location.search);
      const code = params.get('sso_error');
      if (params.has('sso_error')) {
        params.delete('sso_error');
        const qs = params.toString();
        window.history.replaceState(null, '', window.location.pathname + (qs ? `?${qs}` : '') + window.location.hash);
      }
      restoreSsoReturn();
      if (code) {
        setSsoError(code);
        setGate('login');
        return;
      }
      if ((await ensureAuth()) && token()) setGate('app');
      else if ((await ssoSession()).authenticated) setGate('app');
      else setGate((await openAccess()) ? 'app' : 'login');
    })();
  }, [toLogin]);

  useEffect(() => {
    if (gate !== 'app') document.title = `Sign in · Kryton · ${window.location.hostname || 'localhost'}`;
  }, [gate]);

  const toggleTheme = () => {
    const next: Theme = theme === 'dark' ? 'light' : 'dark';
    applyTheme(next);
    setTheme(next);
  };

  const signOut = async () => {
    clearToken();
    const idpLogout = await ssoSignOut();
    if (idpLogout) {
      window.location.assign(idpLogout); // the provider sends the browser back to the console root
      return;
    }
    setSession((s) => s + 1);
    toLogin('');
  };

  if (gate === 'checking')
    return (
      <div className="boot-splash">
        <ConnectingMark />
      </div>
    );
  if (gate === 'login')
    return (
      <Login
        initialError={loginError}
        ssoError={ssoError}
        onLogin={() => {
          setLoginError('');
          setSession((s) => s + 1);
          setGate('app');
        }}
      />
    );
  return (
    <AppProvider
      key={session}
      onFatal={(msg) => {
        if (msg === AUTH_REQUIRED) toLogin(EXPIRED);
        else toLogin(msg);
      }}
    >
      <ErrorBoundary>
        <Shell theme={theme} onToggleTheme={toggleTheme} onSignOut={signOut} />
      </ErrorBoundary>
    </AppProvider>
  );
}

/** Catches a render crash so the operator sees a page with a way out instead of a blank screen. */
export class ErrorBoundary extends Component<{ children: ReactNode }, { error: Error | null }> {
  state: { error: Error | null } = { error: null };
  static getDerivedStateFromError(error: Error) {
    return { error };
  }
  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('console render error', error, info.componentStack);
  }
  render() {
    if (!this.state.error) return this.props.children;
    return (
      <main id="main" tabIndex={-1}>
        <StatusPage
          kind="error"
          title="Something went wrong in the console."
          actions={
            <button type="button" className="primary" onClick={() => window.location.reload()}>
              Reload
            </button>
          }
        >
          The page hit an unexpected error. Your machines are not affected. Reloading usually clears it; if it keeps happening, the browser console has the details.
        </StatusPage>
      </main>
    );
  }
}

function useRouteMiss(): string {
  const [miss, setMiss] = useState(() => unknownRoute(window.location.hash, PAGES));
  useEffect(() => {
    const on = () => setMiss(unknownRoute(window.location.hash, PAGES));
    window.addEventListener('hashchange', on);
    return () => window.removeEventListener('hashchange', on);
  }, []);
  return miss;
}

function Shell({ theme, onToggleTheme, onSignOut }: { theme: Theme; onToggleTheme: () => void; onSignOut: () => void }) {
  const app = useApp();
  const main = useRef<HTMLElement | null>(null);
  const first = useRef(true);
  const [overlay, setOverlay] = useState<'palette' | 'help' | null>(null);
  const missing = useRouteMiss();

  // Each page has its own tab title, and moving between pages moves focus to the new content
  // (so keyboard and screen-reader users are not left on the nav button they just pressed).
  useEffect(() => {
    document.title = `${missing ? 'Not found' : PAGE_TITLES[app.page]} · Kryton · Zyvor`;
    if (first.current) {
      first.current = false;
      return;
    }
    main.current?.focus({ preventScroll: true });
  }, [app.page, missing]);

  // Keyboard shortcuts: / search, n new machine, g then o m f i j a s to jump.
  const { go, openCreate, canOperate, ready, createFor, detailId, confirmReq } = app;
  useEffect(() => {
    let pending = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const onKey = (e: KeyboardEvent) => {
      if (!ready || createFor || detailId || confirmReq) return;
      const t = e.target as HTMLElement | null;
      if ((e.metaKey || e.ctrlKey) && !e.altKey && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setOverlay((o) => (o === 'palette' ? null : 'palette'));
        return;
      }
      if (e.key === '?' && !e.ctrlKey && !e.metaKey && !['input', 'textarea', 'select'].includes((t?.tagName || '').toLowerCase()) && !t?.isContentEditable) {
        e.preventDefault();
        setOverlay('help');
        return;
      }
      const act = shortcutFor(
        { key: e.key, ctrlKey: e.ctrlKey, metaKey: e.metaKey, altKey: e.altKey, targetTag: t?.tagName, editable: !!t?.isContentEditable },
        pending,
      );
      pending = false;
      clearTimeout(timer);
      if (!act) return;
      if (act.kind === 'pending-go') {
        pending = true;
        timer = setTimeout(() => (pending = false), 1500);
      } else if (act.kind === 'go') go(act.page);
      else if (act.kind === 'create') {
        if (canOperate) {
          e.preventDefault();
          openCreate();
        }
      } else if (act.kind === 'search') {
        const box = document.querySelector<HTMLInputElement>('input[name="search"]');
        if (box) {
          e.preventDefault();
          box.focus();
        }
      }
    };
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('keydown', onKey);
      clearTimeout(timer);
    };
  }, [ready, createFor, detailId, confirmReq, canOperate, go, openCreate]);

  return (
    <>
      <a className="skip-link" href="#main" onClick={(e) => { e.preventDefault(); main.current?.focus(); }}>
        Skip to content
      </a>
      <Nav theme={theme} onToggleTheme={onToggleTheme} onSignOut={onSignOut} lost={!!missing} />
      <main id="main" tabIndex={-1} ref={main}>
        {!app.ready ? (
          <PageSkeleton />
        ) : missing ? (
          <StatusPage
            kind="lost"
            title="That page does not exist."
            actions={
              <button type="button" className="primary" onClick={() => app.go('overview')}>
                Back to Overview
              </button>
            }
          >
            Nothing lives at <code>#/{missing}</code>. Use the navigation above, or press <kbd>g</kbd> then <kbd>o</kbd> for Overview.
          </StatusPage>
        ) : (
          <>
            {app.page === 'overview' && <Overview />}
            {app.page === 'machines' && <Machines />}
            {app.page === 'fleet' && <Fleet />}
            {app.page === 'images' && <Images />}
            {app.page === 'jobs' && <Jobs />}
            {app.page === 'activity' && <Activity />}
            {app.page === 'settings' && <SettingsPage onSignOut={onSignOut} />}
          </>
        )}
      </main>
      <footer className="site-footer">
        Kryton by{' '}
        <a href="https://zyvor.dev" target="_blank" rel="noopener noreferrer">
          Zyvor
        </a>{' '}
        · Zyvor Production Licence v2.0 ·{' '}
        <button type="button" className="footer-link" onClick={() => setOverlay('help')}>
          Keyboard shortcuts
        </button>
      </footer>
      {app.createFor && <CreateMachine />}
      {app.detailId && <MachineDetail />}
      {overlay === 'palette' && !app.createFor && !app.detailId && <CommandPalette onClose={() => setOverlay(null)} onToggleTheme={onToggleTheme} />}
      {overlay === 'help' && <ShortcutHelp onClose={() => setOverlay(null)} />}
      <ConfirmDialog />
      <Toasts />
    </>
  );
}

function PageSkeleton() {
  return (
    <div className="page-skeleton" aria-busy="true" aria-label="Loading Kryton">
      <div className="skeleton skeleton-eyebrow" />
      <div className="skeleton skeleton-title" />
      <div className="skeleton skeleton-lede" />
      <div className="skeleton skeleton-band" />
      <div className="skeleton skeleton-card" />
    </div>
  );
}
