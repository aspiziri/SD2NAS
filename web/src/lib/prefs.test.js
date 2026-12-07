import { test, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { loadPref, savePref, PATTERN_KEY, STAGING_VIEW_KEY, FOLDER_VIEW_KEY } from './prefs.js';
import { promoteStart } from './naming.js';

const real = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
function stub(impl) {
  Object.defineProperty(globalThis, 'localStorage', { value: impl, configurable: true });
}
afterEach(() => {
  if (real) Object.defineProperty(globalThis, 'localStorage', real);
  else delete globalThis.localStorage;
});
const memory = (init = {}) => {
  const m = { ...init };
  return { getItem: (k) => (k in m ? m[k] : null), setItem: (k, v) => { m[k] = String(v); }, m };
};

test('the keys', () => {
  assert.equal(PATTERN_KEY, 'sd2nas.defaultPattern');
  assert.equal(typeof STAGING_VIEW_KEY, 'string');
  assert.equal(typeof FOLDER_VIEW_KEY, 'string');
  assert.notEqual(STAGING_VIEW_KEY, FOLDER_VIEW_KEY);
});

test('loadPref returns an allowed stored value, else the fallback', () => {
  stub(memory({ a: 'list', b: 'bogus' }));
  assert.equal(loadPref('a', ['cards', 'list'], 'cards'), 'list');
  assert.equal(loadPref('b', ['cards', 'list'], 'cards'), 'cards');
  assert.equal(loadPref('missing', ['cards', 'list'], 'cards'), 'cards');
});

test('loadPref without an allowed list takes any non-empty value', () => {
  stub(memory({ p: '{year}/{name}', e: '' }));
  assert.equal(loadPref('p', null, '{name}'), '{year}/{name}');
  assert.equal(loadPref('e', null, '{name}'), '{name}');
});

test('storage that throws gives the fallback and does not throw', () => {
  stub({ getItem() { throw new Error('denied'); }, setItem() { throw new Error('denied'); } });
  assert.equal(loadPref('a', ['x'], 'x'), 'x');
  assert.equal(savePref('a', 'x'), false);
});

test('savePref stores and reports success', () => {
  const m = memory();
  stub(m);
  assert.equal(savePref('a', 'list'), true);
  assert.equal(m.m.a, 'list');
});

// MYPR-492: a separate-folders promote typed as "{name} - Halloween" was
// saved as the device's pattern, so every later promote, of any folder,
// opened as "<its name> - Halloween". The old key is no longer read.
test('a pattern an earlier version saved from a promote no longer opens every promote', () => {
  stub(memory({ 'sd2nas.promotePattern': '{name} - Halloween' }));
  const may = { id: 1, name: '2024-05-00', dates: ['2024-05-01', '2024-05-30'] };
  const park = { id: 2, name: '2026-11-02 - Park', dates: ['2026-11-02'] };
  for (let i = 0; i < 3; i++) { // reopening changes nothing
    assert.deepEqual(promoteStart([may], loadPref(PATTERN_KEY, null, null)), { pattern: '{name}', target: '2024-05-00' });
    assert.equal(promoteStart([park], loadPref(PATTERN_KEY, null, null)).target, '2026-11-02 - Park');
  }
});

// node --test can't load .svelte files, so the call sites are checked in
// the source: only Settings writes the default pattern, so nothing typed in
// a promote dialog carries over to the next one.
const src = fileURLToPath(new URL('..', import.meta.url));
const sources = (dir) => readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
  e.isDirectory() ? sources(join(dir, e.name)) : /\.(svelte|js)$/.test(e.name) && !e.name.endsWith('.test.js') ? [join(dir, e.name)] : []);

test('only Settings saves the default promote pattern', () => {
  const writes = sources(src).filter((f) => /savePref\(\s*PATTERN_KEY\b/.test(readFileSync(f, 'utf8'))).map((f) => relative(src, f));
  assert.deepEqual(writes, ['pages/Settings.svelte']);
});
