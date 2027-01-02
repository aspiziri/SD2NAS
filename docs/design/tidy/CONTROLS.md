# Control checklist (MYPR-609)

Every interactive control in the web UI as of `main` @ 068e98c, page by page. It was taken from the `<button>`, `<a>`, `<input>`, `<select>` and `<textarea>` elements in `web/src`.

The Tidy restyle must keep **every row**, with the same label, the same condition and the same effect. Tick each row on desktop (1440px) and on a phone (390px). The "Where in Tidy" column says where the control lives after the change.

Labels in `{braces}` are computed. "→" means it navigates.

## App shell (`App.svelte`, `Nav.svelte`, `HealthBanner.svelte`, `Toast.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| Nav: Card ingest / Staging / Archive / Settings (→) | always | unchanged (sidebar; bottom tab bar on phone) |
| Nav `live` pill, Archive warn count pill | importing / archive badge | unchanged |
| "Go to Card ingest" link (→ /) | unknown route | unchanged |
| Toast (click to dismiss) | after actions | unchanged |

## Card ingest (`Ingest.svelte`, `LiveIngest.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| "When" date link per import (→ /ingest/:id) | history loaded (desktop table) | table first column |
| Whole-row link per import (→ /ingest/:id) | phone list | unchanged phone `.list` |
| Load more | more history exists | card footer, right |
| "Details" link in the last-import note (→ /ingest/:id) | after an import, idle | live card body |

## Import detail (`IngestDetail.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| ← Card ingest (→ /ingest) | always | breadcrumb `Card ingest` |
| `<details>` toggles: known, seen before, missing copies, failed, not imported, clock | each list non-empty | rows of the Details card (chevron) |
| Re-import these anyway | seen-before files, re-import allowed (disabled while importing) | seen-before row, right |
| Re-import {N missing files}… | missing copies to request | missing-copies row, right |
| Forget this import… (danger) | always (import loaded) | "Forget this import" card, right |
| Dialog "Forget this import?": checkbox "Also delete the N files still in staging", Cancel, Forget / Forget and delete N files (bad) | after Forget… | dialog |
| Dialog "Re-import N files?": Cancel, Re-import (primary) | after Re-import these anyway | dialog |
| Dialog "Re-import N missing files?": Cancel, Re-import (primary) | after Re-import missing… | dialog |

## Staging (`Staging.svelte`, `StagingPhotos.svelte`, `PromoteProgress.svelte`, `FolderMenu.svelte`, `ViewSwitch.svelte`, `SelectionBar.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| Rescan staging / Rescanning… | always | title row |
| Dismiss (rescan problems note) | last rescan had problems | warning note, inline |
| Rescan to add it/them | untracked folders found | warning note, inline button |
| PromoteProgress: Cancel per queued job / Cancelling… | queued promotes | promote card footer |
| PromoteProgress: Dismiss (last promote) | a promote finished | promote card footer |
| ViewSwitch Timeline / List | not empty | toolbar |
| **List view** | | |
| Sort select (Name, Oldest, Largest, Most files) | list view | toolbar |
| Select all (link) | list view, nothing selected, desktop | toolbar right |
| Row checkbox per folder | list view | row tick column |
| Folder name link (→ /staging/:id) | always | row Folder column |
| Cancel (queued promote of that folder) | folder waiting to promote | row Status column |
| Selection bar: Select all, Clear, Merge (2+), Rename (exactly 1), Move to month, Cull (danger), Promote → (primary) | list view, something selected | selection bar |
| **Timeline view** | | |
| Chips All / RAW / JPG / Video (counts) | timeline view | toolbar |
| Select {N} in archive | in-archive files exist | toolbar right |
| Folder header checkbox (tri-state) | timeline view | folder card header |
| Folder name link (→ /staging/:id) | always | folder card header |
| FolderMenu: Rename, Promote →, ⋯ | folder not held | folder card header, right |
| ⋯ menu items: Rename (phone), Move to…, Move to month (may be disabled, with tooltip), Promote → (phone), Cull folder (danger), Shift times…, Open folder (→) | menu open | unchanged popover (must not be clipped by the card) |
| Cancel (held folder) | folder queued to promote | folder card header, right |
| File tile (opens the Lightbox) and tile tick (select; Ctrl-click / long-press / drag to select) | always | folder card body |
| Selection bar: Select all, Clear, Move to…, Move to month, Shift times…, Cull (danger) | files selected | selection bar |
| **Dialogs** (`FolderDialogs.svelte`, `FileActions.svelte`, `MoveToMonth.svelte`, `FolderPicker.svelte`) | | |
| Rename folder: Folder name input, Cancel, Rename (primary) | Rename | dialog |
| Merge N folders: Folder name input, Cancel, Merge (primary) | Merge | dialog |
| Move folder: FolderPicker, Cancel, Move (primary) | Move to… (folder) | dialog |
| Cull folder(s)?: Cancel, Cull folder / Cull N folders (bad) | Cull / Cull folder | dialog |
| Promote N folders: ViewSwitch Separate folders / One folder, FolderPicker or Destination pattern input, Cancel, Promote / Promote into existing / Promote as one folder / Add to the queue (primary) | Promote → | dialog |
| Move to month: Cancel, Move N files (primary) | Move to month | dialog |
| Move N files: FolderPicker, Cancel, Move / Move to new folder (primary) | Move to… (files) | dialog |
| Shift N files: radios By an amount / So that a file reads…, + / − buttons, Days/Hours/Minutes/Seconds inputs, datetime input, Cancel, Shift (primary) | Shift times… | dialog |
| Cull N files?: Cancel, Cull N files (bad) | Cull (files) | dialog |
| FolderPicker: combobox input, clear (×), chevron toggle, option rows, "+ New folder “x”" row; phone: field button, full-screen chooser with Cancel and search | in the dialogs above | unchanged behavior, new input look |

## Staging folder (`Folder.svelte`, `FileTile.svelte`, `Lightbox.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| ← Staging (→ /staging) | always | breadcrumb `Staging` |
| "Back to staging" link | folder gone | warning note |
| FolderMenu (Rename, Promote →, ⋯ with the same items as above) | folder not held | title row |
| Cancel (held folder) | queued promote | title row, next to the live pill |
| Chips (only kinds present) | files exist | toolbar |
| ViewSwitch Grid / List | always | toolbar |
| Select {N} in archive | in-archive files | toolbar right |
| Grid: tile and tile tick | grid view | tiles |
| List: row tick (`.lpick`) and row body (opens the Lightbox) | list view | rows in a flush card |
| Selection bar: Select all, Clear, Move to…, Move to month, Shift times…, Cull (danger) | files selected | selection bar |
| Lightbox: ✕, ‹ ›, ▶ play, play/pause, scrubber | lightbox open | unchanged |
| Lightbox: − (Zoom out), readout Fit / 2× (Reset zoom), + (Zoom in) | a photo's preview is shown; touch screens have only the readout, while zoomed | top bar, right end |
| Dialogs: Move, Move to month, Shift, Cull (files); Rename, Move, Cull, Promote (folder) | as in Staging | dialogs |

## Archive index (`Archive.svelte`, `ChecksCard.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| Rescan now | idle | title row |
| Re-index everything… | idle | title row (quiet) |
| Pause | scan running | title row |
| Resume (primary) | scan paused by the user | title row |
| `<details>` "N problems in the last scan" | problems | status card footer |
| Open checks → | always | Checks section title, right |
| Check row link (→ /archive/checks/:id), one per check | always | Checks table row |
| Open quarantine (link) | quarantine non-empty | Checks card footer |
| Ignore / Ignoring… per missing file | missing files | Missing card rows |
| `<details>` "N ignored missing files" | ignored files | Ignored card |
| Un-ignore / Saving… per ignored file | ignored files | Ignored card rows |
| Accept new hashes (primary) | changed files | Changed card footer |
| Silent damage (link) | the last scan found damaged files | note under the header |
| Dialog "Re-index everything?": Cancel, Re-index everything (primary) | after Re-index… | dialog |

## Archive checks (`Checks.svelte`, `CheckOptions.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| ← Archive (→ /archive) | always | breadcrumb `Archive` |
| Open quarantine → | always | quarantine card |
| Pause, Stop | check running | check card header |
| Resume (primary), Stop | check paused (Resume only if the user paused it) | check card header |
| Cancel | check queued | check card header |
| Run now (primary if never run); Continue for Damaged pictures when a run stopped early | idle | check card header |
| {N} found so far (link) | Damaged pictures running, something found | check card, progress line |
| Review {N} → / Review → (primary when open > 0) | idle, has run | check card header |
| Run nightly checkbox | always | card footer (switch) |
| Settings (`details.set`) | check has options | card footer, right |
| CheckOptions: each checkbox / number input | Settings open | box under the footer |

## Quarantine (`Quarantine.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| ← Checks (→ /archive/checks) | always | breadcrumb `Archive / Checks` |
| Purge all… (danger) | not empty; disabled while a purge is queued or running, as is every Purge… | title row |
| Purge: Pause / Resume, Stop (Cancel while queued) | a purge is queued or running | purge card, above the batches |
| Tile (toggles selection) | per file | batch card body |
| Restore all | per non-change batch | batch card header |
| Purge… (danger) | per batch | batch card header |
| Show all / Show fewer | batch > 12 files | batch card body, under the tiles |
| Selection bar: Select all, Clear, Restore, Purge… (danger) | files selected | selection bar |
| Purge dialog: Cancel, Purge N files / Compare and purge (only files damaged like their kept copy) / Take them off the list (bad) | Purge… | dialog |

## Check review, shared (`CheckReview.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| ← Checks (→ /archive/checks) | always | breadcrumb `Archive / Checks` |
| "See the checks" link | unknown check id | unchanged |
| Run now / Continue / Queued / Running… | always (Continue: Damaged pictures, when a run stopped early) | title row |
| Download as text (old names report) | old_names | report disclosure row |
| `<details>` dry-run report | old_names | report disclosure card |
| Chips Open / Possible / Dismissed / Fixed | per check | **tabs** |
| Run now (primary), empty state | never run | `.waiting` |
| Open quarantine →, See dismissed → | all handled | `.waiting` |
| Select all (link) + prompt text | nothing selected | tabs row, right |
| Selection bar: Select all, Clear | something selected | selection bar |
| Open again | Dismissed tab, selected | selection bar |
| Set date… | Bad capture dates, Open tab, changes on, selected | selection bar |
| Dismiss | Open/Possible tab, selected | selection bar |
| Quarantine {N JPGs / copies / files} (primary) | twins, duplicates, broken; selected | selection bar |
| Revert per change | Fixed tab | Fixed card rows, right |
| Revert dialog: Cancel, Revert (primary) | Revert | dialog |
| Quarantine dialog: Cancel, Quarantine N files (primary) | Quarantine | dialog |

## Check review lists (`components/review/*`)
| List | Control | Shown when | Where in Tidy |
|---|---|---|---|
| DatesList | folder checkbox (tri-state) | always | folder card header |
| DatesList | fold button (name, chevron) | always | folder card header |
| DatesList | Dismiss folder | Open tab | folder card header, right |
| DatesList | Open folder again | Dismissed tab | folder card header, right |
| DatesList | row tick | always | row |
| DatesList | Open again | Dismissed tab | row action column |
| DatesList | Set date… | Open tab, changes on, eligible photo or video | row action column |
| SilentList | row tick | always | row |
| SilentList | In quarantine (link) | a copy is in quarantine | row, under the copy's path |
| SilentList | Open import (link) | came from an import that wasn't forgotten | row action column |
| DuplicatesList | Damaged: see Silent damage (link) | a copy is known to be damaged | under the copy's path; it can't be picked as Keep |
| StrayList | folder checkbox (tri-state) | always | folder card header |
| StrayList | fold button (name, chevron) | always | folder card header |
| StrayList | Dismiss folder | Open tab | folder card header, right |
| StrayList | Open folder again | Dismissed tab | folder card header, right |
| StrayList | row tick | always | row |
| StrayList | Copy (suggested folder) | Open tab, a folder fits | row action column |
| StrayList | Open again | Dismissed tab | row action column |
| MismatchList | row tick | always | folder card header |
| MismatchList | Shift times… | changes on, has dated cameras, folder date exists | card footer, right |
| MismatchList | Rename folder… | changes on, has a suggested name | card footer, left |
| MismatchList | Copy (suggested name) | changes off, has a suggested name | card footer, left |
| MismatchList | Open again | Dismissed tab | card footer, right |
| ClockList | row tick | always | folder card header |
| ClockList | Shift times… | Open tab, changes on | card footer, right |
| ClockList | Open again | Dismissed tab | card footer, right |
| PairsList | folder checkbox (tri-state) | always | folder card header |
| PairsList | pair tick | always | pair card top row |
| PairsList | Swap | always | pair card footer |
| DuplicatesList | group checkbox (tri-state) | always | group card header |
| DuplicatesList | "Keep copies in" select | 2+ folders | group card header, right |
| DuplicatesList | row tick | always | row |
| DuplicatesList | Keep radio per copy | always | Copies column |
| BrokenList | row tick | always | row |
| BrokenList | Open import (→ /ingest/:id) | file has an import | row action column |
| NamesList | row tick | always | folder card header |
| NamesList | Rename files… (primary) | renames ready, actions on | card header, right |
| NamesList | Rename anyway… | decisions pending, actions on | card header, right |
| NamesList | Never rename files here (link) | not marked never | card footer |
| NamesList | Allow renaming again | marked never | card header, right |
| FixedList | Revert | always | row, right |

## Check review dialogs
| Dialog | Controls |
|---|---|
| Rename folder (`RenameFolderDialog`) | Date input, Title input, Cancel, Rename (primary) |
| Rename files / Rename anyway (`RenameFilesDialog`) | "I’ve read why these were left out…" checkbox (anyway only), Cancel, Rename N files (primary) |
| Set capture date(s) (`SetDateDialog`) | radios (When it was really taken / From one of these photos, By an amount), Photo select, datetime input, + / −, Days/Hours/Minutes/Seconds, Cancel, Set date / Set N dates (primary) |
| Shift times (`ShiftTimesDialog`) | camera radios, radios (From one of its files, By an amount), file select, datetime input, + / −, amount inputs, Cancel, Shift N files (primary) |

## Settings (`Settings.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| Retry | load error | error note |
| Day starts at (time) | always | Imports row |
| Check known files (select Quick/Full) | always | Imports row |
| Free-space reserve (GB) (text) | always | Imports row |
| Flag folders older than (days) (text) | always | Staging row |
| Daily notice at (time) | always | Staging row |
| Nightly scan and backup at (time) | always | Archive index row |
| Backup folder (text) + **Use default** (disabled when the field is empty) | always | Archive index row |
| Skip in the archive (textarea) | always | Archive index row |
| Let SD2NAS change the archive (checkbox) | always | Archive changes row (switch) |
| Save changes (primary) / Discard | always (disabled until a change) | title row (+ phone save bar) |
| Default promote pattern (text) + Save pattern | always | This device row |
| Sign out on this device | auth on | This device row |

## Sign in (`Login.svelte`)
| Control | Shown when | Where in Tidy |
|---|---|---|
| Password input | always | form |
| Sign in / Signing in… (primary, submit) | always | form |
