// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Pure helpers behind the console's small visuals (capacity rings, status strip, sparkline, OS glyphs).
// Kept free of React so they are cheap to unit test.

import type { CloudEvent, Machine } from '../types';

export type StatusGroup = 'running' | 'stopped' | 'transition' | 'attention' | 'other';

export const STATUS_GROUPS: { key: StatusGroup; label: string }[] = [
  { key: 'running', label: 'Running' },
  { key: 'stopped', label: 'Stopped' },
  { key: 'transition', label: 'Changing' },
  { key: 'attention', label: 'Needs attention' },
  { key: 'other', label: 'Other' },
];

export function statusGroup(state?: string): StatusGroup {
  switch (state) {
    case 'running':
      return 'running';
    case 'stopped':
      return 'stopped';
    case 'pending':
    case 'provisioning':
    case 'starting':
    case 'stopping':
    case 'migrating':
    case 'deleting':
      return 'transition';
    case 'failed':
    case 'unknown':
      return 'attention';
    default:
      return 'other';
  }
}

export function statusCounts(machines: Pick<Machine, 'state'>[]): Record<StatusGroup, number> {
  const out: Record<StatusGroup, number> = { running: 0, stopped: 0, transition: 0, attention: 0, other: 0 };
  for (const m of machines) out[statusGroup(m.state)]++;
  return out;
}

export type Allocation = { running: number; total: number };

/** vCPU and memory (MiB) held by machines, split into running and everything else that still holds a reservation. */
export function allocation(machines: Pick<Machine, 'state' | 'spec'>[]): { cpu: Allocation; memoryMiB: Allocation } {
  const out = { cpu: { running: 0, total: 0 }, memoryMiB: { running: 0, total: 0 } };
  for (const m of machines) {
    const cpu = m.spec?.compute?.cpu || 0;
    const mem = m.spec?.compute?.memoryMiB || 0;
    out.cpu.total += cpu;
    out.memoryMiB.total += mem;
    if (m.state === 'running') {
      out.cpu.running += cpu;
      out.memoryMiB.running += mem;
    }
  }
  return out;
}

/** Arc fractions (0..1 of the ring) for the running and not-running shares. A limit of 0 or less means "no limit": the total is the whole ring. */
export function ringFractions(a: Allocation, limit = 0): { running: number; idle: number; over: boolean } {
  const denom = limit > 0 ? limit : a.total;
  if (denom <= 0) return { running: 0, idle: 0, over: false };
  const running = Math.min(1, a.running / denom);
  const idle = Math.max(0, Math.min(1 - running, (a.total - a.running) / denom));
  return { running, idle, over: limit > 0 && a.total > limit };
}

/** Events per hour for the last `hours` hours, oldest first. Events without a parseable time are ignored. */
export function eventsPerHour(events: Pick<CloudEvent, 'time'>[], now = Date.now(), hours = 24): number[] {
  const out = new Array<number>(hours).fill(0);
  const hour = 3600_000;
  for (const e of events) {
    const t = e.time ? Date.parse(e.time) : NaN;
    if (Number.isNaN(t) || t > now) continue;
    const age = Math.floor((now - t) / hour);
    if (age < hours) out[hours - 1 - age]++;
  }
  return out;
}

/** Points for an SVG polyline in a width x height box; a flat series sits on the baseline. */
export function sparkPoints(values: number[], width: number, height: number, pad = 3): [number, number][] {
  if (!values.length) return [];
  const max = Math.max(1, ...values);
  const step = values.length > 1 ? (width - pad * 2) / (values.length - 1) : 0;
  return values.map((v, i) => [pad + i * step, height - pad - (v / max) * (height - pad * 2)]);
}

export type OsKey = 'win10' | 'win11' | 'winserver' | 'tiny' | 'ubuntu' | 'debian' | 'alma' | 'rocky' | 'fedora' | 'centos' | 'linux' | 'windows';

/** Maps an image id (or family) to one of the glyphs; unknown ids fall back to a generic Linux or Windows mark. */
export function osKey(id?: string, family?: string): OsKey {
  const s = `${id || ''} ${family || ''}`.toLowerCase();
  if (/tiny/.test(s)) return 'tiny';
  if (/windows-server|windows server|winserver/.test(s)) return 'winserver';
  if (/windows-11|windows 11|win11/.test(s)) return 'win11';
  if (/windows-10|windows 10|win10/.test(s)) return 'win10';
  if (/ubuntu/.test(s)) return 'ubuntu';
  if (/debian/.test(s)) return 'debian';
  if (/alma/.test(s)) return 'alma';
  if (/rocky/.test(s)) return 'rocky';
  if (/fedora/.test(s)) return 'fedora';
  if (/centos/.test(s)) return 'centos';
  if (/windows/.test(s)) return 'windows';
  return 'linux';
}

export type StepState = 'done' | 'active' | 'pending' | 'failed';

/** Rough durations shown under the Windows first-install steps, from the measured runs in docs/DOCKUR.md. */
export function stepHint(label: string): string {
  const l = label.toLowerCase();
  if (l.includes('download')) return 'about 3 min';
  if (l.includes('unattended') || l.includes('setup')) return '60 to 90 min';
  return '';
}

/** Whether a job carries the multi-step Windows install, so Jobs can draw the stepper. */
export function isInstallJob(job: { kind: string; steps?: { label: string }[] }): boolean {
  return job.kind === 'machine' && (job.steps?.length || 0) >= 4 && !!job.steps?.some((s) => /windows/i.test(s.label));
}

/** The route after "#/" when it is not one of the console's pages (so a mistyped URL can say so); '' when fine. Plain fragments such as #main are not routes. */
export function unknownRoute(hash: string, pages: readonly string[]): string {
  if (!hash.startsWith('#/')) return '';
  const h = hash.slice(2).replace(/\/+$/, '');
  if (!h || pages.includes(h)) return '';
  return h;
}
