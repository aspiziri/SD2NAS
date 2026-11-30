import { test } from 'node:test';
import assert from 'node:assert/strict';
import { matchFolders, findFolder, archiveMatch, pickerOptions, folderDepth, pickerKey } from './picker.js';

const ARCHIVE = [
  { name: '2026-11-10 - Pumpkin patch', files: 57 },
  { name: '2026-11-11 - Veterans Day parade', files: 133 },
  { name: '2026-11-12 - Ice skating', files: 214 },
  { name: '2026-11-22 - Thanksgiving', files: 509 },
];
const names = (l) => l.map((f) => f.name);

test('matchFolders filters by prefix, ignoring case, in the given (oldest first) order', () => {
  assert.deepEqual(names(matchFolders(ARCHIVE, '2026-11-1')), ['2026-11-10 - Pumpkin patch', '2026-11-11 - Veterans Day parade', '2026-11-12 - Ice skating']);
  assert.deepEqual(names(matchFolders(ARCHIVE, '2026-11-12 - ICE')), ['2026-11-12 - Ice skating']);
  assert.deepEqual(matchFolders(ARCHIVE, '2026-11-13 - l'), []);
  assert.equal(matchFolders(ARCHIVE, '  ').length, ARCHIVE.length);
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
  assert.equal(pickerOptions(ARCHIVE, '2026-11-1', false).length, 3);
});

test('folderDepth counts the levels below Archive/', () => {
  assert.equal(folderDepth('2026-11-13 - Lake'), 1);
  assert.equal(folderDepth('2026/2026-11-13 - Lake'), 2);
  assert.equal(folderDepth(''), 1);
  assert.equal(folderDepth('a/b/c/d/e/f/g/h/i/j'), 8);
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
  assert.equal(pickerKey({ open: true, forced: false, active: -1 }, 'Enter', 3).handled, false);
  assert.equal(pickerKey({ open: false, forced: false, active: 1 }, 'Enter', 3).handled, false); // list shut
  assert.equal(pickerKey({ open: true, forced: true, active: -1 }, 'Enter', 0).handled, false);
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
  assert.deepEqual(archiveMatch(ARCHIVE, '2026-11-12 - ice skating'), { kind: 'case', folder: ARCHIVE[2] });
  assert.deepEqual(archiveMatch(ARCHIVE, '2026-11-13 - Lake'), { kind: 'new', folder: null });
  const twins = [{ name: 'Trip', files: 1 }, { name: 'trip', files: 2 }];
  assert.equal(archiveMatch(twins, 'trip').kind, 'existing'); // an exact twin wins
});
