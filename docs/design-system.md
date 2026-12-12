# Operator console design system

Use the console to answer three questions quickly: what happened, what was allowed, and which action is safe now? The first screen leads with the selected time window, volume, completion rate, fallbacks and availability. A chart is accompanied by a textual distribution and drill-down to request detail.

## Tokens and type

The [stylesheet](../preview/console.css) owns the exact values. Canvas is deep green-black (#101514), surfaces are #18201e, primary text is #edf4ef and supporting text is #a3b2ab. Mint denotes available/complete and primary actions. Amber identifies fallback, paused or missing evidence. Rose marks terminal blocks. Pair every semantic color with a visible word. Reserve monospace for IDs, units, timestamps and route names.

Use Inter or the host's system sans; IBM Plex Mono or Consolas for identifiers. Bundle or use local font fallbacks so the offline UI makes zero font requests. Use a 4 px spacing rhythm; 14–20 px panel gaps and generous page margins separate distinct tasks. Controls have at least 44 px touch height. Headings scale from 30 to 48 px with viewport width.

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
