package catalog

// migrations[i] upgrades a database from user_version i to i+1. Append only;
// never edit a migration that has shipped.
var migrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15}

const schemaV1 = `
CREATE TABLE ingests (
  id             INTEGER PRIMARY KEY,
  card_path      TEXT NOT NULL,
  card_label     TEXT NOT NULL DEFAULT '',
  card_uuid      TEXT NOT NULL DEFAULT '',     -- filesystem UUID (the reader's SERIAL is shared by every card)
  card_size      INTEGER NOT NULL DEFAULT 0,   -- bytes of media files found
  started_at     TEXT NOT NULL,
  finished_at    TEXT,
  status         TEXT NOT NULL CHECK (status IN ('queued','running','done','failed','refused','cancelled')),
  seen           INTEGER NOT NULL DEFAULT 0,
  new            INTEGER NOT NULL DEFAULT 0,
  in_archive     INTEGER NOT NULL DEFAULT 0,
  in_staging     INTEGER NOT NULL DEFAULT 0,
  seen_before    INTEGER NOT NULL DEFAULT 0,
  failed         INTEGER NOT NULL DEFAULT 0,
  unsupported    INTEGER NOT NULL DEFAULT 0,
  unsupported_exts TEXT NOT NULL DEFAULT '', -- JSON array of the unsupported files' distinct extensions; '' = none
  clock_warnings INTEGER NOT NULL DEFAULT 0,
  safe_to_format INTEGER NOT NULL DEFAULT 0,
  error          TEXT NOT NULL DEFAULT ''
);

-- One row per unique file content ever seen, whether imported or indexed.
CREATE TABLE assets (
  sha256        BLOB PRIMARY KEY CHECK (length(sha256) = 32),
  size          INTEGER NOT NULL,
  kind          TEXT NOT NULL CHECK (kind IN ('image','raw','video')),
  capture_time  TEXT,                         -- local wall clock as named, 2006-01-02T15:04:05
  tz_offset     TEXT NOT NULL DEFAULT '',     -- EXIF OffsetTimeOriginal, if any
  state         TEXT NOT NULL CHECK (state IN ('staged','archived','culled','missing')),
  rel_path      TEXT,                         -- slash-separated, relative to /photos; NULL when culled
  mtime         INTEGER,                      -- UnixNano of the stored file, for cheap rescans
  first_ingest  INTEGER REFERENCES ingests(id),  -- NULL if found by the indexer
  updated_at    TEXT NOT NULL
);
CREATE INDEX assets_path ON assets(rel_path);

-- Quick fingerprints, many-to-one, never deleted (§6 "aliases").
CREATE TABLE fingerprints (
  quick_fp  BLOB NOT NULL CHECK (length(quick_fp) = 32),
  sha256    BLOB NOT NULL REFERENCES assets(sha256),
  PRIMARY KEY (quick_fp, sha256)
);

-- Content that used to be an asset but changed in place.
CREATE TABLE aliases (
  old_sha256 BLOB PRIMARY KEY CHECK (length(old_sha256) = 32),
  sha256     BLOB NOT NULL REFERENCES assets(sha256),
  seen_at    TEXT NOT NULL
);

-- What happened to each file on the card.
CREATE TABLE ingest_files (
  ingest_id  INTEGER NOT NULL REFERENCES ingests(id),
  card_path  TEXT NOT NULL,                   -- slash-separated, relative to the card root
  size       INTEGER NOT NULL,
  quick_fp   BLOB,
  sha256     BLOB,
  outcome    TEXT NOT NULL CHECK (outcome IN ('new','in_archive','in_staging','seen_before','failed','unsupported')),
  error      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX ingest_files_ingest ON ingest_files(ingest_id);

CREATE TABLE clock_warnings (
  ingest_id  INTEGER NOT NULL REFERENCES ingests(id),
  card_path  TEXT NOT NULL,
  sha256     BLOB,
  kind       TEXT NOT NULL CHECK (kind IN ('future','reset_default','gps_mismatch')),
  detail     TEXT NOT NULL
);
CREATE INDEX clock_warnings_ingest ON clock_warnings(ingest_id);

CREATE TABLE staging_folders (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL UNIQUE,            -- directory name under Staging/
  dates      TEXT NOT NULL,                   -- JSON array of YYYY-MM-DD it covers, sorted
  created_at TEXT NOT NULL
);

CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`

// schemaV2 (M4): "Forget this import" marks the ingest instead of deleting
// it, and forgetting finds an import's assets by first_ingest.
const schemaV2 = `
ALTER TABLE ingests ADD COLUMN forgotten_at TEXT;   -- set by "Forget this import"; NULL = never
CREATE INDEX assets_first_ingest ON assets(first_ingest);
-- Forgetting deletes per asset: keep those deletes (and the foreign-key checks) off full scans.
CREATE INDEX fingerprints_sha256 ON fingerprints(sha256);
CREATE INDEX aliases_sha256 ON aliases(sha256);

-- Folder ids are never reused (a lock or a waiter may still hold a deleted
-- folder's id): rebuild staging_folders with AUTOINCREMENT, keeping every id.
CREATE TABLE staging_folders_new (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL UNIQUE,
  dates      TEXT NOT NULL,
  created_at TEXT NOT NULL
);
INSERT INTO staging_folders_new (id, name, dates, created_at) SELECT id, name, dates, created_at FROM staging_folders;
DROP TABLE staging_folders;
ALTER TABLE staging_folders_new RENAME TO staging_folders;
`

// schemaV3 (M5): the archive indexer. Imports record files whose archive
// copy is missing; the indexer keeps duplicate paths, in-place changes,
// when it last read each file, and its scan history; promotes record when
// they happened.
const schemaV3 = `
ALTER TABLE ingests ADD COLUMN missing INTEGER NOT NULL DEFAULT 0;  -- files whose archive copy is missing (block safe_to_format)

-- SQLite can't change a CHECK constraint: rebuild ingest_files with the
-- 'missing' outcome, keeping rowids (IngestFiles orders by rowid).
CREATE TABLE ingest_files_new (
  ingest_id  INTEGER NOT NULL REFERENCES ingests(id),
  card_path  TEXT NOT NULL,
  size       INTEGER NOT NULL,
  quick_fp   BLOB,
  sha256     BLOB,
  outcome    TEXT NOT NULL CHECK (outcome IN ('new','in_archive','in_staging','seen_before','failed','unsupported','missing')),
  error      TEXT NOT NULL DEFAULT ''
);
INSERT INTO ingest_files_new (rowid, ingest_id, card_path, size, quick_fp, sha256, outcome, error)
  SELECT rowid, ingest_id, card_path, size, quick_fp, sha256, outcome, error FROM ingest_files;
DROP TABLE ingest_files;
ALTER TABLE ingest_files_new RENAME TO ingest_files;
CREATE INDEX ingest_files_ingest ON ingest_files(ingest_id);
CREATE INDEX ingest_files_sha256 ON ingest_files(sha256);

ALTER TABLE assets ADD COLUMN checked_at TEXT;   -- the indexer last read the file at rel_path then; NULL = never
ALTER TABLE assets ADD COLUMN promoted_at TEXT;  -- set by promote; "Recently promoted" orders by it
UPDATE assets SET promoted_at = updated_at WHERE state = 'archived' AND first_ingest IS NOT NULL;

-- Other archive paths holding the content of an archived asset (an asset
-- has one rel_path). No foreign key: a copy can outlive its asset (Forget
-- deletes staged and culled ones); the indexer resolves such a copy again.
CREATE TABLE archive_copies (
  rel_path   TEXT PRIMARY KEY,
  sha256     BLOB NOT NULL CHECK (length(sha256) = 32),
  size       INTEGER NOT NULL,
  mtime      INTEGER NOT NULL,
  checked_at TEXT NOT NULL
);
CREATE INDEX archive_copies_sha256 ON archive_copies(sha256);

-- "Changed since indexed": archive files whose content changed in place,
-- until accepted. One row per path; a re-change gets a new id.
CREATE TABLE archive_changes (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  rel_path   TEXT NOT NULL UNIQUE,
  old_sha256 BLOB NOT NULL CHECK (length(old_sha256) = 32),
  sha256     BLOB NOT NULL CHECK (length(sha256) = 32),
  old_size   INTEGER NOT NULL,
  size       INTEGER NOT NULL,
  indexed_at TEXT NOT NULL,                 -- when the old content was last indexed
  changed_at TEXT NOT NULL
);

-- Indexer passes and nightly backups; result is JSON owned by internal/indexer.
-- A pass with NULL finished_at is running (or the process died).
CREATE TABLE archive_scans (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  kind          TEXT NOT NULL CHECK (kind IN ('manual','nightly','backup')),
  reread        INTEGER NOT NULL DEFAULT 0,   -- a full re-index: files not checked since reread_before are re-read
  reread_before TEXT,
  started_at    TEXT NOT NULL,
  finished_at   TEXT,
  complete      INTEGER NOT NULL DEFAULT 0,   -- ran to the end; an incomplete re-index is continued by the next pass
  result        TEXT NOT NULL DEFAULT ''
);
`

// schemaV4 (M6): notices for the Unraid host — a stale staging folder, a
// failed catalog backup, files missing from the archive. The card script
// takes them (POST /api/notifications/take) and hands them to Unraid's
// notify. key is unique, so a restart never queues the same event twice.
const schemaV4 = `
CREATE TABLE notifications (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  key        TEXT NOT NULL UNIQUE,
  level      TEXT NOT NULL CHECK (level IN ('normal','warning','alert')),
  message    TEXT NOT NULL,
  created_at TEXT NOT NULL,
  taken_at   TEXT              -- NULL = waiting for the card script
);
CREATE INDEX notifications_pending ON notifications(taken_at, id);
`

// schemaV5 (M7): "Re-import missing files". A row asks the next import of
// a card holding this content to copy it into Staging again. No foreign
// key: a request counts only while its asset is missing and was marked
// missing before the request; RequestRestore and RestoreRequested clear
// the rest.
const schemaV5 = `
CREATE TABLE restore_requests (
  sha256       BLOB PRIMARY KEY CHECK (length(sha256) = 32),
  requested_at TEXT NOT NULL
);
`

// schemaV6 (M8): archive checks. A check lists findings for the owner to
// review; acting on one moves files into a quarantine folder outside
// Archive/ until the owner restores or purges them. asset_meta caches what
// the checks' header pass read from each content hash, so later runs only
// read new content. JSON columns are owned by internal/checks.
const schemaV6 = `
CREATE TABLE check_config (
  check_id TEXT PRIMARY KEY,
  nightly  INTEGER NOT NULL DEFAULT 0,   -- run after the nightly archive pass
  options  TEXT NOT NULL DEFAULT ''      -- JSON; '' = the check's defaults
);

-- A run with NULL finished_at is running (or the process died).
CREATE TABLE check_runs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  check_id    TEXT NOT NULL,
  trigger     TEXT NOT NULL CHECK (trigger IN ('manual','nightly')),
  started_at  TEXT NOT NULL,
  finished_at TEXT,
  result      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX check_runs_check ON check_runs(check_id, id);

-- key is stable across runs, so a dismissed finding stays dismissed.
CREATE TABLE check_findings (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  check_id   TEXT NOT NULL,
  key        TEXT NOT NULL,
  state      TEXT NOT NULL CHECK (state IN ('open','dismissed','resolved')),
  possible   INTEGER NOT NULL DEFAULT 0,  -- the check is less sure: never preselected
  folder     TEXT NOT NULL DEFAULT '',    -- what the review page groups by
  data       TEXT NOT NULL,
  found_at   TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (check_id, key)
);
CREATE INDEX check_findings_state ON check_findings(check_id, state);

-- What the header pass read from one content hash; reader is the version of
-- the reader that wrote the row (an older one is read again).
CREATE TABLE asset_meta (
  sha256        BLOB PRIMARY KEY CHECK (length(sha256) = 32),
  reader        INTEGER NOT NULL,
  read_at       TEXT NOT NULL,
  problem       TEXT NOT NULL DEFAULT '' CHECK (problem IN ('','empty','truncated','unreadable')),
  detail        TEXT NOT NULL DEFAULT '',
  expected_size INTEGER NOT NULL DEFAULT 0   -- truncated: the size the file's own layout asks for; 0 = unknown
);

-- Files a check moved out of Archive/, until restored or purged. qpath is
-- relative to the photos root. kept_* is the copy the file was removed in
-- favour of (NULL when none); asset_culled: the move culled the asset (no
-- other archive copy), so a restore makes it archived again.
CREATE TABLE quarantine (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  check_id       TEXT NOT NULL,
  day            TEXT NOT NULL,             -- YYYY-MM-DD, the folder under Quarantine/
  sha256         BLOB NOT NULL CHECK (length(sha256) = 32),
  rel_path       TEXT NOT NULL,
  qpath          TEXT NOT NULL UNIQUE,
  size           INTEGER NOT NULL,
  mtime          INTEGER NOT NULL,
  kept_sha256    BLOB,
  kept_rel_path  TEXT,
  asset_culled   INTEGER NOT NULL DEFAULT 0,
  quarantined_at TEXT NOT NULL
);
CREATE INDEX quarantine_sha256 ON quarantine(sha256);
`

// schemaV7 (M8): the metadata pass. The header pass also reads the EXIF or
// video header: capture time, camera, pixel size, the Software tag and a
// video's duration, and the HEIC/JPG check stores each picture's dHash.
// Rows written before (reader 1) are read again.
const schemaV7 = `
ALTER TABLE asset_meta ADD COLUMN capture_time   TEXT;                       -- EXIF or mvhd wall clock, 2006-01-02T15:04:05; NULL = none
ALTER TABLE asset_meta ADD COLUMN capture_source TEXT NOT NULL DEFAULT '';   -- exif | mvhd | ''
ALTER TABLE asset_meta ADD COLUMN camera         TEXT NOT NULL DEFAULT '';
ALTER TABLE asset_meta ADD COLUMN width          INTEGER NOT NULL DEFAULT 0;
ALTER TABLE asset_meta ADD COLUMN height         INTEGER NOT NULL DEFAULT 0;
ALTER TABLE asset_meta ADD COLUMN software       TEXT NOT NULL DEFAULT '';
ALTER TABLE asset_meta ADD COLUMN duration       REAL NOT NULL DEFAULT 0;    -- seconds (video)
ALTER TABLE asset_meta ADD COLUMN dhash          TEXT NOT NULL DEFAULT '';   -- 16 hex digits; '' = not computed
`

// schemaV8 (M8 review): a quarantine row is written as pending before its
// file is moved and confirmed after, so a stop between the two leaves a
// trace: at startup the checks move a pending row's file back.
const schemaV8 = `
ALTER TABLE quarantine ADD COLUMN pending INTEGER NOT NULL DEFAULT 0;
`

// schemaV9 (MYPR-586): archive changes. A changeset is one action on one
// folder, started from a check's finding: its steps are planned (the
// preview), then each is journalled as pending before it runs and done
// after, in the same transaction as the catalog paths it moves. A finding a
// changeset fixed is 'fixed' (the Fixed tab) until the change is reverted;
// SQLite can't change a CHECK constraint, so check_findings is rebuilt,
// keeping every id.
const schemaV9 = `
CREATE TABLE check_findings_new (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  check_id   TEXT NOT NULL,
  key        TEXT NOT NULL,
  state      TEXT NOT NULL CHECK (state IN ('open','dismissed','resolved','fixed')),
  possible   INTEGER NOT NULL DEFAULT 0,
  folder     TEXT NOT NULL DEFAULT '',
  data       TEXT NOT NULL,
  found_at   TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (check_id, key)
);
INSERT INTO check_findings_new (id, check_id, key, state, possible, folder, data, found_at, updated_at)
  SELECT id, check_id, key, state, possible, folder, data, found_at, updated_at FROM check_findings;
DROP TABLE check_findings;
ALTER TABLE check_findings_new RENAME TO check_findings;
CREATE INDEX check_findings_state ON check_findings(check_id, state);

-- input and the steps are owned by internal/archiveops; finding_id is the
-- finding the changeset fixes (NULL: none). log is the undo log's path
-- below the photos root ('' until written).
CREATE TABLE changesets (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  action      TEXT NOT NULL,
  check_id    TEXT NOT NULL,
  finding_id  INTEGER,
  finding_key TEXT NOT NULL DEFAULT '',
  title       TEXT NOT NULL,
  input       TEXT NOT NULL DEFAULT '',
  state       TEXT NOT NULL CHECK (state IN ('planned','applying','applied','reverting','reverted','skipped')),
  created_at  TEXT NOT NULL,
  applied_at  TEXT,
  reverted_at TEXT,
  log         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX changesets_finding ON changesets(finding_id);
CREATE INDEX changesets_state ON changesets(state);

-- One step of a changeset, in order. sha256 is a file's content hash, or
-- for a folder a digest of what the catalog lists under it; size and files
-- are its bytes and file count. A step goes planned -> pending -> done (or
-- skipped, with a reason), and on revert done -> undoing -> undone.
CREATE TABLE changeset_steps (
  changeset_id INTEGER NOT NULL REFERENCES changesets(id) ON DELETE CASCADE,
  seq          INTEGER NOT NULL,
  op           TEXT NOT NULL,
  dir          INTEGER NOT NULL DEFAULT 0,
  from_path    TEXT NOT NULL,
  to_path      TEXT NOT NULL,
  sha256       TEXT NOT NULL DEFAULT '',
  size         INTEGER NOT NULL DEFAULT 0,
  files        INTEGER NOT NULL DEFAULT 0,
  state        TEXT NOT NULL CHECK (state IN ('planned','pending','done','skipped','undoing','undone')),
  reason       TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (changeset_id, seq)
);
`

// schemaV10 (MYPR-587): file renames. A step's grp ties steps that must
// run together or not at all (a RAW and its JPG, a Live Photo and its
// MOV): 0 is a step on its own. A step that went back and has to follow
// its group forward again is journalled as redoing (undone -> redoing ->
// done); SQLite can't change a CHECK constraint, so changeset_steps is
// rebuilt. rename_never lists the folders whose files the owner said never
// to rename (the Old file names check); it lives outside the findings, so a
// finding dropped by a run or a revert can't lose it, and it follows a
// folder rename.
const schemaV10 = `
CREATE TABLE changeset_steps_new (
  changeset_id INTEGER NOT NULL REFERENCES changesets(id) ON DELETE CASCADE,
  seq          INTEGER NOT NULL,
  op           TEXT NOT NULL,
  dir          INTEGER NOT NULL DEFAULT 0,
  from_path    TEXT NOT NULL,
  to_path      TEXT NOT NULL,
  sha256       TEXT NOT NULL DEFAULT '',
  size         INTEGER NOT NULL DEFAULT 0,
  files        INTEGER NOT NULL DEFAULT 0,
  grp          INTEGER NOT NULL DEFAULT 0,
  state        TEXT NOT NULL CHECK (state IN ('planned','pending','done','skipped','undoing','undone','redoing')),
  reason       TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (changeset_id, seq)
);
INSERT INTO changeset_steps_new (changeset_id, seq, op, dir, from_path, to_path, sha256, size, files, state, reason)
  SELECT changeset_id, seq, op, dir, from_path, to_path, sha256, size, files, state, reason FROM changeset_steps;
DROP TABLE changeset_steps;
ALTER TABLE changeset_steps_new RENAME TO changeset_steps;
CREATE TABLE rename_never (
  folder TEXT PRIMARY KEY,
  set_at TEXT NOT NULL
);
`

// schemaV11 (MYPR-588): rewrites. A rewrite step (Shift times on an archive
// folder) changes a file's content: exiftool writes a new copy, the
// original goes to quarantine and the copy takes its place. Its journal
// keeps where the original went (qpath), the copy's content hash and size
// (new_sha256, new_size; sha256 and size stay the original's), the
// asset's capture_time before the change (capture_before), and on revert
// where the edited copy went (back_qpath). note is a planner's line about
// a step for the preview (a file's old and new capture time); a
// changeset's notes are the files its plan left alone, and why (JSON).
// A quarantine row's changeset_id ties it to the change that moved it
// there: only that change's Revert brings it back.
const schemaV11 = `
ALTER TABLE changeset_steps ADD COLUMN note           TEXT NOT NULL DEFAULT '';
ALTER TABLE changeset_steps ADD COLUMN qpath          TEXT NOT NULL DEFAULT '';
ALTER TABLE changeset_steps ADD COLUMN new_sha256     TEXT NOT NULL DEFAULT '';
ALTER TABLE changeset_steps ADD COLUMN new_size       INTEGER NOT NULL DEFAULT 0;
ALTER TABLE changeset_steps ADD COLUMN back_qpath     TEXT NOT NULL DEFAULT '';
ALTER TABLE changeset_steps ADD COLUMN capture_before TEXT NOT NULL DEFAULT '';
ALTER TABLE changesets ADD COLUMN notes TEXT NOT NULL DEFAULT '';
ALTER TABLE quarantine ADD COLUMN changeset_id INTEGER;
CREATE INDEX quarantine_changeset ON quarantine(changeset_id) WHERE changeset_id IS NOT NULL;
`

// schemaV12 (MYPR-608): a change that fixes several findings at once (Set
// date on Bad capture dates: one photo, one finding, many in a change).
// A step's finding_id is the finding it fixes (NULL: the changeset's own,
// changesets.finding_id): once the change is applied, each finding whose
// step is done is fixed, and a revert opens them all again.
const schemaV12 = `
ALTER TABLE changeset_steps ADD COLUMN finding_id INTEGER;
CREATE INDEX changeset_steps_finding ON changeset_steps(finding_id) WHERE finding_id IS NOT NULL;
`

// schemaV13 (MYPR-652): silent damage. A row says the file at rel_path no
// longer reads as the content the catalog has for it (sha256), although its
// size and modified time didn't change: found_sha256 is what it reads as,
// NULL when it can't be read (a disk error). It counts only while rel_path
// is still catalogued with that content, size and time, so replacing or
// accepting the file settles it. verified_at is when a file was last read in
// full and matched its hash (NULL: not since it was indexed); checked_at
// also moves when a file is indexed, moved or found damaged. A quarantined
// file has both: one that matches may be the last healthy copy.
const schemaV13 = `
CREATE TABLE archive_damage (
  rel_path     TEXT PRIMARY KEY,
  sha256       BLOB NOT NULL CHECK (length(sha256) = 32),
  found_sha256 BLOB CHECK (length(found_sha256) = 32),
  size         INTEGER NOT NULL,
  mtime        INTEGER NOT NULL,
  found_at     TEXT NOT NULL,
  checked_at   TEXT NOT NULL
);
CREATE INDEX archive_damage_sha256 ON archive_damage(sha256);
ALTER TABLE assets         ADD COLUMN verified_at TEXT;
ALTER TABLE archive_copies ADD COLUMN verified_at TEXT;
ALTER TABLE quarantine     ADD COLUMN checked_at  TEXT;
ALTER TABLE quarantine     ADD COLUMN verified_at TEXT;
`

// schemaV14 (MYPR-652): damaged pictures. What reading a photo's picture all
// the way through told, once per content hash and version of the check
// (decoder). verdict is ok, damaged, possible or unchecked (SD2NAS can't
// tell); detail holds the check's codes for why. The first run takes hours,
// so each result is stored as it comes. again says why the next run tries the
// photo once more, after those it never read: 'stopped' (a decoder was, so
// the result is worth less) or 'error' (the photo was skipped because of an
// error; decoder is 0, and verdict means nothing unless an earlier version's).
const schemaV14 = `
CREATE TABLE picture_checks (
  sha256     BLOB PRIMARY KEY CHECK (length(sha256) = 32),
  decoder    INTEGER NOT NULL,
  checked_at TEXT NOT NULL,
  verdict    TEXT NOT NULL CHECK (verdict IN ('ok','damaged','possible','unchecked')),
  detail     TEXT NOT NULL DEFAULT '',
  again      TEXT NOT NULL DEFAULT '' CHECK (again IN ('','stopped','error'))
);
`

// schemaV15 (MYPR-652): the GPS clock check. gps_time is the GPS date and
// time (UTC) a photo's EXIF holds, NULL when it has none; tz_offset is the
// time zone its capture time is in as the file gives it ("+02:00"), ” when
// it doesn't. Rows from before are read again (asset_meta.reader), and stay
// in use until then.
const schemaV15 = `
ALTER TABLE asset_meta ADD COLUMN gps_time  TEXT;
ALTER TABLE asset_meta ADD COLUMN tz_offset TEXT NOT NULL DEFAULT '';
`
