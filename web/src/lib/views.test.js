import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { sortFolders, groupByMonth, photoSections, folderLine, needsReload, unlessNewer, onPromoteProgress, loadPromoteQueue } from './views.js';

const f = (name, o = {}) => ({ name, date: name.slice(0, 10).match(/^\d{4}-\d\d-\d\d$/) ? name.slice(0, 10) : '', age_days: 0, bytes: 0, files: 0, ...o });
const names = (l) => l.map((x) => x.name);

test('sortFolders: name ascending; age, size and files descending; ties by name', () => {
  const l = [f('b', { age_days: 3, bytes: 5, files: 2 }), f('a', { age_days: 3, bytes: 9, files: 2 }), f('c', { age_days: 9, bytes: 5, files: 7 })];
  assert.deepEqual(names(sortFolders(l, 'name')), ['a', 'b', 'c']);
  assert.deepEqual(names(sortFolders(l, 'age')), ['c', 'a', 'b']);
  assert.deepEqual(names(sortFolders(l, 'size')), ['a', 'b', 'c']);
  assert.deepEqual(names(sortFolders(l, 'files')), ['c', 'a', 'b']);
});

test('sortFolders does not mutate its input', () => {
  const l = [f('b'), f('a')];
  sortFolders(l, 'name');
  assert.deepEqual(names(l), ['b', 'a']);
});

test('groupByMonth groups by month, oldest first, no date last, names in order', () => {
  const g = groupByMonth([f('2025-06-01'), f('Misc'), f('2025-05-30 - Trip'), f('2025-05-02'), f('Another')]);
  assert.deepEqual(g.map((x) => [x.key, x.label]), [['2025-05', 'May 2025'], ['2025-06', 'June 2025'], ['', 'No date']]);
  assert.deepEqual(names(g[0].folders), ['2025-05-02', '2025-05-30 - Trip']);
  assert.deepEqual(names(g[2].folders), ['Another', 'Misc']);
  assert.deepEqual(groupByMonth([]), []);
});

test('folderLine says "1 file", not "1 files"', () => {
  assert.equal(folderLine({ files: 1, bytes: 2_100_000 }), '1 file · 2.1 MB');
  assert.equal(folderLine({ files: 3, bytes: 2_100_000 }), '3 files · 2.1 MB');
  assert.equal(folderLine({ files: 1234, bytes: 0 }), '1,234 files · 0 B');
});

test('needsReload only when connected, versions differ and the live one is known', () => {
  assert.equal(needsReload(3, 4, true), true);
  assert.equal(needsReload(4, 4, true), false);
  assert.equal(needsReload(3, 4, false), false);
  assert.equal(needsReload(3, 0, true), false);
});

// live.svelte.js's promote.progress handler and the Staging page's queue
// load, against a plain store (MYPR-466).
function promoteRace() {
  const live = { promote: null, promoteCount: 0 };
  let reply;
  const load = () => new Promise((resolve) => (reply = resolve));
  return { live, reply: (q) => reply(q), frame: (q) => onPromoteProgress(live, q), loadQueue: () => loadPromoteQueue(live, load) };
}
const running = { running: { id: 2, files_done: 8, files_total: 9 }, queued: [], last: { id: 1 } };
const finished = { running: null, queued: [], last: { id: 2, files_done: 9, files_total: 9 } };

test('loadPromoteQueue: a promote that finishes while the GET is in flight leaves no stale card', async () => {
  const r = promoteRace();
  r.frame(running); // before the GET: the reply is newer
  const shown = r.loadQueue();
  r.frame(finished); // the job's last frame lands first...
  r.reply(running); // ...then the GET's reply, answered at 8 of 9
  await shown;
  assert.deepEqual(r.live.promote, finished);
});

test('loadPromoteQueue: with no frame in flight the GET reply is shown', async () => {
  const r = promoteRace();
  r.frame(running);
  const shown = r.loadQueue();
  r.reply(finished);
  await shown;
  assert.deepEqual(r.live.promote, finished);
  // The stream disconnected (no frames at all): the reply still shows.
  const d = promoteRace();
  const shownD = d.loadQueue();
  d.reply(running);
  await shownD;
  assert.deepEqual(d.live.promote, running);
});

test('onPromoteProgress shows the frame and counts it', () => {
  const live = { promote: null, promoteCount: 0 };
  onPromoteProgress(live, running);
  onPromoteProgress(live, finished);
  assert.deepEqual(live, { promote: finished, promoteCount: 2 });
});

test('unlessNewer passes a failed load through', async () => {
  await assert.rejects(unlessNewer(() => Promise.reject(new Error('boom')), () => 0), /boom/);
});

test('photoSections: months of folders, each with its files in order', () => {
  const a = f('2025-05-30 - Trip', { id: 1 });
  const b = f('2025-05-02', { id: 2 });
  const c = f('Loose', { id: 3 });
  const files = [{ sha256: 'x', folder_id: 1 }, { sha256: 'y', folder_id: 2 }, { sha256: 'z', folder_id: 1 }, { sha256: 'q', folder_id: 9 }];
  const s = photoSections([a, b, c], files, false);
  assert.deepEqual(s.map((g) => g.label), ['May 2025', 'No date']);
  assert.deepEqual(s[0].folders.map((x) => [x.folder.id, x.files.map((y) => y.sha256)]), [[2, ['y']], [1, ['x', 'z']]]);
  assert.deepEqual(s[1].folders.map((x) => [x.folder.id, x.files]), [[3, []]]); // an empty folder still shows
  // A kind chip leaves out folders with none of that kind.
  assert.deepEqual(photoSections([a, b, c], files, true).map((g) => g.label), ['May 2025']);
  assert.deepEqual(photoSections([], [], false), []);
});

// node --test can't load .svelte or $state modules, so the call sites are
// checked in the source: only views.js writes live.promote, through the two
// functions tested above (MYPR-466).
const src = fileURLToPath(new URL('..', import.meta.url));
const sources = (dir) => readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
  e.isDirectory() ? sources(join(dir, e.name)) : /\.(svelte|js)$/.test(e.name) && !e.name.endsWith('.test.js') && e.name !== 'views.js' ? [join(dir, e.name)] : []);

test('live.promote is written only through onPromoteProgress and loadPromoteQueue', () => {
  const writes = sources(src).flatMap((f) => (readFileSync(f, 'utf8').match(/\blive\.promote(Count)?\s*(=(?!=)|\+=|\+\+)[^\n]*/g) ?? []).map((m) => `${relative(src, f)}: ${m}`));
  assert.deepEqual(writes, []);
  const calls = (file, fn) => readFileSync(join(src, file), 'utf8').includes(`${fn}(live,`);
  assert.ok(calls('lib/live.svelte.js', 'onPromoteProgress'), 'live.svelte.js: promote.progress must call onPromoteProgress(live, …)');
  // Every GET of the queue (after a promote, FolderDialogs; after a cancel,
  // cancel.svelte.js) goes through loadPromoteQueue(live, …).
  const gets = sources(src).flatMap((f) => (readFileSync(f, 'utf8').match(/[^\n]*api\('\/api\/staging\/promote'\)[^\n]*/g) ?? []).map((line) => [relative(src, f), line]));
  assert.ok(gets.length > 0, 'no promote queue GET found');
  for (const [file, line] of gets) {
    assert.match(line, /loadPromoteQueue\(live, \(\) => api\('\/api\/staging\/promote'\)\)/, `${file}: the promote queue GET must go through loadPromoteQueue(live, …)`);
  }
});
