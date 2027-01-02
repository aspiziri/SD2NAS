import { test } from 'node:test';
import assert from 'node:assert/strict';
import { classifyGesture } from './gesture.js';

const W = 900;
const g = (o) => classifyGesture({ dx: 0, dy: 0, x: 450, width: W, multi: false, ...o });

test('horizontal swipes step', () => {
  assert.equal(g({ dx: -120, dy: 10 }), 'next');
  assert.equal(g({ dx: 120, dy: -10 }), 'prev');
});

test('a downward swipe closes, an upward one does nothing', () => {
  assert.equal(g({ dx: 10, dy: 150 }), 'close');
  assert.equal(g({ dx: 10, dy: -150 }), null);
});

test('taps split the stage into thirds', () => {
  assert.equal(g({ x: 450 }), 'toggle');
  assert.equal(g({ x: 100 }), 'prev');
  assert.equal(g({ x: 800 }), 'next');
});

test('without tapSteps every tap toggles, and swipes still work', () => {
  for (const x of [100, 450, 800]) assert.equal(g({ x, tapSteps: false }), 'toggle', String(x));
  assert.equal(g({ dx: -120, tapSteps: false }), 'next');
  assert.equal(g({ dx: 120, tapSteps: false }), 'prev');
  assert.equal(g({ dy: 150, tapSteps: false }), 'close');
});

test('a small diagonal move is nothing', () => {
  assert.equal(g({ dx: 30, dy: 30 }), null);
});

test('multi-touch gestures are ignored', () => {
  for (const o of [{ dx: -120 }, { dx: 120 }, { dy: 150 }, { x: 450 }, { x: 100 }, { x: 800 }]) {
    assert.equal(g({ ...o, multi: true }), null, JSON.stringify(o));
  }
});

test('zoomed, a drag never steps or closes and every tap toggles', () => {
  for (const o of [{ dx: -120 }, { dx: 120 }, { dy: 150 }]) assert.equal(g({ ...o, zoomed: true }), null, JSON.stringify(o));
  for (const x of [100, 450, 800]) assert.equal(g({ x, zoomed: true }), 'toggle', String(x));
  assert.equal(g({ zoomed: true, multi: true }), null);
});

test('zoomed, a drag back to where it began is not a tap', () => {
  assert.equal(g({ dx: 2, dy: -3, zoomed: true, moved: true }), null);
});
