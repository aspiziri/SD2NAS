# M8 Archive Checks Implementation Plan

**Goal:** Give the archive a set of **checks**. Each check is a small rule that runs over the catalog (and, where it needs to, the files' headers) and lists **findings** for the owner to review. Acting on a finding moves files into a **quarantine** folder outside `Archive/`; nothing is deleted until the owner purges it. Five checks ship: exact duplicates, broken files, HEIC/JPG twins, bad capture dates and folder/date mismatch. They live on an Archive sub-page (`/archive/checks`), with a summary card on the Archive page.

**Spec:** MYPR-493: the Brainstormer's revised proposal, the owner's answers, the Designer's approved screens (01–12) and `checks.css`, and the Assistant's settled decisions:
- Checks: HEIC/JPG twins, exact duplicates, broken files, bad capture dates, folder/date mismatch. No short-video, non-media or screenshot check.
- Every check has **Run now** and a **Run nightly** toggle, **off by default**. Nightly checks run after the 03:00 archive pass.
- The Archive tab badge counts **broken files**, and since MYPR-652 silent damage and damaged pictures (possible ones left out; plus the existing "changed since indexed" count it already shows).
- Exact duplicates: **nothing preselected**.
- HEIC/JPG: matched **in the same folder with the same base name**, then **confirmed visually**; the **HEIC is kept**. The owner doesn't open these in Capture One, so there is no Capture One warning for pairs.
- Quarantine is never purged automatically. Purge is a manual, confirmed step.

**Build order (one branch, three commits):**
1. The checks framework, quarantine/restore/purge, the exact-duplicates and broken-files checks, the API and the UI.
2. The metadata pass (EXIF capture time, camera, size, software; video duration) and the HEIC/JPG check.
3. The bad-capture-dates and folder/date-mismatch checks.

## Global constraints

- Go 1.24 (no newer API), no new Go or npm dependencies. `go.mod`, `go.sum`, `web/package.json` and `web/package-lock.json` don't change.
- **SD2NAS never edits a file in `Archive/`.** A check reads; the only writes are renames into and out of `Management/SD2NAS/Quarantine/`, and the delete of a purged file inside it.
- `internal/checks` imports `internal/catalog`, `internal/media` and the standard library, plus a one-method thumbnail interface. It never imports `internal/staging`, `internal/ingest`, `internal/indexer` or `internal/api`.
- (MYPR-586) `internal/checks` also imports `internal/archiveops`, the changeset engine: the checks register their actions (planners) with it. The engine imports only `internal/archivefs`, `internal/catalog`, `internal/staging` (folder-name rules) and the standard library, and knows no check. `internal/archiveops/writepath_test.go` pins which packages may change the filesystem.
- (MYPR-652) `internal/archivefs` holds the never-overwrite moves and is the only way to make a folder or move a file in the photos share: the engine, quarantine and Staging all use it. It refuses a write into `Archive/` when the target's folder is suddenly empty (PLAN.md, M5). A folder it made or moved a file out of within the last minute may be written to all the same, so that an undo isn't refused.
- Responsive like the rest of the UI: desktop and 375 px wide; tap targets ≥ 44 px; phone breakpoint 760 px.

## Architecture

### Catalog (schema version 6, then 7)

Schema 6 (commit 1):

| Table | What it holds |
|---|---|
| `check_config` | `check_id` PK, `nightly` (0/1, default 0), `options` (JSON, the check's own settings). A missing row means the defaults. |
| `check_runs` | One row per run: `check_id`, `trigger` (`manual`/`nightly`), `started_at`, `finished_at` (NULL = running or died), `result` (JSON owned by `internal/checks`). The last 20 per check are kept. |
| `check_findings` | `check_id`, `key` (stable: unique per check), `state` (`open`/`dismissed`/`resolved`), `data` (JSON owned by `internal/checks`), `found_at`, `updated_at`. |
| `asset_meta` | One row per content hash read by the header pass: `reader` (the reader version that wrote it), `read_at`, `problem` (`''`, `empty`, `truncated`, `unreadable`), `detail`, `expected_size`. |
| `quarantine` | One row per file in quarantine: `batch` (the check and the day), `sha256`, `rel_path` (where it was), `qpath` (where it is, relative to the photos root), `size`, `mtime`, `kept_sha256`/`kept_rel_path` (the copy it was removed in favour of, `NULL` when none), `asset_culled` (the asset was culled by this move), `quarantined_at`. |

Schema 7 (commit 2) adds the metadata columns to `asset_meta`: `capture_time` (EXIF/mvhd wall clock), `capture_source` (`exif`/`mvhd`/`''`), `camera`, `width`, `height`, `software`, `duration`, `dhash`. Rows written by the commit 1 reader (`reader` < 2) are read again on the next run.

Schema 13 (MYPR-652) is for silent damage. `archive_damage` has one row per archive path whose contents changed although its size and modified time didn't: `sha256` (what it should be; the asset is never re-pointed), `found_sha256` (what it reads as, NULL for a disk error), `size`, `mtime`, `found_at`, `checked_at`. A row counts only while its path is still catalogued with that content, size and time, so replacing or accepting the file settles it. When the content goes missing with the file, the row keeps counting until the content is archived again. `verified_at` on `assets`, `archive_copies` and `quarantine` is when a file was last read in full and matched (`checked_at` is also stamped when a file is indexed or moved, so it proves nothing).

Schema 14 (MYPR-652) is for damaged pictures. `picture_checks` has one row per content hash whose picture was read all the way through: `decoder` (the version of the check; a newer one does all photos again), `checked_at`, `verdict` (`ok`, `damaged`, `possible`, `unchecked`) and `detail` (why: `decode`, `gap`, `preview`, `too_large`, `unsupported`, `timeout`). `again` marks a photo the next run tries once more: `stopped` (a decoder took too long, was killed or died) or `error` (skipped because of an error; `decoder` is 0, so it doesn't count as checked, and an earlier verdict stays listed). A verdict is only ever written from a file that was read in full and matched its hash, so it holds for every copy, and a photo damaged on disk later can't mark the good content as damaged.

Schema 15 (MYPR-652) is for the GPS clock check. `asset_meta` gets `gps_time` (a photo's EXIF GPS date and time, UTC) and `tz_offset` (the zone its capture time is in, as EXIF gives it; `''` when it doesn't). Header reader 5 fills them in, so after the update the first run of any check that needs headers reads every file's header once more. Until a file is read again its old row stays, and stays in use. The same content can't suddenly read as broken or lose its date, so a file that does is read in full right away, as Silent damage does it. If its content changed, the damage is recorded and Silent damage lists it at once; the row stays as it was when the file was whole, and the re-read leaves the file out until Silent damage finds it whole again. If the content is unchanged, what the header says now counts, so Broken files lists a file that really is malformed. A disk error is looked into the same way, but only for the first 10 files in a row: after that the disk is probably gone. The old row is also kept, and the file tried again by the next run, when it can't be read for a reason that isn't the disk's (permissions, say) or an import holds it. The re-read changes nothing else, so picture results and dismissals stay as they are, and a stopped one goes on where it was.

A finding's key keeps a dismissal across runs: silent damage uses `<path>`, `<expected sha>` and `<found sha>`, one a line (so further damage is listed again); exact duplicates, broken files and damaged pictures use the content hash, HEIC/JPG uses `<heic sha>:<jpg sha>`, bad dates the hash, folder mismatch the folder path, stray photos `<folder path>` + newline + `<hash>` (so a dismissed file is listed again only in another folder), GPS clock `<folder path>` + newline + `<camera>`, and for what a shift left, + newline + `<that change's id>` (see below), unsupported formats `<folder path>` + newline + `<extension>`. Renaming a folder moves the paths in a finding's key, folder, members and suggested folders (`RewriteFinding`), a key of several parts part by part. A run replaces the open findings with what it found; a finding found again keeps its state (dismissed stays dismissed); one not found again is dropped. So stray photo dismissals are lost if Folder/date mismatch lists their folder when Stray photos runs: they are open again once it no longer does.

### `internal/checks`

- **Service:** one run at a time. Run now queues a check (a queued check can be cancelled); the running one can be paused and resumed. A run waits between files while an import or promote runs (the same `Busy` as the indexer) and shows "Paused while an import or promote runs".
- **Header pass** (phase "Reading file headers"): every archived asset under `Archive/` without an `asset_meta` row from the current reader is read once: its first bytes, its box or segment layout and its last 64 KB. That's what broken files needs. Commit 2 adds the EXIF and video headers to the same read. Later runs read only new content.
- **Status** is the `checks.progress` event: `{version, running, queued, checks: [Summary], quarantine: {files, bytes}}`. A summary is the check's id, title, `nightly`, `options`, its open, possible and dismissed counts and its last run.
- **Nightly:** the indexer calls `AfterNightly` once its nightly pass ends; every check with `nightly` on is queued, in the list order.

### Quarantine (the only code that moves archive files)

`Management/SD2NAS/Quarantine/<YYYY-MM-DD>/<path below Archive/>` (a taken name gets `-1`, `-2`). Every move is one `os.Rename` within the photos share; `EXDEV` is refused, never copied.

Rules for each file, checked under the folder locks right before the move:
1. **Folder lock:** the name lock (`staging.Locks`, holder `checks`) of the top-level archive folder of the file and of the copy kept. A promote holding either → the file is left in place ("busy"). The indexer already skips held folders.
2. **Size and modified time** of the file must equal what the catalog recorded (the asset's, or the archive copy's). Otherwise it is left in place ("changed since the check ran").
3. **Never the last copy:** for exact duplicates and HEIC/JPG, the kept file must exist on disk with its catalogued size. A finding must keep at least one member. Broken files may be quarantined alone (the owner's explicit choice; the content is broken).

The catalog after a move:
- Content that is still in the archive at another path (an exact duplicate): the asset stays `archived`. A removed copy loses its `archive_copies` row; a removed primary path moves the asset to a remaining copy.
- Content that is no longer anywhere in the archive (the JPG of a pair, a broken file): the asset becomes `culled` with `rel_path = NULL` (PLAN §6: a card or OneDrive import treats it as seen before). The file is read in full first: one that doesn't match its hash is not what the card holds, so it stays, and is recorded as silent damage. A file that was already broken when it was imported matches.

**Restore** renames the file back (refusing when something now sits at that path) and records it again: the asset goes back to `archived` at that path, or the path becomes an archive copy when the asset is archived elsewhere. **Purge** deletes the quarantined file (after checking it is still the size recorded), and drops the row; a culled asset stays culled. The preview reads no file. It lists those that will be left out because their kept copy is gone (`kept_gone`), changed since the last scan (`kept_changed`) or known to be damaged (`last_good`), and says how much the purge will read. Files known to be damaged like their kept copy (`both_damaged`) are listed too: the purge compares each with it.

A purge runs in the background, as a job (`purge`) in the checks' queue, ahead of any waiting check: it has their progress, Pause and Stop, waits while an import or promote runs, and keeps archive changes from starting. It goes through the files by kept content: it reads one kept copy in full, once, whatever `verified_at` says, deletes the files that rely on it, and goes on to the next. A kept copy that doesn't match is recorded as damage and the quarantined file stays. When that one is damaged too, SD2NAS can't tell which is better: it goes only if the archive holds the very same bytes, and otherwise stays with a reason that tells the owner to look for a good copy on the card or in a backup first, then to compare the two, and restore this one or delete it by hand. An archive change's original can't be restored by itself, so it is copied over the archive's instead; the reason says that this undoes the change for that file, and that with a new modified time the next scan accepts the damaged contents and the card counts as safe to format. Restore reads a file at once when its content has known damage, also of a copy that is gone, so a damaged one doesn't lift the block. A Stop that comes while the purge waits for a running quarantine holds too: nothing more is deleted. Quarantine and restore work meanwhile; right before each deletion the kept copy is looked at again. A stop, or a restart partway, leaves every file purged or restorable: the ids are kept in the purge's `check_runs` row, and the next start drops the rows of those whose file is already gone.

Thumbnails of quarantined files resolve through the quarantine row when the asset has no path.

### The checks

| Check | Finds | Preselected | Actions |
|---|---|---|---|
| `duplicates` Exact duplicates | Archived content with one or more `archive_copies` rows: the asset's path plus each copy. The default Keep is the asset's own path. | Nothing | Quarantine the others, Dismiss |
| `broken` Broken files | `asset_meta.problem`: `empty` (0 bytes), `truncated` (a box or segment runs past the end, no JPEG end marker, PNG without `IEND`, or a zero-filled tail), `unreadable` (a header that isn't its format, or a read error). Of a BigTIFF (the TIFF for files over 4 GB) only the start is looked at, and so it is for a raw MPEG-4 video named `.m4v` (a stream without the MP4 file around it, which holds neither its length nor its date). | Nothing | Quarantine, Dismiss |
| `heic_jpg` HEIC/JPG twins | A `.heic`/`.heif`/`.hif` and a `.jpg`/`.jpeg` in the same folder with the same base name (case-insensitive). The option "Also look for twins in other folders" (off) also pairs same capture second + camera + dimensions across folders. Confirmed when the thumbnails' 64-bit dHash differ by ≤ 10 bits and the JPG is not larger. | The confirmed pairs | Quarantine the JPG (or the HEIC after Swap), Dismiss |
| `bad_dates` Bad capture dates | Photos (image/raw) and videos whose own date (EXIF, or a video's header) is in the future (> 1 day ahead) or before 2005 while their folder's date is later (a camera reset), and photos with none in a format that carries EXIF (option "Also list photos with no date", on). PNG, GIF, CR3, BigTIFF and videos are never listed for a missing date. | — | Set date (a video's date is moved, never written new; one is skipped, saying why, when a daylight-saving change between the two dates would leave a wrong time in it), Dismiss, Dismiss folder |
| `folder_dates` Folder/date mismatch | A session folder (the first folder below `Archive/` whose name starts with `YYYY-MM-DD` or `YYYY-MM`) with ≥ 5 dated files where more than half fall outside the folder's dates: a day folder covers its date to `span_days` later (option, default 31); a month folder covers its month; both allow a day before. Suggests the name with the earliest outside date. Also lists a day folder named a day off its first day's date (≥ 2 files that day) when that is the UTC date of one of them and not its wall-clock date: named from an iPhone's UTC file names. Also lists a folder whose date can't exist (month 13 and up, day 32 and up), however few files it has, with a suggested name when any of them is dated; month 00 is no date, and 2007-09-31 reads as 10-01. A range of years (`2019-20 - Season`: no day, and a second number over 12 and over the year's last two digits) is no date either, and a dated folder inside it is checked as usual. Each finding has a group, and all but those with an impossible date `offset_days`: not a real date, wrong year (11 calendar months or more, as the page words "a year"), wrong month (32 days+; a month folder a month+), days off, off by one day (UTC); the summary counts open findings per group. | — | Rename folder, Shift times (not on an impossible date), Dismiss |
| `stray_photos` Stray photos | Each dated photo or video, duplicate copies included, that falls outside its folder's dates by the `folder_dates` rule and its `span_days`. Copies in one folder share a finding. Left out: the folders `folder_dates` lists and the files `bad_dates` lists (both rules are applied directly, so it doesn't matter whether those checks ran), and files in no dated folder. `fits` holds the other folders that cover the date and are named for that exact day or already hold a file from it: day folders before month folders, then the closest date. SD2NAS doesn't move the file; the page offers the path to copy. | — | Dismiss, Dismiss folder |
| `gps_clock` GPS clock mismatch | Cameras whose clock was more than 5 minutes off the GPS time in the same photos, one finding per folder and camera. See below. Definite, or possible. | — | Shift times (that camera's files in that folder that are off by the finding's amount; a definite finding fills in the time), Dismiss |
| `silent_damage` Silent damage | Archive files (duplicate copies included) whose contents no longer match their hash although size and modified time do. Each run reads 1/`cycle_days` of the archive by bytes (option, 7–365, default 90), the files read longest ago first, and always the files already known to be damaged and their other copies. A mismatch is read twice. A read error counts as damage only when it is the disk's (`EIO`, `EUCLEAN`, `EBADMSG`); other failures are counted in the run's `unread`. A file holding another catalogued file's content was renamed, not damaged, but only when its own content turns up at another path and the other content is no longer at its own (`catalog.Renamed`): a copy somebody made of a damaged file is no rename. A damaged file that was deleted stays listed, as missing. What a run finds is stored as it goes, so stopping loses nothing. Each finding lists every path of the content as damaged, healthy (matched since the damage was found) or not checked, quarantined copies included. Groups: no healthy copy, healthy copy found. | — | Dismiss |
| `damaged_pictures` Damaged pictures | Photos whose file looks whole but whose picture can't be read all the way through: damage from before SD2NAS hashed them. See below. Damaged, or possibly damaged. | — | Dismiss |
| `unsupported_formats` Unsupported formats | Photos and videos under `Archive/` in formats SD2NAS doesn't index, so no other check covers them. One finding per folder and extension, with a count, their size and three names. See below. | — | Dismiss |

### Unsupported formats: what is listed

These files aren't in the catalog, so the check lists the folders itself (phase "Listing folders"). It opens no file, and leaves out what the archive scan leaves out: both use `catalog.ArchiveSkipRules`, the built-in names plus `archive_skip`.

- **What counts:** an extension in `media`'s list of known photo and video formats that the import rules (`media.DefaultRules`) don't have. Adding a format to the rules is enough to take it off the list; its findings, dismissed ones too, are dropped when the updated SD2NAS starts. Files made next to a photo or video (`.lrv`, `.thm`, `.lrf`), `.psd` and anything that isn't a photo or video are never listed. A card import is stricter: there every format it doesn't know blocks "safe to format".
- **`.tiff` and `.m4v`** were the first to go: they are indexed, checked and rewritten (or not) like `.tif` and `.mp4`. Files an older version left alone are new to the next ordinary archive scan. Card imports that skipped them stay not safe to format, as recorded; importing the card again brings them in, and that import says whether the card is safe.
- **Dismissing** covers the folder and the format: more files of that format there aren't pointed out, another format or a subfolder is.
- **A folder that can't be read** doesn't fail the run. The result has how many there were (`unread_folders`) and the first five (`unread_at`), the page names them, and what an earlier run found in or below them stays, open or dismissed. An empty list then says "so far", without a green check.
- **`Archive/` missing or unreadable, or no photo or video in it although there were some before** (an unmounted share looks like that): the run fails and the findings stay as they were. "Before" is what the catalog lists under `Archive/`, missing files too (the archive scan leaves the files of a suddenly empty folder as they are, but may have marked them missing earlier); or a finding of this check, open or dismissed. So a list of the last unsupported files in an archive without any other photo stays when they are deleted, until a photo is added.

### GPS clock mismatch: how a camera is judged

Covers archived photos and RAW files with both a capture time and a GPS time, each content once, at the asset's own path; videos and duplicate copies aren't looked at. The folder is the dated folder the photo is in, else the one the other checks group it under.

EXIF writes the camera's local time and GPS writes UTC, so the two always differ by the time zone. What the rest means depends on whether the photo says which zone the camera was set to (`OffsetTimeOriginal`, which older cameras don't write):

| The photo's zone | The difference | Listed as |
|---|---|---|
| Given | 5 minutes or less, once the zone is taken off | Nothing |
| Given | Another real time zone explains it, to within 5 minutes | Possible (`zone`): probably set for another place |
| Given | Exactly a day, to within 5 minutes | Possible (`day`): the wrong date was set, or a GPS date was written in local time |
| Given | No time zone explains it, and at least 3 GPS times agree on it to within a minute | Definite (`clock`) |
| Given | No time zone explains it, but they agree less closely | Possible (`loose`): old GPS positions look like this |
| Not given | A real time zone explains it, to within 5 minutes | Nothing: every correct clock looks like this |
| Not given | No time zone explains it | Possible (`no_zone`), with how far off it was at least |

- **Real time zones** are all UTC offsets in the time zone database since 1998, to the quarter hour, and −12.
- **Enough photos:** at least 3 with a GPS time of their own, and more than half of them off for the same reason by the same amount (within 5 minutes). Photos that share one GPS time are judged by the first of them and count once: the receiver had no new fix, so the others only look further off. One that agrees with GPS time by itself never counts as off; while the first is off, it doesn't count as right either, since it may be a corrected copy, or have been taken after the clock was put right.
- **A wrong receiver:** a camera more than 19 years ahead of GPS is left out. Old receivers count 1,024 weeks and start again, and one without a fix can say 1980.

**What it can't notice:** a clock wrong by whole hours (or by any other amount that lands on a time zone) when the photo doesn't give its zone.

**Shift times** here is its own action (`shift_clock`) with the same steps as Folder/date mismatch's, for the finding's one camera. It shifts only photos that are off, and a photo's own GPS time comes first:

1. It agrees with GPS time, or gives no time zone and fits one: left alone.
2. It is off by the finding's amount, to within 5 minutes: shifted.
3. Neither: it is shifted if an earlier photo with the same GPS time is off by the amount, because it was only taken a while after that fix.

Where SD2NAS can't tell whether a photo is wrong, it leaves it alone and the dialog says so. That is so for one that agrees with GPS time while the first photo with that GPS time is behind: with a clock only minutes behind, a wrong photo can agree by chance, a few minutes after its fix. It is also so for one that is ahead by itself while that first photo is behind, if a clock that was put right explains it with the newer fix. Those that are off by another amount are left alone too. Each has its reason. Files with no usable GPS time are shifted too, and the dialog says how many there are and that SD2NAS can't tell whether their clock was right. They go along only once: one that an applied Shift times (or Set date) already moved is left alone, unless most of the photos shifted with it are still off, because that amount was wrong. What was applied is followed by content, through the change history, so it survives a renamed file or folder, and a reverted change doesn't count. A file whose content no change knows, because another program edited it, is looked up by the path the change left it at, through later renames in SD2NAS. When neither tells and Shift times already moved files of that folder and camera, one with no GPS time is left alone: it may be new, or edited and renamed since. Few videos name their camera, so a finding on photos that name none leaves out the videos that name none. It leaves GPS time alone, in EXIF and in XMP, and a copy whose GPS time moved is not used. Revert lists the finding again.

**What it can get wrong:** with a clock that ran ahead, a right photo is shifted too if it was taken about as long after its last GPS fix as the clock was off, or longer, and an earlier photo with the same GPS time is off by the amount. The files can't show the difference. So the dialog lists every file that will move, not just the first few, and says to check the list. Revert undoes the whole shift, not one photo.

**After a shift** the next run lists the camera in that folder as long as any photo there is off, even one:

- It gives the amount most of the photos that are still off share, so with two errors the second is filled in after the first is corrected. Photos that can be shifted come first, before RAW files the first shift couldn't move, and the card counts the ones off by another amount. The amount is definite by the same rule as before (at least 3 agree to within a minute, and they are more than half of those still off), else possible (`loose`).
- Photos that are off by what an earlier shift there corrected (it skipped them, or they came later) are listed by that amount, however few they are (`clock.again`): the card says so and the dialog fills it in. They are definite if at least 3 GPS times agree on it to within a minute, the corrected ones included.
- Each photo counts itself, so a corrected JPG doesn't hide the RAW file next to it.
- When only files are left that are never rewritten, such as RAW, the card says so and offers no shift.
- Dismissing it lasts until a photo is off that wasn't when it was dismissed (the finding keeps their content ids in `clock.seen`). It doesn't cover what a Revert brings back or what another shift leaves, which have a key of their own.

### Damaged pictures: how a photo is judged

Covers archived photos and RAW files that Broken files doesn't list; videos aren't checked. Each photo is read in full first. A file that doesn't match its hash is recorded as silent damage and says nothing about the photo: the next copy is tried. A photo about to be listed is read against its hash once more, in case the disk gave out meanwhile. Nothing is installed for this: the decoders are those the thumbnails use.

| Format | Looked at | Listed as |
|---|---|---|
| JPEG | ffmpeg, told to stop at any error; a gap scan. Go's decoder gives the second opinion when either objects. | Damaged when two of the three object, else possible. An arithmetic-coded or hierarchical one, which neither decoder knows, is not checked |
| TIFF, GIF | The same with Go's decoder first; the gap scan only in compressed TIFF data. First frame only. | The same; fine when Go can read it and there is no gap. A TIFF neither can read is not checked when it is fax-compressed or has its colour planes one after the other ("per channel"): Go's decoder doesn't know that layout and objects to good ones. A BigTIFF isn't checked either |
| PNG | Its own checksums, then Go's decoder | Damaged on a wrong checksum, else possible |
| HEIC | libheif; a gap scan, and bytes that HEVC never writes | Possible at most: the rule was only tried on photos damaged on purpose |
| RAW | A gap scan of the picture data, and the previews inside. The RAW picture itself isn't decoded. | Possible at most |

A **gap** is a run of zeros as a disk or a copy leaves one: whole 512-byte sectors, 4 KB or more, inside the picture data. Zeros at the end of a RAW strip count only from 64 KB, as cameras pad there.

**What it can't notice:** scrambled (not blank) bytes in RAW data and in most HEIC photos, and most single flipped bits, which still decode. So a photo that isn't listed isn't proven good. A photo in a form SD2NAS can't decode, over the thumbnails' pixel limit, or that takes longer than their time limit is counted as not checked (`coverage.unchecked`). Only the last kind is tried again, at most once a run, after the photos never read; the others wait until the check's version changes. Version 2 (separate colour planes) repeats only the photos version 1 listed because a decoder objected, before those never read; the other results are taken over at the start.

**Errors:** an error with one photo (the disk, permissions, a decoder failing in an unexpected way) skips it: the run goes on, the card counts it (`coverage.skipped`), and later runs come to it after the photos never read. A photo whose only file the disk can't read is listed under Silent damage, and only a run of that check clears it (and the block on its card): until then it stays in the total and among the skipped (`coverage.disk`), and the card says to run Silent damage. One whose contents changed isn't counted: it is Silent damage's alone. Ten errors in a row end the run, since the disk is probably unavailable; files SD2NAS has no permission to read don't count towards that. A missing tool, an unusable thumbnail cache folder, or `Archive/` itself going away ends it at once.

**Long runs:** a first run takes about 5–10 minutes per 1,000 JPEG or HEIC photos and 30 per 1,000 RAW files (measured on a Xeon E5-2690 v2 with an SSD), plus the time a slower disk needs to read them. A run stops after `minutes` (option, 10–1440, default 120; paused and waiting time doesn't count) with `time_up`, and the next run goes on from there. Findings are listed while it runs, every few seconds, and a stop or failure keeps them.

### Silent damage: what else it touches

- **Re-index:** other contents behind the same size and time are recorded as damage and the original hash stays, whether or not a duplicate exists. The scan result counts them (`damaged`); the check lists them after its next run. A changed size or time is an edit, as before.
- **"Safe to format":** worked out each time an import is read (`addDamaged`), so past imports are covered too. An import that holds the original of a damaged file isn't safe until the archive has a copy that was read and matched after the damage was found, the file is restored, or the change is accepted (new modified time, then a rescan). Dismissing doesn't lift it, nor does a healthy copy in quarantine, nor deleting or renaming the damaged file. Without a good copy anywhere, two things the owner can already do lift it: accepting the change while the damaged file is there, and Ignore on the Archive page's missing files once it is gone. A healthy file that goes missing blocks its card too (`addGone`; Ignore lifts it, see PLAN.md, M5).
- **Restore from quarantine:** when the content is known to be damaged and the archive has no copy that matched since, or the file itself was read in quarantine and didn't match, the restored file goes back with a damage row of its own ("can't be read"), written in the same transaction. It is read at once, which settles the row; if it can't be read then, it stays listed and the card stays blocked until a Silent damage run, which reads known damage first, has read it and it matches.
- **Exact duplicates** never suggests keeping a damaged copy. Once any copy of a file is known to be damaged, **quarantine** reads the copy it keeps before it removes another, and **purge** always reads the kept copy, and leaves out a file that may be the last healthy one. A kept copy that was only touched, or can't be read, isn't called damaged: the file stays and the reason says to rescan. Damage that quarantine, restore or purge meets is listed without waiting for a run.

### HTTP API

```
GET    /api/checks                          Status
PUT    /api/checks/{id}                     {nightly?, options?} → the check's Summary
POST   /api/checks/{id}/run                 → 202 {queued}
DELETE /api/checks/{id}/run                 cancel a queued run → 204; 409 when not queued
POST   /api/checks/pause | /api/checks/resume
GET    /api/checks/{id}/findings            ?state=open|dismissed → {version, check, findings, total}
POST   /api/checks/{id}/dismiss             {ids[]} → {changed}
POST   /api/checks/{id}/undismiss           {ids[]} → {changed}
POST   /api/checks/{id}/quarantine          {items: [{id, remove: [rel_path…]}]} → {moved, bytes, left: [{rel_path, reason}]}
GET    /api/quarantine                      {files, bytes, batches: [{batch, check_id, day, files: [...], bytes}], last_purge?: {started_at, finished_at, files, done, bytes, missing, left, stopped?, error?}}
POST   /api/quarantine/restore              {ids[]} → {restored, left}
POST   /api/quarantine/purge/preview        {ids[]} → {purgeable, bytes, kept_gone: [...], kept_changed: [...], last_good: [...], both_damaged: [...], missing, reads, read_bytes}
POST   /api/quarantine/purge                {ids[]} → 202 {queued}; 409 `purging` when one is queued or running. Progress: Status.running.check = "purge"
DELETE /api/quarantine/purge                stop it, or take it off the queue → 204; 409 when there is none
```

Every changing request needs `X-SD2NAS: 1` (the guard). Errors are `{"error": sentence, "code"?}`. Bodies ≤ 4 MiB.

### UI

- **Archive page:** a Checks card under the index card (one 44 px row per check with its count, "Not run yet" before a first run, the quarantine total and which checks run nightly). The nav badge adds the open broken files, silent damage and damaged pictures (possible findings don't count).
- **`/archive/checks`:** the Quarantine card, then one card per check under a heading (Damaged or missed files, Dates and folders, Duplicates and names; `SECTIONS` in `web/src/lib/checks.js`): status pill ("Last run failed" or "Last run stopped" when that run listed nothing and so says nothing about the archive), Run now, Review N →, Run nightly, last run, Settings where the check has options, and the running check's phases, bar and current file (Pause/Resume; a queued check shows Cancel).
- **`/archive/checks/<id>`:** the check's review layout (screens 03, 05–08): Open/Possible/Dismissed chips, `SelectionBar`, groups headed by folder (folder pair for duplicates), Quarantine and Dismiss.
- **`/archive/checks/quarantine`:** batches by day and check, Restore all, Purge…, per-file selection; the purge dialog (red) lists any kept copy that's gone, changed or damaged, and says when both copies are. A running purge shows its progress with Pause and Stop; what it left stays listed with the reasons.
- Styles: the Designer's `checks.css` as `web/src/checks.css` (mockup-only rules dropped).

## Decisions

1. **One check runs at a time**, in a queue. The header pass is shared, so running Broken files then Bad dates reads each file once.
2. **The checks never block an import or a promote.** They wait between files, like the indexer.
3. **Quarantine is a rename, never a copy.** A different filesystem is refused with a sentence, so nothing is ever half-copied out of the archive.
4. **Findings are re-validated at action time**, not trusted: the file's size and modified time, and the kept copy, are checked under the folder lock right before each move. A finding whose files changed is left in place and counted in the result.
5. **Restoring is always possible** while the file is in quarantine; restoring into a path that is taken is refused for that file.
6. **No automatic purge.** Purge asks for confirmation and states the space freed and that it can't be undone.
7. **Nightly is off for every check by default** and is a per-check setting stored in the catalog.
8. **The badge** counts open broken files, silent damage and damaged pictures, possible ones left out (on top of the existing "changed since indexed" count): the checks that suggest real loss.

## Out of scope

- Editing or renaming anything in `Archive/` (bad dates and folder mismatches only say where to fix them).
- Near-duplicate search across the whole archive; short videos; non-media files; screenshots.
- A per-file history of quarantine actions beyond what is in quarantine now.

## Verification

- `gofmt -l .`, `go vet ./...`, `go test ./...` (catalog migrations and queries, the header reader on synthesized files, each check, quarantine/restore/purge on temp dirs including the safety rules, the API).
- `npm test` (the pure helpers in `web/src/lib/checks.js`) and `npm run build` in `web/`.
- A local run against a synthesized archive, with screenshots of the Archive card, the checks list, each review page and quarantine at desktop and phone widths.
