// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { ariaSort, nextSort, sortMachines } from './sort';
import { shortcutFor } from './shortcuts';
import type { Machine } from '../types';

const m = (name: string, over: Partial<Machine> = {}): Machine =>
  ({ id: name, project: 'p', provider: 'demo', state: 'running', spec: { name, image: 'img', compute: { cpu: 1, memoryMiB: 1 }, disk: { sizeGiB: 1 } }, ...over }) as Machine;

describe('machine sorting', () => {
  it('cycles ascending, descending, then the original order', () => {
    const a = nextSort(null, 'name');
    expect(a).toEqual({ key: 'name', dir: 'asc' });
    const d = nextSort(a, 'name');
    expect(d).toEqual({ key: 'name', dir: 'desc' });
    expect(nextSort(d, 'name')).toBeNull();
    expect(nextSort(d, 'state')).toEqual({ key: 'state', dir: 'asc' });
  });
  it('sorts IPv4 addresses numerically and puts machines without one last', () => {
    const rows = [m('a', { ipAddresses: ['10.0.0.10'] }), m('b'), m('c', { ipAddresses: ['10.0.0.9'] })];
    expect(sortMachines(rows, { key: 'ip', dir: 'asc' }).map((x) => x.id)).toEqual(['c', 'a', 'b']);
  });
  it('sorts names case-insensitively and does not mutate the input', () => {
    const rows = [m('beta'), m('Alpha')];
    expect(sortMachines(rows, { key: 'name', dir: 'asc' }).map((x) => x.id)).toEqual(['Alpha', 'beta']);
    expect(rows[0].id).toBe('beta');
    expect(sortMachines(rows, null)).toBe(rows);
  });
  it('reports aria-sort', () => {
    expect(ariaSort({ key: 'name', dir: 'desc' }, 'name')).toBe('descending');
    expect(ariaSort({ key: 'name', dir: 'desc' }, 'state')).toBe('none');
  });
});

describe('keyboard shortcuts', () => {
  it('maps / n g to actions and g+letter to pages', () => {
    expect(shortcutFor({ key: '/' }, false)).toEqual({ kind: 'search' });
    expect(shortcutFor({ key: 'n' }, false)).toEqual({ kind: 'create' });
    expect(shortcutFor({ key: 'g' }, false)).toEqual({ kind: 'pending-go' });
    expect(shortcutFor({ key: 'j' }, true)).toEqual({ kind: 'go', page: 'jobs' });
    expect(shortcutFor({ key: 'z' }, true)).toBeNull();
  });
  it('ignores typing in fields and modified keys', () => {
    expect(shortcutFor({ key: 'n', targetTag: 'INPUT' }, false)).toBeNull();
    expect(shortcutFor({ key: 'n', editable: true }, false)).toBeNull();
    expect(shortcutFor({ key: 'n', metaKey: true }, false)).toBeNull();
  });
});
