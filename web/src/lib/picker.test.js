import { test } from 'node:test';
import assert from 'node:assert/strict';
import { matchFolders, matchSplit, findFolder, archiveMatch, pickerOptions, chooserRows, folderDepth, pickerKey, listPlace, LIST_MAX } from './picker.js';

const ARCHIVE = [
  { name: '2026-11-10 - Pumpkin patch', files: 57 },
  { name: '2026-11-11 - Veterans Day parade', files: 133 },
  { name: '2026-11-12 - Birthday', files: 88 },
  { name: '2026-11-12 - Ice skating', files: 214 },
  { name: '2026-11-22 - Thanksgiving', files: 509 },
];
const names = (l) => l.map((f) => f.name);

test('matchFolders keeps a partly typed date, ignoring case, in the given (oldest first) order', () => {
  assert.deepEqual(names(matchFolders(ARCHIVE, '2026-11-1')), ['2026-11-10 - Pumpkin patch', '2026-11-11 - Veterans Day parade', '2026-11-12 - Birthday', '2026-11-12 - Ice skating']);
  assert.deepEqual(names(matchFolders(ARCHIVE, '2026-11-12 - ICE')), ['2026-11-12 - Ice skating']);
  assert.deepEqual(matchFolders(ARCHIVE, '2026-11-13 - l'), []);
  assert.equal(matchFolders(ARCHIVE, '  ').length, ARCHIVE.length);
});

test('matchFolders finds what is typed anywhere in the name, ignoring case', () => {
  assert.deepEqual(names(matchFolders(ARCHIVE, 'bir')), ['2026-11-12 - Birthday']);
  assert.deepEqual(names(matchFolders(ARCHIVE, ' BIRTH ')), ['2026-11-12 - Birthday']);
  assert.deepEqual(names(matchFolders(ARCHIVE, 'day')), ['2026-11-11 - Veterans Day parade', '2026-11-12 - Birthday']);
  assert.deepEqual(names(matchFolders(ARCHIVE, '12 - ')), ['2026-11-12 - Birthday', '2026-11-12 - Ice skating']);
  assert.deepEqual(matchFolders(ARCHIVE, 'birthdays'), []);
});

test('matchSplit sets apart the first place the name holds what is typed', () => {
  assert.deepEqual(matchSplit('2026-11-12 - Birthday', 'bir'), ['2026-11-12 - ', 'Bir', 'thday']);
  assert.deepEqual(matchSplit('2026-11-12 - Birthday', '2026-11-1'), ['', '2026-11-1', '2 - Birthday']);
  assert.deepEqual(matchSplit('2026-11-12 - Birthday', ' DAY '), ['2026-11-12 - Birth', 'day', '']);
  assert.deepEqual(matchSplit('Day 1 - day 2', 'day'), ['', 'Day', ' 1 - day 2']); // the first one
  assert.deepEqual(matchSplit('2026-11-12 - Birthday', ''), ['', '', '2026-11-12 - Birthday']);
  assert.deepEqual(matchSplit('2026-11-12 - Birthday', 'lake'), ['', '', '2026-11-12 - Birthday']);
  assert.deepEqual(matchSplit('İzmir trip', 'trip'), ['İzmir ', 'trip', '']); // İ lowercases to two characters
});

test('findFolder is an exact match ignoring case and outer spaces', () => {
  assert.equal(findFolder(ARCHIVE, ' 2026-11-12 - ice skating ').name, '2026-11-12 - Ice skating');
  assert.equal(findFolder(ARCHIVE, '2026-11-12 - Ice'), null);
  assert.equal(findFolder(ARCHIVE, ''), null);
  assert.equal(findFolder([], 'x'), null);
});

test('pickerOptions hides a list that only repeats what is typed', () => {
  assert.deepEqual(pickerOptions(ARCHIVE, '2026-11-22 - Thanksgiving', false), []);
  assert.equal(pickerOptions(ARCHIVE, '2026-11-22 - Thanksgiving', true).length, 1); // asked for: show it
  assert.equal(pickerOptions(ARCHIVE, '2026-11-2', false).length, 1); // a prefix still offers the folder
  assert.equal(pickerOptions(ARCHIVE, '2026-11-1', false).length, 4);
  assert.equal(pickerOptions(ARCHIVE, 'birthday', false).length, 1); // part of a name: offered
  assert.deepEqual(pickerOptions(ARCHIVE, '2026-11-12 - birthday', false), []); // the whole name, in another case
});

test('pickerOptions lists matches newest first, the same order as chooserRows', () => {
  assert.deepEqual(names(pickerOptions(ARCHIVE, '2026-11-1', false)), ['2026-11-12 - Ice skating', '2026-11-12 - Birthday', '2026-11-11 - Veterans Day parade', '2026-11-10 - Pumpkin patch']);
  assert.deepEqual(pickerOptions(ARCHIVE, '', true), [...ARCHIVE].reverse()); // the chevron's whole list
  const archive = [{ name: '2024-07-14 - Tyler with Mimi and Popi', files: 160 }, { name: '2025-03-07 - Cougar Mountain Zoo with Mimi and Popi', files: 147 },
    { name: '2026-11-19 - Mimi and Popi Meet Nathan and Thanksgiving', files: 288 }, { name: 'Mimi scans', files: 3 }];
  assert.deepEqual(names(pickerOptions(archive, 'mimi', false)), ['2026-11-19 - Mimi and Popi Meet Nathan and Thanksgiving',
    '2025-03-07 - Cougar Mountain Zoo with Mimi and Popi', '2024-07-14 - Tyler with Mimi and Popi', 'Mimi scans']); // undated last
  for (const typed of ['', 'mimi', 'popi', '2025']) assert.deepEqual(pickerOptions(archive, typed, true), chooserRows(archive, typed).rows);
});

test('chooserRows lists matches newest first and offers what is typed as a new folder unless one has that name', () => {
  assert.deepEqual(chooserRows(ARCHIVE, '2026-11-1'), { create: '2026-11-1', rows: ARCHIVE.slice(0, 4).reverse(), checked: true });
  assert.deepEqual(chooserRows(ARCHIVE, ' 2026-11-12 - birthday '), { create: null, rows: [ARCHIVE[2]], checked: true });
  assert.deepEqual(chooserRows(ARCHIVE, 'zzz'), { create: 'zzz', rows: [], checked: true });
  assert.deepEqual(chooserRows(ARCHIVE, '  '), { create: null, rows: [...ARCHIVE].reverse(), checked: true });
});

test('chooserRows offers no new folder when allowNew is false (Move to… a staging folder)', () => {
  assert.deepEqual(chooserRows(ARCHIVE, 'zzz', false), { create: null, rows: [], checked: true });
  assert.deepEqual(chooserRows(null, 'zzz', false), { create: null, rows: [], checked: false });
});

test('chooserRows puts folders whose name starts with a date first, by that date, then the others in name order', () => {
  const archive = [ // the server's order: by name
    { name: '2019-07-04 Fireworks', files: 1 },
    { name: '2019-07-04_Picnic', files: 1 },
    { name: '2025-06-02 - Birthday party', files: 1 },
    { name: '2026-11-12', files: 1 },
    { name: '2026-11-12 - Birthday', files: 1 },
    { name: 'Birthday cards', files: 1 },
    { name: 'Misc', files: 1 },
    { name: 'Wallpapers', files: 1 },
  ];
  assert.deepEqual(names(chooserRows(archive, '').rows), ['2026-11-12 - Birthday', '2026-11-12', '2025-06-02 - Birthday party',
    '2019-07-04_Picnic', '2019-07-04 Fireworks', 'Birthday cards', 'Misc', 'Wallpapers']);
  assert.deepEqual(names(chooserRows(archive, 'birth').rows), ['2026-11-12 - Birthday', '2025-06-02 - Birthday party', 'Birthday cards']);
  // A deeper folder is dated by its own name, and sorted by that date, not its path.
  const nested = [{ name: '2025/2025-05-30 - Trip', files: 1 }, { name: '2025/Scans', files: 1 }, { name: '2026/2026-01-02 - Snow', files: 1 }, { name: 'Trips/2020-01-01 - Old', files: 1 }];
  assert.deepEqual(names(chooserRows(nested, '').rows), ['2026/2026-01-02 - Snow', '2025/2025-05-30 - Trip', 'Trips/2020-01-01 - Old', '2025/Scans']);
  assert.deepEqual(names(chooserRows([{ name: '2026-1-2 - Short', files: 1 }, { name: 'Zoo', files: 1 }], '').rows), ['2026-1-2 - Short', 'Zoo']); // not YYYY-MM-DD: undated
});

test('chooserRows with folders that could not be listed offers what is typed, unchecked', () => {
  assert.deepEqual(chooserRows(null, ' 2026-11-29 - Hike '), { create: '2026-11-29 - Hike', rows: [], checked: false });
  assert.deepEqual(chooserRows(null, '  '), { create: null, rows: [], checked: false });
});

test('folderDepth counts the levels below Archive/', () => {
  assert.equal(folderDepth('2026-11-13 - Lake'), 1);
  assert.equal(folderDepth('2026/2026-11-13 - Lake'), 2);
  assert.equal(folderDepth(''), 1);
  assert.equal(folderDepth('a/b/c/d/e/f/g/h/i/j'), 8);
});

const field = (top) => ({ top, bottom: top + 44 });

test('listPlace: below the field when there is room, its top 4px under it', () => {
  assert.deepEqual(listPlace(field(300), { top: 0, bottom: 844 }, 140), { up: false, top: 348, maxHeight: LIST_MAX });
  assert.deepEqual(listPlace(field(60), { top: 0, bottom: 300 }, 400), { up: false, top: 108, maxHeight: 188 }); // less room above: below, only what's left there
});

test('listPlace: above the field with the keyboard up, its bottom 4px over the field', () => {
  // The owner's iPhone: the visible area is the 433px above the keyboard,
  // panned 200px down, and the field sits near its bottom.
  const view = { top: 200, bottom: 633 };
  for (const natural of [54, 142, 400]) { // 1 row, 3 rows, more than fit
    const p = listPlace(field(574), view, natural);
    assert.equal(p.up, true);
    assert.equal(p.top + Math.min(natural, p.maxHeight), 574 - 4, `natural ${natural}`); // attached to the field
    assert.ok(p.top >= view.top, `natural ${natural}: off the top`);
  }
  assert.equal(listPlace(field(574), view, 400).maxHeight, LIST_MAX);
  assert.equal(listPlace(field(380), { top: 200, bottom: 500 }, 400).maxHeight, 172); // only what's left above
  assert.equal(listPlace(field(260), { top: 200, bottom: 320 }, 400).maxHeight, 88); // a cramped view still shows a little
});

test('pickerKey: ↓ opens the list on row 1, then moves down and stops at the last row', () => {
  const closed = { open: false, forced: false, active: -1 };
  let r = pickerKey(closed, 'ArrowDown', 3);
  assert.deepEqual(r, { state: { open: true, forced: true, active: 0 }, pick: -1, handled: true });
  r = pickerKey({ open: true, forced: false, active: -1 }, 'ArrowDown', 3);
  assert.equal(r.state.active, 0);
  r = pickerKey({ open: true, forced: false, active: 2 }, 'ArrowDown', 3);
  assert.equal(r.state.active, 2);
  // No options: ↓ still opens the list, to show why it's empty.
  r = pickerKey(closed, 'ArrowDown', 0);
  assert.deepEqual(r.state, { open: true, forced: true, active: -1 });
  // Focused but nothing to show (open, not forced, 0 options): ↓ asks for the list.
  r = pickerKey({ open: true, forced: false, active: -1 }, 'ArrowDown', 0);
  assert.deepEqual(r.state, { open: true, forced: true, active: -1 });
});

test('pickerKey: ↑ goes back to the text above row 1, and is not ours while the list is shut', () => {
  assert.equal(pickerKey({ open: true, forced: false, active: 1 }, 'ArrowUp', 3).state.active, 0);
  assert.equal(pickerKey({ open: true, forced: false, active: 0 }, 'ArrowUp', 3).state.active, -1);
  assert.equal(pickerKey({ open: true, forced: false, active: -1 }, 'ArrowUp', 3).state.active, -1);
  assert.equal(pickerKey({ open: false, forced: false, active: -1 }, 'ArrowUp', 3).handled, false);
});

test('pickerKey: Enter picks the highlighted row, else it is left to submit', () => {
  const r = pickerKey({ open: true, forced: false, active: 1 }, 'Enter', 3);
  assert.deepEqual(r, { state: { open: false, forced: false, active: -1 }, pick: 1, handled: true });
  assert.equal(pickerKey({ open: true, forced: false, active: -1 }, 'Enter', 3, true).handled, false); // a folder's whole name
  assert.equal(pickerKey({ open: false, forced: false, active: 1 }, 'Enter', 3).handled, false); // list shut
  assert.equal(pickerKey({ open: true, forced: true, active: -1 }, 'Enter', 0).handled, false);
});

test('pickerKey: Enter on part of a name with folders showing only closes the list; the next Enter submits', () => {
  const open = { open: true, forced: false, active: -1 };
  const first = pickerKey(open, 'Enter', 2);
  assert.deepEqual(first, { state: { open: false, forced: false, active: -1 }, pick: -1, handled: true });
  assert.equal(pickerKey(first.state, 'Enter', 2).handled, false); // list shut: submits
  // A folder's whole name (or a case-only match) submits at once, even with
  // longer names that hold it showing ("Trip" with "Trip 2").
  assert.equal(pickerKey(open, 'Enter', 2, true).handled, false);
});

test('pickerKey: Esc closes an open list only; Tab closes it without picking', () => {
  assert.deepEqual(pickerKey({ open: true, forced: false, active: 2 }, 'Escape', 3), { state: { open: false, forced: false, active: -1 }, pick: -1, handled: true });
  assert.deepEqual(pickerKey({ open: true, forced: true, active: -1 }, 'Escape', 0).handled, true); // the empty row is showing
  assert.equal(pickerKey({ open: true, forced: false, active: -1 }, 'Escape', 0).handled, false); // nothing showing: the dialog closes
  const tab = pickerKey({ open: true, forced: false, active: 1 }, 'Tab', 3);
  assert.deepEqual(tab, { state: { open: false, forced: false, active: -1 }, pick: -1, handled: false });
});

test('archiveMatch tells an exact name from a case-only clash', () => {
  assert.deepEqual(archiveMatch(ARCHIVE, '2026-11-12 - Ice skating'), { kind: 'existing', folder: null });
  assert.deepEqual(archiveMatch(ARCHIVE, '2026-11-12 - ice skating'), { kind: 'case', folder: ARCHIVE[3] });
  assert.deepEqual(archiveMatch(ARCHIVE, '2026-11-13 - Lake'), { kind: 'new', folder: null });
  assert.deepEqual(archiveMatch(ARCHIVE, 'Birthday'), { kind: 'new', folder: null }); // part of a name is not that folder
  const twins = [{ name: 'Trip', files: 1 }, { name: 'trip', files: 2 }];
  assert.equal(archiveMatch(twins, 'trip').kind, 'existing'); // an exact twin wins
});
