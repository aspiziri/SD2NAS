import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { parseAmount, secondsBetween, shiftWall, shiftedName, folderDateOf, wholeFolderName, previewShift, shiftGroups, shiftOrder, previewShiftGroups } from './shift.js';

// The table the Go test (TestShiftRuleCases) reads too: Decision 27.
const cases = JSON.parse(readFileSync(new URL('./testdata/rules-cases.json', import.meta.url), 'utf8'));

test('rule cases: shiftWall', () => {
  assert.ok(cases.shiftWall.length >= 2);
  for (const c of cases.shiftWall) assert.equal(shiftWall(c.capture, c.seconds), c.want, JSON.stringify(c));
});

test('rule cases: shiftedName', () => {
  assert.ok(cases.shiftedName.length >= 5);
  for (const c of cases.shiftedName) assert.equal(shiftedName(c.name, c.capture, c.seconds), c.want, JSON.stringify(c));
});

test('rule cases: folderDate', () => {
  assert.ok(cases.folderDate.length >= 3);
  for (const c of cases.folderDate) assert.equal(folderDateOf(c.capture, c.dayStartsAt), c.want, JSON.stringify(c));
});

test('rule cases: wholeName', () => {
  assert.ok(cases.wholeName.length >= 2);
  for (const c of cases.wholeName) assert.equal(wholeFolderName(c.name, c.dates), c.want, JSON.stringify(c));
});

const amt = (sign, days, hours, minutes, seconds) => ({ sign, days, hours, minutes, seconds });

test('parseAmount', () => {
  assert.deepEqual(parseAmount(amt('+', '0', '1', '30', '0')), { seconds: 5400 });
  assert.deepEqual(parseAmount(amt('-', '0', '1', '30', '0')), { seconds: -5400 });
  assert.deepEqual(parseAmount(amt('+', '', '', '', '45')), { seconds: 45 });
  assert.deepEqual(parseAmount(amt('+', '0', '0', '0', '0')), { error: 'Shift by at least one second.' });
  assert.deepEqual(parseAmount(amt('+', '', '', '', '')), { error: 'Shift by at least one second.' });
  assert.deepEqual(parseAmount(amt('+', '1.5', '0', '0', '0')), { error: 'Use whole numbers.' });
  assert.deepEqual(parseAmount(amt('+', '0', 'x', '0', '0')), { error: 'Use whole numbers.' });
  assert.deepEqual(parseAmount(amt('-', '36525', '0', '0', '0')), { seconds: -3155760000 });
  assert.deepEqual(parseAmount(amt('+', '36525', '0', '0', '1')), { error: 'Shift by at most 100 years.' });
  assert.deepEqual(parseAmount(amt('+', '99999999999999999999', '0', '0', '0')), { error: 'Shift by at most 100 years.' });
});

test('secondsBetween', () => {
  assert.equal(secondsBetween('2000-01-01T00:03:10', '2000-01-01T00:03:20'), 10);
  assert.equal(secondsBetween('2025-05-30T14:02:00', '2025-05-30T14:02'), 0);
  // 9281 days (2000-01-01 to 2025-05-30, 7 leap days) and 13:58:50
  assert.equal(secondsBetween('2000-01-01T00:03:10', '2025-05-30T14:02'), (9281 * 24 * 3600) + (13 * 3600 + 58 * 60 + 50));
  assert.equal(secondsBetween('2025-05-30T14:02', '2000-01-01T00:03:10'), -((9281 * 24 * 3600) + (13 * 3600 + 58 * 60 + 50)));
});

test('shiftWall ignores DST', () => {
  assert.equal(shiftWall('2025-03-09T01:30:00', 3600), '2025-03-09T02:30:00');
  assert.equal(shiftWall('2025-11-02T01:30:00', 3600), '2025-11-02T02:30:00');
});

test('folderDateOf', () => {
  assert.equal(folderDateOf('2025-05-31T03:59:59', '04:00'), '2025-05-30');
  assert.equal(folderDateOf('2025-03-01T00:30:00', '04:00'), '2025-02-28');
  assert.equal(folderDateOf('2025-01-01T00:30:00', '04:00'), '2024-12-31');
});

test('wholeFolderName', () => {
  assert.equal(wholeFolderName('2025-05-30 - Trip', ['2025-05-31', '2025-06-01']), '2025-05-31 - Trip');
  assert.equal(wholeFolderName('Untitled', ['2025-05-31']), 'Untitled');
});

test('previewShift', () => {
  const files = [
    { name: '2025-05-30 23.00.00.JPG', capture_time: '2025-05-30T23:00:00' },
    { name: '2025-05-30 10.00.00.JPG', capture_time: '2025-05-30T10:00:00' },
    { name: 'clip.MP4', capture_time: '' },
  ];
  const folder = { name: '2025-05-30 - Trip', dates: ['2025-05-30'] };
  const whole = previewShift(files, 86400, { dayStartsAt: '04:00', folder, whole: true });
  assert.equal(whole.first.to, '2025-05-31 10.00.00.JPG');
  assert.equal(whole.last.to, '2025-05-31 23.00.00.JPG');
  assert.equal(whole.skipped, 1);
  assert.equal(whole.folderName, '2025-05-31 - Trip');
  const part = previewShift(files, 3 * 3600, { dayStartsAt: '04:00', folder, whole: false });
  assert.equal(part.moved, 0);
  assert.equal(part.folderName, null);
  assert.equal(previewShift(files, 5 * 3600, { dayStartsAt: '04:00', folder, whole: false }).moved, 1);
  assert.equal(previewShift(files, 3600, { dayStartsAt: '', folder, whole: false }).moved, null);
});

// MYPR-491: a month folder keeps its name, and a partial shift keeps the
// files that stay in its month (TestShiftPartialMonthFolder).
test('previewShift of a month folder', () => {
  const files = [
    { name: '2024-05-03 10.00.00.JPG', capture_time: '2024-05-03T10:00:00' },
    { name: '2024-05-30 10.00.00.JPG', capture_time: '2024-05-30T10:00:00' },
  ];
  const folder = { name: '2024-05-00', dates: ['2024-05-03', '2024-05-30'] };
  assert.equal(wholeFolderName('2024-05-00', ['2024-06-02']), '2024-05-00');
  assert.equal(wholeFolderName('2024-05-00 - Misc', ['2024-05-06']), '2024-05-06 - Misc');
  const whole = previewShift(files, 3 * 86400, { dayStartsAt: '04:00', folder, whole: true });
  assert.equal(whole.folderName, '2024-05-00');
  const part = previewShift(files, 3 * 86400, { dayStartsAt: '04:00', folder, whole: false });
  assert.equal(part.moved, 1); // 05-06 stays in May; 06-02 leaves
  const titled = { name: '2024-05-00 - Misc', dates: folder.dates };
  assert.equal(previewShift(files, 3 * 86400, { dayStartsAt: '04:00', folder: titled, whole: false }).moved, 2);
});

test('shiftGroups splits by folder and applies the server whole rule', () => {
  const folders = [{ id: 1, name: 'a', files: 2 }, { id: 2, name: 'b', files: 3 }, { id: 3, name: 'c', files: 1 }];
  const files = [{ sha256: 'x', folder_id: 2 }, { sha256: 'y', folder_id: 1 }, { sha256: 'z', folder_id: 1 }];
  const g = shiftGroups(files, folders);
  assert.deepEqual(g.map((x) => [x.folder.id, x.files.map((f) => f.sha256), x.whole]), [[1, ['y', 'z'], true], [2, ['x'], false]]);
  assert.deepEqual(shiftGroups([], folders), []);
});

test('previewShiftGroups', () => {
  const a = { id: 1, name: '2025-05-30 - Trip', dates: ['2025-05-30'], files: 2 };
  const b = { id: 2, name: '2025-06-01', dates: ['2025-06-01'], files: 3 };
  const files = [
    { name: '2025-06-01 08.00.00.JPG', capture_time: '2025-06-01T08:00:00', folder_id: 2 },
    { name: '2025-05-30 10.00.00.JPG', capture_time: '2025-05-30T10:00:00', folder_id: 1 },
    { name: '2025-05-30 23.00.00.JPG', capture_time: '2025-05-30T23:00:00', folder_id: 1 },
    { name: 'clip.MP4', capture_time: '', folder_id: 2 },
  ];
  const groups = shiftGroups(files, [a, b]);
  const p = previewShiftGroups(groups, 86400, { dayStartsAt: '04:00' });
  assert.equal(p.first.to, '2025-05-31 10.00.00.JPG');
  assert.equal(p.last.to, '2025-06-02 08.00.00.JPG');
  assert.equal(p.count, 3);
  assert.equal(p.skipped, 1);
  assert.deepEqual(p.renames, [{ folder: a, name: '2025-05-31 - Trip' }]); // a is whole, b is not
  assert.equal(p.moved, 1); // b's 08:00 file lands on 06-02
  // One folder: the same as previewShift.
  const one = previewShiftGroups([groups[0]], 3600, { dayStartsAt: '04:00' });
  const want = previewShift(groups[0].files, 3600, { dayStartsAt: '04:00', folder: a, whole: true });
  assert.deepEqual([one.first, one.last, one.count, one.skipped, one.renames[0].name, one.moved], [want.first, want.last, want.count, want.skipped, want.folderName, null]);
  // Without the day start: no rename or move preview.
  const blind = previewShiftGroups(groups, 3600, { dayStartsAt: '' });
  assert.equal(blind.moved, null);
  assert.equal(blind.renames, null);
  // An out-of-range result in any folder is the error.
  const late = shiftGroups([{ name: 'z.JPG', capture_time: '2099-12-31T23:00:00', folder_id: 2 }], [a, b]);
  assert.equal(previewShiftGroups(late, 7200, { dayStartsAt: '' }).error, 'Shifting by that much would put z.JPG outside 1970–2099.');
});

test('previewShift reports a result outside 1970-2099', () => {
  const folder = { name: 'x', dates: [] };
  const files = [{ name: 'a.JPG', capture_time: '2099-12-31T23:00:00' }];
  assert.equal(previewShift(files, 7200, { dayStartsAt: '', folder, whole: false }).error, 'Shifting by that much would put a.JPG outside 1970–2099.');
  assert.equal(previewShift(files, 60, { dayStartsAt: '', folder, whole: false }).error, undefined);
});

test('shiftOrder: by earliest capture, latest first for a positive shift, earliest first for a negative one', () => {
  // One card, a wrong clock, consecutive days (MYPR-474 review): in name
  // order, +1 day would want "2025-05-31" while that folder still has it.
  const a = { id: 1, name: '2025-05-30', dates: ['2025-05-30'], files: 1 };
  const b = { id: 2, name: '2025-05-31', dates: ['2025-05-31'], files: 1 };
  const c = { id: 3, name: 'Loose', dates: [], files: 1 };
  const files = [
    { name: 'x.JPG', capture_time: '2025-05-30T10:00:00', folder_id: 1 },
    { name: 'y.JPG', capture_time: '2025-05-31T09:00:00', folder_id: 2 },
    { name: 'z.MP4', capture_time: '', folder_id: 3 },
  ];
  const groups = shiftGroups(files, [a, b, c]);
  assert.deepEqual(groups.map((g) => g.folder.id), [1, 2, 3]); // the listing's order
  assert.deepEqual(shiftOrder(groups, 86400).map((g) => g.folder.id), [2, 1, 3]);
  assert.deepEqual(shiftOrder(groups, -86400).map((g) => g.folder.id), [1, 2, 3]);
  assert.deepEqual(shiftOrder(groups.slice().reverse(), -86400).map((g) => g.folder.id), [1, 2, 3]);
  assert.deepEqual(shiftOrder([], 60), []);
  // Both directions compare earliest captures: a whole folder's new name
  // comes from its earliest date.
  const wide = { id: 4, name: 'w', dates: [], files: 2 };
  const spread = shiftGroups([
    { name: 'p', capture_time: '2025-05-29T08:00:00', folder_id: 4 },
    { name: 'q', capture_time: '2025-06-02T08:00:00', folder_id: 4 },
    { name: 'y', capture_time: '2025-05-31T09:00:00', folder_id: 2 },
  ], [b, wide]);
  assert.deepEqual(shiftOrder(spread, 60).map((g) => g.folder.id), [2, 4]);
  assert.deepEqual(shiftOrder(spread, -60).map((g) => g.folder.id), [4, 2]);
  // A merged folder "2025-05-30" covering 05-30 and 06-02, next to "2025-05-31"
  // (MYPR-474 review): +1 day makes "2025-05-30" want "2025-05-31", so that
  // folder must go first, although "2025-05-30" holds the latest photo.
  const merged = { id: 5, name: '2025-05-30', dates: ['2025-05-30', '2025-06-02'], files: 2 };
  const pair = shiftGroups([
    { name: 'm1', capture_time: '2025-05-30T10:00:00', folder_id: 5 },
    { name: 'm2', capture_time: '2025-06-02T10:00:00', folder_id: 5 },
    { name: 'y', capture_time: '2025-05-31T09:00:00', folder_id: 2 },
  ], [merged, b]);
  assert.deepEqual(shiftOrder(pair, 86400).map((g) => g.folder.name), ['2025-05-31', '2025-05-30']);
  assert.deepEqual(shiftOrder(pair, -86400).map((g) => g.folder.name), ['2025-05-30', '2025-05-31']);
});
