# Operator console design system

Use the console to answer three questions quickly: what happened, what was allowed, and which action is safe now? The first screen leads with the selected time window, volume, completion rate, fallbacks and availability. A chart is accompanied by a textual distribution and drill-down to request detail.

## Tokens and type

The operator console uses the **Trống đồng · mực tím** system. The website defines the brand. The Dewee admin implementation adapts it for operator interfaces, including fixed type sizes, status foregrounds and shell dimensions. This preview includes a pinned copy of the [admin tokens](../preview/admin-tokens.css). Refresh it from the upstream file when the admin design system changes and verify shared values against the website. [Dewee admin source](https://github.com/nextlevelbuilder/dewee/blob/c061c355/apps/dewee-admin/src/styles/admin-tokens.css) · [Website tokens](https://github.com/nextlevelbuilder/dewee-web-v2/blob/8bd1aa73/src/styles/tokens.css)

| Role | Tokens or assets |
| --- | --- |
| Canvas, panels and separators | `--paper`, `--surface`, `--rule` |
| Copy, active navigation and actions | `--ink`, `--ink-3`, `--accent-ink`, `--accent-soft`, `--accent-contrast` |
| Status and focus | Success, warning and danger each use a labelled soft fill and status ink. Keyboard focus uses `--focus`. |
| Typography | Newsreader page titles, Be Vietnam Pro interface, JetBrains Mono identifiers. The preview bundles the website font assets and their OFL notices for offline use. |
| Structure | Admin rail, top bar, content width, gutter, spacing, radius and elevation tokens. Interactive targets retain a 44 px minimum. |

The shared stylesheet follows the operator’s system light/dark preference. Charts reference semantic colors in both schemes. The Dewee icon and font files are bundled from the [website brand assets](https://github.com/nextlevelbuilder/dewee-web-v2/tree/8bd1aa73/public/brand) and [font directory](https://github.com/nextlevelbuilder/dewee-web-v2/tree/8bd1aa73/scripts/og/fonts).

## Shell and components

- Persistent desktop navigation groups operations, routing, controls and system. The top bar identifies workspace and data mode.
- The mobile menu is explicitly toggled. Multi-column panels collapse and wide data tables scroll inside their own containers.
- Metric cards show value, unit or denominator, and measurement window. A zero, unknown measurement and empty dataset require distinct copy.
- Tables align numeric/status fields consistently. A labelled Inspect action opens a native modal. Escape closes it and focus returns to its trigger.
- Status labels use short factual outcomes. A partial stream says why further dispatch stopped. A successful fallback retains the primary failure in its timeline.
- Configuration errors identify the affected route and corrective action. Keep edits visible after validation. Announce asynchronous results and never reveal credentials.
- Descriptive titles, visible focus, skip navigation, native controls and chart text alternatives are required. The preview uses static charts without animation.

## Production state contract

| State | Operator experience |
| --- | --- |
| First use / empty | Identify the missing connection or absence of matching requests. Preserve filters and offer the relevant next action. |
| Loading | Keep layout stable and announce the fetch. Disable duplicate submissions. |
| Stale / offline | Keep the last successful scoped snapshot, timestamp it, distinguish demo from live and offer retry. |
| Denied | Explain the missing permission without disclosing another scope's resources. |
| Validation / conflict | Keep draft text, identify the operation or stale revision, and offer reload/diff before a new apply. |
| Success / terminal failure | Attach result to the action; provide an inspectable attempt sequence for diagnostic workflows. |

## Review acceptance

Exercise each navigation item at 375, 768 and 1440 px, keyboard-only controls, Escape, browser Back and enlarged text. Check viewport overflow outside bounded tables, chart alternatives, labels and color contrast. Verify that stale or unknown cost is never displayed as zero. Exercise scoped reads, redacted CSV, conflicting edits and denied writes against the real management API before promoting the console to production.
