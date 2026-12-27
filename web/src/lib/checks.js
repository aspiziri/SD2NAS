// Pure helpers for Archive → Checks (M8): no DOM and no Svelte, tested with node --test.
// `sum` is a check's Summary, `st` the checks Status, `f` a Finding, `p` the running Progress.
import { formatBytes, formatCount, formatWhen } from './format.js';
import { plural, joinList } from './messages.js';

// SECTIONS head the checks on the Checks page, in order.
export const SECTIONS = [
  { key: 'files', title: 'Damaged or missed files', icon: 'shield' },
  { key: 'dates', title: 'Dates and folders', icon: 'calendar' },
  { key: 'names', title: 'Duplicates and names', icon: 'list' },
];

// areOpen reports whether findings, the ones the page shows, are the open
// ones. On the Dismissed and Fixed tabs they aren't, so a summary, which is
// about what is open, can't take its numbers from them.
const areOpen = (sum, findings) => findings.every((f) => (f.state ?? 'open') === 'open') && (findings.length > 0 || !sum.open);

// countIn counts a check's open findings, and their folders when they are the
// ones shown: "3 pairs in 2 folders". inFolders is that for one finding per file.
const countIn = (sum, findings, ...unit) =>
  plural(sum.open, ...unit) + (areOpen(sum, findings) ? ` in ${plural(new Set(findings.map((f) => f.folder)).size, 'folder', 'folders')}` : '');
const inFolders = (sum, findings) => countIn(sum, findings, 'file', 'files');

// possibleOf ends a summary with how many of what is open is only possible.
const possibleOf = (sum) => (!sum.possible ? '' : sum.possible < sum.open ? `, ${formatCount(sum.possible)} of them possible` : ', possible only');

// FOLDER_GROUPS are a folder/date mismatch's groups (Finding.group), the most urgent first.
export const FOLDER_GROUPS = [
  { key: 'impossible', title: 'Not a real date', note: "The date in the name can't exist, so SD2NAS can't compare the photos with it." },
  { key: 'year', title: 'Wrong year', note: 'About a year or more off: a mistyped year, or a camera clock that was reset.' },
  { key: 'month', title: 'Wrong month', note: 'A month or more off: usually a mistyped month.' },
  { key: 'days', title: 'Days off', note: 'Two to 31 days off: a typo, or a trip filed under its last day.' },
  { key: 'utc', title: 'Off by one day (UTC)', note: "Named after the photos' UTC date, as an iPhone's file names give it. Quick to fix, and the least urgent." },
];

// SILENT_GROUPS are Silent damage's groups (Finding.group), the most urgent first.
export const SILENT_GROUPS = [
  { key: 'none', title: 'No healthy copy', note: 'Nothing else in the archive matches. Look on the card or in another backup.' },
  { key: 'healthy', title: 'Healthy copy found', note: 'Another copy still matches.' },
];

// What the UI says about each check, in the order it lists them (the server's
// order is the nightly queue's). section: its SECTIONS key. unit: what a
// finding counts (one, many). empty: what the page says when a run found
// nothing. groups: the sections its findings are split into (Finding.group).
// bad: its count is red and in the Archive badge: it may mean a lost photo.
// partial: a run reads only part of the archive (sum.coverage says how much
// so far), and a stopped run keeps what it read.
// rereads: a run compares nothing until every photo's header is read, once
// more after an update; sum.coverage says how far that is.
// resumes: a run goes on where the last one stopped or ran out of time, and
// its findings are listed while it runs (sum.coverage counts photos).
export const CHECKS = {
  broken: {
    section: 'files',
    title: 'Broken files',
    empty: 'No broken files found',
    blurb: 'Empty, cut-short or unreadable photos and videos.',
    unit: ['file', 'files'],
    noun: ['file', 'files'],
    quarantine: true,
    lead: "Removing a broken file doesn't bring the photo back. If the card or another backup still has it, copy that over the broken one, then run this check again. Nothing here is selected for you.",
    leadClass: 'warn',
    aside: "Files the archive index couldn't read at all (a disk read error) aren't listed here: they show up under the last scan's problems on the Archive page.",
    headers: true, // reads file headers (the first run reads every file)
    bad: true,
  },
  silent_damage: {
    section: 'files',
    title: 'Silent damage',
    empty: 'No silent damage found so far',
    blurb: 'Files whose contents changed although their size and modified time didn’t. Reads a part of the archive on each run, the files checked longest ago first.',
    unit: ['file', 'files'],
    groups: SILENT_GROUPS,
    bad: true,
    partial: true,
    lead: 'The contents of these files changed, but their size and modified time didn’t, so it’s unlikely anyone edited them. SD2NAS changes nothing here: replace the damaged file yourself with a healthy copy or a backup, then rescan the archive and run this check again. Until then, a card that holds the original isn’t safe to format, even if you delete the damaged file. Dismiss only hides a file here; it doesn’t make the card safe. If you did change a file on purpose, update its modified time, then rescan the archive: SD2NAS accepts the new contents.',
    leadClass: 'warn',
    aside: 'Thumbnails are here to tell files apart. They may have been made before the damage, so a good thumbnail doesn’t mean a good file.',
    options: [{ key: 'cycle_days', type: 'int', min: 7, max: 365, label: 'Read the whole archive once every', suffix: 'runs',
      help: 'With Run nightly on, that’s the number of days. Fewer runs mean each one reads more and takes longer.' }],
  },
  damaged_pictures: {
    section: 'files',
    title: 'Damaged pictures',
    empty: 'No damaged pictures found',
    blurb: 'Photos whose file looks whole but whose picture can’t be read all the way through.',
    unit: ['photo', 'photos'],
    headers: true,
    possible: true,
    bad: true,
    resumes: true,
    lead: 'SD2NAS changes nothing here. If the card or a backup has a good copy, copy it over the damaged one, rescan the archive, then run this check again. Possible ones may be fine: open the photo itself at full size, and dismiss it if it looks right.',
    leadClass: 'warn',
    aside: 'In RAW files SD2NAS looks for blank gaps and checks the built-in preview, but it doesn’t open the RAW picture itself, so a RAW file that isn’t listed can still be damaged. HEIC photos are listed as possible at most. Videos aren’t checked. Thumbnails may have been made before the damage.',
    options: [{ key: 'minutes', type: 'int', min: 10, max: 1440, label: 'Stop a run after', suffix: 'minutes',
      help: 'It keeps what it has checked, and the next run carries on from there. With Run nightly on, that’s the next night. Time spent paused doesn’t count.' }],
    summary: (sum) => plural(sum.open, 'photo', 'photos') + possibleOf(sum),
  },
  unsupported_formats: {
    section: 'files',
    title: 'Unsupported formats',
    empty: 'No unsupported photos or videos found',
    blurb: 'Photos and videos in the archive that SD2NAS doesn’t index, so no other check covers them.',
    unit: ['folder', 'folders'],
    // Findings are a folder and a format each, so the folders are counted
    // from the list, and the formats where only the summary is known.
    count: (sum) => plural(Object.keys(sum.groups ?? {}).length || sum.open, 'format', 'formats'),
    lead: 'SD2NAS doesn’t index these formats: it can’t tell whether these files are duplicated, broken or already backed up from a card. The files themselves are untouched. Dismiss the folders you don’t need covered: more files of that format there won’t be pointed out.',
    aside: 'Only photo and video formats SD2NAS knows by their extension are listed. Folders and files the archive scan skips (Settings) are left out here too.',
    summary: (sum, findings) => {
      const open = findings.filter((f) => f.state === 'open');
      if (open.length !== sum.open) return CHECKS.unsupported_formats.count(sum);
      return `${plural(open.reduce((n, f) => n + f.total, 0), 'file', 'files')} in ${plural(new Set(open.map((f) => f.folder)).size, 'folder', 'folders')}`;
    },
  },
  bad_dates: {
    section: 'dates',
    title: 'Bad capture dates',
    empty: 'No bad capture dates found',
    blurb: "Photos and videos dated at a camera's reset default or in the future, and photos with no date.",
    unit: ['file', 'files'],
    headers: true,
    // lead depends on the master switch (the findings' `changes`): Set date (MYPR-608) needs it.
    lead: ({ changes }) => (changes
      ? 'Set date… corrects a photo’s or video’s capture date inside the file. Select several from one folder to move them all by the same amount. A photo with no date gets the date you give written into it, several a second apart in name order. The originals wait in quarantine and the Fixed tab can revert it. RAW files can’t be set here. Fix those in Capture One or Immich. Dismiss the ones that are fine as they are.'
      : 'Setting dates from here is off. Turn on “Let SD2NAS change the archive” in Settings, or fix the dates in Capture One or Immich, then run this check again. Dismiss the ones that are fine as they are.'),
    options: [{ key: 'no_date', type: 'bool', label: 'Also list photos with no date', help: 'Videos, PNG and GIF files are left out: they often carry no date.' }],
    summary: inFolders,
  },
  folder_dates: {
    section: 'dates',
    title: 'Folder/date mismatch',
    empty: 'No folder/date mismatches found',
    blurb: 'Folders whose name says one date while most of their photos say another, or whose date can’t exist.',
    unit: ['folder', 'folders'],
    groups: FOLDER_GROUPS,
    headers: true,
    // lead depends on the master switch (the findings' `changes`).
    lead: ({ changes }) => (changes
      ? 'Rename folder… shows the old and new paths before anything moves, and the Fixed tab can revert it. The cameras under each folder show whether its name is wrong or one camera\'s clock is: when it\'s a clock, Shift times… corrects that camera\'s dates inside its files, then run the check again. Dismiss folders that are right as they are.'
      : 'Renaming from here is off. Turn on “Let SD2NAS change the archive” in Settings, or copy the suggested name and rename the folder yourself, then run the check again. Dismiss folders that are right as they are.'),
    options: [{ key: 'span_days', type: 'int', min: 1, max: 366, label: 'A dated folder covers', suffix: 'days after its date',
      help: 'A trip filed under its first day stays a match. A month folder (YYYY-MM) covers its month.' }],
    summary: (sum) => [plural(sum.open, 'folder', 'folders'), groupCounts(sum, FOLDER_GROUPS)].filter(Boolean).join(': '),
  },
  stray_photos: {
    section: 'dates',
    title: 'Stray photos',
    empty: 'No stray photos found',
    blurb: 'Single photos and videos whose date doesn’t fit the folder they’re in.',
    unit: ['file', 'files'],
    headers: true,
    lead: 'Each file’s own date falls outside the dates its folder’s name covers. Where another folder fits, its path is shown so you can move the file yourself, then rescan the archive. How many days a folder covers is set under Folder/date mismatch. Dismiss the files that belong where they are.',
    summary: inFolders,
  },
  gps_clock: {
    section: 'dates',
    title: 'GPS clock mismatch',
    empty: 'No GPS clock mismatches found',
    blurb: 'Cameras whose clock disagreed with GPS time. Only covers photos that carry GPS time.',
    unit: ['camera', 'cameras'],
    headers: true,
    possible: true,
    rereads: true,
    // lead depends on the master switch (the findings' `changes`).
    lead: ({ changes }) => `These cameras’ clocks disagree with the GPS time in the same photos by more than 5 minutes. A difference of whole hours is usually a time zone, so those are listed as possible. ${changes
      ? 'Shift times… corrects a camera’s dates inside its files, and the Fixed tab can revert it. '
      : 'Correcting them from here is off: turn on “Let SD2NAS change the archive” in Settings. '}Dismiss the ones that are right as they are.`,
    aside: 'Older cameras don’t record a time zone. SD2NAS can’t notice when their clock is wrong by whole hours, and lists them as possible at most. Videos aren’t checked.',
    summary: (sum) => plural(sum.open, 'camera', 'cameras') + possibleOf(sum),
  },
  heic_jpg: {
    section: 'names',
    title: 'HEIC/JPG twins',
    empty: 'No HEIC/JPG twins found',
    blurb: 'JPG copies of HEIC originals, from the old conversion. Keeps the HEIC.',
    unit: ['pair', 'pairs'],
    quarantine: true,
    headers: true,
    possible: true, // the Possible chip: pairs left for you to look at
    preselect: true, // confident pairs start selected
    nounFor: (items) => (items.length && items.every((it) => it.remove.every(isJPGPath)) ? ['JPG', 'JPGs'] : ['file', 'files']),
    lead: 'Confident pairs are selected for you: same folder, same name, and the pictures match. Each keeps the HEIC original and quarantines the JPG copy. Possible pairs are left for you to look at.',
    keepLine: 'The file you keep in each pair stays where it is.',
    options: [{ key: 'other_folders', type: 'bool', label: 'Also look for twins in other folders',
      help: 'Matched by capture time, camera and size; always left for you to look at. Your converter wrote each JPG next to its HEIC, so the default already finds those.' }],
    summary: (sum, findings) => countIn(sum, findings, 'pair', 'pairs'),
  },
  duplicates: {
    section: 'names',
    title: 'Exact duplicates',
    empty: 'No exact duplicates found',
    blurb: 'The same file, byte for byte, in more than one folder. Keeps one copy.',
    unit: ['group', 'groups'],
    noun: ['copy', 'copies'],
    quarantine: true,
    keepLine: 'The copy you keep stays where it is.',
    summary: (sum, findings) => {
      if (!areOpen(sum, findings)) return plural(sum.open, 'group', 'groups');
      const files = findings.reduce((n, f) => n + f.members.length, 0);
      const bytes = findings.reduce((n, f) => n + f.bytes, 0);
      return `${plural(sum.open, 'group', 'groups')} · ${plural(files, 'file', 'files')} · removing the extra copies frees ${formatBytes(bytes)} once you purge`;
    },
  },
  old_names: {
    section: 'names',
    title: 'Old file names',
    empty: 'No old file names found',
    blurb: 'Files that still have the names they arrived with (IMG_1234.HEIC), not SD2NAS’s date and time.',
    unit: ['folder', 'folders'],
    headers: true,
    // lead depends on the master switch and on the check's own Rename switch (its actions).
    lead: ({ changes, actions }) => {
      if (actions) return 'Rename files… shows every old and new name before anything moves, and the Fixed tab can revert it. Names come from each file’s capture time, never from its old name (an iPhone’s are in UTC). Files that need your decision are left out, each folder says why; Rename anyway… takes them too.';
      if (changes) return 'This is a dry run: nothing here renames anything yet. Look over the folders and the report below, then turn on “Show the Rename buttons” in this check’s settings.';
      return 'This is a dry run: nothing here renames anything. Look over the folders and the report below. Renaming also needs “Let SD2NAS change the archive” in Settings.';
    },
    options: [{ key: 'rename', type: 'bool', label: 'Show the Rename buttons',
      help: 'Off until you have looked over a run and its report. Renaming also needs “Let SD2NAS change the archive” in Settings.' }],
    summary: (sum) => `${plural(sum.open, 'folder', 'folders')} with old file names`,
  },
};

// orderedChecks is summaries in the UI's order; a check the UI doesn't know comes last.
export function orderedChecks(sums) {
  const ids = Object.keys(CHECKS);
  const at = (c) => (ids.includes(c.id) ? ids.indexOf(c.id) : ids.length);
  return [...(sums ?? [])].sort((a, b) => at(a) - at(b));
}

// checkSections is summaries under SECTIONS' headings, those without a check left out.
export function checkSections(sums) {
  const last = SECTIONS.at(-1).key;
  const checks = orderedChecks(sums);
  return SECTIONS.map((x) => ({ ...x, checks: checks.filter((c) => (CHECKS[c.id]?.section ?? last) === x.key) })).filter((x) => x.checks.length);
}

export const checkTitle = (id) => CHECKS[id]?.title ?? id;

// skipped counts the photos an error kept a check from reading when it last tried.
const skipped = (sum) => sum?.coverage?.skipped ?? 0;

// unreadFolders counts the folders Unsupported formats couldn't list in its last run.
const unreadFolders = (sum) => sum?.last?.unread_folders ?? 0;

// partly: files are left that a check never read, or skipped.
const partly = (sum) => unreadFolders(sum) > 0 || (sum.coverage?.checked ?? 0) < (sum.coverage?.files ?? 0) || skipped(sum) > 0;

// nothingFound words an empty result.
const nothingFound = (sum) => (partly(sum) ? 'Nothing found so far' : 'Nothing found');

// failed: the last run ended in an error, so it says nothing about the archive.
const failed = (sum) => !!sum.last?.error && !sum.last.stopped;

// cutShort: the last run was stopped before it listed anything. Headers it had
// yet to read may have been read since, by another check. (What a partial or
// resuming check found until then is listed.)
const cutShort = (sum) => !!sum.last?.stopped && !CHECKS[sum.id]?.partial && !CHECKS[sum.id]?.resumes;

// noVerdict words a last run that can't say nothing was found; '' when it can.
export const noVerdict = (sum) => (failed(sum) ? 'Last run failed' : cutShort(sum) ? 'Last run stopped' : '');

// countLabel is a summary's count as the Archive card shows it: "312 pairs",
// "Not run yet", "Last run failed", "Last run stopped", "Nothing found". A purge or another check
// can list damage before Silent damage ever ran, so what is open comes first.
export function countLabel(sum) {
  if (sum.open > 0) return CHECKS[sum.id]?.count?.(sum) ?? plural(sum.open, ...(CHECKS[sum.id]?.unit ?? ['finding', 'findings']));
  return noVerdict(sum) || (sum.last ? nothingFound(sum) : 'Not run yet');
}

// openClass colours what is open: red for damaged files, amber for the rest
// and for damage that is only possible.
const openClass = (sum) => (CHECKS[sum.id]?.bad && sum.open > (sum.possible ?? 0) ? 'bad' : 'warn');

// countClass colours that count; muted when none, unless the last run failed.
export const countClass = (sum) => (sum.open > 0 ? openClass(sum) : failed(sum) ? 'bad' : 'muted');

// photosDone is a resuming check's progress: "11,040 of 131,900 photos".
const photosDone = (done, total) => `${formatCount(done)} of ${plural(total, 'photo', 'photos')}`;

// unfinished: a resuming check was stopped, or ran out of time, with photos
// left that it can read itself.
export function unfinished(sum) {
  const c = sum?.coverage;
  return !!CHECKS[sum?.id]?.resumes && !!(sum.last?.stopped || sum.last?.time_up) && !!c && c.checked < c.files - (c.disk ?? 0);
}

// runLabel is the button that starts a check.
export const runLabel = (sum) => (unfinished(sum) ? 'Continue' : 'Run now');

// state is where a check stands in the list: running, paused, queued, or idle.
export function checkState(st, id) {
  const r = st?.running;
  if (r && r.check === id) return r.paused_by ? 'paused' : 'running';
  if (st?.queued?.includes(id)) return 'queued';
  return 'idle';
}

// statusPill is the pill next to a check's title: { text, cls } or null.
export function statusPill(st, sum) {
  const state = checkState(st, sum.id);
  if (state === 'running') return { text: 'Running', cls: 'acc' };
  if (state === 'paused') return { text: 'Paused', cls: 'warn' };
  if (state === 'queued') return { text: 'Queued', cls: '' };
  if (unfinished(sum)) return { text: `${coveragePercent(sum)}% checked`, cls: '' };
  if (sum.open > 0) return { text: `${formatCount(sum.open)} open`, cls: openClass(sum) };
  if (!sum.last) return { text: 'Not run yet', cls: '' };
  if (noVerdict(sum)) return { text: noVerdict(sum), cls: failed(sum) ? 'bad' : '' };
  if (skipped(sum)) return { text: `${formatCount(skipped(sum))} skipped`, cls: 'warn' };
  if (unreadFolders(sum)) return { text: `${plural(unreadFolders(sum), 'folder', 'folders')} not read`, cls: 'warn' };
  return { text: `✓ ${nothingFound(sum)}`, cls: 'ok' };
}

// runLine is the footer's last-run text.
export function runLine(sum, nightlyAt = '03:00') {
  const parts = [];
  if (sum.nightly) parts.push(`After the ${nightlyAt} archive scan`);
  if (sum.last) parts.push(`${sum.nightly ? 'last' : 'Last'} run ${formatWhen(sum.last.finished_at)}`);
  return parts.join(' · ');
}

// coverageLine is how much of the archive a partial check has read at least
// once: "41,200 of 148,210 files checked at least once", '' for the others.
// A resuming check says where it stopped, and nothing once it has read all;
// nor does one that rereads.
export function coverageLine(sum) {
  const c = sum?.coverage;
  if (!c?.files) return '';
  if (CHECKS[sum.id]?.rereads) return sum.last && partly(sum) ? `Read ${photosDone(c.checked, c.files)} for their GPS time so far. The next run reads the rest.` : '';
  if (CHECKS[sum.id]?.resumes) {
    const at = photosDone(c.checked, c.files);
    if (!unfinished(sum)) return sum.last && c.checked < c.files ? `${at} checked` : '';
    const on = sum.nightly ? 'Continue carries on from there, and so does the next nightly run.' : 'Continue carries on from there.';
    return sum.last.time_up ? `The run reached its time limit at ${at}. ${on}` : `Stopped at ${at}. ${on}`;
  }
  return `${formatCount(c.checked)} of ${plural(c.files, 'file', 'files')} checked at least once`;
}

// coveragePercent is that line's bar.
export const coveragePercent = (sum) => (sum?.coverage?.files ? Math.min(100, Math.floor((100 * sum.coverage.checked) / sum.coverage.files)) : 0);

// longRunNote prepares for a resuming check's first run, before and while it
// reads the photos; '' once one has read them all.
export function longRunNote(sum, run = null) {
  if (!CHECKS[sum.id]?.resumes || (run ? run.phase !== 'decoding' : !!sum.last)) return '';
  const note = 'The first run reads every photo in full and can take many hours. Pause or stop it at any time: it keeps what it has checked.';
  return run ? `${note} Later runs only read new photos.` : note;
}

// uncheckedLine counts the photos a check can't tell anything about; '' when none.
export function uncheckedLine(sum) {
  const n = sum?.coverage?.unchecked ?? 0;
  if (!n) return '';
  return `SD2NAS can’t check ${plural(n, 'photo', 'photos')}: a format it can’t decode, more than 120 megapixels, or a decoder that took too long or stopped. The next run tries the last kind again.`;
}

// emptyTitle is a check's empty heading, "so far" while photos are left to
// read. While it runs (running), how the run before ended doesn't matter.
export function emptyTitle(sum, running = false) {
  const { empty, resumes, rereads } = CHECKS[sum.id];
  if (!running && failed(sum)) return 'The last run failed';
  if (!running && cutShort(sum)) return rereads ? 'Not compared yet' : 'The last run was stopped';
  return (resumes || rereads || unreadFolders(sum)) && partly(sum) ? `${empty} so far` : empty;
}

// emptyLine is what the page says under that heading.
export function emptyLine(sum) {
  const c = sum.coverage;
  if (cutShort(sum) && CHECKS[sum.id]?.rereads) return 'A run compares the clocks once it has read every photo’s header.';
  if (cutShort(sum) || (failed(sum) && !(c?.checked && !CHECKS[sum.id]?.rereads))) return 'Only a run that finishes can say whether there is anything to find.';
  if (CHECKS[sum.id]?.rereads) {
    return sum.last.checked ? `Compared ${plural(sum.last.checked, 'photo', 'photos')} with GPS time.` : 'None of the photos read carry GPS time.';
  }
  if (c && CHECKS[sum.id]?.resumes) {
    const left = c.files - c.checked;
    return `Read ${plural(c.checked - (c.unchecked ?? 0), 'photo', 'photos')} and found no damage.${left > 0 ? ` ${formatCount(left)} ${left === 1 ? 'hasn’t' : 'haven’t'} been checked yet.` : ''}`;
  }
  if (!c) return `Last run ${formatWhen(sum.last.finished_at)} checked ${plural(sum.last.checked, 'file', 'files')}.`;
  const left = c.files - c.checked;
  if (left <= 0) return `All ${plural(c.files, 'file', 'files')} have been checked at least once, and match.`;
  return `The ${plural(c.checked, 'file', 'files')} checked so far ${c.checked === 1 ? 'matches' : 'match'}. ${formatCount(left)} ${left === 1 ? 'hasn’t' : 'haven’t'} been checked yet.`;
}

// skippedAdvice says what to do about s skipped photos. This check can't try
// again the disk ones among them: they are listed as silent damage, and only
// reading them there clears that, and the block on their card.
function skippedAdvice(s, disk) {
  const them = (n) => (n === 1 ? 'it' : 'them');
  const again = 'after the photos they haven’t read yet. If this number grows, check the disk: SD2NAS’s log says what went wrong (on Unraid: Docker → SD2NAS → Logs).';
  if (!disk) return `Later runs try ${them(s)} again, ${again}`;
  const which = disk < s ? `The disk couldn’t read ${formatCount(disk)} of them` : `The disk couldn’t read ${them(s)}`;
  const run = `${which}, so ${disk === 1 ? 'it’s' : 'they’re'} listed under Silent damage too. Check the disk, then run Silent damage to read ${them(disk)} again, and this check after that. Until then, a card that holds ${disk === 1 ? 'the original' : 'the originals'} isn’t safe to format.`;
  return disk < s ? `${run} Later runs of this check try the other${s - disk === 1 ? '' : ` ${formatCount(s - disk)}`} again, ${again}` : run;
}

// unreadLine words the files the last run couldn't open, for a reason other
// than the disk, or the photos a check skipped because of any error; '' when none.
export function unreadLine(sum) {
  const s = skipped(sum);
  if (s) return `SD2NAS skipped ${plural(s, 'photo', 'photos')} because of an error. ${skippedAdvice(s, sum.coverage.disk ?? 0)}`;
  const dirs = unreadFolders(sum);
  if (dirs) {
    const at = (sum.last.unread_at ?? []).map((d) => `${bare(d)}/`);
    const more = dirs - at.length;
    const it = dirs === 1 ? 'it' : 'them';
    return `${plural(dirs, 'folder', 'folders')} couldn’t be read in the last run: ${joinList(more > 0 ? [...at, `${formatCount(more)} more`] : at)}. Files in ${it} may be missing from this list; what an earlier run found there is kept. Check ${dirs === 1 ? 'its' : 'their'} permissions and the disk, then run this check again.`;
  }
  const n = sum?.last?.unread ?? 0;
  if (!n) return '';
  return `${plural(n, 'file', 'files')} couldn’t be opened in the last run, so ${n === 1 ? 'it wasn’t' : 'they weren’t'} checked. Look at ${n === 1 ? 'its' : 'their'} permissions: SD2NAS’s log names ${n === 1 ? 'it' : 'them'} (on Unraid: Docker → SD2NAS → Logs).`;
}

// rereadStopped: what a stopped run read of the headers is kept.
const rereadStopped = (sum) => cutShort(sum) && !!CHECKS[sum.id]?.rereads;

// runProblem is the note for a run that failed or stopped; '' when it finished.
// problemClass is its colour: nothing is lost when a partial check stops.
export const problemClass = (sum) => (sum.last?.stopped && CHECKS[sum.id]?.partial || rereadStopped(sum) ? '' : 'bad');
export function runProblem(sum) {
  const l = sum.last;
  if (!l) return '';
  const when = formatWhen(l.finished_at);
  const kept = rereadStopped(sum) ? ` What it read is kept.${sum.open + sum.dismissed > 0 ? ' The list is from the run before.' : ''}` : CHECKS[sum.id]?.resumes ? ' What it has checked is kept, and the next run carries on from there.'
    : sum.open + sum.dismissed > 0 ? ' The list is from the run before.' : '';
  if (failed(sum)) return `The last run failed at ${when}: ${l.error}${kept && !/[.?!]$/.test(l.error) ? '.' : ''}${kept}`;
  if (l.stopped && CHECKS[sum.id]?.resumes) return ''; // coverageLine says where it stopped
  if (l.stopped && CHECKS[sum.id]?.partial) return `The last run was stopped at ${when}. What it read is kept, and the next run carries on from there.`;
  if (l.stopped) return `The last run was stopped at ${when}.${kept}`;
  return '';
}

export const PHASE_LABELS = {
  index: 'Reading the index',
  headers: 'Reading file headers',
  pictures: 'Comparing pictures',
  folders: 'Listing folders',
  contents: 'Reading files',
  decoding: 'Reading pictures',
  checking: 'Checking',
  purging: 'Purging',
};

// phaseSteps is the running check's phase row: [{ label, state: done|current|todo }].
export function phaseSteps(p) {
  const i = p.phases.indexOf(p.phase);
  return p.phases.map((ph, j) => ({ label: PHASE_LABELS[ph] ?? ph, state: j < i ? 'done' : j === i ? 'current' : 'todo' }));
}

// progressPercent is the bar: null while there is nothing to measure.
export function progressPercent(p) {
  if (!p || !p.total) return null;
  return Math.max(0, Math.min(100, Math.floor((100 * p.done) / p.total)));
}

// progressLine is the sentence under the bar.
export function progressLine(p) {
  if (!p) return '';
  if (p.paused_by === 'user' && p.phase === 'decoding') return `Paused at ${photosDone(p.done, p.total)}. Press Resume to carry on. Other checks wait until then; Stop lets them run and keeps this progress.`;
  if (p.paused_by === 'user') return 'Paused. Press Resume to carry on.';
  if (p.paused_by === 'busy') return 'Waiting for an import or promote to finish. It carries on by itself.';
  if ((p.phase === 'headers' || p.phase === 'contents' || p.phase === 'purging') && p.total) return `${formatCount(p.done)} of ${plural(p.total, 'file', 'files')}`;
  if (p.phase === 'decoding' && p.total) return photosDone(p.done, p.total);
  if (p.phase === 'folders') return `${plural(p.done, 'folder', 'folders')} so far`;
  if (p.phase === 'pictures' && p.total) return `${formatCount(p.done)} of ${plural(p.total, 'pair', 'pairs')} compared`;
  if (p.total) return `${formatCount(p.done)} of ${formatCount(p.total)}`;
  return PHASE_LABELS[p.phase] ? `${PHASE_LABELS[p.phase]}…` : 'Starting…';
}

// groupByFolder groups findings by their folder, keeping the server's order.
export function groupByFolder(findings) {
  const out = [];
  const at = new Map();
  for (const f of findings) {
    let g = at.get(f.folder);
    if (!g) {
      g = { folder: f.folder, findings: [] };
      at.set(f.folder, g);
      out.push(g);
    }
    g.findings.push(f);
  }
  return out;
}

// bare drops the "Archive/" prefix.
export const bare = (p) => (p ?? '').replace(/^Archive\//, '');

// leaf is a folder's last name ("2019-08-10 - Lake").
export const leaf = (p) => bare(p).split('/').filter(Boolean).at(-1) ?? '';

// fileName is a path's last element.
export const fileName = (p) => (p ?? '').split('/').at(-1);

// dirOf is a path's folder with a trailing slash, without "Archive/".
export function dirOf(p) {
  const b = bare(p);
  const i = b.lastIndexOf('/');
  return i < 0 ? '' : b.slice(0, i + 1);
}

// folderPairLabel heads a group of duplicates: "2019-08-10 - Lake ⇄ 2019-08 - misc",
// or "Copies in 3 folders".
export function folderPairLabel(folder) {
  const parts = folder.split('\n').filter(Boolean);
  if (parts.length === 2) return `${leaf(parts[0])} ⇄ ${leaf(parts[1])}`;
  if (parts.length === 1) return `Copies in ${leaf(parts[0])}`;
  return `Copies in ${parts.length} folders`;
}

// pairFolders lists a duplicates group's folders.
export const pairFolders = (folder) => folder.split('\n').filter(Boolean);

// sessionOf is the folder a member counts under (its folder, Capture One subfolders folded in).
export function sessionOf(rel) {
  const parts = rel.split('/');
  parts.pop();
  if (parts.length > 1 && ['capture', 'selects', 'videos', 'output', 'trash', 'other'].includes(parts.at(-1).toLowerCase())) parts.pop();
  return parts.join('/');
}

// defaultKeep is the path each duplicates finding keeps by default: the member marked keep.
export function defaultKeep(findings) {
  const keep = {};
  for (const f of findings) keep[f.id] = (f.members.find((m) => m.keep) ?? f.members[0])?.rel_path;
  return keep;
}

// keepIn sets the kept copy of every finding with a member in folder to that member.
// When a finding has several copies in folder, the one already kept there stays,
// else the suggested one (keep: true), else the first. A copy known to be
// damaged is never picked.
export function keepIn(keep, findings, folder) {
  const out = { ...keep };
  for (const f of findings) {
    const there = f.members.filter((x) => sessionOf(x.rel_path) === folder && x.state !== 'damaged');
    const m = there.find((x) => x.rel_path === keep[f.id]) ?? there.find((x) => x.keep) ?? there[0];
    if (m) out[f.id] = m.rel_path;
  }
  return out;
}

// copyLines labels a duplicates finding's copies: { rel_path, dir, name } each,
// damaged: true on one known to be damaged.
// name is the copy's file name when the copies' names differ (two copies in one
// folder always do), else '' and the folder alone tells them apart.
export function copyLines(f) {
  const named = new Set(f.members.map((m) => fileName(m.rel_path))).size > 1;
  return f.members.map((m) => ({ rel_path: m.rel_path, dir: dirOf(m.rel_path), name: named ? fileName(m.rel_path) : '', ...(m.state === 'damaged' && { damaged: true }) }));
}

// keptFolder is the folder that keeps every finding of a group, or '' when they differ.
export function keptFolder(keep, findings) {
  const folders = new Set(findings.map((f) => sessionOf(keep[f.id] ?? '')));
  return folders.size === 1 ? [...folders][0] : '';
}

// removals is the quarantine request for the selected findings:
// [{ id, remove: [paths…] }], removing every member but the kept one.
export function removals(findings, selected, keep = {}) {
  const out = [];
  for (const f of findings) {
    if (!selected.has(f.id)) continue;
    const kept = keep[f.id];
    const remove = f.members.filter((m) => (kept ? m.rel_path !== kept : !m.keep)).map((m) => m.rel_path);
    if (remove.length) out.push({ id: f.id, remove });
  }
  return out;
}

// removalBytes is what those removals free once purged.
export function removalBytes(findings, items) {
  const byId = new Map(findings.map((f) => [f.id, f]));
  let n = 0;
  for (const it of items) {
    const f = byId.get(it.id);
    for (const m of f?.members ?? []) if (it.remove.includes(m.rel_path)) n += m.size;
  }
  return n;
}

export const removalCount = (items) => items.reduce((n, it) => n + it.remove.length, 0);

const BROKEN = {
  empty: 'Empty',
  truncated: 'Cut short',
  unreadable: "Can't be read",
};

// brokenLabel is a broken file's pill: "Empty · 0 bytes", "Cut short · 1.2 of 4.8 MB", "Can't be read".
export function brokenLabel(f) {
  const m = f.members[0];
  if (f.reason === 'empty') return `${BROKEN.empty} · 0 bytes`;
  if (f.reason === 'truncated' && f.expected_size > m.size) return `${BROKEN.truncated} · ${formatBytes(m.size).replace(/ [KMGT]?B$/, '')} of ${formatBytes(f.expected_size)}`;
  return BROKEN[f.reason] ?? f.reason;
}

// problemPill is the pill of a row in the Broken files list, which Damaged pictures shares.
export function problemPill(id, f) {
  if (id === 'broken') return { text: brokenLabel(f), cls: 'bad' };
  return f.possible ? { text: 'Possible', cls: 'warn' } : { text: 'Damaged', cls: 'bad' };
}

// ingestLine is where a broken file came from.
export function ingestLine(f) {
  if (!f.ingest) return 'Indexed before SD2NAS: no import to get it from.';
  const when = formatWhen(f.ingest.at).slice(0, 10);
  if (f.ingest.forgotten) return `Imported ${when} from card ${f.ingest.card} (the import was forgotten).`;
  return `Imported ${when} from card ${f.ingest.card}.`;
}

// silentGroups splits Silent damage's findings into SILENT_GROUPS' sections;
// a note says when the only healthy copy of some is in quarantine.
export function silentGroups(findings) {
  const known = new Set(SILENT_GROUPS.map((x) => x.key));
  const healthy = (f, quarantined) => f.members.some((m) => m.state === 'healthy' && !!m.quarantined === quarantined);
  return SILENT_GROUPS.map((x, i) => {
    const mine = findings.filter((f) => f.group === x.key || (i === 0 && !known.has(f.group)));
    const held = x.key === 'healthy' ? mine.filter((f) => healthy(f, true) && !healthy(f, false)).length : 0;
    if (!held) return { ...x, findings: mine };
    const where = held === mine.length ? 'The copy that still matches is in quarantine, where it can be purged. Restore it first.'
      : `${x.note} For ${formatCount(held)} of these it’s in quarantine, where it can be purged. Restore ${held === 1 ? 'it' : 'them'} first.`;
    return { ...x, note: where, findings: mine };
  }).filter((x) => x.findings.length);
}

const COPY_STATES = { damaged: ['Damaged', 'bad'], missing: ['Missing', 'bad'], healthy: ['Healthy', 'ok'] };

// silentCopies is a damaged file's paths, itself first: { rel_path, dir, name
// (when it isn't the file's own), label, cls, read (the day it was read
// again and matched, '' = not), quarantined } each.
export function silentCopies(f) {
  const own = fileName(f.members[0].rel_path);
  return f.members.map((m) => {
    const [label, cls] = COPY_STATES[m.state] ?? ['Not checked', ''];
    const name = fileName(m.rel_path);
    return { rel_path: m.rel_path, dir: dirOf(m.rel_path), name: name === own ? '' : name, label, cls,
      read: m.state === 'healthy' && m.read_at ? formatWhen(m.read_at).slice(0, 10) : '', quarantined: !!m.quarantined };
  });
}

// silentFound is a damaged file's first line: "Damage found 2026-12-25".
export function silentFound(f) {
  const when = `Damage found ${formatWhen(f.found_at).slice(0, 10)}`;
  if (f.members[0]?.state === 'missing') return `${when}, and gone from the archive since. Put a healthy copy back, or import its card again.`;
  return f.reason === 'unreadable' ? `${when}: a disk error, it can’t be read` : when;
}

// batchLine is a quarantine batch's sub-line.
export function batchLine(b) {
  const n = b.files.length;
  const what = b.check_id === 'duplicates' ? plural(n, 'copy', 'copies') : plural(n, 'file', 'files');
  return `${what} · ${formatBytes(b.bytes)}`;
}

// purgeTitle and purgeNotes word the purge dialog from a PurgePlan.
export const purgeTitle = (plan) => `Purge ${plural(plan.purgeable || (plan.both_damaged?.length ?? 0), 'file', 'files')}?`;

// purgeButton is the dialog's button for that plan; '' when there is nothing to do.
export function purgeButton(plan) {
  if (plan.purgeable) return `Purge ${plural(plan.purgeable, 'file', 'files')}`;
  if (plan.both_damaged?.length) return 'Compare and purge';
  return plan.missing ? 'Take them off the list' : '';
}

export function purgeNotes(plan) {
  const notes = [];
  if (plan.kept_gone.length) {
    notes.push({
      cls: 'bad',
      text: `The copy kept for ${plan.kept_gone.length === 1 ? 'one of these files' : `${formatCount(plan.kept_gone.length)} of these files`} isn't in the archive any more. ${plan.kept_gone.length === 1 ? 'It is' : 'Those are'} left out of the purge: restore ${plan.kept_gone.length === 1 ? 'it' : 'them'} instead.`,
    });
  }
  const good = plan.last_good?.length ?? 0;
  if (good) {
    notes.push({
      cls: 'bad',
      text: `The archive's copy of ${good === 1 ? 'one of these files' : `${formatCount(good)} of these files`} is damaged, so ${good === 1 ? 'this may be the last healthy one. It is' : 'these may be the last healthy ones. Those are'} left out of the purge: restore ${good === 1 ? 'it' : 'them'} instead.`,
    });
  }
  const both = plan.both_damaged?.length ?? 0;
  if (both) {
    notes.push({
      cls: 'warn',
      text: both === 1
        ? "One of these files is damaged, and so is the archive's copy. The purge compares the two and deletes this one only if they're identical. Otherwise it stays, and this page says what you can do."
        : `${formatCount(both)} of these files are damaged, and so are the archive's copies. The purge compares each with its copy and deletes it only if the two are identical. The others stay, and this page says what you can do.`,
    });
  }
  const odd = plan.kept_changed?.length ?? 0;
  if (odd) {
    notes.push({
      cls: 'warn',
      text: `The copy kept for ${odd === 1 ? 'one of these files' : `${formatCount(odd)} of these files`} changed since the last scan, or can't be read. ${odd === 1 ? 'It is' : 'Those are'} left out of the purge: rescan the archive, then try again.`,
    });
  }
  if (!plan.kept_gone.length && !good && !both && !odd && plan.purgeable) {
    notes.push({ cls: 'ok', text: '✓ The copy kept in place of each of these is still in the archive.' });
  }
  if (plan.reads) {
    notes.push({
      cls: '',
      text: `SD2NAS reads ${plan.reads === 1 ? 'that copy' : `the ${plural(plan.reads, 'kept copy', 'kept copies')}`} first (${formatBytes(plan.read_bytes)}), in the background, and leaves out any file whose kept copy is damaged.`,
    });
  }
  if (plan.missing) notes.push({ cls: 'warn', text: `${plural(plan.missing, 'file is', 'files are')} already gone from the quarantine folder; ${plan.missing === 1 ? 'it is' : 'they are'} only taken off the list.` });
  return notes;
}

// PURGE is what a purge goes by in the checks Status (running.check, queued).
export const PURGE = 'purge';

// purgeToast sums up a finished purge (QuarantineList.last_purge): { text, kind }.
export function purgeToast(p) {
  const done = `Purged ${plural(p.done, 'file', 'files')}${p.done ? `, freeing ${formatBytes(p.bytes)}` : ''}.`;
  if (p.stopped) return { text: `Purge stopped. ${done} The rest are still in quarantine.`, kind: 'warn' };
  if (p.error) return { text: `The purge failed: ${p.error}. ${done} The rest are still in quarantine.`, kind: 'bad' };
  if (p.left.length) return { text: `${done} ${plural(p.left.length, 'file is', 'files are')} still in quarantine: the page says why.`, kind: p.done ? 'warn' : 'bad' };
  if (!p.done && p.missing) return { text: `Took ${plural(p.missing, 'file', 'files')} off the list.`, kind: 'ok' };
  return { text: done, kind: 'ok' };
}

// purgeLeft is what the page keeps showing of the last purge while files are
// in quarantine (theirs are rels): { title, reasons: [{ reason, files }] }, or
// null when it left nothing to deal with.
export function purgeLeft(p, rels) {
  if (!p || !rels.length) return null;
  const when = formatWhen(p.finished_at);
  if (p.error) {
    return { title: p.stopped ? "SD2NAS stopped during the last purge. The files it hadn't got to are still in quarantine." : `The purge failed at ${when}: ${p.error}`, reasons: [] };
  }
  const here = new Set(rels);
  const by = new Map();
  for (const l of p.left) if (here.has(l.rel_path)) by.set(l.reason, [...(by.get(l.reason) ?? []), l.rel_path]);
  if (!by.size) return null;
  const n = [...by.values()].reduce((k, fs) => k + fs.length, 0);
  return { title: `The purge at ${when} left ${plural(n, 'file', 'files')} in quarantine`, reasons: [...by].map(([reason, files]) => ({ reason, files })) };
}

// actionToast sums up a quarantine or restore result: { text, kind }.
export function actionToast(verb, res, noun = ['file', 'files']) {
  const done = plural(res.done, noun[0], noun[1]);
  if (!res.left.length) return { text: `${verb} ${done}.`, kind: 'ok' };
  const reasons = [...new Set(res.left.map((l) => l.reason))];
  const left = plural(res.left.length, `${noun[0]} was`, `${noun[1]} were`);
  return { text: `${verb} ${done}. ${left} left in place: ${reasons.join(' ')}`, kind: res.done ? 'warn' : 'bad' };
}

// nightlyLine is the Archive card's footer: "Nightly: Exact duplicates." or ''.
export function nightlyLine(sums) {
  const on = sums.filter((s) => s.nightly).map((s) => checkTitle(s.id));
  return on.length ? `Nightly: ${joinList(on)}.` : 'No check runs nightly.';
}

// damagedOpen is the nav badge's share: open findings that may mean a lost
// photo (the checks marked bad), possible ones left out.
export const damagedOpen = (st) => (st?.checks ?? []).filter((c) => CHECKS[c.id]?.bad).reduce((n, c) => n + Math.max(0, (c.open ?? 0) - (c.possible ?? 0)), 0);

// badgeText caps a count at 99+.
export const badgeText = (n) => (n > 99 ? '99+' : String(n));

// localDay is today's date in the browser's zone, YYYY-MM-DD (the quarantine folder's name).
export function localDay(d = new Date()) {
  const pad = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

export const isJPGPath = (p) => /\.jpe?g$/i.test(p);

// extOf is a path's extension in capitals ("HEIC").
export const extOf = (p) => (p.split('.').at(-1) ?? '').toUpperCase();

// stem is a file name without its extension ("IMG_4012").
export function stem(p) {
  const n = fileName(p);
  const i = n.lastIndexOf('.');
  return i > 0 ? n.slice(0, i) : n;
}

// swapped is the member a pair would keep after Swap.
export function swapped(f, kept) {
  return f.members.find((m) => m.rel_path !== kept)?.rel_path ?? kept;
}

// dims is "4032×3024", or '' when unknown.
export const dims = (m) => (m.width && m.height ? `${m.width}×${m.height}` : '');

const DATE_REASONS = { reset: 'Camera reset date', future: 'In the future', none: 'No date' };

// dateReason is a bad date's pill.
export const dateReason = (f) => DATE_REASONS[f.reason] ?? f.reason;

// formatCaptureText shows a capture wall clock as "2000-01-01 00:00:14".
export const captureLabel = (m) => (m.capture_time ? m.capture_time.replace('T', ' ') : 'No date in the file');

// monthsBetween is b's month minus a's month (dates YYYY-MM-DD or YYYY-MM).
function monthsBetween(a, b) {
  const [ay, am] = a.split('-').map(Number);
  const [by, bm] = b.split('-').map(Number);
  return (by - ay) * 12 + (bm - am);
}

// utcLine words an off-by-one-day UTC finding: "All 3 photos were taken 2019-07-04, a day
// before the folder's date. 2019-07-05 is their date in UTC, which iPhone file names use."
function utcLine(f) {
  const dir = f.folder_date > f.from ? 'before' : 'after';
  const who = f.outside === f.total ? `All ${plural(f.total, 'photo', 'photos')} were` : `The first ${formatCount(f.outside)} of ${plural(f.total, 'photo', 'photos')} were`;
  return `${who} taken ${f.from}, a day ${dir} the folder's date. ${f.folder_date} is their date in UTC, which iPhone file names use.`;
}

// impossibleLine words a folder date that can't exist: "There is no month 13.
// Its photos were taken 2019-01-13 – 2019-01-14."
function impossibleLine(f) {
  const [, month, day] = f.folder_date.split('-');
  const no = month > '12' ? `There is no month ${month}.` : `There is no day ${day}.`;
  if (!f.from) return no;
  return `${no} Its ${f.total === 1 ? 'photo was' : 'photos were'} taken ${f.from === f.to ? f.from : `${f.from} – ${f.to}`}.`;
}

// mismatchLine words a folder/date mismatch: "41 of 52 photos were taken
// 2015-07-04 – 2015-07-05, a year after the folder's date."
export function mismatchLine(f) {
  if (f.reason === 'utc') return utcLine(f);
  if (f.reason === 'impossible') return impossibleLine(f);
  const oneMonth = f.from.slice(0, 7) === f.to.slice(0, 7);
  let when;
  if (f.from === f.to) when = f.from;
  else if (f.folder_date.length === 7 || f.folder_date.endsWith('-00')) when = oneMonth ? `in ${f.from.slice(0, 7)}` : `${f.from.slice(0, 7)} – ${f.to.slice(0, 7)}`;
  else when = `${f.from} – ${f.to}`;
  const months = monthsBetween(f.folder_date, f.from);
  const dir = months > 0 ? 'after' : 'before';
  const n = Math.abs(months);
  let rel = '';
  if (n >= 11 && n <= 13) rel = `, a year ${dir} the folder's date`;
  else if (n > 13) rel = `, about ${Math.round(n / 12)} years ${dir} the folder's date`;
  else if (n >= 2) rel = `, ${n} months ${dir} the folder's date`;
  else if (f.offset_days >= 2 && f.folder_date.length === 10 && !f.folder_date.endsWith('-00')) {
    rel = `, ${formatCount(f.offset_days)} days ${f.from < f.folder_date ? 'before' : 'after'} the folder's date`;
  }
  return `${formatCount(f.outside)} of ${plural(f.total, 'photo', 'photos')} ${f.outside === 1 ? 'was' : 'were'} taken ${when}${rel}.`;
}

// mismatchOff is a folder/date mismatch's or stray photo's pill: how far its
// photos are off the folder's date, from the numbers mismatchLine words ("~5 years early",
// "~3 months late", "12 days early", "1 day early").
export function mismatchOff(f) {
  if (f.reason === 'impossible') return 'No such date';
  const dir = f.from < f.folder_date ? 'early' : 'late';
  if (f.reason === 'utc') return `1 day ${dir}`;
  const n = Math.abs(monthsBetween(f.folder_date, f.from));
  if (n >= 11 && n <= 13) return `~1 year ${dir}`;
  if (n > 13) return `~${Math.round(n / 12)} years ${dir}`;
  if (n >= 2) return `~${n} months ${dir}`;
  const dayFolder = f.folder_date.length === 10 && !f.folder_date.endsWith('-00');
  if (dayFolder && f.offset_days >= 1) return `${plural(f.offset_days, 'day', 'days')} ${dir}`;
  return n === 1 ? `~1 month ${dir}` : '';
}

// folderWindow is the span of dates (YYYY-MM-DD, inclusive) a folder's name
// covers for the camera Status column. By default it is the check's own
// window (checks.datedFolder.covers): a day folder from the day before its
// date to `days` days after it (the check's "A dated folder covers" option),
// a month folder (YYYY-MM or YYYY-MM-00) its month and a day either side.
// exact drops the grace day(s): a day folder from its date, a month folder
// its month only, for an Off by one day (UTC) finding, whose day-early files
// are the finding itself. Null for a date it can't read.
export function folderWindow(folderDate, days, exact = false) {
  const m = /^(\d{4})-(\d{2})(?:-(\d{2}))?$/.exec(folderDate ?? '');
  if (!m) return null;
  const y = Number(m[1]);
  const mo = Number(m[2]) - 1;
  const grace = exact ? 0 : 1;
  const iso = (t) => new Date(t).toISOString().slice(0, 10);
  if (m[3] === undefined || m[3] === '00') return { from: iso(Date.UTC(y, mo, 1 - grace)), to: iso(Date.UTC(y, mo + 1, 0 + grace)) };
  if (!Number.isInteger(days) || days < 0) return null;
  const start = Date.UTC(y, mo, Number(m[3])); // 2007-09-31 reads as 2007-10-01, as the check does
  return { from: iso(start - grace * 86_400_000), to: iso(start + days * 86_400_000) };
}

// cameraMatches says whether camera c of mismatch finding f (its files' date
// range, c.from–c.to) overlaps the dates the folder's name covers: display
// only, for the "Matches folder / Off" column. It uses the check's window,
// except for an Off by one day (UTC) finding (see folderWindow). Null when
// it can't tell.
export function cameraMatches(f, c, days) {
  const w = folderWindow(f?.folder_date, days, f?.reason === 'utc');
  if (!w || !c?.from || !c?.to) return null;
  return c.from <= w.to && c.to >= w.from;
}

// openGroups is the groups of a check's summary with open findings: [{ key, title, note, n }].
export function openGroups(sum, groups = CHECKS[sum?.id]?.groups ?? []) {
  return groups.filter((x) => sum?.groups?.[x.key] > 0).map((x) => ({ ...x, n: sum.groups[x.key] }));
}

// groupCounts words them: "Wrong year 2 · Off by one day (UTC) 140", or ''.
export function groupCounts(sum, groups) {
  // No-break spaces keep each label and its count on one line.
  return openGroups(sum, groups).map((x) => `${x.title} ${formatCount(x.n)}`.replaceAll(' ', '\u00a0')).join(' · ');
}

// mismatchGroups splits folder/date findings into FOLDER_GROUPS' sections, furthest off first
// within each; findings from before groups existed come last, until the check runs again.
export function mismatchGroups(findings) {
  const known = new Set(FOLDER_GROUPS.map((x) => x.key));
  const sections = [
    ...FOLDER_GROUPS.map((x) => ({ ...x, findings: findings.filter((f) => f.group === x.key) })),
    { key: '', title: 'Not grouped yet', note: 'Run the check again to sort these.', findings: findings.filter((f) => !known.has(f.group)) },
  ];
  for (const sec of sections) sec.findings.sort((a, b) => (b.offset_days ?? 0) - (a.offset_days ?? 0) || a.folder.localeCompare(b.folder));
  return sections.filter((sec) => sec.findings.length);
}

// clockAmount words a difference between two clocks: "1 h 12 min", "18 h", "1,974 days 3 h".
export function clockAmount(secs) {
  const min = Math.round(Math.abs(secs) / 60);
  const days = Math.floor(min / 1440);
  const h = Math.floor(min / 60) % 24;
  const m = min % 60;
  return [days && plural(days, 'day', 'days'), h && `${h} h`, m && !days && `${m} min`].filter(Boolean).join(' ').replaceAll(' ', '\u00a0');
}

// clockOff is a GPS clock finding's pill: "1 h 12 min ahead", "Possible · 1 h behind",
// or, when its photos name no time zone, how far off the clock was at least.
export function clockOff(f) {
  const { seconds, least, again } = f.clock;
  if (f.reason === 'no_zone') return `Possible · ${clockAmount(least)} or more off`;
  return `${f.possible ? 'Possible · ' : ''}${f.reason === 'loose' && !again ? 'about ' : ''}${clockAmount(seconds)} ${seconds < 0 ? 'behind' : 'ahead'}`;
}

// CLOCK_WHY is why a difference from GPS time may not be the clock's.
const CLOCK_WHY = {
  zone: ': probably another time zone, not a wrong clock',
  day: ': its date was set wrong, or it writes GPS time with the wrong date',
  loose: ', but too few photos agree on the amount: probably old GPS positions, not a wrong clock',
};

// clockLine words a GPS clock finding: "38 of 64 photos carry GPS time. This
// camera’s clock was 1 h 12 min ahead of it in 30 of them." After an earlier
// shift it is about what that left: "After an earlier shift it was still …".
// clock.again: they are off by what that shift corrected in the others.
export function clockLine(f) {
  const { seconds, least, gps, off, photos, after, rest, again } = f.clock;
  const clock = after ? 'After an earlier shift, this camera’s clock was still' : 'This camera’s clock was';
  const others = rest ? ` ${plural(rest, 'other is', 'others are')} off by another amount.` : '';
  const some = off < gps ? ` in ${formatCount(off)} of them` : '';
  const carry = `${formatCount(gps)} of ${plural(photos, 'photo', 'photos')} ${gps === 1 ? 'carries' : 'carry'} GPS time`;
  if (f.reason === 'no_zone') return `${carry}, but no time zone. ${clock} ${clockAmount(seconds)} ${seconds < 0 ? 'behind' : 'ahead of'} UTC${some}, which fits no time zone, so it was probably wrong by ${clockAmount(least)} or more.${again ? ' The earlier shift corrected the same in other files.' : ''}${others}`;
  const zone = Math.round(seconds / 900) * 900; // zones are quarter hours apart
  const by = f.reason === 'zone' ? `${Math.abs(seconds - zone) < 60 ? 'exactly' : 'about'} ${clockAmount(zone)}` : `${f.reason === 'loose' && !again ? 'about ' : ''}${clockAmount(seconds)}`;
  return `${carry}. ${clock} ${by} ${seconds < 0 ? 'behind' : 'ahead of'} it${some}${again ? ', the amount that shift corrected in other files' : CLOCK_WHY[f.reason] ?? ''}.${others}`;
}

// clockStuck says that Shift times can't correct any of a GPS clock finding's
// photos; '' when it can.
export function clockStuck(f) {
  if (f.clock.shift !== 0) return '';
  return `SD2NAS can’t shift ${f.clock.off === 1 ? 'this photo: it is a RAW file, or another' : 'these photos: they are RAW files, or others'} it never rewrites. Dismiss this to hide it.`;
}

// strayOff is the header line of a folder's stray photos: "4 of 13 dated files",
// and whether every dated file is off.
export function strayOff(f) {
  return { text: `${formatCount(f.outside)} of ${plural(f.total, 'dated file', 'dated files')}`, every: f.outside === f.total };
}

// strayFits words a stray photo's suggested folder: { best: its path ('' = none),
// also: how many others fit, or which one }.
export function strayFits(f) {
  const [best, ...rest] = f.fits ?? [];
  if (!best) return { best: '', also: '' };
  const also = rest.length === 1 ? `${leaf(rest[0])} also covers this date` : rest.length ? `${formatCount(rest.length)} other folders also cover this date` : '';
  return { best: `${bare(best)}/`, also };
}

// strayWhere says where in its folder a stray photo is when that isn't
// plain from its name: "In Capture/", and the copies of it there.
export function strayWhere(f) {
  const [first, ...copies] = f.members.map((m) => m.rel_path.slice(f.folder.length + 1));
  const sub = first.slice(0, first.lastIndexOf('/') + 1);
  return [sub && `In ${sub}`, copies.length && `Also here as ${joinList(copies)}`].filter(Boolean).join(' · ');
}

// formatSections splits unsupported files into a section per extension, the
// one with the most files first: { key, title, note, files, findings }.
export function formatSections(findings) {
  const by = new Map();
  for (const f of findings) {
    const sec = by.get(f.group) ?? { key: f.group, title: `.${f.group}`, note: f.detail ?? '', files: 0, findings: [] };
    sec.files += f.total;
    sec.findings.push(f);
    by.set(f.group, sec);
  }
  const out = [...by.values()].sort((a, b) => b.files - a.files || a.key.localeCompare(b.key));
  for (const sec of out) sec.findings.sort((a, b) => a.folder.localeCompare(b.folder));
  return out;
}

// formatFiles names a folder's first files: "a.rw2, b.rw2, c.rw2 and 81 more".
export function formatFiles(f) {
  const names = (f.samples ?? []).map((m) => fileName(m.rel_path));
  const more = f.total - names.length;
  return `${names.join(', ')}${more > 0 ? ` and ${formatCount(more)} more` : ''}`;
}

// reviewPhotos is every thumbnail a check's list shows, in the order it shows
// them, as the full-screen viewer (Lightbox) steps through them (MYPR-616):
// each a finding's member with its name, and key (photoKey) to find it again.
// Duplicates show one thumbnail per file, its copies being the same photo.
// folded: the Bad capture dates and Stray photos folders folded away, whose photos aren't shown.
export const photoKey = (f, m) => `${f.id}/${m.rel_path}`;
export function reviewPhotos(id, findings, folded = new Set()) {
  let shown; // [finding, its members shown]
  switch (id) {
    case 'heic_jpg':
      shown = groupByFolder(findings).flatMap((g) => g.findings.map((f) => [f, f.members]));
      break;
    case 'duplicates':
      shown = groupByFolder(findings).flatMap((g) => g.findings.map((f) => [f, f.members.slice(0, 1)]));
      break;
    case 'bad_dates':
    case 'stray_photos':
      shown = groupByFolder(findings).filter((g) => !folded.has(g.folder)).flatMap((g) => g.findings.map((f) => [f, f.members.slice(0, 1)]));
      break;
    case 'broken':
    case 'damaged_pictures':
      shown = findings.map((f) => [f, f.members.slice(0, 1)]);
      break;
    case 'silent_damage':
      shown = silentGroups(findings).flatMap((sec) => sec.findings.map((f) => [f, f.members.slice(0, 1)]));
      break;
    case 'folder_dates':
      shown = mismatchGroups(findings).flatMap((sec) => sec.findings.map((f) => [f, f.samples ?? []]));
      break;
    case 'gps_clock':
    case 'old_names':
      shown = findings.map((f) => [f, f.samples ?? []]);
      break;
    default:
      return [];
  }
  return shown.flatMap(([f, ms]) => ms.map((m) => ({ ...m, name: fileName(m.rel_path), key: photoKey(f, m) })));
}

// leadOf is a check's note above its findings; a lead may depend on whether changes are on,
// and whether the check offers actions.
export const leadOf = (meta, changes, actions = []) =>
  (typeof meta?.lead === 'function' ? meta.lead({ changes: !!changes, actions: actions.length > 0 }) : (meta?.lead ?? ''));

// handledCount is what the check's findings no longer list as open: quarantined, dismissed or fixed.
export const handledCount = (sum) => (sum?.resolved ?? 0) + (sum?.dismissed ?? 0) + (sum?.fixed ?? 0);

// handledLine words them: "3 quarantined, 1 dismissed". A check that can't
// quarantine doesn't mention it.
export function handledLine(sum) {
  const parts = [];
  if (CHECKS[sum.id]?.quarantine || sum.resolved) parts.push(`${formatCount(sum.resolved ?? 0)} quarantined`);
  parts.push(`${formatCount(sum.dismissed ?? 0)} dismissed`);
  if (sum.fixed) parts.push(`${formatCount(sum.fixed)} fixed`);
  return parts.join(', ');
}

// cameraLines words a folder/date finding's cameras: ["GoPro HERO3: 63 files, 2010-01-21 – 2010-01-23", …].
export function cameraLines(f) {
  return (f.cameras ?? []).map((c) => {
    const range = c.from === c.to ? c.from : `${c.from} – ${c.to}`;
    return `${c.camera || 'Unknown camera'}: ${plural(c.files, 'file', 'files')}, ${range}`;
  });
}

const FOLDER_DATE = /^(\d{4})-(\d{2})(?:-(\d{2}))?$/;

// validFolderDate mirrors checks.validFolderDate: a day (a real one), a month, or a month written YYYY-MM-00.
export function validFolderDate(d) {
  const m = FOLDER_DATE.exec(d);
  if (!m || m[1] < '1900') return false;
  if (m[3] === undefined || m[3] === '00') return m[2] >= '01' && m[2] <= '12';
  const t = new Date(`${d}T00:00:00Z`);
  return !Number.isNaN(t.getTime()) && t.toISOString().slice(0, 10) === d;
}

// splitFolderName mirrors checks.SplitFolderName: what follows a dated folder's date, split into
// the separator and the title ("2014-07-04 - BBQ" → " - ", "BBQ").
export function splitFolderName(name, prefix) {
  const rest = name.startsWith(prefix) ? name.slice(prefix.length) : name;
  const title = rest.replace(/^[ \-_]+/, '');
  return { sep: rest.slice(0, rest.length - title.length), title };
}

// renamedFolder mirrors checks.RenamedFolder: the name with a new date and title, keeping its separator.
export function renamedFolder(name, prefix, date, title) {
  if (!title) return date;
  const { sep } = splitFolderName(name, prefix);
  return date + (sep || ' - ') + title;
}

// renameStart is where the Rename folder dialog starts: the suggested date and the folder's own title.
export function renameStart(f) {
  const name = leaf(f.folder);
  const date = /^\d{4}-\d{2}(?:-\d{2})?/.exec(f.suggest ?? '')?.[0] ?? f.folder_date ?? '';
  return { date, title: splitFolderName(name, f.folder_date ?? '').title };
}

// renamedPath is the folder's path with a new name, without "Archive/".
export function renamedPath(folder, name) {
  const b = bare(folder);
  const i = b.lastIndexOf('/');
  return (i < 0 ? '' : b.slice(0, i + 1)) + name;
}

// changeToast sums up an apply or revert result: { text, kind }.
// skippedLine words the files a change left as they were: their reasons
// when there are one or two, else how many with one example (the owner's
// 60 refused Casio files each had a reason with its own numbers), since
// SD2NAS's log lists every file with its reason; the line says where that
// log is (MYPR-601: the owner didn't know).
export function skippedLine(skipped) {
  const list = skipped ?? [];
  if (list.length <= 2) return [...new Set(list.map((s) => s.reason))].join(' ');
  const first = list[0];
  const name = first.from ? `${leaf(first.from)}: ` : '';
  return `${list.length} files were left as they were, for example ${name}${first.reason} SD2NAS's log lists each file with its reason (on Unraid: Docker → SD2NAS → Logs).`;
}

export function changeToast(verb, res) {
  const reasons = skippedLine(res.skipped);
  if (res.done === 0) return { text: `Nothing was ${verb === 'Reverted' ? 'reverted' : 'changed'}: ${reasons}`, kind: 'bad' };
  const text = verb === 'Reverted' ? `Reverted: ${res.changeset.title}.` : `${res.changeset.title}. You can revert it from the Fixed tab.`;
  if (reasons) return { text: `${text} Not all of it: ${reasons}`, kind: 'warn' };
  if (res.warning) return { text: `${text} ${res.warning}`, kind: 'warn' };
  return { text, kind: 'ok' };
}

// fixedLine is a Fixed card's sub-line: "Applied 2026-12-16 10:00 · undo log Management/SD2NAS/Changes/….tsv".
export function fixedLine(change) {
  if (!change) return '';
  const parts = [`Applied ${formatWhen(change.applied_at)}`];
  if (change.log) parts.push(`undo log ${change.log}`);
  return parts.join(' · ');
}

// revertLeft is why the last revert left steps of a change as they are, or ''.
export function revertLeft(change) {
  const steps = (change?.steps ?? []).filter((s) => s.state === 'done' && s.reason);
  return [...new Set(steps.map((s) => s.reason))].join(' ');
}

// NAME_REASONS words why an old file name needs the owner's decision (checks.why*).
const NAME_REASONS = {
  capture_one: 'Capture One',
  unknown: 'a name no pattern knows',
  sidecar: 'a sidecar file with the same name',
  odd_date: 'a capture date that looks wrong',
};

// namesLine words an Old file names finding's tiers: "12 iPhone files · 3 camera files ready to rename".
export function namesLine(f) {
  const n = f.names ?? {};
  const parts = [];
  if (n.iphone) parts.push(`${formatCount(n.iphone)} iPhone`);
  if (n.camera) parts.push(`${formatCount(n.camera)} camera`);
  const ready = (n.iphone ?? 0) + (n.camera ?? 0);
  return ready ? `${parts.join(' · ')} ${ready === 1 ? 'file' : 'files'} ready to rename` : 'Nothing to rename without your decision';
}

// namesDecideLine words the files that need a decision: "4 need your decision: Capture One (Session.cosessiondb) 3, a sidecar file with the same name 1".
export function namesDecideLine(f) {
  const n = f.names ?? {};
  if (!n.decide) return '';
  const why = (n.reasons ?? []).map((r) => {
    const what = NAME_REASONS[r.reason] ?? r.reason;
    const detail = r.reason === 'capture_one' && n.traces ? ` (${leaf(n.traces)})` : r.detail ? ` (${r.detail})` : '';
    return `${what}${detail} ${formatCount(r.files)}`;
  });
  return `${formatCount(n.decide)} ${n.decide === 1 ? 'needs' : 'need'} your decision: ${why.join(', ')}`;
}

// ANYWAY_NOTES says what renaming anyway risks, by reason.
const ANYWAY_NOTES = {
  capture_one: 'Renaming files in a Capture One session can cost their edits there.',
  unknown: 'A name SD2NAS doesn’t know may be one you gave the file.',
  sidecar: 'A sidecar with the same name keeps its old name, so it no longer goes with its file.',
  odd_date: 'A wrong capture date gives a wrong name.',
};

// anywayNotes is why Rename files left a finding's files out, one sentence per reason it has.
export function anywayNotes(f) {
  return [...new Set((f.names?.reasons ?? []).map((r) => ANYWAY_NOTES[r.reason]).filter(Boolean))].join(' ');
}

// namesUnindexedLine words the files held back because a file with the same name isn't indexed.
export function namesUnindexedLine(f) {
  const k = f.names?.unindexed ?? 0;
  if (!k) return '';
  const exts = (f.names?.held ?? []).map((h) => h.detail || 'no extension').join(', ');
  return `${formatCount(k)} ${k === 1 ? 'keeps its' : 'keep their'} name for now: a file with the same name${exts ? ` (${exts})` : ''} isn't in the archive index, and pairs are renamed together. Run the archive scan; a kind SD2NAS doesn't import stays this way.`;
}

// namesSkipLine words the files never renamed: "2 have no capture time".
export function namesSkipLine(f) {
  const k = f.names?.no_date ?? 0;
  return k ? `${formatCount(k)} ${k === 1 ? 'has' : 'have'} no capture time, so ${k === 1 ? 'it keeps its' : 'they keep their'} name` : '';
}

// renameGroups gathers a rename preview's steps by group: pairs together, in plan order.
export function renameGroups(steps) {
  const out = [];
  const at = new Map();
  for (const s of steps ?? []) {
    if (s.group && at.has(s.group)) {
      out[at.get(s.group)].push(s);
      continue;
    }
    if (s.group) at.set(s.group, out.length);
    out.push([s]);
  }
  return out;
}

// shownSteps caps a change's steps for a card or a dialog (max Infinity: all of them): { shown, more }.
export function shownSteps(steps, max = 6) {
  const list = steps ?? [];
  return { shown: list.slice(0, max), more: Math.max(0, list.length - max) };
}

// Shift times on an archive folder (MYPR-588).

// formatShift words a shift in seconds as checks.FormatShift does: "+1974 days 3:00:00", "-0:00:05".
export function formatShift(secs) {
  const sign = secs < 0 ? '-' : '+';
  const abs = Math.abs(secs);
  const days = Math.floor(abs / 86400);
  const rest = abs % 86400;
  const hms = `${Math.floor(rest / 3600)}:${String(Math.floor(rest / 60) % 60).padStart(2, '0')}:${String(rest % 60).padStart(2, '0')}`;
  if (days === 1) return `${sign}1 day ${hms}`;
  if (days > 0) return `${sign}${days} days ${hms}`;
  return sign + hms;
}

// shiftCameraLine words one camera of the Shift times dialog: its name, how
// many of its files can be shifted, and their capture dates.
export function shiftCameraLine(c) {
  const dates = c.files.map((f) => f.capture.slice(0, 10)).sort();
  const range = dates.length === 0 ? '' : dates[0] === dates[dates.length - 1] ? dates[0] : `${dates[0]} – ${dates[dates.length - 1]}`;
  const left = c.files.length - c.shiftable;
  const n = left ? `${c.shiftable} of ${plural(c.files.length, 'file', 'files')}` : plural(c.files.length, 'file', 'files');
  return `${c.camera || 'Unknown camera'}: ${n}, ${range}`;
}

// noGPSLine says how many of the files a GPS clock shift moves have no GPS
// time to go by; '' when none.
export function noGPSLine(files) {
  const n = (files ?? []).filter((f) => f.no_gps && !f.left).length;
  if (!n) return '';
  return `${plural(n, 'file has', 'files have')} no usable GPS time, so SD2NAS can’t tell whether ${n === 1 ? 'its' : 'their'} clock was right. ${n === 1 ? 'It is' : 'They are'} shifted with the others.`;
}

// clockAheadNote is what the dialog says above the files that a GPS clock
// shift of secs moves, when the clock ran ahead (secs < 0): a right photo
// taken long after its last GPS fix looks ahead just the same.
export function clockAheadNote(secs) {
  return secs < 0
    ? "Check this list first. A photo whose time was already right can be in it, if it was taken long after the camera's last GPS fix."
    : '';
}

// shiftLeft groups a plan's files left alone by reason: [{reason, n}].
export function shiftLeft(left) {
  const by = new Map();
  for (const l of left ?? []) by.set(l.reason, (by.get(l.reason) ?? 0) + 1);
  return [...by].map(([reason, n]) => ({ reason, n }));
}

// planBytes is the size of a plan's files (what the originals take in quarantine).
export const planBytes = (plan) => (plan?.steps ?? []).reduce((n, s) => n + (s.size ?? 0), 0);

// batchTitle is a quarantine batch's heading after its day: its check, or
// for a change's batch (Shift times, Set date) the action and its folder.
export function batchTitle(b) {
  if (b.check_id === 'shift_times') return `Shift times · ${leaf(sessionOf(b.files?.[0]?.rel_path ?? ''))}`;
  if (b.check_id === 'set_date') return `Set date · ${leaf(sessionOf(b.files?.[0]?.rel_path ?? ''))}`;
  return checkTitle(b.check_id);
}

// Set date on Bad capture dates (MYPR-608): Shift times with an anchor,
// or for photos with no date a date written into them (MYPR-611).

// REWRITE_EXTS are the file types a shift rewrites (checks.shiftExts).
const REWRITE_EXTS = new Set(['jpg', 'jpeg', 'heic', 'mp4', 'm4v', 'mov']);

// mediaNoun is what to call files (each with its kind): photos, videos, or files when both.
export function mediaNoun(files) {
  const videos = files.filter((f) => f.kind === 'video').length;
  if (!videos) return ['photo', 'photos'];
  return videos === files.length ? ['video', 'videos'] : ['file', 'files'];
}

// setDateWhy says why a Bad capture dates finding's photo can't have its
// date set ('' = it can): RAW files are never rewritten, and SD2NAS
// rewrites only some kinds of file. A photo with no date can be set: it
// gets one written. The server decides; this words the button.
export function setDateWhy(f) {
  const m = f?.members?.[0];
  if (!m) return 'It can’t be set here';
  if (m.kind === 'raw') return 'RAW files can’t be rewritten';
  const ext = extOf(m.rel_path).toLowerCase();
  return REWRITE_EXTS.has(ext) ? '' : `SD2NAS doesn’t rewrite .${ext} files`;
}

// setDateEligible reports whether a finding's photo can have its date set
// (setDateWhy): it shows the row's button.
export const setDateEligible = (f) => !setDateWhy(f);

// setDatePick sums up a selection for the Set date button: the selected
// findings (in list order), how many folders they span, how many can be
// set and how many of those have no date. ok: one folder with at least one
// photo that can be set, all of them dated or all with no date; why says
// what stops it ('' = ok).
export function setDatePick(findings, selected) {
  const picked = (findings ?? []).filter((f) => selected.has(f.id));
  const folders = new Set(picked.map((f) => f.folder)).size;
  const eligible = picked.filter(setDateEligible);
  const undated = eligible.filter((f) => f.reason === 'none').length;
  let why = '';
  if (folders > 1) why = `${folders} folders · set dates one folder at a time`;
  else if (!eligible.length) {
    const whys = new Set(picked.map(setDateWhy));
    why = whys.size === 1 ? [...whys][0] : 'None of these can be set here';
  } else if (undated && undated < eligible.length) why = 'Set photos with no date apart from dated ones';
  return { picked, folders, eligible: eligible.length, undated, ok: !why, why };
}

// setDateNote is the selection bar's note: why Set date… is off.
export const setDateNote = (pick) => pick.why;

// setDateWritePrefill is the "taken at" field's first value for photos
// with no date: the folder's date at noon, or nothing to go on.
export const setDateWritePrefill = (folderDate) => (/^\d{4}-\d{2}-\d{2}$/.test(folderDate ?? '') ? `${folderDate}T12:00:00` : '');

// setDatePrefill is the "really taken at" field's first value: the
// folder's date with the photo's own time of day, or (no folder date) the
// time it reads now. Capture times are "YYYY-MM-DDTHH:MM:SS".
export function setDatePrefill(folderDate, capture) {
  const time = (capture ?? '').slice(11, 19);
  if (/^\d{4}-\d{2}-\d{2}$/.test(folderDate ?? '') && time.length === 8) return `${folderDate}T${time}`;
  return (capture ?? '').slice(0, 19);
}

// setDateCameras lists the cameras of the photos a Set date moves, in
// order, "" as "Unknown camera": more than one means one shift fits all
// only if every clock was off by the same amount.
export function setDateCameras(files) {
  const out = [];
  for (const f of files ?? []) {
    if (f.left) continue;
    const c = f.camera || 'Unknown camera';
    if (!out.includes(c)) out.push(c);
  }
  return out;
}

// stepsOf is what a Fixed card lists of its change: a change that fixed
// several findings (its steps name them) shows each finding its own step.
export function stepsOf(change, findingID) {
  const steps = change?.steps ?? [];
  if (!steps.some((s) => s.finding_id)) return steps;
  return steps.filter((s) => s.finding_id === findingID);
}

// changeFindings is how many findings a change fixed: one, or as many as its
// done steps name. A change of several listed with one of its findings
// carries only that finding's steps, and the count (findings).
export function changeFindings(change) {
  if (change?.findings) return change.findings;
  const ids = new Set((change?.steps ?? []).filter((s) => s.state === 'done').map((s) => s.finding_id).filter(Boolean));
  return Math.max(1, ids.size);
}

// revertSteps is what the Revert dialog lists of a change: its done steps,
// capped, and how many more go back with them (for a change of several
// findings listed with one of them, the other findings' too).
export function revertSteps(change, max = 8) {
  const done = shownSteps((change?.steps ?? []).filter((s) => s.state === 'done'), max);
  if (!change?.findings) return done;
  return { shown: done.shown, more: Math.max(done.more, change.findings - done.shown.length) };
}
