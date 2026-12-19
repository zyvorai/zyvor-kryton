#!/usr/bin/env python3
# Copyright 2026 Zyvor AI Labs · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
"""Writes the Kryton icon set from the one table below (standard library only).

    python3 scripts/gen-icons.py

Outputs, all committed:
  docs/assets/icons/<name>.svg      one 24px stroke icon each, Apple blue, light and dark aware
  docs/assets/icons/sprite.svg      every icon as a <symbol id="i-<name>"> for inline use (currentColor)
  site/icons.svg                    the same sprite, served next to the landing page
  web/src/components/iconPaths.ts   path data used by the console's <Icon>

To add or change an icon edit ICONS, run the script and commit the result.
Every icon is drawn on a 24x24 grid, 1.75 stroke, round caps and joins, no fill.
"""
import os

ICONS = {
    # console basics
    'plus': 'M12 5v14M5 12h14',
    'close': 'M6 6l12 12M18 6 6 18',
    'search': 'M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14zM20 20l-4-4',
    'sun': 'M12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41',
    'moon': 'M21 14.5A8.5 8.5 0 1 1 11.5 3a7 7 0 0 0 9.5 11.5z',
    'user': 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4 20a8 8 0 0 1 16 0',
    'logout': 'M15 4H7a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h8M10 12h11m0 0-3.5-3.5M21 12l-3.5 3.5',
    'refresh': 'M20 11a8 8 0 1 0-2.3 5.7M20 4v7h-7',
    'linux': 'M4 6h16v10H4zM8 20h8M12 16v4',
    'windows': 'M3 5.5 10.5 4.5v7H3zM12 4.3 21 3v8.5h-9zM3 12.5h7.5v7L3 18.5zM12 12.5h9V21l-9-1.3z',
    'server': 'M4 4h16v6H4zM4 14h16v6H4zM8 7h.01M8 17h.01',
    'chevron': 'm9 6 6 6-6 6',
    'copy': 'M9 9h10v10H9zM5 15V5h10',
    'terminal': 'M4 5h16v14H4zM8 10l3 2-3 2M13 15h3',
    'power': 'M12 3v9M6.3 7.3a8 8 0 1 0 11.4 0',
    'camera': 'M4 8h3l2-3h6l2 3h3v11H4zM12 17a4 4 0 1 0 0-8 4 4 0 0 0 0 8z',
    'trash': 'M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13',
    # product concepts
    'monitor': 'M3 4h18v12H3zM8 20h8M12 16v4',
    'api': 'M8 4C6 4 5 5 5 7v2c0 1.5-1 3-2.5 3C4 12 5 13.5 5 15v2c0 2 1 3 3 3M16 4c2 0 3 1 3 3v2c0 1.5 1 3 2.5 3-1.5 0-2.5 1.5-2.5 3v2c0 2-1 3-3 3',
    'key': 'M16 4a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM13.2 10.8 4 20h3v-3h3v-3h1.5',
    'shield': 'M12 3 4 6v6c0 5 3.4 8 8 9 4.6-1 8-4 8-9V6zM9 12l2.2 2.2L15.5 10',
    'lock': 'M6 11h12v9H6zM8.5 11V8a3.5 3.5 0 0 1 7 0v3',
    'cloud': 'M7 18a4.5 4.5 0 0 1-.5-8.97A6 6 0 0 1 18 10.5a3.75 3.75 0 0 1-.5 7.5z',
    'layers': 'm12 3 9 4.5-9 4.5-9-4.5zM3 12l9 4.5 9-4.5M3 16.5 12 21l9-4.5',
    'bolt': 'M13 2 4 14h7l-1 8 9-12h-7z',
    'webhook': 'M12 3a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM6 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM18 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM11 8.5 7.5 15M13 8.5 16.5 15M9 18h6',
    'clock': 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 7v5l3 2',
    'disc': 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4z',
    'cpu': 'M7 7h10v10H7zM10 10h4v4h-4zM9 3v4M15 3v4M9 17v4M15 17v4M3 9h4M3 15h4M17 9h4M17 15h4',
    'memory': 'M3 7h18v10H3zM7 11v2M11 11v2M15 11v2M7 17v3M12 17v3M17 17v3',
    'folder': 'M3 6a1 1 0 0 1 1-1h5l2 2.5h8a1 1 0 0 1 1 1V18a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z',
    'agent': 'M5 9h14v10H5zM12 9V5M12 3.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3zM9 13.5h.01M15 13.5h.01M9.5 16.5h5M2.5 13v3M21.5 13v3',
    'pulse': 'M3 12h4l2-6 4 12 2-6h6',
    'network': 'M12 3a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM5 16a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM19 16a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM12 8v4M12 12H5v4M12 12h7v4',
    'check': 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM8 12.5l3 3 5-6',
    'alert': 'M12 3 2 20h20zM12 10v4.5M12 17.5h.01',
    'info': 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 11v5.5M12 7.8h.01',
    'play': 'M7 4.5v15l12-7.5z',
    'stop': 'M6 6h12v12H6z',
    'pause': 'M8 5v14M16 5v14',
    'download': 'M12 4v11m0 0-4-4m4 4 4-4M5 20h14',
    'globe': 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18',
    'bell': 'M6 17v-6a6 6 0 0 1 12 0v6l2 2H4zM10 21h4',
    'sso': 'M3 5h18v14H3zM8 9.5a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM5.2 17a3 3 0 0 1 5.6 0M14 10h4M14 14h4',
    'hexagon': 'M12 2.5 20.5 7.25v9.5L12 21.5 3.5 16.75v-9.5z',
    'chart': 'M4 20v-8M10 20V5M16 20V9M2.5 20.5h19',
    'audit': 'M9 6h11M9 12h11M9 18h11M4 6l1 1 2-2M4 12l1 1 2-2M4 18l1 1 2-2',
    'gauge': 'M4 18a8.5 8.5 0 1 1 16 0M12 18l4-5',
    'plug': 'M8 3v4M16 3v4M6 7h12v4a6 6 0 0 1-12 0zM12 17v4',
    'inbox': 'M3 13l3-8h12l3 8v6H3zM3 13h5l1 2h6l1-2h5',
    'link': 'M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1',
}

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ATTR = 'fill="none" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"'


def title(name):
    return name.replace('-', ' ')


def one(name, d):
    return (
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" %s stroke="#0071e3" role="img" aria-labelledby="t">\n'
        '<title id="t">%s</title>\n<style>@media (prefers-color-scheme:dark){svg{stroke:#2997ff}}</style>\n<path d="%s"/>\n</svg>\n'
    ) % (ATTR, title(name), d)


def sprite():
    out = ['<svg xmlns="http://www.w3.org/2000/svg" width="0" height="0" style="position:absolute" aria-hidden="true">\n']
    for n, d in ICONS.items():
        out.append('<symbol id="i-%s" viewBox="0 0 24 24" %s stroke="currentColor"><path d="%s"/></symbol>\n' % (n, ATTR, d))
    out.append('</svg>\n')
    return ''.join(out)


def paths_ts():
    lines = [
        '// Copyright 2026 Zyvor AI Labs · https://zyvor.dev',
        '// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0',
        '',
        '// Generated by scripts/gen-icons.py. Edit ICONS there, not here.',
        'export const ICON_PATHS: Record<string, string> = {',
    ]
    for n, d in ICONS.items():
        lines.append("  %s: '%s'," % (n if n.isidentifier() else "'%s'" % n, d))
    lines.append('};')
    return '\n'.join(lines) + '\n'


def put(rel, text):
    p = os.path.join(ROOT, rel)
    os.makedirs(os.path.dirname(p), exist_ok=True)
    with open(p, 'w') as f:
        f.write(text)


for n, d in ICONS.items():
    put('docs/assets/icons/%s.svg' % n, one(n, d))
put('docs/assets/icons/sprite.svg', sprite())
put('site/icons.svg', sprite())
put('web/src/components/iconPaths.ts', paths_ts())
print('wrote %d icons' % len(ICONS))
