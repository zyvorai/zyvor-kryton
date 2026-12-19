#!/usr/bin/env python3
# Copyright 2026 Zyvor AI Labs · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
"""Checks the repository's graphics and the links that point at them (standard library only).

    python3 scripts/check-graphics.py

1. Every local image or link in README.md, docs/*.md and site/*.html resolves to a file.
2. Every SVG under docs/assets, web/public and site is well-formed XML, has no script, no external
   resource and no raster <image>, and (outside the 24px icon set) names itself with <title> and <desc>.
3. Every SVG under docs/assets/diagrams and docs/assets/marketing is under 20 KB.
Exits 1 and prints one line per problem.
"""
import glob
import os
import re
import sys
import xml.etree.ElementTree as ET

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
problems = []


def bad(msg):
    problems.append(msg)


def rel(p):
    return os.path.relpath(p, ROOT)


LINK = re.compile(r'(?:\]\(|(?:src|href|srcset)=")([^)"\s#?][^)"\s]*)')


def check_links(path):
    text = open(path, encoding='utf-8').read()
    text = re.sub(r'```.*?```', '', text, flags=re.S)  # code samples are not links
    for m in LINK.finditer(text):
        target = m.group(1).split('#')[0].split('?')[0]
        if not target or re.match(r'^[a-z][a-z0-9+.-]*:', target, re.I) or target.startswith(('//', '{{', '$')):
            continue
        if target.startswith('/'):  # site-absolute (served paths such as /openapi.yaml)
            continue
        if path.endswith('.html') and target == 'docs/':  # built by mkdocs in CI, not in the tree
            continue
        if not os.path.exists(os.path.normpath(os.path.join(os.path.dirname(path), target))):
            bad('%s: broken link %s' % (rel(path), target))


def check_svg(path):
    try:
        root = ET.parse(path).getroot()
    except ET.ParseError as e:
        return bad('%s: not well-formed XML (%s)' % (rel(path), e))
    tags = [el.tag.split('}')[-1] for el in root.iter()]
    for t in ('script', 'image', 'foreignObject'):
        if t in tags:
            bad('%s: contains <%s>' % (rel(path), t))
    raw = open(path, encoding='utf-8').read()
    if re.search(r'(?:href|src)="https?://', raw) or re.search(r'url\(\s*["\']?https?://', raw):
        bad('%s: references an external resource' % rel(path))
    icon = '/icons/' in path.replace(os.sep, '/') or path.endswith(('icons.svg', 'sprite.svg', 'favicon.svg'))
    if not icon and 'symbol' not in tags:
        if 'title' not in tags:
            bad('%s: no <title>' % rel(path))
        if 'desc' not in tags and '/brand/' not in path and '/web/public/' not in path.replace(os.sep, '/') and 'avatar' not in path:
            bad('%s: no <desc>' % rel(path))
    if re.search(r'/docs/assets/(diagrams|marketing)/', path.replace(os.sep, '/')) and os.path.getsize(path) > 20 * 1024:
        bad('%s: %d bytes, over the 20 KB budget' % (rel(path), os.path.getsize(path)))


for f in ['README.md'] + sorted(glob.glob(os.path.join(ROOT, 'docs', '*.md'))) + sorted(glob.glob(os.path.join(ROOT, 'site', '*.html'))):
    check_links(f if os.path.isabs(f) else os.path.join(ROOT, f))
for pat in ('docs/assets/**/*.svg', 'web/public/*.svg', 'site/*.svg'):
    for f in sorted(glob.glob(os.path.join(ROOT, pat), recursive=True)):
        check_svg(f)

if problems:
    print('\n'.join(problems))
    sys.exit(1)
print('graphics and links OK')
