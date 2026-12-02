// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { copyText } from '../lib/clipboard';
import { useApp } from '../state';
import Icon from './Icon';

/** Small icon button that copies a value (an ID, an address) and confirms with a toast. */
export default function CopyButton({ value, label }: { value: string; label: string }) {
  const app = useApp();
  return (
    <button
      type="button"
      className="copy-btn"
      aria-label={`Copy ${label}`}
      title={`Copy ${label}`}
      onClick={async (e) => {
        e.stopPropagation();
        app.toast((await copyText(value)) ? `Copied ${label}` : `Copy failed. Select and copy: ${value}`);
      }}
      onKeyDown={(e) => e.stopPropagation()}
    >
      <Icon name="copy" size={12} />
    </button>
  );
}
