import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  countLabel, countClass, checkState, statusPill, runProblem, phaseSteps, progressPercent, progressLine,
  groupByFolder, folderPairLabel, sessionOf, defaultKeep, keepIn, keptFolder, copyLines, removals, removalBytes, removalCount,
  checkSections, orderedChecks, openGroups, handledLine, strayOff, strayFits, strayWhere, mediaNoun, brokenLabel, ingestLine, purgeTitle, purgeButton, purgeNotes, purgeToast, purgeLeft, actionToast, nightlyLine, damagedOpen, badgeText, dirOf, leaf, localDay, CHECKS, stem, swapped, dims, extOf, dateReason, captureLabel, mismatchLine, groupCounts, mismatchGroups, FOLDER_GROUPS,
  mismatchOff, folderWindow, cameraMatches, reviewPhotos, photoKey, SILENT_GROUPS, silentGroups, silentCopies, silentFound, coverageLine, coveragePercent, emptyLine, unreadLine, problemClass,
  problemPill, runLabel, longRunNote, uncheckedLine, emptyTitle, noVerdict, clockAmount, clockOff, clockLine, clockStuck, leadOf, formatSections, formatFiles,
} from './checks.js';

const last = { finished_at: '2026-12-08T03:21:00Z', found: 1 };

test('countLabel and countClass', () => {
  assert.equal(countLabel({ id: 'duplicates', open: 0 }), 'Not run yet');
  assert.equal(countLabel({ id: 'duplicates', open: 0, last }), 'Nothing found');
  assert.equal(countLabel({ id: 'duplicates', open: 48, last }), '48 groups');
  assert.equal(countLabel({ id: 'broken', open: 1, last }), '1 file');
  assert.equal(countClass({ id: 'broken', open: 3, last }), 'bad');
  assert.equal(countClass({ id: 'duplicates', open: 3, last }), 'warn');
  assert.equal(countClass({ id: 'duplicates', open: 0, last }), 'muted');
});

test('checkState and statusPill', () => {
  const st = { running: { check: 'broken', paused_by: '' }, queued: ['duplicates'] };
  assert.equal(checkState(st, 'broken'), 'running');
  assert.equal(checkState(st, 'duplicates'), 'queued');
  assert.equal(checkState({ running: { check: 'broken', paused_by: 'busy' }, queued: [] }, 'broken'), 'paused');
  assert.equal(checkState(st, 'other'), 'idle');
  assert.deepEqual(statusPill(st, { id: 'broken' }), { text: 'Running', cls: 'acc' });
  assert.deepEqual(statusPill({ queued: [] }, { id: 'x', open: 0 }), { text: 'Not run yet', cls: '' });
  assert.deepEqual(statusPill({ queued: [] }, { id: 'duplicates', open: 1200, last }), { text: '1,200 open', cls: 'warn' });
  assert.deepEqual(statusPill({ queued: [] }, { id: 'broken', open: 0, last }), { text: '✓ Nothing found', cls: 'ok' });
});

test('runProblem says whether the list is from the run before', () => {
  assert.equal(runProblem({ last }), '');
  assert.match(runProblem({ open: 9, dismissed: 0, last: { ...last, error: "Archive/ isn't there." } }), /failed at .*Archive\/ isn't there\. The list is from the run before\.$/);
  assert.match(runProblem({ open: 0, dismissed: 0, last: { ...last, stopped: true, error: 'x' } }), /was stopped at [^.]*\.$/);
});

test('phases and progress', () => {
  const p = { phases: ['index', 'headers', 'checking'], phase: 'headers', done: 61204, total: 152418, paused_by: '' };
  assert.deepEqual(phaseSteps(p).map((s) => s.state), ['done', 'current', 'todo']);
  assert.equal(phaseSteps(p)[1].label, 'Reading file headers');
  assert.equal(progressPercent(p), 40);
  assert.equal(progressPercent({ ...p, total: 0 }), null);
  assert.equal(progressLine(p), '61,204 of 152,418 files');
  assert.equal(progressLine({ ...p, paused_by: 'busy' }), 'Waiting for an import or promote to finish. It carries on by itself.');
  assert.equal(progressLine({ ...p, paused_by: 'user' }), 'Paused. Press Resume to carry on.');
  assert.equal(progressLine({ ...p, phase: 'index', total: 0 }), 'Reading the index…');
});

const dup = (id, folder, paths) => ({
  id, folder, members: paths.map((p, i) => ({ rel_path: p, size: 10 * (i + 1), keep: i === 0 })),
});

test('duplicates: groups, labels and keeps', () => {
  const a = dup(1, 'Archive/2019-08 - misc\nArchive/2019-08-10 - Lake', ['Archive/2019-08-10 - Lake/a.NEF', 'Archive/2019-08 - misc/a.NEF']);
  const b = dup(2, 'Archive/2019-08 - misc\nArchive/2019-08-10 - Lake', ['Archive/2019-08 - misc/b.NEF', 'Archive/2019-08-10 - Lake/b.NEF']);
  const c = dup(3, 'Archive/x\nArchive/y\nArchive/z', ['Archive/x/Selects/c.jpg', 'Archive/y/c.jpg', 'Archive/z/c.jpg']);
  const groups = groupByFolder([a, b, c]);
  assert.equal(groups.length, 2);
  assert.equal(folderPairLabel(groups[0].folder), '2019-08 - misc ⇄ 2019-08-10 - Lake');
  assert.equal(folderPairLabel(groups[1].folder), 'Copies in 3 folders');
  assert.equal(sessionOf('Archive/x/Selects/c.jpg'), 'Archive/x');
  assert.equal(sessionOf('Archive/2019/2019-08-10 - Lake/a.NEF'), 'Archive/2019/2019-08-10 - Lake');
  let keep = defaultKeep([a, b, c]);
  assert.deepEqual(keep, { 1: 'Archive/2019-08-10 - Lake/a.NEF', 2: 'Archive/2019-08 - misc/b.NEF', 3: 'Archive/x/Selects/c.jpg' });
  assert.equal(keptFolder(keep, [a, b]), '');
  keep = keepIn(keep, [a, b], 'Archive/2019-08-10 - Lake');
  assert.equal(keptFolder(keep, [a, b]), 'Archive/2019-08-10 - Lake');
  const items = removals([a, b, c], new Set([1, 2]), keep);
  assert.deepEqual(items, [{ id: 1, remove: ['Archive/2019-08 - misc/a.NEF'] }, { id: 2, remove: ['Archive/2019-08 - misc/b.NEF'] }]);
  assert.equal(removalBytes([a, b, c], items), 20 + 10);
  assert.equal(removalCount(items), 2);
  // Without a keep map the suggestion (keep: true) stays.
  assert.deepEqual(removals([c], new Set([3])), [{ id: 3, remove: ['Archive/y/c.jpg', 'Archive/z/c.jpg'] }]);
});

test('duplicates: copy lines name the files when the names differ', () => {
  // Same name in two folders: the folder alone tells the copies apart, as before.
  const apart = dup(1, 'Archive/2019-08 - misc\nArchive/2019-08-10 - Lake', ['Archive/2019-08-10 - Lake/a.NEF', 'Archive/2019-08 - misc/a.NEF']);
  assert.deepEqual(copyLines(apart), [
    { rel_path: 'Archive/2019-08-10 - Lake/a.NEF', dir: '2019-08-10 - Lake/', name: '' },
    { rel_path: 'Archive/2019-08 - misc/a.NEF', dir: '2019-08 - misc/', name: '' },
  ]);
  // Two names in one folder (MYPR-646): every line carries its file name.
  const xmas = 'Archive/2023/2023-12-21 - Wendy and Vince in Kirkland for Christmas';
  const same = dup(2, xmas, [`${xmas}/2023-12-25 18.32.30.JPG`, `${xmas}/2023-12-25 18.32.30_1.JPG`]);
  assert.deepEqual(copyLines(same).map((l) => [l.dir, l.name]), [
    ['2023/2023-12-21 - Wendy and Vince in Kirkland for Christmas/', '2023-12-25 18.32.30.JPG'],
    ['2023/2023-12-21 - Wendy and Vince in Kirkland for Christmas/', '2023-12-25 18.32.30_1.JPG'],
  ]);
  // Mixed: one name differs, so all of them are named; names differing only in case count.
  const mixed = dup(3, 'Archive/x\nArchive/y', ['Archive/x/c.jpg', 'Archive/y/c.jpg', 'Archive/y/C.JPG']);
  assert.deepEqual(copyLines(mixed).map((l) => l.name), ['c.jpg', 'c.jpg', 'C.JPG']);
  assert.deepEqual(copyLines(dup(4, 'Archive', ['Archive/top.jpg', 'Archive/a/top.jpg'])).map((l) => [l.dir, l.name]), [['', ''], ['a/', '']]);
});

test('duplicates: keeping a folder with two copies keeps the one already chosen there', () => {
  // a.jpg (suggested) and a_1.jpg sit in Lake, a third copy in misc.
  const f = dup(1, 'Archive/Lake\nArchive/misc', ['Archive/Lake/a.jpg', 'Archive/misc/a.jpg', 'Archive/Lake/a_1.jpg']);
  // From misc back to Lake: the suggested copy, not just the first one listed there.
  const g = { ...f, members: [f.members[1], f.members[2], f.members[0]].map((m) => ({ ...m })) };
  assert.deepEqual(keepIn({ 1: 'Archive/misc/a.jpg' }, [g], 'Archive/Lake'), { 1: 'Archive/Lake/a.jpg' });
  // The owner picked a_1.jpg in Lake: choosing Lake again keeps that one.
  assert.deepEqual(keepIn({ 1: 'Archive/Lake/a_1.jpg' }, [f], 'Archive/Lake'), { 1: 'Archive/Lake/a_1.jpg' });
  assert.deepEqual(keepIn({ 1: 'Archive/Lake/a_1.jpg' }, [f], 'Archive/misc'), { 1: 'Archive/misc/a.jpg' });
  // Neither kept nor suggested in the folder: its first copy there.
  const h = dup(2, 'Archive/Lake\nArchive/misc', ['Archive/misc/b.jpg', 'Archive/Lake/b_2.jpg', 'Archive/Lake/b.jpg']);
  assert.deepEqual(keepIn({ 2: 'Archive/misc/b.jpg' }, [h], 'Archive/Lake'), { 2: 'Archive/Lake/b_2.jpg' });
});

test('broken file labels', () => {
  const f = (reason, size, expected) => ({ reason, expected_size: expected, members: [{ size }] });
  assert.equal(brokenLabel(f('empty', 0, 0)), 'Empty · 0 bytes');
  assert.equal(brokenLabel(f('truncated', 1_200_000, 4_800_000)), 'Cut short · 1.2 of 4.8 MB');
  assert.equal(brokenLabel(f('truncated', 1_200_000, 0)), 'Cut short');
  assert.equal(brokenLabel(f('unreadable', 5, 0)), "Can't be read");
  assert.equal(ingestLine({}), 'Indexed before SD2NAS: no import to get it from.');
  assert.match(ingestLine({ ingest: { card: 'EOS_DIGITAL', at: '2025-04-03T10:00:00Z' } }), /^Imported 2025-04-0\d from card EOS_DIGITAL\.$/);
});

test('purge dialog wording', () => {
  assert.equal(purgeTitle({ purgeable: 298 }), 'Purge 298 files?');
  assert.deepEqual(purgeNotes({ purgeable: 3, kept_gone: [], missing: 0 }).map((n) => n.cls), ['ok']);
  const gone = purgeNotes({ purgeable: 296, kept_gone: [{}, {}], missing: 1 });
  assert.equal(gone[0].cls, 'bad');
  assert.match(gone[0].text, /^The copy kept for 2 of these files isn't in the archive any more\. Those are left out/);
  assert.equal(gone[1].cls, 'warn');
  // The archive's copy is damaged: what is left here may be the last good one.
  const good = purgeNotes({ purgeable: 2, kept_gone: [], last_good: [{}], missing: 0 });
  assert.deepEqual(good.map((n) => n.cls), ['bad']);
  assert.equal(good[0].text, "The archive's copy of one of these files is damaged, so this may be the last healthy one. It is left out of the purge: restore it instead.");
  assert.match(purgeNotes({ purgeable: 0, kept_gone: [], last_good: [{}, {}], missing: 0 })[0].text, /copy of 2 of these files .* restore them instead\.$/);
});

test('purge dialog: what is read first, and a kept copy that changed', () => {
  const n = purgeNotes({ purgeable: 5, kept_gone: [], last_good: [], kept_changed: [], missing: 0, reads: 3, read_bytes: 12_000_000 });
  assert.deepEqual(n.map((x) => x.cls), ['ok', '']);
  assert.equal(n[1].text, 'SD2NAS reads the 3 kept copies first (12.0 MB), in the background, and leaves out any file whose kept copy is damaged.');
  const odd = purgeNotes({ purgeable: 0, kept_gone: [], last_good: [], kept_changed: [{}], missing: 0, reads: 0 });
  assert.deepEqual(odd, [{ cls: 'warn', text: "The copy kept for one of these files changed since the last scan, or can't be read. It is left out of the purge: rescan the archive, then try again." }]);
});

test('purge dialog: both copies damaged', () => {
  const plan = { purgeable: 0, kept_gone: [], last_good: [], both_damaged: [{}], kept_changed: [], missing: 0, reads: 0 };
  assert.equal(purgeTitle(plan), 'Purge 1 file?');
  assert.equal(purgeButton(plan), 'Compare and purge');
  assert.deepEqual(purgeNotes(plan), [{ cls: 'warn', text: "One of these files is damaged, and so is the archive's copy. The purge compares the two and deletes this one only if they're identical. Otherwise it stays, and this page says what you can do." }]);
  const two = { ...plan, purgeable: 3, both_damaged: [{}, {}] };
  assert.deepEqual([purgeTitle(two), purgeButton(two)], ['Purge 3 files?', 'Purge 3 files']);
  assert.deepEqual(purgeNotes(two).map((n) => n.cls), ['warn']); // not "the copy kept is still in the archive"
  assert.match(purgeNotes(two)[0].text, /^2 of these files are damaged, and so are the archive's copies\./);
  assert.equal(purgeButton({ ...plan, both_damaged: [], missing: 2 }), 'Take them off the list');
  assert.equal(purgeButton({ ...plan, both_damaged: [] }), '');
});

// A purge or Broken files lists damage before Silent damage ever ran.
test('open findings of a check that never ran', () => {
  const sum = { id: 'silent_damage', open: 2, possible: 0, dismissed: 0 };
  assert.equal(countLabel(sum), '2 files');
  assert.equal(countClass(sum), 'bad');
  assert.deepEqual(statusPill({ checks: [sum] }, sum), { text: '2 open', cls: 'bad' });
  const none = { ...sum, open: 0 };
  assert.equal(countLabel(none), 'Not run yet');
  assert.equal(countClass(none), 'muted');
  assert.deepEqual(statusPill({ checks: [none] }, none), { text: 'Not run yet', cls: '' });
});

test('purge progress and result', () => {
  const p = { phase: 'purging', phases: ['purging'], done: 3, total: 1200, paused_by: '' };
  assert.equal(progressLine(p), '3 of 1,200 files');
  assert.match(progressLine({ ...p, paused_by: 'busy' }), /^Waiting for an import or promote/);
  const r = (o) => ({ finished_at: '2026-12-26T12:00:00Z', files: 5, done: 5, bytes: 2_000_000, left: [], missing: 0, ...o });
  assert.deepEqual(purgeToast(r()), { text: 'Purged 5 files, freeing 2.0 MB.', kind: 'ok' });
  assert.deepEqual(purgeToast(r({ done: 0, bytes: 0, missing: 2 })), { text: 'Took 2 files off the list.', kind: 'ok' });
  assert.deepEqual(purgeToast(r({ done: 1, stopped: true })), { text: 'Purge stopped. Purged 1 file, freeing 2.0 MB. The rest are still in quarantine.', kind: 'warn' });
  assert.equal(purgeToast(r({ error: 'x', done: 0 })).text, 'The purge failed: x. Purged 0 files. The rest are still in quarantine.');
  const left = [{ rel_path: 'Archive/a.JPG', reason: 'One.' }, { rel_path: 'Archive/b.JPG', reason: 'Two.' }, { rel_path: 'Archive/c.JPG', reason: 'One.' }];
  assert.deepEqual(purgeToast(r({ done: 2, left })), { text: 'Purged 2 files, freeing 2.0 MB. 3 files are still in quarantine: the page says why.', kind: 'warn' });

  const l = purgeLeft(r({ left }), ['Archive/a.JPG', 'Archive/b.JPG', 'Archive/c.JPG', 'Archive/d.JPG']);
  assert.match(l.title, /^The purge at 2026-12-26 .* left 3 files in quarantine$/);
  assert.deepEqual(l.reasons, [{ reason: 'One.', files: ['Archive/a.JPG', 'Archive/c.JPG'] }, { reason: 'Two.', files: ['Archive/b.JPG'] }]);
  // Restored since: nothing left to say.
  assert.equal(purgeLeft(r({ left }), ['Archive/d.JPG']), null);
  assert.equal(purgeLeft(r({ stopped: true }), ['Archive/d.JPG']), null); // the owner stopped it
  assert.match(purgeLeft(r({ stopped: true, error: 'x' }), ['Archive/d.JPG']).title, /^SD2NAS stopped during the last purge\./);
  assert.match(purgeLeft(r({ error: 'disk full' }), ['Archive/d.JPG']).title, /^The purge failed at .*: disk full$/);
  assert.equal(purgeLeft(undefined, ['Archive/d.JPG']), null);
  assert.equal(purgeLeft(r({ error: 'x' }), []), null);
});

test('action toasts', () => {
  assert.deepEqual(actionToast('Quarantined', { done: 3, left: [] }), { text: 'Quarantined 3 files.', kind: 'ok' });
  const t = actionToast('Quarantined', { done: 295, left: [{ reason: 'It changed.' }, { reason: 'It changed.' }, { reason: 'It changed.' }] }, ['JPG', 'JPGs']);
  assert.equal(t.text, 'Quarantined 295 JPGs. 3 JPGs were left in place: It changed.');
  assert.equal(t.kind, 'warn');
  assert.equal(actionToast('Restored', { done: 0, left: [{ reason: 'x' }] }).kind, 'bad');
});

test('footers, badge and paths', () => {
  assert.equal(nightlyLine([{ id: 'duplicates', nightly: true }, { id: 'broken', nightly: false }]), 'Nightly: Exact duplicates.');
  assert.equal(nightlyLine([{ id: 'broken', nightly: false }]), 'No check runs nightly.');
  // Broken files and silent damage count, without possible findings; no other check does.
  assert.equal(damagedOpen({ checks: [{ id: 'broken', open: 3 }] }), 3);
  assert.equal(damagedOpen({ checks: [{ id: 'broken', open: 3, possible: 1 }, { id: 'silent_damage', open: 2, possible: 0 }, { id: 'duplicates', open: 40 }] }), 4);
  assert.equal(damagedOpen(null), 0);
  assert.equal(badgeText(150), '99+');
  assert.equal(badgeText(12), '12');
  assert.equal(dirOf('Archive/2012/2012-03-03 - Snow/IMG_0931.JPG'), '2012/2012-03-03 - Snow/');
  assert.equal(leaf('Archive/2019/2019-08-10 - Lake'), '2019-08-10 - Lake');
});

test('localDay', () => {
  assert.equal(localDay(new Date(2026, 11, 7, 23, 30)), '2026-12-07');
});

test('HEIC/JPG helpers', () => {
  const f = { members: [{ rel_path: 'Archive/a/IMG_4012.HEIC', width: 4032, height: 3024 }, { rel_path: 'Archive/a/IMG_4012.jpg' }] };
  assert.equal(stem(f.members[0].rel_path), 'IMG_4012');
  assert.equal(extOf(f.members[0].rel_path), 'HEIC');
  assert.equal(swapped(f, 'Archive/a/IMG_4012.HEIC'), 'Archive/a/IMG_4012.jpg');
  assert.equal(dims(f.members[0]), '4032×3024');
  assert.equal(dims(f.members[1]), '');
  const noun = CHECKS.heic_jpg.nounFor;
  assert.deepEqual(noun([{ remove: ['a/x.jpg'] }, { remove: ['b/y.JPEG'] }]), ['JPG', 'JPGs']);
  assert.deepEqual(noun([{ remove: ['a/x.jpg'] }, { remove: ['b/y.HEIC'] }]), ['file', 'files']);
  assert.equal(CHECKS.heic_jpg.summary({ open: 3 }, [{ folder: 'a' }, { folder: 'a' }, { folder: 'b' }]), '3 pairs in 2 folders');
  // The Dismissed and Fixed tabs show other findings (or none): only the count is known there.
  const count = { heic_jpg: '3 pairs', duplicates: '3 groups', stray_photos: '3 files', bad_dates: '3 files' };
  for (const [id, want] of Object.entries(count)) {
    for (const state of ['dismissed', 'fixed']) assert.equal(CHECKS[id].summary({ open: 3 }, [{ state, folder: 'a', bytes: 5, members: [{}, {}] }]), want);
    assert.equal(CHECKS[id].summary({ open: 3 }, []), want);
  }
  assert.equal(CHECKS.heic_jpg.summary({ open: 1 }, [{ state: 'open', folder: 'a' }]), '1 pair in 1 folder');
  assert.equal(CHECKS.heic_jpg.summary({ open: 0 }, []), '0 pairs in 0 folders');
});

test('date check wording', () => {
  assert.equal(dateReason({ reason: 'reset' }), 'Camera reset date');
  assert.equal(captureLabel({ capture_time: '2000-01-01T00:00:14' }), '2000-01-01 00:00:14');
  assert.equal(captureLabel({}), 'No date in the file');
  const f = { outside: 41, total: 52, from: '2015-07-04', to: '2015-07-05', folder_date: '2014-07-04' };
  assert.equal(mismatchLine(f), "41 of 52 photos were taken 2015-07-04 – 2015-07-05, a year after the folder's date.");
  assert.equal(mismatchLine({ outside: 118, total: 187, from: '2021-01-02', to: '2021-01-30', folder_date: '2020-12' }), '118 of 187 photos were taken in 2021-01.');
  assert.equal(mismatchLine({ outside: 5, total: 9, from: '2018-03-01', to: '2018-03-01', folder_date: '2014-07-04' }), "5 of 9 photos were taken 2018-03-01, about 4 years after the folder's date.");
  assert.equal(mismatchLine({ outside: 6, total: 8, from: '2014-03-01', to: '2014-03-09', folder_date: '2014-07-04' }), "6 of 8 photos were taken 2014-03-01 – 2014-03-09, 4 months before the folder's date.");
});

test('folder/date mismatch groups', () => {
  const utc = { reason: 'utc', outside: 3, total: 3, from: '2019-07-04', to: '2019-07-04', folder_date: '2019-07-05' };
  assert.equal(mismatchLine(utc), "All 3 photos were taken 2019-07-04, a day before the folder's date. 2019-07-05 is their date in UTC, which iPhone file names use.");
  assert.equal(mismatchLine({ ...utc, outside: 2, total: 6 }), "The first 2 of 6 photos were taken 2019-07-04, a day before the folder's date. 2019-07-05 is their date in UTC, which iPhone file names use.");
  assert.equal(mismatchLine({ ...utc, from: '2019-07-05', folder_date: '2019-07-04' }).includes("a day after the folder's date"), true);

  assert.equal(mismatchLine({ outside: 5, total: 5, from: '2016-03-02', to: '2016-03-02', folder_date: '2016-03-10', offset_days: 8 }), "5 of 5 photos were taken 2016-03-02, 8 days before the folder's date.");
  assert.equal(mismatchLine({ outside: 5, total: 5, from: '2014-08-05', to: '2014-08-05', folder_date: '2014-07-04', offset_days: 32 }), "5 of 5 photos were taken 2014-08-05, 32 days after the folder's date.");
  assert.equal(mismatchLine({ outside: 5, total: 5, from: '2021-01-09', to: '2021-01-09', folder_date: '2020-12', offset_days: 39 }), '5 of 5 photos were taken 2021-01-09.');
  const nb = (t) => t.replaceAll(' ', '\u00a0');
  assert.equal(groupCounts({ id: 'folder_dates', groups: { utc: 140, year: 2, days: 1 } }), [nb('Wrong year 2'), nb('Days off 1'), nb('Off by one day (UTC) 140')].join(' · '));
  assert.equal(groupCounts({ id: 'folder_dates', groups: {} }), '');
  assert.equal(groupCounts({}), '');
  assert.equal(CHECKS.folder_dates.summary({ open: 3, groups: { utc: 2, month: 1 } }), `3 folders: ${nb('Wrong month 1')} · ${nb('Off by one day (UTC) 2')}`);
  assert.equal(CHECKS.folder_dates.summary({ open: 1 }), '1 folder');

  const f = (id, group, offset, folder = `Archive/${id}`) => ({ id, group, offset_days: offset, folder });
  const secs = mismatchGroups([f(1, 'utc', 1, 'Archive/b'), f(2, 'days', 5), f(3, 'year', 400), f(4, 'year', 800), f(5, 'utc', 1, 'Archive/a'), f(6, undefined, 0)]);
  assert.deepEqual(secs.map((s) => s.key), ['year', 'days', 'utc', '']);
  assert.deepEqual(secs.map((s) => s.findings.map((x) => x.id)), [[4, 3], [2], [5, 1], [6]]);
  assert.deepEqual(FOLDER_GROUPS.map((g) => g.key), ['impossible', 'year', 'month', 'days', 'utc']);
  // Any check with groups can use them; one without has none.
  assert.deepEqual(openGroups({ id: 'folder_dates', groups: { utc: 1, impossible: 2 } }).map((x) => [x.key, x.n]), [['impossible', 2], ['utc', 1]]);
  assert.deepEqual(openGroups({ id: 'broken', groups: { utc: 1 } }), []);
});

test('a folder date that cannot exist', () => {
  const f = { reason: 'impossible', group: 'impossible', folder: 'Archive/2019-13-01 - Typo', folder_date: '2019-13-01', suggest: '2019-01-13 - Typo', total: 4, outside: 4, from: '2019-01-13', to: '2019-01-14' };
  assert.equal(mismatchLine(f), 'There is no month 13. Its photos were taken 2019-01-13 – 2019-01-14.');
  assert.equal(mismatchLine({ ...f, folder_date: '2019-05-32', total: 1, to: f.from }), 'There is no day 32. Its photo was taken 2019-01-13.');
  assert.equal(mismatchLine({ reason: 'impossible', folder_date: '2019-15' }), 'There is no month 15.');
  assert.equal(mismatchOff(f), 'No such date');
  assert.equal(mismatchGroups([{ ...f, id: 2, group: 'year' }, { ...f, id: 1 }])[0].key, 'impossible');
});

test('checks under their sections, in the order the pages list them', () => {
  // The server's order is the nightly queue's.
  const sums = ['heic_jpg', 'duplicates', 'broken', 'bad_dates', 'folder_dates', 'stray_photos', 'gps_clock', 'old_names', 'unsupported_formats', 'silent_damage', 'damaged_pictures'].map((id) => ({ id }));
  assert.deepEqual(checkSections(sums).map((s) => [s.title, s.checks.map((c) => c.id)]), [
    ['Damaged or missed files', ['broken', 'silent_damage', 'damaged_pictures', 'unsupported_formats']],
    ['Dates and folders', ['bad_dates', 'folder_dates', 'stray_photos', 'gps_clock']],
    ['Duplicates and names', ['heic_jpg', 'duplicates', 'old_names']],
  ]);
  assert.deepEqual(orderedChecks(sums).map((c) => c.id), Object.keys(CHECKS));
  // A check this UI doesn't know is still listed, last; a section with none isn't shown.
  assert.deepEqual(checkSections([{ id: 'new_one' }, { id: 'duplicates' }]).map((s) => s.checks.map((c) => c.id)), [['duplicates', 'new_one']]);
  assert.deepEqual(checkSections(undefined), []);
  for (const [id, c] of Object.entries(CHECKS)) assert.match(c.empty, /^No \S/, id);
});

test('handledLine leaves quarantine out of a check that only dismisses', () => {
  assert.equal(handledLine({ id: 'stray_photos', resolved: 0, dismissed: 3 }), '3 dismissed');
  assert.equal(handledLine({ id: 'folder_dates', dismissed: 1, fixed: 2 }), '1 dismissed, 2 fixed');
  assert.equal(handledLine({ id: 'broken', resolved: 0, dismissed: 1200 }), '0 quarantined, 1,200 dismissed');
});

const silent = (id, group, members, o = {}) => ({ id, group, reason: 'changed', found_at: '2026-12-25T12:00:00Z',
  members: members.map(([rel_path, state, x]) => ({ rel_path, state, sha256: `s${id}`, kind: 'image', ...x })), ...o });

test('silent damage: sections, copies and the first line', () => {
  const only = silent(1, 'none', [['Archive/2019/Lake/Capture/DSC04417.ARW', 'damaged'], ['Archive/2019/Best/DSC04417.ARW', 'unchecked']]);
  const both = silent(2, 'healthy', [['Archive/2020/Garden/IMG_1.JPG', 'damaged'], ['Archive/2020/Best of/a.JPG', 'healthy', { read_at: '2026-12-25T12:00:00Z' }]]);
  const held = silent(3, 'healthy', [['Archive/2021/x.JPG', 'damaged'], ['Archive/2021/y/x.JPG', 'healthy', { read_at: '2026-12-25T12:00:00Z', quarantined: true }]]);
  const secs = silentGroups([both, held, only]);
  assert.deepEqual(secs.map((s) => [s.key, s.findings.map((f) => f.id)]), [['none', [1]], ['healthy', [2, 3]]]);
  assert.deepEqual(silentGroups([]), []);
  // A healthy copy in quarantine is said to be there: it can still be purged.
  assert.equal(silentGroups([both])[0].note, SILENT_GROUPS[1].note);
  assert.equal(secs[1].note, 'Another copy still matches. For 1 of these it’s in quarantine, where it can be purged. Restore it first.');
  assert.equal(silentGroups([held])[0].note, 'The copy that still matches is in quarantine, where it can be purged. Restore it first.');
  assert.equal(silentGroups([silent(4, 'odd', [['Archive/a.JPG', 'damaged']])])[0].key, 'none'); // never dropped

  assert.deepEqual(silentCopies(only).map((c) => [c.label, c.cls, c.dir, c.name]), [['Damaged', 'bad', '2019/Lake/Capture/', ''], ['Not checked', '', '2019/Best/', '']]);
  assert.deepEqual(silentCopies(both)[1], { rel_path: 'Archive/2020/Best of/a.JPG', dir: '2020/Best of/', name: 'a.JPG', label: 'Healthy', cls: 'ok', read: '2026-12-25', quarantined: false });
  assert.equal(silentCopies(held)[1].quarantined, true);
  assert.equal(silentFound(only), 'Damage found 2026-12-25');
  // A damaged file deleted since stays listed.
  const gone = silent(5, 'none', [['Archive/a.JPG', 'missing']]);
  assert.deepEqual([silentCopies(gone)[0].label, silentCopies(gone)[0].cls], ['Missing', 'bad']);
  assert.match(silentFound(gone), /^Damage found 2026-12-25, and gone from the archive since\./);
  assert.equal(silentFound({ ...only, reason: 'unreadable' }), 'Damage found 2026-12-25: a disk error, it can’t be read');
  // The viewer steps through the files in the list's order, one photo each.
  assert.deepEqual(reviewPhotos('silent_damage', [both, held, only]).map((x) => x.key), [photoKey(only, only.members[0]), photoKey(both, both.members[0]), photoKey(held, held.members[0])]);
});

test('silent damage: how much of the archive is covered', () => {
  const sum = (checked, files, o = {}) => ({ id: 'silent_damage', open: 0, dismissed: 0, coverage: { files, checked }, last: { ...last, checked: 3, ...o } });
  assert.equal(coverageLine(sum(41200, 148210)), '41,200 of 148,210 files checked at least once');
  assert.equal(coveragePercent(sum(41200, 148210)), 27);
  assert.equal(coveragePercent(sum(148209, 148210)), 99);
  assert.equal(coverageLine({ id: 'broken' }), '');
  assert.equal(coverageLine(sum(0, 0)), '');
  assert.equal(emptyLine(sum(41200, 148210)), 'The 41,200 files checked so far match. 107,010 haven’t been checked yet.');
  assert.equal(emptyLine(sum(5, 5)), 'All 5 files have been checked at least once, and match.');
  assert.match(emptyLine({ id: 'broken', last: { ...last, checked: 9 } }), /^Last run .* checked 9 files\.$/);
  assert.deepEqual(statusPill({ queued: [] }, sum(1, 2)), { text: '✓ Nothing found so far', cls: 'ok' });
  assert.deepEqual(statusPill({ queued: [] }, sum(2, 2)), { text: '✓ Nothing found', cls: 'ok' });
  assert.equal(countLabel(sum(1, 2)), 'Nothing found so far');
  assert.deepEqual(statusPill({ queued: [] }, { ...sum(1, 2), open: 3 }), { text: '3 open', cls: 'bad' });
  assert.equal(progressLine({ phase: 'contents', done: 1204, total: 1650, paused_by: '' }), '1,204 of 1,650 files');
  // A stopped run lost nothing.
  const stopped = { ...sum(1, 2, { stopped: true, error: 'x' }), open: 1 };
  assert.match(runProblem(stopped), /What it read is kept, and the next run carries on from there\.$/);
  assert.equal(problemClass(stopped), '');
  assert.equal(problemClass({ id: 'broken', last: { ...last, stopped: true } }), 'bad');
  assert.equal(problemClass(sum(1, 2, { error: 'x' })), 'bad');
  assert.equal(unreadLine(sum(1, 2)), '');
  assert.match(unreadLine(sum(1, 2, { unread: 1 })), /^1 file couldn’t be opened in the last run, so it wasn’t checked\./);
});

test('duplicates: a damaged copy is said to be one, and Keep copies in never picks it', () => {
  const f = { id: 1, members: [{ rel_path: 'Archive/a/x.jpg', state: 'damaged' }, { rel_path: 'Archive/b/x.jpg', keep: true }] };
  assert.deepEqual(copyLines(f).map((l) => !!l.damaged), [true, false]);
  assert.deepEqual(keepIn({ 1: 'Archive/b/x.jpg' }, [f], 'Archive/a'), { 1: 'Archive/b/x.jpg' });
});

test('stray photos', () => {
  const lake = 'Archive/2019/2019-08-10 - Lake';
  const f = { id: 1, reason: 'stray', folder: lake, folder_date: '2019-08-10', from: '2015-07-04', offset_days: 1498, outside: 4, total: 13,
    members: [{ rel_path: `${lake}/IMG_0101.JPG` }], fits: ['Archive/2015/2015-07-04 - BBQ', 'Archive/2015/2015-07 - misc'] };
  assert.equal(mismatchOff(f), '~4 years early');
  assert.equal(mismatchOff({ ...f, folder_date: '2017-03-11', from: '2016-03-11', offset_days: 365 }), '~1 year early');
  assert.equal(mismatchOff({ ...f, from: '2019-09-20', offset_days: 41 }), '41 days late');
  assert.deepEqual(strayOff(f), { text: '4 of 13 dated files', every: false });
  assert.deepEqual(strayOff({ outside: 1, total: 1 }), { text: '1 of 1 dated file', every: true });
  assert.deepEqual(strayFits(f), { best: '2015/2015-07-04 - BBQ/', also: '2015-07 - misc also covers this date' });
  assert.equal(strayFits({ fits: ['Archive/a', 'Archive/b', 'Archive/c'] }).also, '2 other folders also cover this date');
  assert.deepEqual(strayFits({ fits: ['Archive/a'] }), { best: 'a/', also: '' });
  assert.deepEqual(strayFits({}), { best: '', also: '' });
  assert.equal(strayWhere(f), '');
  assert.equal(strayWhere({ ...f, members: [{ rel_path: `${lake}/Capture/a.jpg` }, { rel_path: `${lake}/a copy.jpg` }] }), 'In Capture/ · Also here as a copy.jpg');
  assert.equal(CHECKS.stray_photos.summary({ open: 8 }, [{ folder: 'a' }, { folder: 'b' }]), '8 files in 2 folders');
  assert.deepEqual(reviewPhotos('stray_photos', [f, { ...f, id: 2, folder: 'Archive/x' }], new Set([lake])).map((p) => p.key), [`2/${lake}/IMG_0101.JPG`]);
});

test('mediaNoun', () => {
  assert.deepEqual(mediaNoun([{ kind: 'image' }, { kind: 'raw' }]), ['photo', 'photos']);
  assert.deepEqual(mediaNoun([{ kind: 'video' }]), ['video', 'videos']);
  assert.deepEqual(mediaNoun([{ kind: 'video' }, { kind: 'image' }]), ['file', 'files']);
});

test('Rename folder helpers mirror the Go planner', async () => {
  const { validFolderDate, splitFolderName, renamedFolder, renameStart, renamedPath } = await import('./checks.js');
  for (const [d, want] of Object.entries({
    '2015-06-18': true, '2015-06': true, '2015-06-00': true, '2016-02-29': true,
    '2015-02-29': false, '2015-06-31': false, '2015-13': false, '2015-00-01': false, '15-06-18': false, '2015-6-18': false, '': false, '1899-01-01': false,
  })) assert.equal(validFolderDate(d), want, d);
  assert.deepEqual(splitFolderName('2014-07-04 - BBQ', '2014-07-04'), { sep: ' - ', title: 'BBQ' });
  assert.deepEqual(splitFolderName('2015-06-21_Lake', '2015-06-21'), { sep: '_', title: 'Lake' });
  assert.deepEqual(splitFolderName('2015-06-21', '2015-06-21'), { sep: '', title: '' });
  assert.equal(renamedFolder('2015-06-21 - Lake Chelan', '2015-06-21', '2015-06-18', 'Lake Chelan'), '2015-06-18 - Lake Chelan');
  assert.equal(renamedFolder('2015-06-21_Lake', '2015-06-21', '2015-06-18', 'Lake'), '2015-06-18_Lake');
  assert.equal(renamedFolder('2015-06-21', '2015-06-21', '2015-06-18', 'Lake'), '2015-06-18 - Lake');
  assert.equal(renamedFolder('2015-06-21 - Lake', '2015-06-21', '2015-06-18', ''), '2015-06-18');
  const f = { folder: 'Archive/2015/2015-06-21 - Lake Chelan', folder_date: '2015-06-21', suggest: '2015-06-18 - Lake Chelan' };
  assert.deepEqual(renameStart(f), { date: '2015-06-18', title: 'Lake Chelan' });
  assert.deepEqual(renameStart({ folder: 'Archive/2020-12 - Phone', folder_date: '2020-12', suggest: '2021-01 - Phone' }), { date: '2021-01', title: 'Phone' });
  assert.equal(renamedPath(f.folder, '2015-06-18 - Lake'), '2015/2015-06-18 - Lake');
  assert.equal(renamedPath('Archive/X', 'Y'), 'Y');
});

test('cameraLines, changeToast, fixedLine, revertLeft, leadOf, handledCount', async () => {
  const { cameraLines, changeToast, fixedLine, revertLeft, leadOf, handledCount } = await import('./checks.js');
  assert.deepEqual(cameraLines({ cameras: [
    { camera: 'GoPro HERO3', files: 63, from: '2010-01-21', to: '2010-01-23' },
    { camera: '', files: 1, from: '2015-06-18', to: '2015-06-18' },
  ] }), ['GoPro HERO3: 63 files, 2010-01-21 – 2010-01-23', 'Unknown camera: 1 file, 2015-06-18']);
  assert.deepEqual(cameraLines({}), []);
  const cs = { title: 'Renamed folder A to B' };
  assert.deepEqual(changeToast('Applied', { done: 1, skipped: [], changeset: cs }), { text: 'Renamed folder A to B. You can revert it from the Fixed tab.', kind: 'ok' });
  assert.equal(changeToast('Applied', { done: 0, skipped: [{ reason: 'Something is there.' }], changeset: cs }).kind, 'bad');
  assert.deepEqual(changeToast('Reverted', { done: 0, skipped: [{ reason: 'It changed.' }], changeset: cs }), { text: 'Nothing was reverted: It changed.', kind: 'bad' });
  assert.equal(changeToast('Applied', { done: 1, skipped: [], warning: 'No log.', changeset: cs }).kind, 'warn');
  assert.match(fixedLine({ applied_at: '2026-12-16T10:00:00Z', log: 'Management/SD2NAS/Changes/2026-12-16-3.tsv' }), /^Applied \d{4}-\d{2}-\d{2} \d{2}:\d{2} · undo log Management\/SD2NAS\/Changes\/2026-12-16-3\.tsv$/);
  assert.equal(revertLeft({ steps: [{ state: 'done', reason: 'Taken.' }, { state: 'undone', reason: '' }] }), 'Taken.');
  assert.equal(revertLeft({ steps: [{ state: 'done', reason: '' }] }), '');
  assert.match(leadOf(CHECKS.folder_dates, true), /^Rename folder…/);
  assert.match(leadOf(CHECKS.folder_dates, false), /Let SD2NAS change the archive/);
  assert.equal(leadOf(CHECKS.broken, true), CHECKS.broken.lead);
  assert.equal(handledCount({ resolved: 1, dismissed: 2, fixed: 3 }), 6);
});

test('old file names: tiers, reasons, groups and capped steps', async () => {
  const { namesLine, namesDecideLine, namesSkipLine, namesUnindexedLine, renameGroups, shownSteps, anywayNotes, leadOf: lead } = await import('./checks.js');
  const f = { names: { iphone: 12, camera: 3, decide: 4, no_date: 1, traces: '2024/2024-11-14 - S/S.cosessiondb',
    reasons: [{ reason: 'capture_one', files: 3 }, { reason: 'sidecar', files: 1 }] } };
  assert.equal(namesLine(f), '12 iPhone · 3 camera files ready to rename');
  assert.equal(namesLine({ names: { iphone: 1 } }), '1 iPhone file ready to rename');
  assert.equal(namesLine({ names: { decide: 2 } }), 'Nothing to rename without your decision');
  assert.equal(namesDecideLine(f), '4 need your decision: Capture One (S.cosessiondb) 3, a sidecar file with the same name 1');
  assert.equal(namesDecideLine({ names: { decide: 0 } }), '');
  assert.equal(namesSkipLine(f), '1 has no capture time, so it keeps its name');
  assert.equal(anywayNotes(f), 'Renaming files in a Capture One session can cost their edits there. A sidecar with the same name keeps its old name, so it no longer goes with its file.');
  assert.equal(anywayNotes({ names: {} }), '');
  assert.match(namesUnindexedLine({ names: { unindexed: 2, held: [{ detail: '.rw2', files: 1 }, { detail: '.arw', files: 1 }] } }),
    /^2 keep their name for now: a file with the same name \(\.rw2, \.arw\) isn't in the archive index/);
  assert.equal(namesUnindexedLine({ names: {} }), '');
  assert.equal(namesSkipLine({ names: { no_date: 2 } }), '2 have no capture time, so they keep their name');
  const steps = [{ seq: 1, group: 1 }, { seq: 2, group: 1 }, { seq: 3, group: 2 }, { seq: 4 }];
  assert.deepEqual(renameGroups(steps).map((g) => g.map((s) => s.seq)), [[1, 2], [3], [4]]);
  assert.deepEqual(shownSteps([1, 2, 3], 2), { shown: [1, 2], more: 1 });
  assert.deepEqual(shownSteps(undefined), { shown: [], more: 0 });
  assert.deepEqual(shownSteps(Array(14).fill(0), Infinity), { shown: Array(14).fill(0), more: 0 }); // a GPS clock shift lists them all
  assert.match(lead(CHECKS.old_names, true, [{ id: 'rename_files' }]), /^Rename files…/);
  assert.match(lead(CHECKS.old_names, true, []), /dry run.*Show the Rename buttons/);
  assert.match(lead(CHECKS.old_names, false), /Let SD2NAS change the archive/);
  assert.equal(CHECKS.old_names.summary({ open: 2 }), '2 folders with old file names');
});

test('Shift times helpers (MYPR-588)', async () => {
  const { formatShift, shiftCameraLine, shiftLeft, noGPSLine, clockAheadNote, planBytes, batchTitle } = await import('./checks.js');
  assert.equal(formatShift(1974 * 86400 + 3 * 3600), '+1974 days 3:00:00');
  assert.equal(formatShift(-5), '-0:00:05');
  assert.equal(formatShift(86400 + 61), '+1 day 0:01:01');
  const cam = {
    camera: 'GoPro HERO3', shiftable: 2,
    files: [{ capture: '2010-01-23T10:00:00' }, { capture: '2010-01-21T10:05:33' }, { capture: '2010-01-21T10:05:33' }],
  };
  assert.equal(shiftCameraLine(cam), 'GoPro HERO3: 2 of 3 files, 2010-01-21 – 2010-01-23');
  assert.equal(shiftCameraLine({ camera: '', shiftable: 1, files: [{ capture: '2015-06-18T21:30:00' }] }), 'Unknown camera: 1 file, 2015-06-18');
  assert.deepEqual(shiftLeft([{ path: 'a', reason: 'RAW' }, { path: 'b', reason: 'RAW' }, { path: 'c', reason: 'x' }]), [{ reason: 'RAW', n: 2 }, { reason: 'x', n: 1 }]);
  assert.deepEqual(shiftLeft(undefined), []);
  assert.equal(noGPSLine([{ no_gps: true }, { no_gps: true }, { no_gps: true, left: 'RAW' }, {}]),
    '2 files have no usable GPS time, so SD2NAS can’t tell whether their clock was right. They are shifted with the others.');
  assert.match(noGPSLine([{ no_gps: true }]), /^1 file has .* its clock was right\. It is shifted/);
  assert.equal(noGPSLine([{}]), '');
  assert.match(clockAheadNote(-20 * 60), /^Check this list first\. A photo whose time was already right can be in it/);
  assert.equal(clockAheadNote(20 * 60), ''); // the clock ran behind
  assert.equal(planBytes({ steps: [{ size: 10 }, { size: 5 }] }), 15);
  assert.equal(batchTitle({ check_id: 'shift_times', files: [{ rel_path: 'Archive/2015-06-21 - Lake Chelan/a.JPG' }] }), 'Shift times · 2015-06-21 - Lake Chelan');
  assert.equal(batchTitle({ check_id: 'duplicates', files: [] }), 'Exact duplicates');
});

test('a change that left many files as they were is summarised, with one example', async () => {
  const { changeToast, skippedLine } = await import('./checks.js');
  const cs = { title: 'Shifted the times of 60 files from CASIO EX-Z750 by +1500 days 0:00:00' };
  const skipped = Array.from({ length: 60 }, (_, i) => ({ from: `Archive/2009-03-14 - Spring Break/CIMG${3088 + i}.JPG`,
    reason: `The shifted copy was not used: Casio:PreviewImageStart changed from 2286 to ${11000 + i}.` }));
  assert.deepEqual(changeToast('Applied', { done: 0, skipped, changeset: cs }), { kind: 'bad',
    text: "Nothing was changed: 60 files were left as they were, for example CIMG3088.JPG: The shifted copy was not used: Casio:PreviewImageStart changed from 2286 to 11000. SD2NAS's log lists each file with its reason (on Unraid: Docker → SD2NAS → Logs)." });
  assert.equal(skippedLine(skipped.slice(0, 2)), 'The shifted copy was not used: Casio:PreviewImageStart changed from 2286 to 11000. The shifted copy was not used: Casio:PreviewImageStart changed from 2286 to 11001.');
  assert.equal(skippedLine([]), '');
});

test('Set date: eligible photos, the selection, the prefill, cameras, a change of several findings', async () => {
  const { setDateEligible, setDateWhy, setDatePick, setDateNote, setDatePrefill, setDateWritePrefill, setDateCameras, stepsOf, changeFindings, batchTitle,
    leadOf: lead } = await import('./checks.js');
  const photo = (id, folder, rel, reason = 'reset', kind = 'image') => ({ id, folder, reason, members: [{ rel_path: `${folder}/${rel}`, kind }] });
  const bbq = 'Archive/2014-07-04 - BBQ';
  const a = photo(1, bbq, '2000-01-01 00.03.12.jpg');
  const raw = photo(2, bbq, 'DSC0001.ARW', 'reset', 'raw');
  const none = photo(3, bbq, 'IMG_1.jpg', 'none');
  const heic = photo(4, bbq, 'IMG_2.HEIC', 'future');
  const tif = photo(5, bbq, 'scan.tif');
  const other = photo(6, 'Archive/2013-05-01 - Other', '2000-01-01 00.09.00.jpg');
  const none2 = photo(7, bbq, 'IMG_0.JPG', 'none');
  const rawNone = photo(8, bbq, 'DSC0002.ARW', 'none', 'raw');
  assert.deepEqual(['clip.M4V', 'scan.tiff'].map((n) => setDateWhy(photo(9, bbq, n))), ['', 'SD2NAS doesn’t rewrite .tiff files']);
  // A photo with no date can be set (MYPR-611): it gets one written.
  assert.deepEqual([a, raw, none, heic, tif, other, rawNone].map(setDateEligible), [true, false, true, true, false, true, false]);
  assert.deepEqual([a, raw, none, tif, rawNone].map(setDateWhy), ['', 'RAW files can’t be rewritten', '', 'SD2NAS doesn’t rewrite .tif files', 'RAW files can’t be rewritten']);

  const all = [a, raw, none, heic, tif, other, none2, rawNone];
  let pick = setDatePick(all, new Set([1, 2]));
  assert.deepEqual([pick.folders, pick.eligible, pick.undated, pick.ok, pick.picked.map((f) => f.id)], [1, 1, 0, true, [1, 2]]);
  assert.equal(setDateNote(pick), '');
  pick = setDatePick(all, new Set([1, 6, 4]));
  assert.deepEqual([pick.folders, pick.ok], [2, false]);
  assert.equal(setDateNote(pick), '2 folders · set dates one folder at a time');
  // Photos with no date, a RAW among them left alone.
  pick = setDatePick(all, new Set([3, 7, 8]));
  assert.deepEqual([pick.eligible, pick.undated, pick.ok, setDateNote(pick)], [2, 2, true, '']);
  // Dated and undated together: set them apart.
  pick = setDatePick(all, new Set([1, 3]));
  assert.deepEqual([pick.ok, setDateNote(pick)], [false, 'Set photos with no date apart from dated ones']);
  // Nothing in it can be set: why, when it's one reason.
  pick = setDatePick(all, new Set([2, 8]));
  assert.deepEqual([pick.ok, setDateNote(pick)], [false, 'RAW files can’t be rewritten']);
  pick = setDatePick(all, new Set([2, 5]));
  assert.deepEqual([pick.ok, setDateNote(pick)], [false, 'None of these can be set here']);

  assert.equal(setDateWritePrefill('2007-09-25'), '2007-09-25T12:00:00');
  assert.equal(setDateWritePrefill(''), '');
  assert.equal(setDateWritePrefill(undefined), '');

  assert.equal(setDatePrefill('2014-07-04', '2000-01-01T00:03:12'), '2014-07-04T00:03:12');
  assert.equal(setDatePrefill('', '2000-01-01T00:03:12'), '2000-01-01T00:03:12');
  assert.equal(setDatePrefill(undefined, '2031-02-03T04:05:06+01:00'), '2031-02-03T04:05:06');

  assert.deepEqual(setDateCameras([{ camera: 'Canon EOS 80D' }, { camera: 'iPhone 12' }, { camera: 'Canon EOS 80D' }, { camera: 'X', left: 'RAW' }, { camera: '' }]),
    ['Canon EOS 80D', 'iPhone 12', 'Unknown camera']);

  const several = { steps: [{ seq: 1, finding_id: 1, state: 'done' }, { seq: 2, finding_id: 4, state: 'done' }, { seq: 3, finding_id: 5, state: 'skipped' }] };
  assert.deepEqual(stepsOf(several, 4).map((s) => s.seq), [2]);
  assert.equal(stepsOf({ steps: [{ seq: 1 }, { seq: 2 }] }, 9).length, 2); // a change of one finding: every step
  assert.equal(changeFindings(several), 2); // the skipped step's finding stayed open
  assert.equal(changeFindings({ steps: [{ seq: 1 }] }), 1);
  // As the Fixed tab lists a change of several: one finding's own step, and the count.
  const listed = { findings: 12, steps: [{ seq: 3, finding_id: 4, state: 'done' }] };
  assert.equal(changeFindings(listed), 12);
  assert.deepEqual(stepsOf(listed, 4).map((s) => s.seq), [3]);
  const { revertSteps } = await import('./checks.js');
  assert.deepEqual([revertSteps(listed).shown.length, revertSteps(listed).more], [1, 11]);
  const shift = { steps: Array.from({ length: 10 }, (_, i) => ({ seq: i + 1, state: 'done' })) };
  assert.deepEqual([revertSteps(shift).shown.length, revertSteps(shift).more], [8, 2]);

  assert.equal(batchTitle({ check_id: 'set_date', files: [{ rel_path: `${bbq}/a.jpg` }] }), 'Set date · 2014-07-04 - BBQ');
  assert.match(lead(CHECKS.bad_dates, true), /^Set date… corrects/);
  assert.match(lead(CHECKS.bad_dates, true), /A photo with no date gets the date you give written into it/);
  assert.doesNotMatch(lead(CHECKS.bad_dates, true), /Photos with no date/);
  assert.match(lead(CHECKS.bad_dates, false), /^Setting dates from here is off/);
});

test('mismatchOff: the folder card pill, from the numbers mismatchLine uses', () => {
  assert.equal(mismatchOff({ from: '2015-01-01', folder_date: '2019-07-21', offset_days: 1662 }), '~5 years early');
  assert.equal(mismatchOff({ from: '2015-07-04', folder_date: '2014-07-04', offset_days: 365 }), '~1 year late');
  assert.equal(mismatchOff({ from: '2015-03-11', folder_date: '2014-12-31', offset_days: 70 }), '~3 months late');
  assert.equal(mismatchOff({ from: '2014-06-20', folder_date: '2014-07-04', offset_days: 14 }), '14 days early');
  assert.equal(mismatchOff({ from: '2021-01-02', folder_date: '2020-12', offset_days: 32 }), '~1 month late');
  assert.equal(mismatchOff({ reason: 'utc', from: '2026-12-03', folder_date: '2026-12-04', offset_days: 1 }), '1 day early');
});

test("folderWindow: the check's window, a day folder from the day before to N days after, a month folder a day either side", () => {
  assert.deepEqual(folderWindow('2019-07-21', 31), { from: '2019-07-20', to: '2019-08-21' });
  assert.deepEqual(folderWindow('2019-07-21', 0), { from: '2019-07-20', to: '2019-07-21' });
  assert.deepEqual(folderWindow('2016-02', 31), { from: '2016-01-31', to: '2016-03-01' });
  assert.deepEqual(folderWindow('2016-12-00', undefined), { from: '2016-11-30', to: '2017-01-01' });
  assert.deepEqual(folderWindow('2007-09-31', 1), { from: '2007-09-30', to: '2007-10-02' }); // reads as 2007-10-01
  assert.deepEqual(folderWindow('2019-01-01', 31), { from: '2018-12-31', to: '2019-02-01' });
  assert.equal(folderWindow('2019-07-21', undefined), null); // the option isn't known: no column
  assert.equal(folderWindow('Misc', 31), null);
});

test('folderWindow exact: no grace day, for Off by one day (UTC) findings', () => {
  assert.deepEqual(folderWindow('2019-07-21', 31, true), { from: '2019-07-21', to: '2019-08-21' });
  assert.deepEqual(folderWindow('2016-02', 31, true), { from: '2016-02-01', to: '2016-02-29' });
  assert.deepEqual(folderWindow('2016-12-00', undefined, true), { from: '2016-12-01', to: '2016-12-31' });
});

test('cameraMatches: a mismatch finding uses the check\'s window, a UTC finding its exact date', () => {
  const mm = { reason: 'mismatch', folder_date: '2019-07-21' };
  const utc = { reason: 'utc', folder_date: '2019-07-21' };
  // Day folder, the day before its date: inside the check's window, so a mismatch finding counts it as matching…
  assert.equal(cameraMatches(mm, { from: '2019-07-20', to: '2019-07-20' }, 31), true);
  // …but in a UTC finding the day-early files are the finding.
  assert.equal(cameraMatches(utc, { from: '2019-07-20', to: '2019-07-20' }, 31), false);
  assert.equal(cameraMatches(mm, { from: '2019-07-19', to: '2019-07-19' }, 31), false);
  assert.equal(cameraMatches(utc, { from: '2019-07-21', to: '2019-07-21' }, 31), true);
  // Day folder, the last covered day and the one after.
  for (const f of [mm, utc]) {
    assert.equal(cameraMatches(f, { from: '2019-08-21', to: '2019-09-01' }, 31), true);
    assert.equal(cameraMatches(f, { from: '2019-08-22', to: '2019-09-01' }, 31), false);
    assert.equal(cameraMatches(f, { from: '2015-01-01', to: '2015-01-06' }, 31), false);
  }
  // The Lake-trip case: GoPro years early, iPhone the evening before the folder's date.
  const lake = { reason: 'mismatch', folder_date: '2019-07-21' };
  assert.equal(cameraMatches(lake, { from: '2015-01-01', to: '2015-01-06' }, 31), false);
  assert.equal(cameraMatches(lake, { from: '2019-07-20', to: '2019-07-20' }, 31), true);
  // Month folder: a day either side for a mismatch finding, the month only otherwise.
  const month = { reason: 'mismatch', folder_date: '2016-08' };
  assert.equal(cameraMatches(month, { from: '2016-09-01', to: '2016-09-01' }, 31), true);
  assert.equal(cameraMatches(month, { from: '2016-07-31', to: '2016-07-31' }, 31), true);
  assert.equal(cameraMatches(month, { from: '2016-09-02', to: '2016-09-06' }, 31), false);
  assert.equal(cameraMatches(month, { from: '2016-07-30', to: '2016-07-30' }, 31), false);
  const monthUtc = { reason: 'utc', folder_date: '2016-08' };
  assert.equal(cameraMatches(monthUtc, { from: '2016-09-01', to: '2016-09-01' }, 31), false);
  assert.equal(cameraMatches(monthUtc, { from: '2016-08-31', to: '2016-08-31' }, 31), true);
  assert.equal(cameraMatches(mm, { from: '2019-07-21', to: '2019-07-21' }, undefined), null);
});

test('reviewPhotos: the thumbnails a list shows, in its order', () => {
  const m = (rel, sha = rel) => ({ sha256: sha, rel_path: rel, kind: 'jpg', size: 1 });
  // Grouped by folder in first-seen order; duplicates show only a file's first copy.
  const dups = [
    { id: 1, folder: 'Archive/a⇄Archive/b', members: [m('Archive/a/1.jpg', 'x'), m('Archive/b/1.jpg', 'x')] },
    { id: 2, folder: 'Archive/c⇄Archive/d', members: [m('Archive/c/2.jpg', 'y'), m('Archive/d/2.jpg', 'y')] },
    { id: 3, folder: 'Archive/a⇄Archive/b', members: [m('Archive/a/3.jpg', 'z'), m('Archive/b/3.jpg', 'z')] },
  ];
  const got = reviewPhotos('duplicates', dups);
  assert.deepEqual(got.map((x) => x.rel_path), ['Archive/a/1.jpg', 'Archive/a/3.jpg', 'Archive/c/2.jpg']);
  assert.equal(got[0].name, '1.jpg'); // what the Lightbox titles it
  assert.equal(got[0].sha256, 'x');
  assert.equal(got[1].key, photoKey(dups[2], dups[2].members[0]));
  assert.deepEqual(reviewPhotos('bad_dates', dups).map((x) => x.rel_path), ['Archive/a/1.jpg', 'Archive/a/3.jpg', 'Archive/c/2.jpg']);
  // Bad capture dates leaves out the folders folded away; other checks don't fold.
  assert.deepEqual(reviewPhotos('bad_dates', dups, new Set(['Archive/a⇄Archive/b'])).map((x) => x.rel_path), ['Archive/c/2.jpg']);
  assert.equal(reviewPhotos('duplicates', dups, new Set(['Archive/a⇄Archive/b'])).length, 3);
  assert.deepEqual(reviewPhotos('broken', dups).map((x) => x.rel_path), ['Archive/a/1.jpg', 'Archive/c/2.jpg', 'Archive/a/3.jpg']);
  // HEIC/JPG pairs show both twins.
  const pairs = [{ id: 9, folder: 'Archive/p', members: [m('Archive/p/i.heic'), m('Archive/p/i.jpg')] }];
  assert.deepEqual(reviewPhotos('heic_jpg', pairs).map((x) => x.name), ['i.heic', 'i.jpg']);
  // Folder/date mismatch: its sections' order (wrong year first), each folder's samples.
  const mm = [
    { id: 4, folder: 'Archive/u', group: 'utc', offset_days: 1, samples: [m('Archive/u/a.jpg')] },
    { id: 5, folder: 'Archive/y', group: 'year', offset_days: 400, samples: [m('Archive/y/b.jpg'), m('Archive/y/c.jpg')] },
    { id: 6, folder: 'Archive/n', group: 'year', offset_days: 500 },
  ];
  assert.deepEqual(reviewPhotos('folder_dates', mm).map((x) => x.name), ['b.jpg', 'c.jpg', 'a.jpg']);
  assert.deepEqual(reviewPhotos('old_names', mm).map((x) => x.name), ['a.jpg', 'b.jpg', 'c.jpg']);
  // The same file in two findings is two photos, found again apart.
  const twice = [{ id: 7, folder: 'Archive/q', samples: [m('Archive/q/s.jpg')] }, { id: 8, folder: 'Archive/r', samples: [m('Archive/q/s.jpg')] }];
  assert.notEqual(reviewPhotos('old_names', twice)[0].key, reviewPhotos('old_names', twice)[1].key);
  assert.deepEqual(reviewPhotos('nope', dups), []);
});

// pictures is a Damaged pictures summary: checked of files photos, last run as given (null: never).
const pictures = (checked, files, last, o = {}) => ({ id: 'damaged_pictures', open: 0, possible: 0, dismissed: 0, coverage: { files, checked }, last: last && { finished_at: '2026-12-26T10:00:00Z', ...last }, ...o });

test('damaged pictures: possible ones never turn it red or add to the badge', () => {
  const some = pictures(9, 9, {}, { open: 4, possible: 2 });
  const only = pictures(9, 9, {}, { open: 2, possible: 2 });
  assert.equal(countClass(some), 'bad');
  assert.equal(countClass(only), 'warn');
  assert.deepEqual(statusPill({}, some), { text: '4 open', cls: 'bad' });
  assert.deepEqual(statusPill({}, only), { text: '2 open', cls: 'warn' });
  assert.equal(damagedOpen({ checks: [some] }), 2);
  assert.equal(damagedOpen({ checks: [only] }), 0);
  assert.equal(CHECKS.damaged_pictures.summary(some), '4 photos, 2 of them possible');
  assert.equal(CHECKS.damaged_pictures.summary(only), '2 photos, possible only');
  assert.equal(CHECKS.damaged_pictures.summary({ ...some, possible: 0 }), '4 photos');
  assert.deepEqual(problemPill('damaged_pictures', { possible: true }), { text: 'Possible', cls: 'warn' });
  assert.deepEqual(problemPill('damaged_pictures', { possible: false }), { text: 'Damaged', cls: 'bad' });
  assert.deepEqual(problemPill('broken', { reason: 'unreadable', members: [{ size: 1 }] }), { text: "Can't be read", cls: 'bad' });
});

test('damaged pictures: a run that was stopped or ran out of time goes on', () => {
  const never = pictures(0, 131900, null);
  assert.equal(statusPill({}, never).text, 'Not run yet');
  assert.equal(runLabel(never), 'Run now');
  assert.match(longRunNote(never), /^The first run reads every photo in full .* it keeps what it has checked\.$/);
  assert.equal(coverageLine(never), '');

  const stopped = pictures(11040, 131900, { stopped: true }, { open: 4 });
  assert.deepEqual(statusPill({}, stopped), { text: '8% checked', cls: '' });
  assert.equal(runLabel(stopped), 'Continue');
  assert.equal(coverageLine(stopped), 'Stopped at 11,040 of 131,900 photos. Continue carries on from there.');
  assert.equal(runProblem(stopped), ''); // nothing was lost
  assert.equal(longRunNote(stopped), '');
  // SD2NAS restarted: stopped, with an error that says so.
  assert.equal(runProblem(pictures(11040, 131900, { stopped: true, error: 'SD2NAS stopped before this run finished' })), '');

  const timeUp = pictures(11040, 131900, { time_up: true });
  assert.equal(statusPill({}, timeUp).text, '8% checked');
  assert.equal(runLabel(timeUp), 'Continue');
  assert.equal(coverageLine(timeUp), 'The run reached its time limit at 11,040 of 131,900 photos. Continue carries on from there.');
  assert.equal(coverageLine({ ...timeUp, nightly: true }), 'The run reached its time limit at 11,040 of 131,900 photos. Continue carries on from there, and so does the next nightly run.');

  // All read, and later some new photos: nothing to go on with, just another run.
  const done = pictures(131900, 131900, {});
  assert.equal(statusPill({}, done).text, '✓ Nothing found');
  assert.equal(coverageLine(done), '');
  assert.equal(coverageLine(pictures(131900, 131950, {})), '131,900 of 131,950 photos checked');
  assert.equal(runLabel(pictures(131900, 131950, {})), 'Run now');
  // Stopped just as it had read the last one.
  assert.equal(runLabel(pictures(131900, 131900, { stopped: true })), 'Run now');

  // A failed run is a problem, and keeps what it checked.
  assert.match(runProblem(pictures(5, 9, { error: 'ffmpeg is missing' })), /failed at .*: ffmpeg is missing\. What it has checked is kept, and the next run carries on from there\.$/);
  // Silent damage's own text stays.
  assert.equal(runLabel({ id: 'silent_damage', coverage: { files: 9, checked: 1 }, last: { stopped: true } }), 'Run now');
});

test('damaged pictures: progress, pause and empty states', () => {
  const p = { phase: 'decoding', phases: ['index', 'headers', 'decoding', 'checking'], done: 11040, total: 131900, paused_by: '' };
  assert.equal(progressLine(p), '11,040 of 131,900 photos');
  assert.equal(phaseSteps(p)[2].label, 'Reading pictures');
  assert.equal(progressLine({ ...p, paused_by: 'user' }), 'Paused at 11,040 of 131,900 photos. Press Resume to carry on. Other checks wait until then; Stop lets them run and keeps this progress.');
  assert.match(progressLine({ ...p, paused_by: 'busy' }), /^Waiting for an import or promote/);
  assert.equal(progressLine({ ...p, phase: 'headers', paused_by: 'user' }), 'Paused. Press Resume to carry on.');
  const sum = pictures(11040, 131900, null);
  assert.match(longRunNote(sum, p), /Later runs only read new photos\.$/);
  assert.equal(longRunNote(sum, { ...p, phase: 'headers' }), '');
  assert.equal(longRunNote({ id: 'broken', last: null }), '');

  assert.equal(emptyTitle(sum), 'No damaged pictures found so far');
  assert.equal(emptyLine(sum), 'Read 11,040 photos and found no damage. 120,860 haven’t been checked yet.');
  const done = pictures(10, 10, {});
  assert.equal(emptyTitle(done), 'No damaged pictures found');
  assert.equal(emptyLine(done), 'Read 10 photos and found no damage.');
  assert.equal(emptyTitle({ id: 'broken' }), 'No broken files found');
  // Photos it can't tell about aren't called undamaged.
  const some = { ...done, coverage: { files: 10, checked: 10, unchecked: 1 } };
  assert.equal(emptyLine(some), 'Read 9 photos and found no damage.');
  assert.match(uncheckedLine(some), /^SD2NAS can’t check 1 photo: .* tries the last kind again\.$/);
  assert.equal(uncheckedLine(done), '');

  const f = { id: 3, folder: 'Archive/T', members: [{ rel_path: 'Archive/T/a.jpg' }, { rel_path: 'Archive/U/a.jpg' }] };
  assert.deepEqual(reviewPhotos('damaged_pictures', [f]).map((x) => x.rel_path), ['Archive/T/a.jpg']);
});

test('damaged pictures: skipped photos never look like a clean run', () => {
  const skip = (checked, files, n, o) => pictures(checked, files, {}, { coverage: { files, checked, skipped: n }, ...o });
  const one = skip(9, 10, 1);
  assert.deepEqual(statusPill({}, one), { text: '1 skipped', cls: 'warn' });
  assert.match(unreadLine(one), /^SD2NAS skipped 1 photo because of an error\. Later runs try it again, .* check the disk/);
  // The disk couldn't read them: only a run of Silent damage clears that.
  const disk = skip(4, 1204, 1200, { coverage: { files: 1204, checked: 4, skipped: 1200, disk: 1200 } });
  assert.deepEqual(statusPill({}, disk), { text: '1,200 skipped', cls: 'warn' });
  assert.equal(unreadLine(disk), 'SD2NAS skipped 1,200 photos because of an error. The disk couldn’t read them, so they’re listed under Silent damage too. Check the disk, then run Silent damage to read them again, and this check after that. Until then, a card that holds the originals isn’t safe to format.');
  assert.equal(countLabel(disk), 'Nothing found so far');
  assert.equal(emptyTitle(disk), 'No damaged pictures found so far');
  assert.equal(runLabel({ ...disk, last: { stopped: true } }), 'Run now'); // nothing here to continue with
  const both = (n, d) => unreadLine(skip(0, 9, n, { coverage: { files: 9, checked: 0, skipped: n, disk: d } }));
  assert.match(both(3, 1), /The disk couldn’t read 1 of them, so it’s listed under Silent damage too\. .* to read it again, .* holds the original isn’t safe to format\. Later runs of this check try the other 2 again, after /);
  assert.match(both(3, 2), /couldn’t read 2 of them, so they’re .* try the other again, after /);
  assert.match(both(1, 1), /skipped 1 photo because of an error\. The disk couldn’t read it, so it’s listed/);
  // What it found comes first, and a run with none skipped says nothing.
  assert.equal(statusPill({}, skip(9, 10, 1, { open: 2 })).text, '2 open');
  assert.equal(unreadLine(skip(10, 10, 0)), '');
});

test('a run that failed never says nothing was found', () => {
  const failed = { finished_at: '2026-12-26T10:00:00Z', checked: 0, error: 'the cache folder is missing' };
  for (const id of ['damaged_pictures', 'silent_damage', 'broken', 'duplicates']) {
    const sum = { id, open: 0, dismissed: 0, last: failed };
    assert.deepEqual(statusPill({}, sum), { text: 'Last run failed', cls: 'bad' });
    assert.deepEqual([countLabel(sum), countClass(sum)], ['Last run failed', 'bad']); // the Archive page's row
    // What an earlier run found is still worth more.
    assert.match(countLabel({ ...sum, open: 3 }), /^3 /);
    assert.equal(statusPill({}, { ...sum, open: 3 }).text, '3 open');
    assert.equal(statusPill({}, { ...sum, last: { ...failed, error: '' } }).cls, 'ok');
    assert.equal(emptyTitle(sum), 'The last run failed');
    assert.equal(emptyLine(sum), 'Only a run that finishes can say whether there is anything to find.');
    assert.doesNotMatch(emptyTitle(sum, true), /failed/); // running again
  }
  // After an outage that ended the run.
  assert.equal(statusPill({}, pictures(0, 14, failed, { coverage: { files: 14, checked: 0, skipped: 10, disk: 10 } })).text, 'Last run failed');
});

test('a run stopped before it listed anything never says nothing was found', () => {
  const last = { finished_at: '2026-12-26T10:00:00Z', checked: 0, stopped: true, error: '' };
  const lists = Object.keys(CHECKS).filter((id) => !['silent_damage', 'damaged_pictures'].includes(id));
  assert.ok(lists.length >= 9);
  for (const id of lists) {
    const sum = { id, open: 0, dismissed: 0, last };
    for (const s of [sum, { ...sum, last: { ...last, error: 'SD2NAS stopped before this run finished' } }]) {
      assert.deepEqual(statusPill({}, s), { text: 'Last run stopped', cls: '' }, id);
      assert.deepEqual([countLabel(s), countClass(s)], ['Last run stopped', 'muted'], id);
      assert.equal(noVerdict(s), 'Last run stopped');
      assert.match(emptyTitle(s), /^(The last run was stopped|Not compared yet)$/, id);
      assert.doesNotMatch(emptyLine(s), /checked 0|None of/, id);
    }
    assert.match(countLabel({ ...sum, open: 3 }), /^3 /);
    assert.equal(noVerdict({ ...sum, last: { ...last, stopped: false } }), '');
  }
  // These two list what they find as they go, and count what they read.
  assert.equal(countLabel({ id: 'silent_damage', open: 0, last, coverage: { files: 9, checked: 4 } }), 'Nothing found so far');
  assert.equal(statusPill({}, pictures(4, 9, { ...last })).text, '44% checked');
});

test('GPS clock mismatch: the pill and the line', () => {
  const f = (reason, seconds, o = {}) => ({ reason, possible: reason !== 'clock', clock: { seconds, gps: 38, off: o.gps ?? 38, photos: 64, ...o } });
  const words = (x) => [clockOff(x), clockLine(x)].map((t) => t.replaceAll('\u00a0', ' '));
  assert.deepEqual(words(f('clock', 4320)), ['1 h 12 min ahead', '38 of 64 photos carry GPS time. This camera’s clock was 1 h 12 min ahead of it.']);
  assert.deepEqual(words(f('zone', -3605, { gps: 112, photos: 112 })), ['Possible · 1 h behind',
    '112 of 112 photos carry GPS time. This camera’s clock was exactly 1 h behind it: probably another time zone, not a wrong clock.']);
  // Some of them agree with GPS time: Shift times leaves those.
  assert.match(words(f('clock', 4320, { off: 30 }))[1], /was 1 h 12 min ahead of it in 30 of them\.$/);
  assert.match(words(f('no_zone', 4320, { least: 720, off: 30 }))[1], /ahead of UTC in 30 of them, which fits no time zone/);
  assert.deepEqual(words(f('day', 86400)), ['Possible · 1 day ahead',
    '38 of 64 photos carry GPS time. This camera’s clock was 1 day ahead of it: its date was set wrong, or it writes GPS time with the wrong date.']);
  assert.deepEqual(words(f('loose', 780, { off: 20 })), ['Possible · about 13 min ahead',
    '38 of 64 photos carry GPS time. This camera’s clock was about 13 min ahead of it in 20 of them, but too few photos agree on the amount: probably old GPS positions, not a wrong clock.']);
  // What an earlier shift left, and photos no shift can correct.
  assert.deepEqual(words(f('clock', 2400, { off: 4, after: true, shift: 4, rest: 5 })), ['40 min ahead',
    '38 of 64 photos carry GPS time. After an earlier shift, this camera’s clock was still 40 min ahead of it in 4 of them. 5 others are off by another amount.']);
  // The photos that shift skipped are off by what it corrected, not by old GPS positions.
  const again = { off: 2, after: true, shift: 2, again: -4320 };
  for (const reason of ['clock', 'loose']) {
    assert.deepEqual(words(f(reason, 4320, again)), [`${reason === 'loose' ? 'Possible · ' : ''}1 h 12 min ahead`,
      '38 of 64 photos carry GPS time. After an earlier shift, this camera’s clock was still 1 h 12 min ahead of it in 2 of them, the amount that shift corrected in other files.']);
  }
  assert.match(words(f('zone', -3600, { ...again, again: 3600 }))[1], /still exactly 1 h behind it in 2 of them, the amount that shift corrected in other files\.$/);
  assert.match(words(f('no_zone', 4320, { ...again, least: 720, again: -720 }))[1], /12 min or more\. The earlier shift corrected the same in other files\.$/);
  assert.equal(clockStuck(f('clock', 4320, { shift: 7 })), '');
  assert.match(clockStuck(f('clock', 4320, { shift: 0 })), /^SD2NAS can’t shift these photos: they are RAW files, .* Dismiss/);
  assert.match(clockStuck(f('clock', 4320, { shift: 0, off: 1 })), /^SD2NAS can’t shift this photo: it is a RAW file, /);
  // The clock may be a few minutes off as well: half-hour and 45-minute zones the same way.
  assert.match(words(f('zone', 12600 - 200))[1], /was about 3 h 30 min ahead of it: probably another time zone/);
  assert.match(words(f('zone', 13500))[1], /was exactly 3 h 45 min ahead of it/);
  assert.deepEqual(words(f('no_zone', 4320, { least: 720 })), ['Possible · 12 min or more off',
    '38 of 64 photos carry GPS time, but no time zone. This camera’s clock was 1 h 12 min ahead of UTC, which fits no time zone, so it was probably wrong by 12 min or more.']);
  assert.match(words(f('no_zone', -8640000, { least: 8596800, gps: 1, photos: 1 }))[1], /^1 of 1 photo carries GPS time, .* was 100 days behind UTC, .* 99 days 12 h or more\.$/);
  for (const [secs, want] of [[-170564400, '1,974 days 3 h'], [90000, '1 day 1 h'], [86340, '23 h 59 min'], [86399, '1 day'], [330, '6 min']]) {
    assert.equal(clockAmount(secs).replaceAll('\u00a0', ' '), want);
  }
  const sum = { id: 'gps_clock', open: 2, possible: 1, dismissed: 0 };
  assert.equal(CHECKS.gps_clock.summary(sum), '2 cameras, 1 of them possible');
  assert.equal(countClass(sum), 'warn');
  assert.equal(damagedOpen({ checks: [{ ...sum, open: 5 }] }), 0); // never in the Archive badge
  assert.match(leadOf(CHECKS.gps_clock, true), /possible\. Shift times… .*Dismiss/);
  assert.match(leadOf(CHECKS.gps_clock, false), /possible\. .*Let SD2NAS change the archive.*Dismiss/);
  const m = { sha256: 'x', rel_path: 'Archive/a/1.jpg', kind: 'image' };
  assert.deepEqual(reviewPhotos('gps_clock', [{ id: 1, folder: 'Archive/a', samples: [m] }]).map((p) => p.name), ['1.jpg']);
});

test('GPS clock mismatch: an empty list is no clean result until every header is read again', () => {
  const at = { finished_at: '2026-12-26T10:00:00Z', checked: 0 };
  const sum = (checked, last, o = {}) => ({ id: 'gps_clock', open: 0, possible: 0, dismissed: 0, coverage: { files: 1000, checked }, last, ...o });
  const stopped = sum(999, { ...at, stopped: true });
  assert.deepEqual(statusPill({}, stopped), { text: 'Last run stopped', cls: '' });
  assert.equal(countLabel(stopped), 'Last run stopped');
  // Another check read the rest of the headers: still nothing was compared.
  const others = sum(1000, { ...at, stopped: true });
  assert.deepEqual(statusPill({}, others), { text: 'Last run stopped', cls: '' });
  assert.equal(countLabel(others), 'Last run stopped');
  assert.equal(emptyTitle(others), 'Not compared yet');
  assert.match(emptyLine(others), /once it has read every photo’s header/);
  assert.equal(coverageLine(others), '');
  assert.equal(problemClass(others), '');
  assert.equal(emptyTitle(stopped), 'Not compared yet');
  assert.match(emptyLine(stopped), /once it has read every photo’s header/);
  assert.equal(coverageLine(stopped), 'Read 999 of 1,000 photos for their GPS time so far. The next run reads the rest.');
  assert.match(runProblem(stopped), /^The last run was stopped at .*\. What it read is kept\.$/);
  assert.equal(problemClass(stopped), '');
  assert.match(runProblem({ ...stopped, open: 1 }), /What it read is kept\. The list is from the run before\.$/);
  // A run that finished, but couldn't read a few.
  const some = sum(990, { ...at, checked: 40 });
  assert.equal(statusPill({}, some).text, '✓ Nothing found so far');
  assert.equal(emptyTitle(some), 'No GPS clock mismatches found so far');
  assert.equal(emptyLine(some), 'Compared 40 photos with GPS time.');
  assert.match(coverageLine(some), /^Read 990 of 1,000 photos/);
  // All of them.
  const all = sum(1000, at);
  assert.equal(statusPill({}, all).text, '✓ Nothing found');
  assert.equal(emptyTitle(all), 'No GPS clock mismatches found');
  assert.equal(emptyLine(all), 'None of the photos read carry GPS time.');
  assert.equal(coverageLine(all), '');
  assert.equal(coverageLine(sum(10, null)), ''); // never run: "Not run yet" says it
  assert.equal(statusPill({}, sum(10, { ...at, error: 'x' })).text, 'Last run failed');
});

test('unsupported formats: sections, names and counts', () => {
  const f = (id, folder, group, total, names, bytes = 10) => ({ id, state: 'open', folder: `Archive/${folder}`, group, detail: `${group} note`, total, bytes, members: [],
    samples: names.map((n) => ({ rel_path: `Archive/${folder}/${n}` })) });
  const ff = [f(1, '2014/Alps/Capture', 'rw2', 84, ['a.RW2', 'b.RW2', 'c.RW2']), f(2, 'Scans', 'tiff', 31, ['1.tiff']), f(3, '2012/Beach', 'rw2', 12, ['d.rw2']), f(4, '2012/Beach', 'm4v', 1, ['beach.m4v'])];
  assert.deepEqual(formatSections(ff).map((s) => [s.title, s.note, s.files, s.findings.map((x) => x.id)]),
    [['.rw2', 'rw2 note', 96, [3, 1]], ['.tiff', 'tiff note', 31, [2]], ['.m4v', 'm4v note', 1, [4]]]);
  assert.deepEqual(ff.map(formatFiles), ['a.RW2, b.RW2, c.RW2 and 81 more', '1.tiff and 30 more', 'd.rw2 and 11 more', 'beach.m4v']);
  const sum = { id: 'unsupported_formats', open: 4, dismissed: 1, groups: { rw2: 2, tiff: 1, m4v: 1 }, last: { ...last, checked: 5000 } };
  assert.equal(CHECKS.unsupported_formats.summary(sum, ff), '128 files in 3 folders');
  assert.equal(CHECKS.unsupported_formats.summary(sum, [{ ...ff[0], state: 'dismissed' }]), '3 formats'); // the Dismissed tab
  assert.deepEqual([countLabel(sum), countClass(sum)], ['3 formats', 'warn']);
  assert.equal(damagedOpen({ checks: [sum] }), 0); // never in the Archive badge
  assert.deepEqual(reviewPhotos('unsupported_formats', ff), []);
  const none = { ...sum, open: 0, dismissed: 0, groups: undefined };
  assert.deepEqual(statusPill({}, none), { text: '✓ Nothing found', cls: 'ok' });
  assert.equal(emptyTitle(none), 'No unsupported photos or videos found');
  assert.match(emptyLine(none), /checked 5,000 files\.$/);
  assert.equal(progressLine({ phase: 'folders', done: 1204, total: 0 }), '1,204 folders so far');
});

test('unsupported formats: folders that could not be read are named', () => {
  const sum = (dirs, at, o = {}) => ({ id: 'unsupported_formats', open: 0, dismissed: 0, last: { ...last, checked: 9, unread_folders: dirs, unread_at: at }, ...o });
  const one = sum(1, ['Archive/2014/Alps']);
  assert.deepEqual(statusPill({}, one), { text: '1 folder not read', cls: 'warn' });
  assert.equal(countLabel(one), 'Nothing found so far');
  assert.equal(emptyTitle(one), 'No unsupported photos or videos found so far');
  assert.equal(unreadLine(one), '1 folder couldn’t be read in the last run: 2014/Alps/. Files in it may be missing from this list; what an earlier run found there is kept. Check its permissions and the disk, then run this check again.');
  assert.match(unreadLine(sum(7, ['Archive/A', 'Archive/B'])), /^7 folders couldn’t be read in the last run: A\/, B\/ and 5 more\. Files in them may be/);
  assert.equal(statusPill({}, sum(1, ['Archive/A'], { open: 2 })).text, '2 open');
  assert.match(unreadLine(sum(1, ['Archive/A'], { open: 2 })), /^1 folder couldn’t/);
});
