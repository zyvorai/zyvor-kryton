---
hero:
  eyebrow: GRAPHICS
  title: Graphics gallery
---

Every picture in Kryton is original, hand-written SVG. There are no stock images, no external fonts, no icon or chart library and no
third-party artwork. Files are plain text, scale to any size, and are licensed like the rest of the repository
([Zyvor Production Licence v2.0](https://github.com/zyvorai/zyvor-kryton/blob/main/LICENSE)).

**Conventions.** Each SVG carries `role="img"`, a `<title>` and a `<desc>`, uses the system font stack, keeps text at AA contrast, and is
under 20 KB. The accent is the apple.com blue: `#0071e3` fills and strokes (hover `#006edb`, active `#0062c4`; Apple's own `#0077ed` hover is 4.3:1 under white text, so it is darkened to stay AA), `#0066cc` for text and links on light, `#2997ff` on dark; the hexagon-K mark runs `#0a84ff` to `#0071e3` with a white K. Green, red and amber stay semantic. Diagrams and the icon set follow `prefers-color-scheme` from inside the file (a `<style>` block with a dark `@media` rule), so
one file serves both themes when it is shown as an image. The README and overview banners come as `-light` and `-dark` pairs chosen with `<picture>`,
because GitHub follows the reader's GitHub theme rather than the operating system. The console and the landing page paint from their own
theme tokens instead, so the toggle there always wins.

## Diagrams

Source: `docs/assets/diagrams/`. Used in the README, the overview, the user guide, AUTH, SSO, MCP, DOCKUR and ARCHITECTURE.

| Asset | Shows | Used in |
|---|---|---|
| <img src="assets/diagrams/architecture.svg" alt="" width="200"><br>`architecture.svg` | Clients, krytond, four providers, machines, events and webhooks out | README, ARCHITECTURE |
| <img src="assets/diagrams/lifecycle.svg" alt="" width="200"><br>`lifecycle.svg` | Machine states, delete protection, Windows first install | OVERVIEW, USER-GUIDE |
| <img src="assets/diagrams/sso-sequence.svg" alt="" width="200"><br>`sso-sequence.svg` | Browser, Kryton and IdP: PKCE, group to role map, `id_token_hint` sign-out | OVERVIEW, SSO |
| <img src="assets/diagrams/mcp-gates.svg" alt="" width="200"><br>`mcp-gates.svg` | Read-only, write and destructive gates, confirm-by-name | OVERVIEW, MCP |
| <img src="assets/diagrams/providers.svg" alt="" width="200"><br>`providers.svg` | demo, dockur, libvirt and KubeVirt compared | OVERVIEW, USER-GUIDE, ARCHITECTURE |
| <img src="assets/diagrams/windows-install.svg" alt="" width="200"><br>`windows-install.svg` | dockur install pipeline with measured durations | OVERVIEW, USER-GUIDE, DOCKUR |
| <img src="assets/diagrams/request-path.svg" alt="" width="200"><br>`request-path.svg` | Auth modes, failed-key lockout, role, limits, protection | OVERVIEW, USER-GUIDE, AUTH |

Facts in the diagrams come from the documents they sit in: provider capabilities from the providers' reported `Capabilities`, durations
from the measured run in [DOCKUR.md](DOCKUR.md#how-long-the-first-install-takes), gates from [MCP.md](MCP.md#safety-model), SSO from
[SSO.md](SSO.md). If one of those changes, change the diagram in the same pull request.

## Marketing

Source: `docs/assets/marketing/`.

| Asset | Size | Used in |
|---|---|---|
| `hero-light.svg`, `hero-dark.svg` | 1200x400 | Older README banner |
| `features-light.svg`, `features-dark.svg` | 1200x500 | Overview feature grid |
| `how-it-works-light.svg`, `how-it-works-dark.svg` | 1200x250 | Overview "How a request flows" |
| `og-light.svg`, `og-dark.svg` | 1200x630 | Open Graph card sources |
| `og-card.png`, `og-card-light.png` | 1200x630 | Raster cards for link previews (`site/og-card.png` is a copy of the dark one) |
| `avatar.svg`, `avatar.png` | 512x512 | Square avatar for organisation and social profiles |

The PNGs are screenshots of the SVGs at their natural size. To refresh one, open the SVG in a browser window of exactly that size and
capture it, or run `rsvg-convert -w 1200 og-dark.svg -o og-card.png`. The older HTML cards under [`docs/social`](https://github.com/zyvorai/zyvor-kryton/tree/main/docs/social) are unchanged.

## Icons

Source of truth: the `ICONS` table in [`scripts/gen-icons.py`](https://github.com/zyvorai/zyvor-kryton/blob/main/scripts/gen-icons.py)
(standard library only). One style: 24px grid, 1.75 stroke, round caps and joins, no fill.

```sh
python3 scripts/gen-icons.py
```

writes `docs/assets/icons/<name>.svg` (Apple blue, light and dark aware), `docs/assets/icons/sprite.svg` and `site/icons.svg` (every icon as a
`<symbol id="i-<name>">` that takes `currentColor`), and `web/src/components/iconPaths.ts`, which the console's `<Icon>` reads. Edit the
table, run the script, commit the output.

## Console

Source: `web/src/components/art.tsx` (components), `web/src/lib/viz.ts` (pure helpers), `web/src/styles/graphics.css`. All inline SVG
painted with the console's CSS variables, so light, dark and the theme toggle just work. Animation (the connecting mark and the active install
step) stops under `prefers-reduced-motion`. Tests: `web/src/graphics.test.tsx`.

| Visual | Where |
|---|---|
| Empty-state art: no machines, no jobs, no matching images, no activity, no API key in this tab | Machines, Overview, Jobs, Images, Activity, Settings |
| Offline / degraded provider art | Setup-check banner when the doctor fails |
| Capacity rings (vCPU, memory) against the project quota, and the machine status strip | Overview |
| OS glyphs: Windows 10, 11, Server, Tiny11, Ubuntu, Debian, AlmaLinux, Rocky, Fedora, CentOS | Images, create picker, Overview |
| Events-per-hour sparkline | Activity |
| Windows first-install stepper | Jobs |
| Connecting animation | Boot, Overview while loading |
| 404 and error pages | Unknown `#/route`, render crash |

The OS glyphs are neutral monograms (one shape and tint per family). They are not vendor logos and do not imitate them.

The API reports no host totals, so the capacity rings measure against the project's quota (`GET /api/v1/quotas/{project}`) when it can be read,
and otherwise show allocation split into running and not running.

## Landing page

`site/index.html` has an inline hero illustration (themed by the page's own variables), section icons from `site/icons.svg`, and
`site/og-card.png` for link previews.

## Checking

```sh
python3 scripts/check-graphics.py
```

fails on a broken local link or image in the README, `docs/*.md` and `site/*.html`, and on any SVG that is malformed, has a script,
raster `<image>` or external reference, lacks `<title>`/`<desc>` (icons exempt), or breaks the 20 KB budget for diagrams and marketing art.
