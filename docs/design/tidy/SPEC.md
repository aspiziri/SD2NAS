# Direction A "Tidy": implementation spec (MYPR-609)

This is a visual cleanup of every page. **No behavior changes.** Every button, link, input, menu item, state and message that exists today must still exist, with the same label and the same effect. `CONTROLS.md` lists them page by page; the Reviewer checks the build against it.

The approved desktop mockups are on MYPR-609, and `mockups/` has their source (see `README.md`). Where a mockup and this spec disagree, the spec wins.

---

## 1. Tokens (`web/src/app.css` `:root`)

Keep every existing token. Add two:

| Token | Value | Use |
|---|---|---|
| `--line-soft` | `#253247` | Dividers *inside* a container: between rows, between a card header and its body, the card footer's top rule. `--line` stays for a container's own border and for table header rules. |
| `--faint` | `#7f8ea5` | A third text tier: column headers, counts inside tabs and chips, and secondary labels in strips. 4.6:1 on `--panel` and 5.2:1 on `--bg` (AA). Never use it for body copy. |

### Type scale
Use these sizes only:
- 11: pill, badge, tile file name
- 12: meta, help, column header
- 13: hint, note, secondary button
- 14: body
- 15/600: card or group title
- 16/600: section title
- 20/700: page title (`h1`)

`h2` is 15px today. Section titles become 16px (see `.sec`); card titles stay 15px/600.

### Spacing
- Card gap: 12px.
- Section title: 26px above, 10px below. The first section on a page has 0 above.
- Card header padding: `8px 12px 8px 0` when it starts with a 44px tick column, otherwise `8px 16px`.
- Card body padding: `12px 16px 16px`.
- Footer padding: `8px 16px`, minimum height 48px.
- Row minimum height: 52px for list rows; 48px for table cells.

### Radius
- `--r` (10px): cards and the selection bar.
- 8px: insets and notes.
- 12px: dialogs.
- 999px: pills.
- 6px: thumbnails.

### Touch targets
`--hit` (44px) stays the minimum on phones and on touch (coarse) pointers. On desktop only, these may shrink to 34px:
- the new `.btn.sm`
- `.chip`
- `ViewSwitch` segments

Use `@media (min-width: 761px) and (pointer: fine)`. Never shrink them below 44px anywhere else.

---

## 2. Components

Add these as global classes in `app.css` (or `checks.css` for review-only classes). Class names here are suggestions; keep whatever reads best next to the existing names, but use one name per pattern app-wide.

### 2.1 Page header
- **Breadcrumb** (`.crumbs`, 13px, `--muted` links, `/` separators in `--faint`, 10px below). It replaces the boxed back buttons, with the same targets:
  - "← Card ingest" (IngestDetail) → `Card ingest`
  - "← Staging" (Folder) → `Staging`
  - "← Archive" (Checks) → `Archive`
  - "← Checks" (CheckReview, Quarantine) → `Archive / Checks`. Each crumb links to its page.
- **`.titlerow`**: the `h1` takes `flex: 1`, and the page's actions sit on the right in `.acts` (gap 8px).
  - One page action: a plain `.btn`. Run now, Rescan staging and Rescan now stay plain.
  - Destructive page actions are `.btn.danger` (Purge all…).
  - Secondary page actions become `.btn.link`-style quiet buttons (Re-index everything…).
- **Meta line** (`.meta`, 14px, `--muted`, 2px above): today's `.sub` text, unchanged.
- **Hint line** (`.hint`, 13px, `--muted`, max-width 860px, 10px above): a 16px ⓘ icon in `--accent` followed by the text, with no box. Use it for every **informational** `.note` that sits under a page title. The CheckReview lead notes and the Checks first-run note become hints. Warning and error notes stay boxed (2.8).

### 2.2 Tabs vs chips
- **Tabs** (`.tabs`/`.tab`) switch between views of one list:
  - CheckReview: Open / Possible / Dismissed / Fixed.
  - Layout: a row with a 1px `--line` rule under it, 24px gap, 18px above and 16px below.
  - A tab is 14px `--muted` text with 10px top / 11px bottom padding and a transparent 2px bottom border. Active: `--text`, weight 600, `--accent` underline.
  - The count is a pill: 12px, `--panel2` background, `--muted` text, padding `0 7px`.
  - Right of the tabs, in this order: the existing selection prompt ("Select findings to dismiss or quarantine them.", 12px muted), then **Select all** (`.btn.link`). The prompt and Select all were `.toolbar.row` and move here. Keep the toolbar's sticky behavior on the tabs row.
- **Chips** stay for filters only (All / RAW / JPG / Video):
  - Resting: no fill, `--line` border, `--muted` text, count in `--faint`.
  - `.on`: `--panel2` fill, `--hover-line` border, `--text`.
- **ViewSwitch** (Timeline|List, Grid|List, Separate folders|One folder): the active segment is `--panel2` with `--text`, **not** an accent fill. Accent fill is reserved for primary actions. Use a 2px inner padding and 6px segment radius.

### 2.3 Section title (`.sec`)
- An `h2` at 16px/600, optionally followed by a 13px muted count or a status pill, a spacer, and a section action (e.g. `Open checks →` as a quiet button).
- The title sits **above** its card instead of inside it: Recent imports, Checks, Recently promoted, Settings groups, Importing now.

### 2.4 Grouped card
One container per group: a folder, a batch, a check, a pair group or an import.
- `.card` keeps the panel, `--line` border and `--r` radius.
- Add a flush variant (padding 0) with these parts:
  - **Header** (`.card-head`): optional tick column (44px), title block (15px/600 name, 12px muted sub-line), then `.acts` on the right.
  - **Body** (`.card-body`): `--line-soft` top border.
  - **Rows** (`.card-row`, see 2.5).
  - **Footer** (`.card-foot`): `--line-soft` top border, 13px muted, actions on the right.
- **Do not put `overflow: hidden` on cards.** FolderMenu's ⋯ popover and the sticky Staging folder header must not be clipped. Round the first and last child instead where it matters.
- **Selected group** (all items ticked): keep today's accent ring (`border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent)`) on the card.

### 2.5 Rows inside a card
- Rows (`.card-row`) are a CSS grid with fixed columns, so the same column lines up across rows and across groups.
- Rows are separated by a 1px `--line-soft` top border, with no gap and no per-row border or radius. The first row after a header has the header's rule only.
- **Column header row** (`.cols`): 12px `--faint`, weight 500, 8px vertical padding, same grid as the rows. Hidden on phones.
- **Selected row:** `background: rgba(79,156,249,.07)` and the filled tick. Remove the per-row accent ring (`.lrow.sel` box-shadow) inside cards; the ring stays on standalone cards (`.pair`).
- **Hover:** `background: rgba(255,255,255,.025)`.
- **Thumbnail in a row:** 60×40 (desktop) with radius 4.
- **Row actions** (Set date…, Open again, Open import, Ignore): `.btn.link`, right-aligned in the last column.

### 2.6 Tables
Applies to Ingest Recent imports, the Archive Checks summary, Changed files, Recently promoted and Missing files.
- Put the table **inside** a flush card.
- `th`: 12px, weight 500, `--faint`, padding `10px 16px 8px`, `--line` bottom border.
- `td`: 48px tall, padding `0 16px`, `--line-soft` top border. Numbers keep `.num` (right-aligned, tabular).
- "Load more" moves into the card footer as a quiet button, with "Showing N of M" muted on the left. Only show that text if the count is already known; don't add an API call for it.

### 2.7 Stat strip (replaces `.stats` tiles inside cards)
- Strip (`.figs`): one row of equal columns with no tile backgrounds. Columns are divided by 1px `--line-soft` left borders.
- Figure (`.fig`): padding `14px 16px`. Number at 20px/600, tabular. Label at 12px `--muted`.
- The colour classes (`ok`, `warn`, `bad`, `acc`) colour the number exactly as `.stat.*` does today.
- Use it on: LiveIngest, IngestDetail and the Archive status card. The Archive "last scan" value is 16px.

### 2.8 Notes
- Boxed notes are for **warnings and errors only**: `.note.warn`, `.note.bad`, and `.note.ok` where it reports a result.
- New look: background alpha `.08`, existing border colours, 8px radius, `10px 12px` padding, a 16px icon (⚠ for warn/bad) and an optional trailing button (e.g. "Rescan to add them").
- Informational `.note` (blue) under page titles becomes a hint line (2.1).
- Inside dialogs, informational notes become plain 12–13px muted paragraphs; warnings stay boxed.
- Keep every note's text and its show/hide condition.

### 2.9 Selection bar (SelectionBar.svelte)
- **Desktop:**
  - Look: `--panel2` background, 1px `--accent` border, `--r` radius, padding `6px 8px 6px 14px`, 14px bottom margin. Still sticky at the top, as today.
  - Content: count (bold), note (muted, small), Select all and Clear links, spacer, then the action buttons as `.btn.sm`.
  - Keep the existing `primary` and `danger` classes on the buttons.
- **Phone:** unchanged from today (fixed above the tab bar, two rows, `--panel` background, accent top border).

### 2.10 Thumbnails and tiles
- Tiles are unchanged: FileTile, Quarantine `.cell.q`, `--tile-min` 140px, `--tile-gap`, and the 3-column phone grid.
- In grouped views (Staging timeline, Quarantine batches), the tile grid lives in the group card's body, indented to the name column (44px left padding) on desktop.

### 2.11 Switch
Use a switch for "Run nightly" (Checks) and "Let SD2NAS change the archive" (Settings).
- Keep the real `<input type="checkbox">` and add `role="switch"`. Style it as a 36×20 track: `--accent` when on; `--panel2` with a `--line` border when off. The thumb is 16px.
- The label keeps its text, and the whole row stays a 44px target.

### 2.12 Dialog (Dialog.svelte)
- **Header:** title at 17px (red when `danger`, as today), with an optional 13px muted sub-line (the folder or item the dialog acts on).
- **Body:** padding `12px 20px 16px`. Group labels are 12px muted, weight 500, 14px above.
- **Footer:** a `--line-soft` top rule, background `#19232f`, padding `12px 20px`, actions right-aligned. The order and labels are as today.
- **Preview lists** (`.inset`: Shift times, Set date, Rename files, Promote destinations, Move to month): background `--bg`, `--line` border, 8px radius. Rows are 12px mono with `--line-soft` dividers, and the "→" separators are in `--faint`.
- **Phone:** unchanged bottom sheet with stacked full-width buttons.

### 2.13 Settings row (`.srow`)
- Grid: `280px minmax(0, 420px) 1fr`, gap 24px, padding `14px 16px`, with `--line-soft` dividers.
- Left column: the label (14px/500) with the help text under it (12px muted).
- Middle column: the control. Inputs are 40px tall on desktop and 44px on phones.
- Right column: the default ("Default 04:00") and, when the field differs from the saved value, "● Changed" in `--warn`. Field errors (`.field-error`) stay under the control.
- **Phone:** the columns stack.

---

## 3. Per-page changes

Read each section alongside its mockup image of the same name. Text and conditions are unchanged unless stated.

### Card ingest (`Ingest.svelte`, `LiveIngest.svelte`)
- The header has no actions. `.sub` becomes the meta line.
- **LiveIngest:** add a "Importing now" section title. The card's parts:
  - Header: card name with the `live` pill, then the mono path · size.
  - Body: phases row, a 6px progress bar, the progress line with speed/time-left right-aligned, and the copying line.
  - Footer: the stat strip.
  - Waiting list, last-import note with its **Details** link, and the reconnecting line: same text and conditions as today, inside the body.
- **Idle:** keep `.waiting` (dashed).
- **Recent imports:** a section title with the count, then a table card. "Load more" goes in the card footer.
- **Phone:** keep today's `.list` rendering of the imports (do not stack the table).

### Import detail (`IngestDetail.svelte`)
- Breadcrumb `Card ingest`. The h1, Forgotten pill and meta line are unchanged.
- The summary note keeps its level:
  - A warn/bad summary stays boxed above the strip.
  - An `ok` summary becomes a hint line.
- `.stats` becomes a stat strip card.
- The `<details>` disclosures become one "Details" card: each `<details>` is a row with a chevron, the summary text, and a count or action on the right. Inside each:
  - the expanded list in an `.inset`
  - the existing buttons ("Re-import these anyway", "Re-import N missing files…") in the row header
  - the existing `open` defaults and the 200-row cap with "…and N more"
- "Forget this import" becomes a section title plus a one-row card with the description on the left and `.btn.danger` on the right.

### Staging (`Staging.svelte`, `StagingPhotos.svelte`, `PromoteProgress.svelte`, `FolderMenu.svelte`)
- **Header:** title + Rescan staging; `.sub` becomes the meta line.
- **PromoteProgress:** a "Promoting to the archive" section title and a card.
  - Body: progress line and bar.
  - One row per folder: status icon, name, → mono destination, tags, error line.
  - Footer: "Waiting (N promotes)" with each job's Cancel. The last-promote summary and its Dismiss stay in the footer.
- **Notes:** rescan problems (with Dismiss), stale folders, and untracked folders (with "Rescan to add them") are warning notes with their buttons inline.
- **Toolbar:** ViewSwitch (new look), sort select (List view), chips (Timeline), hint, and Select all / Select N in archive.
- **Timeline view:**
  - Month headings become section titles.
  - Each folder becomes **one card**: the header row (checkbox, name link, pills, date-range · files · size · kinds line, "all 212" / "5 of 212" count, FolderMenu) with the tile grid in the card body.
  - The header row stays **sticky** as today (`--stick` offset), with `--panel` background and the top corners rounded.
  - The left rail and dots (`.tl`, `.pf::before`) are removed: the month section titles carry the timeline. This is decoration only.
- **List view:** one table-like card. The grid columns are `44px | Folder (name link + date range) | Files (num) | Size (num) | Kinds | Status (pills + queued Cancel)`. Held rows keep 0.75 opacity, and selected rows get the selected-row tint.
- **Phone:** the timeline cards keep the sticky header. FolderMenu shows only ⋯ (as today). In the List view the metadata wraps under the name (as today).

### Staging folder (`Folder.svelte`)
- Breadcrumb `Staging`. The title row has the name, then Rename, Promote → (accent border) and ⋯.
- While a promote holds the folder, the `live` pill and Cancel replace them, as today.
- The meta line, the 20,000-file line and the warnings (boxed) are unchanged.
- **Toolbar:** chips, ViewSwitch (Grid|List), then the "Select N in archive" quiet button or the hint.
- **Grid:** unchanged tiles.
- **List:** rows in one flush card using 2.5, with the same columns as today (tick, 84px thumb, name, meta, pills).
- The Lightbox is unchanged.

### Archive index (`Archive.svelte`, `ChecksCard.svelte`)
- **Title row:** Re-index everything… (quiet), then Rescan now. While scanning, Pause or Resume replaces them in the same place, and the progress block (bar, line, detail, path) goes into the status card body.
- **Status card:** the stat strip, then the info lines (next scan, backups, backup errors in `--bad`, not-indexed rule) in the card footer. The scan-problem `<details>` goes in the footer. The interrupted/unfinished warnings stay boxed above the card.
- **Checks:** a section title with "Open checks →". The card is a table with the columns Check (title, plus the mismatch group line under it) / Open (coloured count) / Last run, and a chevron. The whole row is the link, as today. The footer holds the quarantine line with "Open quarantine" and the nightly line.
- **Missing files:** the section title is today's h2 text without the ⚠, plus a warn pill. The card has a `rgba(232,176,74,.45)` border, the lead in the header, and rows of mono path · size · Ignore.
- **Changed files:** the same pattern. Table columns: File / Last indexed / Size change. The footer has **Accept new hashes** (primary) and its alias note.
- **Ignored files:** a disclosure card ("N ignored missing files") with its paragraph and rows ending in Un-ignore.
- **Recently promoted:** a table card. The mono full path sits next to the name on desktop and is hidden on phones, as today.
- **Phone:** the strip is 2×2, and tables use the existing `table.stack` pattern. The Checks table on phones: the name on its own line, then the count, last run and chevron on one line.

### Archive checks (`Checks.svelte`, `CheckOptions.svelte`)
- Breadcrumb `Archive`. The first-run note appears **once**, as a page hint under the meta line, and only when at least one check would show it today. Remove the per-card copy.
- **Quarantine:** a one-row card with "Quarantine · N files · size, waiting for you to purge" and "Open quarantine →".
- "Checks" section title with the count.
- **Each check card:**
  - **Header:** title + status pill, the blurb under it, and the actions on the right, unchanged per state:
    - Running: Pause, Stop
    - Paused: Resume, Stop
    - Queued: Cancel
    - Idle: Run now + Review
  - **Body:** while running, the phases, bar, progress line, first-run line and current path. A run problem (`.note.bad`) also goes in the body.
  - **Footer:** the Run nightly switch, the schedule/last-run text, a spacer, and Settings (`details.set`) for checks with options. The CheckOptions box opens below the footer, full width.

### Quarantine (`Quarantine.svelte`)
- Breadcrumb `Archive / Checks`. The title row has Purge all… (danger). The meta line is "37 files · 1.2 GB in `Management/SD2NAS/Quarantine/`", and the rest of `.sub` becomes a hint.
- The selection bar is unchanged in content.
- **Each batch** is a card:
  - Header: "date · check · folder", the count · size sub-line, then Restore all (not for change batches) and Purge… (danger).
  - Body: the change-batch explanation as a hint line, then the tiles.
  - Footer: "…and N more. Show all / Show fewer" under the tiles.
- The empty state is unchanged.

### Check review, shared (`CheckReview.svelte`, `checks.css`)
- Breadcrumb `Archive / Checks`. The title row has Run now / Queued / Running…; `.sub` becomes the meta line.
- **Lead note:**
  - Becomes a hint, **except** Broken files (`leadClass: 'warn'`), which stays a boxed warning.
  - The old-names report `<details>` becomes a one-row disclosure card with "Download as text" on the right; the `<pre>` opens inside it.
  - The aside stays a muted small paragraph.
- The running note, run problem and load error are unchanged (boxed).
- `.chips.filters` become tabs (2.2), with the prompt and Select all on the tabs row.
- The selection bar's content and conditions are unchanged:
  - Open again (Dismissed tab)
  - Set date… (Bad capture dates)
  - Dismiss
  - Quarantine N (twins, duplicates, broken)
- The empty states (`.waiting`) and the "Showing the first N of M" footer are unchanged.

### Bad capture dates (`DatesList.svelte`)
- One flush card per folder.
  - **Header:** tri-state checkbox; the fold button with name, chevron, and mono path · N photos; Dismiss folder / Open folder again.
  - **Rows:** `44px | 60px thumb | File | Date in the file (mono or "—") | Problem pill | action`.
  - The row text no longer repeats "No date in the file" next to the "No date" pill: when there is no date, the date column shows "—".
- One `.cols` header above the first card.
- Folding is unchanged. Do **not** cap the rows (the mockup's first draft had "Show N more"; that is not part of the change).

### Folder/date mismatch (`MismatchList.svelte`)
- Section titles: "Wrong year · 7", with the note muted on the same line.
- The meta sentence "253 folders: Wrong year 7 · …" becomes a row of jump links to the sections. The sections already have ids (`mmg-*`). If anchors fight the sticky toolbar, keep the sentence as plain text instead.
- **One card per folder:**
  - **Header:** tick, then name (15px/600) and mono path, then the off-by pill on the right ("~5 years early", from the same numbers `mismatchLine` uses).
  - **Body:** two columns, `340px | 1fr`.
    - Left: the strip, the mismatch line and the 6px bar.
    - Right: a camera table with the columns Camera / Files / Dates in the files / Status.
  - **Footer:** "Suggested name" + mono suggestion + Rename folder… (accent border), or **Copy** when changes are off; then a spacer and "One camera's clock wrong?" + Shift times….
  - On the Dismissed tab, "Open again" goes on the right of the footer.
- **Camera Status column** ("● Matches folder" in `--ok`, "● Off" in `--warn`): this is display-only and derived from data the finding already has (`f.cameras[].from/to`, `f.folder_date`).
  - Add a pure helper in `lib/checks.js`, e.g. `cameraMatches(f, c, days)`. It is true when the camera's range overlaps the folder's window, which is the window the check itself uses (`covers()` in `internal/checks/dates.go`), one day on each side:
    - a day folder covers the day before `folder_date` through `folder_date` plus the check's "covers N days" option;
    - a month folder covers its month plus a day either side (the last day of the month before to the first day of the month after).
  - The exception is an Off by one day (UTC) finding: its day-early files are the finding, so its window has no grace day (a day folder from `folder_date` to N days after, a month folder its month only).
  - Add unit tests for the day-folder and month-folder edges of both.
  - If that option value isn't available on the review page, **drop the column** rather than adding an API.
- **Phone:**
  - The two body columns stack.
  - The strip uses today's 4-column rule.
  - In the camera table, the camera and files go on line 1, and the dates and status on line 2.

### HEIC/JPG twins (`PairsList.svelte`)
- Folder card: a header (tri-state checkbox, name + chevron, mono path · "12 pairs · 3 possible") with the pair grid in the body.
- **`.pair` cards:**
  - Background `#1e2a3c`, `--line-soft` border, 8px radius. Selected pairs keep the accent ring.
  - Top row: tick, bold stem, Possible pill, then dims on the right in `--faint`.
  - Then the twins, then a footer row (with a `--line-soft` rule) holding the reason and Swap.
- The Possible tab is part of the tabs.

### Exact duplicates (`DuplicatesList.svelte`)
- Folder-pair card.
  - **Header:** tri-state checkbox, name "A ⇄ B" (or "Copies in N folders") + chevron, the sub-line with the Capture One pill, and "Keep copies in [select]" on the right. On phones it wraps to its own line, as today.
  - **Rows:** `44px | 72px thumb | File (name, size under it) | Copies`.
  - **Copies:** a grid of radio · 62px Keep/Remove pill · mono folder.
  - The Capture One note goes under the copies.
- **The selection bar (Dismiss, Quarantine N copies) is the only way to act.** It must appear as soon as a row or group is ticked, exactly as today.

### Broken files (`BrokenList.svelte`)
- The lead stays a boxed warning. The aside is a muted paragraph under the tabs.
- **One card:**
  - Columns: `44px | 72px thumb | File | Problem | action`.
  - The File cell: the name with the mono folder next to it, then the server detail and the import line on the second line.
  - Problem: the bad pill.
  - Action: Open import (when there is an import).

### Old file names (`NamesList.svelte`)
- One card per folder.
  - **Header:** tick, name + mono path, then Rename anyway… and Rename files… (accent border) on the right. On a "never" folder, Allow renaming again replaces them.
  - **Body:** two columns. Left: the counts line, decisions (warn), no-capture line and unindexed note. Right: the example renames in an `.inset` with 40px thumbs.
  - The "You chose never to rename files in this folder." note goes in the body.
  - **Footer:** "Never rename files here" (link).

### Fixed tab (`FixedList.svelte`)
- One card. Each change is a row:
  - Title (600), the step lines (mono, old in `--muted`, "→" in `--faint`, new in `--text`), "and N more…", the applied/undo-log line, and "Changed together with…".
  - A warning note for the last revert.
  - Revert on the right.
- The "changes are off" line above it is unchanged.

### Settings (`Settings.svelte`)
- **Title row:** "N unsaved changes" (muted, only when N > 0), then Discard and Save changes (primary). Both stay disabled until something changes, as today. On phones, keep a save bar at the bottom of the form as well, or make the title row sticky; don't leave Save off-screen.
- **Groups:** a section title, then a flush card of `.srow`s: Imports, Staging, Archive index, Archive changes, and This device (count text "Kept in this browser only").
- **Backup folder:** keep the "(default)" pill **and the "Use default" button**, plus the empty-value hint.
- **Skip in the archive:** a textarea in the middle column.
- **Let SD2NAS change the archive:** a switch row.
- **This device:**
  - Pattern input + Save pattern, with the example or error on the right.
  - Sign out on this device (danger) as its own row, only when auth is on.
- The error/Retry note is unchanged.

### Sign in (`Login.svelte`)
- A centred 400px card with 28px padding: the brand dot + "SD2NAS" (as in the nav), an h1 "Sign in", the existing `.sub` text as meta, the Password field (error border in `--bad` when wrong), the error and the hint under it, and the full-width primary "Sign in".
- The h1 text changes from "SD2NAS" to "Sign in" because the brand line now shows the name. This is the only copy change in this spec. Drop it if you'd rather not change copy.

### Dialogs (all `Dialog.svelte` users)
- Apply 2.12 to every dialog.
- The sub-line is the item the dialog acts on, where the dialog already shows it in its first paragraph. Move that text up; don't add new text.
- Shift times and Set date: the camera/photo choice becomes a grouped radio list in an `.inset`, and the preview list becomes an `.inset`. The rewrite warning stays boxed.

### Page not found
The header rule only. No other change.

---

## 4. Phone (760px and below)

These apply everywhere. The existing phone behaviors stay: bottom tab bar, fixed selection bar, bottom-sheet dialogs, `table.stack`, the 3-column tiles and the Ingest `.list`.

1. **Title row:** the `h1` wraps. One page action stays inline at its natural width. Several actions drop to a second line, left-aligned at natural width, not stretched.
2. **Tabs:** one line that scrolls horizontally (no wrap, hidden scrollbar). The selection prompt is hidden (the bar shows the count). Select all stays at the right.
3. **Toolbar:** ViewSwitch and sort on line 1; chips on line 2, scrolling horizontally. Hints are hidden, as today.
4. **Card header:** the actions drop to a second line, indented to the name (44px when there's a tick column). The buttons share the width (`flex: 1`) and stay 44px tall.
5. **Rows:** the grid collapses to `44px | (64px thumb) | 1fr`. Every other column stacks under the name in source order. The row action goes last, as a link. `.cols` headers are hidden.
6. **Stat strip:** a 2-column grid, with hairlines between rows and columns.
7. **Tables:** use the existing `table.stack` pattern, except the Archive Checks table (name, then count · last run · chevron on one line) and Ingest (existing `.list`).
8. **Settings rows:** label + help, then the control (full width, 44px tall), then default/changed.
9. **Mismatch card:** the body columns stack. The strip uses 4 columns.
10. **Touch:** `.btn.sm`, chips and ViewSwitch return to 44px.

The phone reference renders are attached to the handoff comment on MYPR-609. Their source is the same mockup files at a 390px viewport.

---

## 5. Out of scope
- Any new feature, endpoint or copy change (except the Sign-in h1 noted above).
- Direction B (dense table) and C (inspector and camera timeline). They are parked, not approved.
- Light theme.

## 6. Done when
- Every row of `CONTROLS.md` is present and works on desktop and on a phone.
- `npm test` in `web/` passes, including tests for any new helper (e.g. `cameraMatches`).
- Screenshots of each page at 1440px and 390px are attached to the PR, side by side with the mockups.
