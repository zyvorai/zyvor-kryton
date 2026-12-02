// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import type { Machine } from '../types';

export type SortKey = 'name' | 'image' | 'state' | 'ip';
export type SortDir = 'asc' | 'desc';
export type Sort = { key: SortKey; dir: SortDir } | null;

/** Rows shown at first; the list grows by this much on "Show more". */
export const PAGE_SIZE = 50;

/** Header click cycle: ascending, then descending, then the server's own order. */
export function nextSort(cur: Sort, key: SortKey): Sort {
  if (!cur || cur.key !== key) return { key, dir: 'asc' };
  return cur.dir === 'asc' ? { key, dir: 'desc' } : null;
}

function ipKey(ip?: string): string {
  // Zero-pad IPv4 octets so 10.0.0.9 sorts before 10.0.0.10; machines without an address go last.
  if (!ip) return '￿';
  return ip
    .split('.')
    .map((p) => (/^\d+$/.test(p) ? p.padStart(3, '0') : p))
    .join('.');
}

function value(m: Machine, key: SortKey): string {
  switch (key) {
    case 'name':
      return m.spec.name.toLowerCase();
    case 'image':
      return (m.spec.image || '').toLowerCase();
    case 'state':
      return m.state || '';
    case 'ip':
      return ipKey(m.ipAddresses?.[0]);
  }
}

export function sortMachines(items: Machine[], sort: Sort): Machine[] {
  if (!sort) return items;
  const sign = sort.dir === 'asc' ? 1 : -1;
  return [...items].sort((a, b) => {
    const c = value(a, sort.key).localeCompare(value(b, sort.key), undefined, { numeric: true });
    return c ? c * sign : a.spec.name.localeCompare(b.spec.name);
  });
}

export function ariaSort(sort: Sort, key: SortKey): 'ascending' | 'descending' | 'none' {
  if (!sort || sort.key !== key) return 'none';
  return sort.dir === 'asc' ? 'ascending' : 'descending';
}
