import { test } from 'node:test';
import assert from 'node:assert/strict';
import { watchApply, stepsRun, resultOf, stallFor, WatchError } from './applywatch.js';
import { ApiError } from './api.js';

// A fake clock: sleep moves it on at once.
function clock() {
  let t = 0;
  return { now: () => t, sleep: async (ms) => { t += ms; await Promise.resolve(); } };
}
const cs = (state, states) => ({ state, steps: states.map((s, i) => ({ seq: i + 1, state: s })) });
const never = () => new Promise(() => {});

test('stepsRun counts the steps that ran', () => {
  assert.deepEqual(stepsRun(cs('applying', ['done', 'skipped', 'pending', 'planned'])), { done: 2, total: 4 });
  assert.deepEqual(stepsRun(null), { done: 0, total: 0 });
});

test('watchApply returns the answer and reports progress meanwhile', async () => {
  const c = clock();
  let resolve;
  const seen = [];
  const polls = [cs('applying', ['done', 'planned']), cs('applying', ['done', 'done'])];
  const p = watchApply({ start: () => new Promise((r) => (resolve = r)), poll: async () => polls.shift() ?? cs('applied', ['done', 'done']),
    onProgress: (x) => { seen.push(x.done); if (x.done === 2) resolve({ done: 2 }); }, ...c });
  assert.deepEqual(await p, { result: { done: 2 } });
  assert.deepEqual(seen.slice(0, 2), [1, 2]);
});

test('watchApply throws a refusal at once', async () => {
  const c = clock();
  const err = new ApiError(409, 'This change was applied already.', { error: 'This change was applied already.', code: 'refused' });
  await assert.rejects(watchApply({ start: () => Promise.reject(err), poll: async () => cs('planned', ['planned']), ...c }), err);
});

test('a stall becomes an error, never an endless wait', async () => {
  const c = clock();
  await assert.rejects(watchApply({ start: never, poll: async () => cs('applying', ['done', 'pending', 'planned']), stallMs: 60000, ...c }),
    (e) => e instanceof WatchError && /No file has finished in 1 minute \(1 of 3 done\)/.test(e.message));
});

test('losing the server becomes an error', async () => {
  const c = clock();
  await assert.rejects(watchApply({ start: never, poll: () => Promise.reject(new ApiError(0, 'down')), ...c }),
    (e) => e instanceof WatchError && /Lost contact/.test(e.message));
});

test('a server that stops answering becomes an error too', async () => {
  const c = clock();
  await assert.rejects(watchApply({ start: never, poll: never, ...c }), (e) => e instanceof WatchError && /Lost contact/.test(e.message));
});

test('a server error is the answer: its message reaches the owner', async () => {
  const c = clock();
  const err = new ApiError(500, 'apply a change: disk I/O error', { error: 'apply a change: disk I/O error' });
  let polls = 0;
  await assert.rejects(watchApply({ start: () => Promise.reject(err), poll: async () => { polls++; return cs('reverted', ['undone']); }, ...c }), err);
  assert.equal(polls, 0);
});

test('the stall limit grows with the largest file', () => {
  assert.equal(stallFor(0), 180000);
  assert.equal(stallFor(2.2e6), 180900);
  assert.equal(Math.round(stallFor(4e9) / 60000), 23); // a 4 GB GoPro chapter
});

test('a dropped request still reports how the change ended', async () => {
  const c = clock();
  const done = cs('applied', ['done', 'skipped']);
  const states = [cs('applying', ['done', 'planned']), done];
  assert.deepEqual(await watchApply({ start: () => Promise.reject(new ApiError(504, 'Gateway Timeout')), poll: async () => states.shift(), ...c }),
    { changeset: done });
  // It never started: the request's error.
  const gone = new ApiError(0, 'SD2NAS is not reachable');
  await assert.rejects(watchApply({ start: () => Promise.reject(gone), poll: async () => cs('planned', ['planned']), ...c }), gone);
});

test('resultOf reads a change as an apply\'s result', () => {
  const c = { title: 't', steps: [{ seq: 1, state: 'done' }, { seq: 2, state: 'skipped', from: 'a', to: 'b', reason: 'r' }] };
  assert.deepEqual(resultOf(c), { changeset: c, done: 1, skipped: [{ from: 'a', to: 'b', reason: 'r' }] });
});

test("a proxy's error without SD2NAS's body isn't the answer: the change is", async () => {
  for (const status of [502, 503, 504, 524]) {
    const c = clock();
    const done = cs('applied', ['done']);
    const states = [cs('applying', ['planned']), done];
    const out = await watchApply({ start: () => Promise.reject(new ApiError(status, `${status} Bad Gateway`)), poll: async () => states.shift(), ...c });
    assert.deepEqual(out, { changeset: done }, String(status));
  }
});

test('a change put back whole after a stop says so', async () => {
  const c = { title: 't', steps: [{ seq: 1, state: 'undone' }, { seq: 2, state: 'planned' }] };
  assert.equal(resultOf(c).skipped[0].reason, 'SD2NAS stopped during the apply and put the files back.');
  const { changeToast } = await import('./checks.js');
  assert.equal(changeToast('Applied', resultOf(c)).text, 'Nothing was changed: SD2NAS stopped during the apply and put the files back.');
});
