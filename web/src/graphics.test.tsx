// @vitest-environment jsdom
// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// The console's inline graphics: the pure helpers behind them, and the accessibility contract of each component
// (decorative art is hidden from assistive tech, meaningful charts carry a text alternative).

import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ErrorBoundary } from './App';
import { CapacityRing, ConnectingMark, EmptyArt, InstallStepper, OsGlyph, Sparkline, StatusPage, StatusStrip, osName } from './components/art';
import { ListEmpty } from './components/kit';
import { ICON_PATHS } from './components/iconPaths';
import Icon from './components/Icon';
import {
  allocation,
  eventsPerHour,
  isInstallJob,
  osKey,
  ringFractions,
  sparkPoints,
  statusCounts,
  statusGroup,
  stepHint,
  unknownRoute,
} from './lib/viz';

afterEach(cleanup);

const m = (state: string, cpu = 2, memoryMiB = 4096) => ({ state, spec: { name: 'x', image: 'i', compute: { cpu, memoryMiB }, disk: { sizeGiB: 10 } } });

describe('viz helpers', () => {
  it('groups machine states', () => {
    expect(statusGroup('running')).toBe('running');
    expect(statusGroup('provisioning')).toBe('transition');
    expect(statusGroup('failed')).toBe('attention');
    expect(statusGroup('paused')).toBe('other');
    expect(statusCounts([m('running'), m('running'), m('stopped'), m('failed')])).toEqual({ running: 2, stopped: 1, transition: 0, attention: 1, other: 0 });
  });

  it('sums allocation and splits running from the rest', () => {
    const a = allocation([m('running', 4, 8192), m('stopped', 2, 4096), m('running', 2, 2048)]);
    expect(a.cpu).toEqual({ running: 6, total: 8 });
    expect(a.memoryMiB).toEqual({ running: 10240, total: 14336 });
  });

  it('draws ring arcs against the limit, or against the total without one', () => {
    expect(ringFractions({ running: 2, total: 4 }, 8)).toEqual({ running: 0.25, idle: 0.25, over: false });
    expect(ringFractions({ running: 2, total: 4 })).toEqual({ running: 0.5, idle: 0.5, over: false });
    expect(ringFractions({ running: 0, total: 0 })).toEqual({ running: 0, idle: 0, over: false });
    const over = ringFractions({ running: 6, total: 12 }, 8);
    expect(over.over).toBe(true);
    expect(over.running + over.idle).toBeLessThanOrEqual(1);
  });

  it('buckets events per hour, oldest first, ignoring bad and future times', () => {
    const now = Date.parse('2026-06-01T12:30:00Z');
    const at = (iso: string) => ({ time: iso });
    const v = eventsPerHour([at('2026-06-01T12:10:00Z'), at('2026-06-01T12:05:00Z'), at('2026-06-01T10:59:00Z'), at('2026-05-30T00:00:00Z'), at('nope'), { time: undefined }, at('2026-06-01T13:00:00Z')], now, 24);
    expect(v).toHaveLength(24);
    expect(v[23]).toBe(2);
    expect(v[22]).toBe(1);
    expect(v.reduce((a, b) => a + b, 0)).toBe(3);
  });

  it('keeps sparkline points inside the box', () => {
    const pts = sparkPoints([0, 5, 10], 100, 40);
    expect(pts).toHaveLength(3);
    for (const [x, y] of pts) {
      expect(x).toBeGreaterThanOrEqual(0);
      expect(x).toBeLessThanOrEqual(100);
      expect(y).toBeGreaterThanOrEqual(0);
      expect(y).toBeLessThanOrEqual(40);
    }
    expect(sparkPoints([0, 0, 0], 100, 40).every(([, y]) => y === 37)).toBe(true);
    expect(sparkPoints([], 100, 40)).toEqual([]);
  });

  it('maps catalog ids to OS glyph keys', () => {
    expect(osKey('windows-11-pro')).toBe('win11');
    expect(osKey('windows-10-ltsc')).toBe('win10');
    expect(osKey('windows-server-2022')).toBe('winserver');
    expect(osKey('windows-tiny11-core')).toBe('tiny');
    expect(osKey('ubuntu-24.04')).toBe('ubuntu');
    expect(osKey('almalinux-9')).toBe('alma');
    expect(osKey('rocky-10')).toBe('rocky');
    expect(osKey('centos-stream-10')).toBe('centos');
    expect(osKey('fedora-44')).toBe('fedora');
    expect(osKey('debian-13')).toBe('debian');
    expect(osKey('custom-thing', 'windows-desktop')).toBe('windows');
    expect(osKey('mystery')).toBe('linux');
    expect(osName('windows-11-pro')).toBe('Windows 11');
  });

  it('recognises the Windows install job and its step hints', () => {
    const steps = ['Allocate', 'Start dockur/windows', 'c', 'd'].map((label) => ({ label }));
    expect(isInstallJob({ kind: 'machine', steps })).toBe(true);
    expect(isInstallJob({ kind: 'machine', steps: ['a', 'b', 'c', 'd'].map((label) => ({ label })) })).toBe(false);
    expect(isInstallJob({ kind: 'golden', steps })).toBe(false);
    expect(isInstallJob({ kind: 'machine', steps: steps.slice(0, 2) })).toBe(false);
    expect(stepHint('Download Windows media')).toBe('about 3 min');
    expect(stepHint('Unattended Windows setup')).toBe('60 to 90 min');
    expect(stepHint('Console ready')).toBe('');
  });

  it('flags only real unknown routes', () => {
    const pages = ['overview', 'machines'];
    expect(unknownRoute('', pages)).toBe('');
    expect(unknownRoute('#/machines', pages)).toBe('');
    expect(unknownRoute('#/machines/', pages)).toBe('');
    expect(unknownRoute('#/nope', pages)).toBe('nope');
    expect(unknownRoute('#main', pages)).toBe('');
    expect(unknownRoute('#/', pages)).toBe('');
  });

  it('has a path for every icon the console asks for', () => {
    for (const n of ['check', 'pulse', 'alert', 'clock', 'refresh', 'plus']) expect(ICON_PATHS[n]).toBeTruthy();
  });
});

describe('graphics components', () => {
  it('hides decorative art and keeps the empty-state heading', () => {
    const { container } = render(<ListEmpty art="machines" title="No machines yet" />);
    const svg = container.querySelector('svg.art');
    expect(svg?.getAttribute('aria-hidden')).toBe('true');
    expect(container.querySelector('.list-empty')?.classList.contains('has-art')).toBe(true);
    expect(screen.getByRole('heading', { name: 'No machines yet', level: 2 })).toBeTruthy();
  });

  it('draws every art kind', () => {
    for (const k of ['machines', 'jobs', 'images', 'activity', 'keys', 'offline', 'lost', 'error'] as const) {
      const { container, unmount } = render(<EmptyArt kind={k} />);
      expect(container.querySelector(`svg[data-art="${k}"]`)).not.toBeNull();
      unmount();
    }
  });

  it('names an OS glyph only when asked', () => {
    const { container, rerender } = render(<OsGlyph id="ubuntu-24.04" />);
    expect(container.querySelector('svg')?.getAttribute('aria-hidden')).toBe('true');
    rerender(<OsGlyph id="ubuntu-24.04" label />);
    expect(screen.getByRole('img', { name: 'Ubuntu' })).toBeTruthy();
  });

  it('gives the capacity ring a text alternative', () => {
    render(<CapacityRing label="vCPU" alloc={{ running: 4, total: 6 }} limit={16} />);
    expect(screen.getByRole('img', { name: 'vCPU: 4 running, 6 allocated of a 16 limit' })).toBeTruthy();
  });

  it('draws no filled arc when there is no quota to measure against', () => {
    const { container } = render(<CapacityRing label="vCPU" alloc={{ running: 2, total: 2 }} />);
    expect(container.querySelector('.ring-run')).toBeNull();
    expect(container.querySelector('.ring-idle')).toBeNull();
    expect(container.querySelector('.ring-track')).not.toBeNull();
    expect(container.querySelector('.ring-num')?.textContent).toBe('2');
    expect(container.querySelector('.ring-sub')?.textContent).toBe('no quota set');
    expect(screen.getByRole('img').getAttribute('aria-label')).toBe('vCPU: 2 running, 2 allocated, no quota set');
  });

  it('still fills the ring against a quota', () => {
    const { container } = render(<CapacityRing label="vCPU" alloc={{ running: 4, total: 6 }} limit={16} />);
    expect(container.querySelector('.ring-run')).not.toBeNull();
    expect(container.querySelector('.ring-idle')).not.toBeNull();
    expect(container.querySelector('.ring-sub')?.textContent).toBe('of 16');
  });

  it('flags a ring that is over its limit in text, not only colour', () => {
    render(<CapacityRing label="Memory" alloc={{ running: 8, total: 20 }} limit={16} />);
    expect(screen.getByRole('img').getAttribute('aria-label')).toContain('over the limit');
  });

  it('summarises machine status for assistive tech', () => {
    render(<StatusStrip machines={[{ state: 'running' }, { state: 'running' }, { state: 'failed' }]} />);
    expect(screen.getByRole('img', { name: 'Machine status: 2 running, 1 needs attention' })).toBeTruthy();
    expect(screen.getByText('Needs attention').parentElement?.textContent).toContain('1');
  });

  it('describes the sparkline in words', () => {
    render(<Sparkline values={[0, 1, 3]} label="Events per hour: 4 in total" />);
    expect(screen.getByRole('img', { name: 'Events per hour: 4 in total' })).toBeTruthy();
  });

  it('marks the current install step', () => {
    render(
      <InstallStepper
        steps={[
          { label: 'Allocate resources', state: 'done' },
          { label: 'Download Windows media', state: 'active', hint: 'about 3 min' },
          { label: 'Unattended Windows setup', state: 'pending' },
        ]}
      />,
    );
    const list = screen.getByRole('list', { name: /1 of 3 steps done, now: Download Windows media/ });
    const items = list.querySelectorAll('li');
    expect(items[1].getAttribute('aria-current')).toBe('step');
    expect(items[0].getAttribute('aria-current')).toBeNull();
    expect(items[1].textContent).toContain('in progress · about 3 min');
  });

  it('announces connecting as a polite busy status', () => {
    render(<ConnectingMark />);
    const s = screen.getByRole('status');
    expect(s.getAttribute('aria-busy')).toBe('true');
    expect(s.textContent).toContain('Connecting to Kryton');
  });

  it('renders the 404 page with a heading and its actions', () => {
    render(
      <StatusPage kind="lost" title="That page does not exist." actions={<button type="button">Back</button>}>
        Nothing here.
      </StatusPage>,
    );
    expect(screen.getByRole('heading', { name: 'That page does not exist.', level: 1 })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Back' })).toBeTruthy();
  });

  it('shows the error page instead of a blank screen when a page crashes', () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const Boom = () => {
      throw new Error('boom');
    };
    render(
      <ErrorBoundary>
        <Boom />
      </ErrorBoundary>,
    );
    expect(screen.getByRole('heading', { name: /something went wrong/i })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Reload' })).toBeTruthy();
    spy.mockRestore();
  });

  it('keeps the Icon component working on the shared path table', () => {
    const { container } = render(<Icon name="check" label="Done" />);
    expect(container.querySelector('path')?.getAttribute('d')).toBe(ICON_PATHS.check);
    expect(screen.getByRole('img', { name: 'Done' })).toBeTruthy();
  });
});

describe('motion', () => {
  it('turns every animation off under prefers-reduced-motion', async () => {
    // vitest strips CSS imports, so read the file itself (the test runs from web/).
    const fs: { readFileSync(p: string, enc: string): string } = await import(/* @vite-ignore */ 'node:' + 'fs');
    const cwd: string = (globalThis as unknown as { process: { cwd(): string } }).process.cwd();
    const css = fs.readFileSync(`${cwd}/src/styles/graphics.css`, 'utf8');
    const reduced = css.slice(css.indexOf('@media (prefers-reduced-motion: reduce)'));
    expect(reduced).toContain('.conn-hex');
    expect(reduced).toContain('animation: none');
    expect(reduced).toContain('.step.active .step-node');
    // Every @keyframes in the file has an off switch above.
    expect((css.match(/@keyframes/g) || []).length).toBe(2);
  });
});
