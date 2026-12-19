// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useMemo, useRef, useState } from 'react';
import { useApp, PAGES, type Page } from '../state';
import Overlay from './Overlay';

type Command = { id: string; label: string; hint?: string; run: () => void };

const PAGE_LABEL: Record<Page, string> = {
  overview: 'Overview',
  machines: 'Machines',
  fleet: 'Fleet',
  images: 'Images',
  jobs: 'Jobs',
  activity: 'Activity',
  settings: 'Settings',
};
const GO_HINT: Record<Page, string> = { overview: 'g o', machines: 'g m', fleet: 'g f', images: 'g i', jobs: 'g j', activity: 'g a', settings: 'g s' };

/** Case-insensitive subsequence-friendly match: every word must appear in the label. */
export function matchCommands<T extends { label: string }>(items: T[], query: string): T[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  return items.filter((c) => words.every((w) => c.label.toLowerCase().includes(w)));
}

/** Cmd/Ctrl-K: jump to a page, a machine, or start a new machine. */
export function CommandPalette({ onClose, onToggleTheme }: { onClose: () => void; onToggleTheme: () => void }) {
  const app = useApp();
  const [q, setQ] = useState('');
  const [sel, setSel] = useState(0);
  const list = useRef<HTMLUListElement | null>(null);
  const commands = useMemo<Command[]>(() => {
    const cmds: Command[] = [];
    if (app.canOperate) cmds.push({ id: 'new', label: 'New machine', hint: 'n', run: () => app.openCreate() });
    for (const p of PAGES) cmds.push({ id: `go-${p}`, label: `Go to ${PAGE_LABEL[p]}`, hint: GO_HINT[p], run: () => app.go(p) });
    for (const m of app.machines.slice(0, 200)) cmds.push({ id: `m-${m.id}`, label: `Machine ${m.spec.name}`, hint: m.state, run: () => app.openDetail(m.id) });
    cmds.push({ id: 'theme', label: 'Toggle dark mode', run: onToggleTheme });
    return cmds;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [app.machines, app.canOperate, app.go, app.openCreate, app.openDetail, onToggleTheme]);
  const shown = matchCommands(commands, q).slice(0, 12);
  const active = Math.min(sel, Math.max(0, shown.length - 1));
  const run = (c?: Command) => {
    if (!c) return;
    onClose();
    // Let the palette release focus first so a following dialog can take it.
    setTimeout(c.run, 0);
  };
  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setSel((active + 1) % Math.max(1, shown.length));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setSel((active - 1 + shown.length) % Math.max(1, shown.length));
    } else if (e.key === 'Enter') {
      e.preventDefault();
      run(shown[active]);
    }
  };
  return (
    <Overlay kind="dialog" label="Command palette" onClose={onClose}>
      <div className="palette" onKeyDown={onKey}>
        <input
          className="input-field palette-input"
          data-autofocus
          role="combobox"
          aria-expanded="true"
          aria-controls="palette-list"
          aria-activedescendant={shown[active] ? `pal-${shown[active].id}` : undefined}
          aria-label="Type a command or machine name"
          placeholder="Type a command or machine name…"
          autoComplete="off"
          spellCheck={false}
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setSel(0);
          }}
        />
        <ul id="palette-list" role="listbox" className="palette-list" ref={list} aria-label="Commands">
          {shown.map((c, i) => (
            <li
              key={c.id}
              id={`pal-${c.id}`}
              role="option"
              aria-selected={i === active}
              className={i === active ? 'on' : ''}
              onMouseEnter={() => setSel(i)}
              onClick={() => run(c)}
            >
              <span>{c.label}</span>
              {c.hint && (c.hint.length <= 4 ? <kbd>{c.hint}</kbd> : <small className="palette-state">{c.hint}</small>)}
            </li>
          ))}
          {!shown.length && <li className="palette-none">Nothing matches “{q}”.</li>}
        </ul>
        <p className="palette-foot">
          <kbd>↑</kbd> <kbd>↓</kbd> to move · <kbd>Enter</kbd> to run · <kbd>Esc</kbd> to close
        </p>
      </div>
    </Overlay>
  );
}

const KEYS: [string, string][] = [
  ['Ctrl/⌘ K', 'Command palette'],
  ['n', 'New machine'],
  ['/', 'Search the machine list'],
  ['g then o m f i j a s', 'Go to Overview, Machines, Fleet, Images, Jobs, Activity, Settings'],
  ['?', 'Show this list'],
  ['Esc', 'Close a dialog or drawer'],
];

export function ShortcutHelp({ onClose }: { onClose: () => void }) {
  return (
    <Overlay kind="dialog" label="Keyboard shortcuts" onClose={onClose}>
      <h2 className="palette-title">Keyboard shortcuts</h2>
      <dl className="shortcut-list">
        {KEYS.map(([k, d]) => (
          <div key={k}>
            <dt>
              <kbd>{k}</kbd>
            </dt>
            <dd>{d}</dd>
          </div>
        ))}
      </dl>
    </Overlay>
  );
}
