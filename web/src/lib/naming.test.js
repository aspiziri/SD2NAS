import { test } from 'node:test';
import assert from 'node:assert/strict';
import { isMonthFolder, splitName, folderName, folderDate, earliestDate, nameProblem, checkFolderName, checkTarget, mergeName, promoteTarget, promoteStart, rememberPattern, rememberedPattern, hasToken, MAX_NAME_BYTES } from './naming.js';

test('splitName reads the archive convention as text', () => {
  assert.deepEqual(splitName('2025-05-30 - Trip'), { date: '2025-05-30', title: 'Trip' });
  assert.deepEqual(splitName('2025-05-30'), { date: '2025-05-30', title: '' });
  assert.deepEqual(splitName('2007-09-31 - Random Party'), { date: '2007-09-31', title: 'Random Party' });
  assert.deepEqual(splitName('Holiday'), { date: '', title: 'Holiday' });
  assert.deepEqual(splitName('2025-05-30 - A - B'), { date: '2025-05-30', title: 'A - B' });
});

test('folderName joins date and title', () => {
  assert.equal(folderName('2025-05-30', 'Trip'), '2025-05-30 - Trip');
  assert.equal(folderName('2025-05-30', ''), '2025-05-30');
  assert.equal(folderName('', 'Trip'), 'Trip');
});

test('folderDate and earliestDate', () => {
  assert.equal(folderDate({ name: '2025-05-30 - Trip', dates: ['2025-05-29'] }), '2025-05-30');
  assert.equal(folderDate({ name: 'Holiday', dates: ['2025-06-01', '2025-06-02'] }), '2025-06-01');
  assert.equal(folderDate({ name: 'Holiday', dates: [] }), '');
  assert.equal(earliestDate([{ name: '2025-05-31', dates: [] }, { name: 'X', dates: ['2025-05-30'] }, { name: 'Y', dates: [] }]), '2025-05-30');
  assert.equal(earliestDate([{ name: 'Y', dates: [] }]), '');
});

test('nameProblem mirrors the server rules', () => {
  assert.equal(nameProblem('Zürich'), '');
  for (const bad of ['a/b', 'a\\b', 'a:b', 'a*b', 'a?b', 'a"b', 'a<b', 'a>b', 'a|b', 'a\tb', '.hidden', 'trailing.', 'trailing ', '', '.', '..']) {
    assert.notEqual(nameProblem(bad), '', bad);
  }
  assert.equal(nameProblem('é'.repeat(MAX_NAME_BYTES / 2)), '');
  assert.match(nameProblem('é'.repeat(MAX_NAME_BYTES / 2 + 1)), /longer than 200 bytes/);
  assert.match(nameProblem('a\ud800b'), /not valid UTF-8/);
});

test('checkFolderName trims and drops a dangling separator like CleanName', () => {
  assert.deepEqual(checkFolderName(' 2025-06-02 - Trip '), { name: '2025-06-02 - Trip', error: '' });
  assert.deepEqual(checkFolderName('2025-06-02 - '), { name: '2025-06-02', error: '' });
  assert.deepEqual(checkFolderName('2025-06-02 -'), { name: '2025-06-02', error: '' });
  assert.deepEqual(checkFolderName('2025-06-02 - A-'), { name: '2025-06-02 - A-', error: '' });
  assert.deepEqual(checkFolderName('   '), { name: '', error: '' });
  assert.match(checkFolderName('2025-06-02 - a/b').error, /^The folder name contains "\/"/);
  assert.match(checkFolderName('x'.repeat(MAX_NAME_BYTES + 1)).error, /longer than 200 bytes/);
});

test('promoteTarget expands the tokens like the server', () => {
  const f = { name: '2025-05-30 - Trip', dates: ['2025-05-30'] };
  assert.deepEqual(promoteTarget(f, ''), { path: '2025-05-30 - Trip', error: '' });
  assert.deepEqual(promoteTarget(f, '{name}'), { path: '2025-05-30 - Trip', error: '' });
  assert.deepEqual(promoteTarget(f, '{year}/{month}/{name}'), { path: '2025/05/2025-05-30 - Trip', error: '' });
  assert.match(promoteTarget(f, '{day}').error, /Unknown token \{day\}/);
  assert.match(promoteTarget(f, '{year}/{name').error, /braces/);
  assert.notEqual(promoteTarget(f, '../{name}').error, '');
  assert.notEqual(promoteTarget(f, '{year}//{name}').error, '');
  assert.match(promoteTarget({ name: 'Holiday', dates: [] }, '{year}').error, /needs a date/);
  assert.notEqual(promoteTarget({ name: 'What?', dates: [] }, '{name}').error, '');
});

test('promoteTarget rejects a malformed date like ExpandPattern', () => {
  assert.match(promoteTarget({ name: 'Holiday', dates: ['2025-6'] }, '{year}').error, /needs a YYYY-MM-DD date/);
  assert.deepEqual(promoteTarget({ name: 'Holiday', dates: ['2025-6'] }, '{name}'), { path: 'Holiday', error: '' });
});

test('checkTarget mirrors CleanTarget: a literal path below Archive/', () => {
  assert.deepEqual(checkTarget(' 2026-11-13 - Lake '), { name: '2026-11-13 - Lake', error: '' });
  assert.deepEqual(checkTarget('2026-11-13 - '), { name: '2026-11-13', error: '' });
  assert.deepEqual(checkTarget('2026/2026-11-13 - Lake'), { name: '2026/2026-11-13 - Lake', error: '' });
  assert.deepEqual(checkTarget('{name}'), { name: '{name}', error: '' }); // not a token here
  assert.deepEqual(checkTarget('   '), { name: '', error: '' });
  assert.equal(checkTarget('a:b').error, 'The folder name contains ":", which can\'t be used in a folder name.');
  assert.equal(checkTarget('2026//Lake').error, 'In “2026//Lake” a folder name is empty.');
  assert.match(checkTarget('../Lake').error, /is not a folder name/);
});

test('mergeName is what the Merge dialog suggests', () => {
  const f = (id, name, dates = []) => ({ id, name, dates });
  assert.equal(mergeName([f(1, '2026-11-25'), f(2, '2026-11-24'), f(3, "2026-11-26 - Grandma's"), f(4, '2026-11-27')]), "2026-11-24 - Grandma's");
  assert.equal(mergeName([f(1, '2026-11-25 - B'), f(2, '2026-11-24 - A')]), '2026-11-24 - A');
  assert.equal(mergeName([f(1, '2026-11-25'), f(2, '2026-11-24')]), '2026-11-24');
  assert.equal(mergeName([f(1, 'Holiday', ['2026-11-20'])]), '2026-11-20 - Holiday');
});

// The promote dialog, as Staging runs it: open → promote → open again.
const openPromote = (chosen, saved) => promoteStart(chosen, saved);
const promote = (saved, separate, pattern) => rememberPattern(separate, pattern) ?? saved;

test('promote: each open starts from the folder being promoted, after promoting another into a named folder', () => {
  const park = { id: 1, name: '2026-11-02 - Park', dates: ['2026-11-02'] };
  const peps = { id: 2, name: '2026-11-03 - First PEPS with Nathan', dates: ['2026-11-03'] };
  let saved = null; // nothing stored yet
  assert.equal(openPromote([park], saved).target, '2026-11-02 - Park');
  saved = promote(saved, false, openPromote([park], saved).pattern); // one folder, picked "2026-11-00" in the picker
  assert.equal(openPromote([peps], saved).target, '2026-11-03 - First PEPS with Nathan');
  // Several folders as separate folders, with a folder name typed as the pattern.
  const a = { id: 3, name: '2026-11-01', dates: ['2026-11-01'] };
  const b = { id: 4, name: '2026-11-04', dates: ['2026-11-04'] };
  saved = promote(saved, true, '2026-11-00');
  assert.equal(saved, null, 'a pattern without a token is not remembered');
  assert.deepEqual(openPromote([peps], saved), { pattern: '{name}', target: '2026-11-03 - First PEPS with Nathan' });
  // A real pattern is remembered and still gives each folder its own target.
  saved = promote(saved, true, '{year}/{name}');
  assert.deepEqual(openPromote([peps], saved), { pattern: '{year}/{name}', target: '2026/2026-11-03 - First PEPS with Nathan' });
  assert.equal(openPromote([a, b], saved).target, '2026/2026-11-01'); // several: the name Merge would make
});

test('promote: a folder name saved by an earlier version no longer prefills every promote', () => {
  const peps = { id: 2, name: '2026-11-03 - First PEPS with Nathan', dates: ['2026-11-03'] };
  assert.deepEqual(openPromote([peps], '2026-11-00'), { pattern: '{name}', target: '2026-11-03 - First PEPS with Nathan' });
  assert.equal(openPromote([{ id: 5, name: 'Holiday', dates: [] }], '{year}/{name}').target, 'Holiday'); // the pattern doesn't fit: its own name
});

test('rememberedPattern and hasToken: only a pattern with a token is a pattern', () => {
  for (const p of ['{name}', '{year}/{name}', 'Trips/{year}', '{month}']) assert.equal(rememberedPattern(p), p, p);
  for (const p of [null, '', '2026-11-00', 'Trips', '{day}', '{Name}']) assert.equal(rememberedPattern(p), '{name}', String(p));
  assert.equal(hasToken('2026-11-00'), false);
  assert.equal(rememberPattern(false, '{year}/{name}'), null, 'one folder or one target: nothing to remember');
  assert.equal(rememberPattern(true, '{year}/{name}'), '{year}/{name}');
});

test('isMonthFolder is the exact YYYY-MM-00 name', () => {
  assert.equal(isMonthFolder('2024-05-00'), true);
  for (const n of ['2024-05-07', '2024-05-00 - Misc', '2024-5-00', 'Misc', '']) assert.equal(isMonthFolder(n), false, n);
});
