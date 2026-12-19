// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Original, dependency-free illustrations for the console. Everything is inline SVG painted with the theme's
// CSS variables (see styles/graphics.css), so it follows light and dark and needs no image requests.

import type { ReactNode } from 'react';
import { fmtMemory } from '../lib/format';
import { ringFractions, sparkPoints, statusCounts, STATUS_GROUPS, osKey, type Allocation, type OsKey, type StepState } from '../lib/viz';

export type ArtKind = 'machines' | 'jobs' | 'images' | 'activity' | 'keys' | 'offline' | 'lost' | 'error';

const HEX = '80,6 126,33 126,87 80,114 34,87 34,33';

function Backdrop() {
  return <polygon className="art-hex" points={HEX} />;
}

const SCENES: Record<ArtKind, ReactNode> = {
  machines: (
    <>
      <rect className="art-card" x="54" y="36" width="52" height="34" rx="5" />
      <path className="art-line" d="M70 82h20M80 70v12" />
      <circle className="art-dot" cx="64" cy="53" r="2.2" />
      <path className="art-line" d="M74 53h24" />
      <circle className="art-badge" cx="112" cy="36" r="12" />
      <path className="art-plus" d="M112 30v12M106 36h12" />
    </>
  ),
  jobs: (
    <>
      <path className="art-line" d="M52 56h56" />
      <circle className="art-badge" cx="52" cy="56" r="9" />
      <path className="art-check" d="m48 56 3 3 6-6" />
      <circle className="art-card" cx="80" cy="56" r="9" strokeDasharray="3 3" />
      <circle className="art-card" cx="108" cy="56" r="9" />
      <rect className="art-card" x="48" y="78" width="64" height="8" rx="4" />
      <rect className="art-bar" x="48" y="78" width="26" height="8" rx="4" />
    </>
  ),
  images: (
    <>
      {[0, 1, 2].map((c) =>
        [0, 1].map((r) => (
          <g key={`${c}${r}`}>
            <rect className="art-card" x={48 + c * 22} y={36 + r * 22} width="18" height="18" rx="4" />
            <circle className="art-dot" cx={57 + c * 22} cy={45 + r * 22} r="3" />
          </g>
        )),
      )}
      <circle className="art-lens" cx="98" cy="80" r="13" />
      <path className="art-plus" d="m107.5 89.5 9 9" />
    </>
  ),
  activity: (
    <>
      <path className="art-line" d="M42 70h76" strokeDasharray="2 5" />
      <path className="art-pulse" d="M42 60h22l7-16 9 30 8-14h30" />
      <circle className="art-badge" cx="118" cy="60" r="4" />
    </>
  ),
  keys: (
    <>
      <circle className="art-card" cx="64" cy="58" r="14" />
      <circle className="art-dot" cx="64" cy="58" r="4.5" />
      <path className="art-pulse" d="M78 58h34M100 58v10M110 58v7" />
      <rect className="art-card" x="52" y="82" width="56" height="12" rx="6" />
      <path className="art-line" d="M62 88h10" />
    </>
  ),
  offline: (
    <>
      <path className="art-line" d="M50 60h14M96 60h14" />
      <rect className="art-card" x="62" y="48" width="16" height="24" rx="4" />
      <path className="art-line" d="M70 40v8" />
      <path className="art-line" d="M66 40v8M74 40v8" />
      <rect className="art-card" x="90" y="48" width="14" height="24" rx="4" />
      <path className="art-pulse" d="m80 50 4 7-6 6 5 8" />
      <circle className="art-badge" cx="112" cy="40" r="10" />
      <path className="art-plus" d="M112 35v6M112 45h.01" />
    </>
  ),
  lost: (
    <>
      <text className="art-big" x="80" y="68" textAnchor="middle">
        404
      </text>
      <path className="art-line" d="M56 82h48" strokeDasharray="2 5" />
      <circle className="art-badge" cx="116" cy="34" r="7" />
    </>
  ),
  error: (
    <>
      <path className="art-card" d="M80 34 112 88H48z" strokeLinejoin="round" />
      <path className="art-plus" d="M80 52v18M80 78h.01" />
      <circle className="art-badge" cx="116" cy="32" r="6" />
    </>
  ),
};

/** Decorative: the heading beside it carries the meaning. */
export function EmptyArt({ kind, size = 'md' }: { kind: ArtKind; size?: 'sm' | 'md' }) {
  return (
    <svg className={`art art-${size}`} viewBox="0 0 160 120" aria-hidden="true" focusable="false" data-art={kind}>
      <Backdrop />
      {SCENES[kind]}
    </svg>
  );
}

// —— Operating system glyphs: neutral monograms, one shape and tint per family, never a vendor logo. ——

type Glyph = { shape: 'squircle' | 'circle' | 'diamond' | 'octagon' | 'shield' | 'drop' | 'quad' | 'small'; mark: string; tint: string; name: string };

const GLYPHS: Record<OsKey, Glyph> = {
  win10: { shape: 'squircle', mark: '10', tint: '#0a6b99', name: 'Windows 10' },
  win11: { shape: 'squircle', mark: '11', tint: '#4f46e5', name: 'Windows 11' },
  winserver: { shape: 'squircle', mark: 'S', tint: '#475569', name: 'Windows Server' },
  windows: { shape: 'squircle', mark: 'W', tint: '#0a6b99', name: 'Windows' },
  tiny: { shape: 'small', mark: 'T', tint: '#0f766e', name: 'Tiny11' },
  ubuntu: { shape: 'circle', mark: 'U', tint: '#c2410c', name: 'Ubuntu' },
  debian: { shape: 'diamond', mark: 'D', tint: '#b42318', name: 'Debian' },
  alma: { shape: 'octagon', mark: 'A', tint: '#0e7490', name: 'AlmaLinux' },
  rocky: { shape: 'shield', mark: 'R', tint: '#1e7b34', name: 'Rocky Linux' },
  fedora: { shape: 'drop', mark: 'F', tint: '#2563eb', name: 'Fedora' },
  centos: { shape: 'quad', mark: 'C', tint: '#7e3fb0', name: 'CentOS Stream' },
  linux: { shape: 'circle', mark: 'L', tint: '#475569', name: 'Linux' },
};

function GlyphShape({ shape, tint }: { shape: Glyph['shape']; tint: string }) {
  switch (shape) {
    case 'circle':
      return <circle cx="16" cy="16" r="14" fill={tint} />;
    case 'diamond':
      return <path d="M16 3 29 16 16 29 3 16z" fill={tint} stroke={tint} strokeWidth="3" strokeLinejoin="round" />;
    case 'octagon':
      return <path d="M10 2h12l8 8v12l-8 8H10l-8-8V10z" fill={tint} />;
    case 'shield':
      return <path d="M16 2 29 7v9c0 7-5 12-13 14C8 28 3 23 3 16V7z" fill={tint} />;
    case 'drop':
      return <path d="M16 2c8 8 12 13 12 18a12 12 0 0 1-24 0c0-5 4-10 12-18z" fill={tint} />;
    case 'quad':
      return (
        <>
          <rect x="2" y="2" width="28" height="28" rx="8" fill={tint} />
          <path d="M16 2v28M2 16h28" stroke="#fff" strokeOpacity=".28" strokeWidth="1.5" />
        </>
      );
    case 'small':
      return <rect x="5" y="5" width="22" height="22" rx="7" fill={tint} />;
    default:
      return <rect x="2" y="2" width="28" height="28" rx="8" fill={tint} />;
  }
}

/** A small tile for an image or machine: `id` is the catalog id (windows-11-pro, ubuntu-24.04, ...). Decorative unless `label` is set. */
export function OsGlyph({ id, family, size = 24, label }: { id?: string; family?: string; size?: number; label?: boolean }) {
  const key = osKey(id, family);
  const g = GLYPHS[key];
  const win = key === 'win10' || key === 'win11' || key === 'windows';
  return (
    <svg
      className="os-glyph"
      width={size}
      height={size}
      viewBox="0 0 32 32"
      role={label ? 'img' : undefined}
      aria-label={label ? g.name : undefined}
      aria-hidden={label ? undefined : true}
      focusable="false"
      data-os={key}
    >
      <GlyphShape shape={g.shape} tint={g.tint} />
      {win && <path d="M16 2v5M16 25v5M2 16h5M25 16h5" stroke="#fff" strokeOpacity=".35" strokeWidth="1.5" />}
      {key === 'winserver' && <path d="M8 8h16M8 24h16" stroke="#fff" strokeOpacity=".5" strokeWidth="1.8" strokeLinecap="round" />}
      <text x="16" y={g.mark.length > 1 ? 20.5 : 21} textAnchor="middle" fontSize={g.mark.length > 1 ? 12 : 14} fontWeight="700" fill="#fff" fontFamily="inherit">
        {g.mark}
      </text>
    </svg>
  );
}

export function osName(id?: string, family?: string): string {
  return GLYPHS[osKey(id, family)].name;
}

// —— Capacity ring ——

export function CapacityRing({
  label,
  alloc,
  limit = 0,
  format = (n: number) => String(n),
}: {
  label: string;
  alloc: Allocation;
  limit?: number;
  format?: (n: number) => string;
}) {
  const quota = limit > 0;
  // Without a quota there is nothing to measure against, so draw only the empty track: a filled arc would read as 100% used.
  const f = quota ? ringFractions(alloc, limit) : { running: 0, idle: 0, over: false };
  const r = 38;
  const c = 2 * Math.PI * r;
  const idleStart = f.running * c;
  const summary = `${label}: ${format(alloc.running)} running, ${format(alloc.total)} allocated${quota ? ` of a ${format(limit)} limit` : ', no quota set'}${f.over ? ' (over the limit)' : ''}`;
  return (
    <figure className={`ring${quota ? '' : ' no-quota'}`} role="img" aria-label={summary}>
      <svg viewBox="0 0 100 100" aria-hidden="true" focusable="false">
        <circle className="ring-track" cx="50" cy="50" r={r} />
        {f.idle > 0 && (
          <circle className="ring-idle" cx="50" cy="50" r={r} strokeDasharray={`${f.idle * c} ${c}`} strokeDashoffset={-idleStart} transform="rotate(-90 50 50)" />
        )}
        {f.running > 0 && (
          <circle className={`ring-run${f.over ? ' over' : ''}`} cx="50" cy="50" r={r} strokeDasharray={`${f.running * c} ${c}`} transform="rotate(-90 50 50)" />
        )}
        <text className="ring-num" x="50" y="53" textAnchor="middle">
          {format(alloc.total)}
        </text>
        <text className="ring-sub" x="50" y="67" textAnchor="middle">
          {quota ? `of ${format(limit)}` : 'no quota set'}
        </text>
      </svg>
      <figcaption>
        <strong>{label}</strong>
        <span>
          {format(alloc.running)} running{f.over ? ' · over limit' : ''}
        </span>
      </figcaption>
    </figure>
  );
}

export const fmtCpu = (n: number) => String(n);
export const fmtMem = (mib: number) => fmtMemory(mib);

// —— Machine status strip ——

export function StatusStrip({ machines }: { machines: { state: string }[] }) {
  const counts = statusCounts(machines);
  const total = machines.length;
  const parts = STATUS_GROUPS.filter((g) => counts[g.key] > 0);
  const summary = total ? parts.map((g) => `${counts[g.key]} ${g.label.toLowerCase()}`).join(', ') : 'No machines';
  return (
    <div className="strip">
      <div className="strip-bar" role="img" aria-label={`Machine status: ${summary}`}>
        {total === 0 && <span className="strip-seg none" style={{ flexGrow: 1 }} />}
        {parts.map((g) => (
          <span key={g.key} className={`strip-seg ${g.key}`} style={{ flexGrow: counts[g.key] }} title={`${counts[g.key]} ${g.label.toLowerCase()}`} />
        ))}
      </div>
      <ul className="strip-legend">
        {STATUS_GROUPS.filter((g) => g.key !== 'other' || counts.other > 0).map((g) => (
          <li key={g.key}>
            <i className={`strip-key ${g.key}`} aria-hidden="true" />
            <span>{g.label}</span>
            <b>{counts[g.key]}</b>
          </li>
        ))}
      </ul>
    </div>
  );
}

// —— Sparkline ——

export function Sparkline({ values, label, width = 240, height = 48 }: { values: number[]; label: string; width?: number; height?: number }) {
  const pts = sparkPoints(values, width, height);
  const line = pts.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ');
  const area = pts.length ? `M${pts[0][0].toFixed(1)},${height} L${line.replace(/ /g, ' L')} L${pts[pts.length - 1][0].toFixed(1)},${height}Z` : '';
  const last = pts[pts.length - 1];
  return (
    <svg className="spark" viewBox={`0 0 ${width} ${height}`} role="img" aria-label={label} preserveAspectRatio="xMidYMid meet">
      <path className="spark-base" d={`M3 ${height - 3}H${width - 3}`} />
      {area && <path className="spark-area" d={area} />}
      {line && <polyline className="spark-line" points={line} />}
      {last && <circle className="spark-dot" cx={last[0]} cy={last[1]} r="3" />}
    </svg>
  );
}

// —— Install stepper (Windows first install on Jobs) ——

export type StepperStep = { label: string; state: StepState; hint?: string };

export function InstallStepper({ steps }: { steps: StepperStep[] }) {
  const doneCount = steps.filter((s) => s.state === 'done').length;
  const active = steps.find((s) => s.state === 'active');
  const summary = `${doneCount} of ${steps.length} steps done${active ? `, now: ${active.label}` : ''}`;
  return (
    <ol className="stepper" aria-label={`Install progress. ${summary}`}>
      {steps.map((s, i) => (
        <li key={`${i}-${s.label}`} className={`step ${s.state}`} aria-current={s.state === 'active' ? 'step' : undefined}>
          <span className="step-node" aria-hidden="true">
            {s.state === 'done' ? (
              <svg viewBox="0 0 16 16" focusable="false">
                <path d="m4 8.5 2.8 2.8L12 5.5" />
              </svg>
            ) : s.state === 'failed' ? (
              <svg viewBox="0 0 16 16" focusable="false">
                <path d="m5 5 6 6M11 5l-6 6" />
              </svg>
            ) : (
              <b>{i + 1}</b>
            )}
          </span>
          <span className="step-text">
            <span className="step-label">{s.label}</span>
            <span className="step-state">
              {s.state === 'done' ? 'done' : s.state === 'active' ? 'in progress' : s.state === 'failed' ? 'failed' : 'waiting'}
              {s.hint && s.state !== 'done' ? ` · ${s.hint}` : ''}
            </span>
          </span>
        </li>
      ))}
    </ol>
  );
}

// —— Connecting animation and the 404 / error page ——

export function ConnectingMark({ label = 'Connecting to Kryton' }: { label?: string }) {
  return (
    <div className="connecting" role="status" aria-live="polite" aria-busy="true">
      <svg viewBox="0 0 64 64" width="72" height="72" aria-hidden="true" focusable="false">
        <path className="conn-hex-track" d="M32 5 56 18.5v27L32 59 8 45.5v-27z" />
        <path className="conn-hex" d="M32 5 56 18.5v27L32 59 8 45.5v-27z" pathLength="100" />
        <path className="conn-k" d="M22 20v24M44 20 31 32l13 12" />
      </svg>
      <p>{label}</p>
    </div>
  );
}

export function StatusPage({
  kind,
  title,
  children,
  actions,
}: {
  kind: 'lost' | 'error';
  title: string;
  children?: ReactNode;
  actions?: ReactNode;
}) {
  return (
    <div className={`page status-page status-${kind}`}>
      <EmptyArt kind={kind} />
      <h1>{title}</h1>
      {children && <p>{children}</p>}
      {actions && <div className="status-actions">{actions}</div>}
    </div>
  );
}
