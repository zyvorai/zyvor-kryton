// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { PAGES, type Page } from '../state';

export type ShortcutAction = { kind: 'search' } | { kind: 'create' } | { kind: 'go'; page: Page } | { kind: 'pending-go' } | null;

/** "g" then a letter jumps to a page: g o(verview) m f i j a s. */
export const GO_KEYS: Record<string, Page> = { o: 'overview', m: 'machines', f: 'fleet', i: 'images', j: 'jobs', a: 'activity', s: 'settings' };

type KeyInfo = { key: string; ctrlKey?: boolean; metaKey?: boolean; altKey?: boolean; targetTag?: string; editable?: boolean };

/**
 * Maps a key press to a console action. Ignored while typing, with modifiers, or (callers' job)
 * while a dialog is open. `pendingGo` is true right after a "g".
 */
export function shortcutFor(e: KeyInfo, pendingGo: boolean): ShortcutAction {
  if (e.ctrlKey || e.metaKey || e.altKey) return null;
  const tag = (e.targetTag || '').toLowerCase();
  if (e.editable || tag === 'input' || tag === 'textarea' || tag === 'select') return null;
  if (pendingGo) {
    const page = GO_KEYS[e.key.toLowerCase()];
    return page && PAGES.includes(page) ? { kind: 'go', page } : null;
  }
  if (e.key === '/') return { kind: 'search' };
  if (e.key === 'n') return { kind: 'create' };
  if (e.key === 'g') return { kind: 'pending-go' };
  return null;
}
