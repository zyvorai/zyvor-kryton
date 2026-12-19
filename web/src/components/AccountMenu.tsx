// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useId, useRef, useState } from 'react';
import { useApp } from '../state';
import { fmtDateTime, methodLabel, until } from '../lib/format';
import Icon from './Icon';

/** Who am I: identity, role, how this browser signed in, when the session ends, and sign-out. */
export default function AccountMenu({ onSignOut }: { onSignOut: () => void }) {
  const app = useApp();
  const me = app.me;
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement | null>(null);
  const button = useRef<HTMLButtonElement | null>(null);
  const panelId = useId();

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false);
        button.current?.focus();
      }
    };
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  const grants = Object.entries(me?.grants || {});
  const projects = (me?.projects || []).join(', ');
  const label = me?.name ? `Account: ${me.name}` : 'Account';
  return (
    <div
      className="account"
      ref={box}
      onBlur={(e) => {
        // relatedTarget is null when focus goes nowhere (Safari does not focus buttons on click), which must not
        // close the menu before the click lands; Escape, an outside mousedown and Tab out of the menu still close it.
        const to = e.relatedTarget as Node | null;
        if (open && to && !box.current?.contains(to)) setOpen(false);
      }}
    >
      <button type="button" ref={button} className="theme-toggle" aria-label={label} title={label} aria-expanded={open} aria-controls={open ? panelId : undefined} onClick={() => setOpen((o) => !o)}>
        <Icon name="user" />
      </button>
      {open && (
        <div className="account-panel" id={panelId} role="group" aria-label="Account">
          <p className="account-name">{me?.name || 'Unknown'}</p>
          <dl className="account-facts">
            <div>
              <dt>Role</dt>
              <dd>{me?.role || (grants.length ? 'per project' : '—')}</dd>
            </div>
            {projects && (
              <div>
                <dt>Projects</dt>
                <dd>{projects}</dd>
              </div>
            )}
            {grants.map(([p, r]) => (
              <div key={p}>
                <dt>{p}</dt>
                <dd>{r}</dd>
              </div>
            ))}
            <div>
              <dt>Signed in with</dt>
              <dd>{methodLabel(me?.method)}</dd>
            </div>
            {me?.expiresAt && (
              <div>
                <dt>Session</dt>
                <dd title={fmtDateTime(me.expiresAt)}>
                  {until(me.expiresAt) === 'ended' ? 'ended' : `ends in ${until(me.expiresAt)}`}
                  <span className="account-sub">{fmtDateTime(me.expiresAt)}</span>
                </dd>
              </div>
            )}
          </dl>
          <button type="button" className="btn-secondary account-signout" onClick={() => {
              setOpen(false);
              onSignOut();
            }}
          >
            <Icon name="logout" size={14} />
            <span>Sign out</span>
          </button>
        </div>
      )}
    </div>
  );
}
