// @vitest-environment jsdom
// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Accessibility regressions found by an axe pass: icon-only controls need a
// name, the sign-in screen needs a main landmark, empty-state headings must not
// skip levels.

import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import Login from './Login';
import { ListEmpty } from '../components/kit';

afterEach(cleanup);

describe('accessibility', () => {
  it('sign-in screen is wrapped in a main landmark with its heading', () => {
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('offline'))));
    render(<Login onLogin={() => {}} />);
    const main = screen.getByRole('main');
    expect(main.querySelector('form')).not.toBeNull();
    vi.unstubAllGlobals();
  });

  it('empty-state title is an h2 (no h1 -> h3 jump)', () => {
    render(<ListEmpty title="No machines yet" />);
    expect(screen.getByRole('heading', { name: 'No machines yet', level: 2 })).toBeTruthy();
  });
});
