// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { ago, fmtDateTime } from '../lib/format';

/** One shared minute-ish tick so every relative time on screen stays honest without per-item timers. */
const listeners = new Set<() => void>();
let timer: ReturnType<typeof setInterval> | undefined;

function useTick() {
  const [, set] = useState(0);
  useEffect(() => {
    const fn = () => set((n) => n + 1);
    listeners.add(fn);
    if (!timer) timer = setInterval(() => listeners.forEach((l) => l()), 30000);
    return () => {
      listeners.delete(fn);
      if (!listeners.size && timer) {
        clearInterval(timer);
        timer = undefined;
      }
    };
  }, []);
}

/** Relative time ("5m ago") with the exact local date and time as a tooltip. */
export default function Time({ value, className }: { value?: string; className?: string }) {
  useTick();
  if (!value) return <span className={className}>—</span>;
  return (
    <time className={className} dateTime={value} title={fmtDateTime(value)}>
      {ago(value)}
    </time>
  );
}
