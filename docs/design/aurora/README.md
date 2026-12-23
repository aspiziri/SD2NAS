# "Aurora": the web UI's look

A re-theme of the whole web UI after [GeoMetrikks](https://github.com/GilbN/geometrikks)
(MIT), whose default dark theme is called Aurora. The palette and the component style come
from there; no code, logo or brand font was copied.

It sits on top of [Tidy](../tidy/SPEC.md). Tidy still says what goes where: the page
structure, every control, and the phone rules. Where Tidy gives a colour, a size or a
control's style, this page and `web/src/app.css` win.

## Rules

- **Colours come from the tokens** in `app.css` `:root`, not from hex values in components (the
  black and white overlays on photos are the exception). For a
  tint, use the channel tokens: `rgb(var(--accent-rgb) / .15)`.
- **Surfaces** go from dark to light: `--bg` (page), `--nav`, `--panel` (cards), `--field`
  (inputs, buttons, the raised segment), `--panel2` (tracks, pills). `--float` is for what
  sits over the page: dialogs, menus, toasts. Hairline borders do the separating, not shadows.
- **Teal means "act here" or "you are here"**: links, primary buttons, the current page,
  selection. Primary buttons are tinted, not solid. The one solid button is `.btn.bad`, the
  last step of something destructive.
- **Ink on a solid accent fill is `--on-accent`**, never white (white on teal is unreadable).
- **Type** is Inter, bundled through `@fontsource-variable/inter` (OFL), so the page asks no
  other host for anything. Column headers are 11px uppercase; the figures in a strip are 28px.
- **Segmented controls** (`ViewSwitch`, `.chips`, `.tabset`) share one look: a `--panel2`
  track with the current segment raised.
- **Icons** are in `Icon.svelte`: 24-unit grid, 1.8 stroke, one per section title.
- **Compact on a desktop with a mouse only**: buttons and fields are 36px, small buttons 32px,
  segments 28px. On touch everything stays at `--hit` (44px).

## Files per import

The chart above Recent imports (`ImportsChart.svelte`, `lib/importchart.js`) stacks New, Known
and Failed for each import the table has loaded, up to 60. It makes no request of its own. The
`--series-*` colours were checked for colour-blind separation in that order on `--panel`; check
again if you change or reorder them.

## App icon

`web/public/icon.svg` and `web/icons/gen.go` hold the same colours. After changing them, run
`go run web/icons/gen.go` from the repo root.
