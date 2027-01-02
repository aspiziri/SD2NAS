import { test } from 'node:test';
import assert from 'node:assert/strict';
import { FIT, MAX_ZOOM, clampPan, zoomAt, panBy, pinch, settle, nextLevel, wheelFactor, zoomLabel } from './zoom.js';

// A portrait photo at Fit in a landscape window.
const box = { width: 1440, height: 900, imgWidth: 675, imgHeight: 900 };
const near = (got, want, msg) => assert.ok(Math.abs(got - want) < 1e-9, `${msg ?? ''} got ${got}, want ${want}`);
// Where on the photo (from its centre, at Fit) a window point is.
const under = (v, p) => ({ x: (p.x - v.x) / v.scale, y: (p.y - v.y) / v.scale });

test('clampPan stops at the edges and centres an axis that fits', () => {
  // At 2× the photo is 1350×1800: narrower than the window, 900 taller.
  assert.deepEqual(clampPan({ scale: 2, x: 300, y: 2000 }, box), { scale: 2, x: 0, y: 450 });
  assert.deepEqual(clampPan({ scale: 2, x: -300, y: -2000 }, box), { scale: 2, x: 0, y: -450 });
  assert.deepEqual(clampPan({ scale: 2, x: 0, y: 100 }, box), { scale: 2, x: 0, y: 100 });
  assert.deepEqual(clampPan({ scale: 4, x: 9999, y: 0 }, box), { scale: 4, x: 630, y: 0 });
});

test('clampPan at Fit is Fit, also for a photo smaller than the window', () => {
  assert.deepEqual(clampPan({ scale: 1, x: 50, y: -50 }, box), FIT);
  assert.deepEqual(clampPan({ scale: 2, x: 50, y: -50 }, { ...box, imgWidth: 100, imgHeight: 80 }), { scale: 2, x: 0, y: 0 });
});

test('a smaller window moves the pan limits', () => {
  const v = clampPan({ scale: 2, x: 0, y: 450 }, box);
  assert.deepEqual(clampPan(v, { width: 1440, height: 600, imgWidth: 450, imgHeight: 600 }), { scale: 2, x: 0, y: 300 });
});

test('zoomAt keeps what is under the point where it is', () => {
  const p = { x: 100, y: -200 };
  const v = zoomAt({ scale: 3, x: 50, y: 100 }, 4, p, box);
  const was = under({ scale: 3, x: 50, y: 100 }, p);
  assert.equal(v.scale, 4);
  near(under(v, p).x, was.x);
  near(under(v, p).y, was.y);
});

test('zoomAt around the centre keeps a centred photo centred', () => {
  assert.deepEqual(zoomAt(FIT, 2, { x: 0, y: 0 }, box), { scale: 2, x: 0, y: 0 });
});

test('zoomAt stays between Fit and the largest level, and Fit is centred', () => {
  assert.equal(zoomAt(FIT, 99, { x: 0, y: 0 }, box).scale, MAX_ZOOM);
  assert.deepEqual(zoomAt({ scale: 2, x: 0, y: 450 }, 0.3, { x: 10, y: 400 }, box), FIT);
});

test('panBy moves within the limits', () => {
  assert.deepEqual(panBy({ scale: 2, x: 0, y: 0 }, 40, -30, box), { scale: 2, x: 0, y: -30 });
  assert.deepEqual(panBy({ scale: 2, x: 0, y: -440 }, 0, -30, box), { scale: 2, x: 0, y: -450 });
});

test('pinch zooms by the spread around the midpoint', () => {
  const v = pinch(FIT, [{ x: -50, y: 100 }, { x: 50, y: 100 }], [{ x: -100, y: 100 }, { x: 100, y: 100 }], box);
  assert.equal(v.scale, 2);
  near(under(v, { x: 0, y: 100 }).y, 100);
});

test('two fingers moving together pan', () => {
  const v = pinch({ scale: 2, x: 0, y: 0 }, [{ x: -50, y: 0 }, { x: 50, y: 0 }], [{ x: -50, y: 70 }, { x: 50, y: 70 }], box);
  assert.deepEqual(v, { scale: 2, x: 0, y: 70 });
});

test('two fingers on one spot do not break the view', () => {
  const p = { x: 5, y: 5 };
  assert.deepEqual(pinch({ scale: 2, x: 0, y: 0 }, [p, p], [p, { x: 50, y: 5 }], box), { scale: 2, x: 0, y: 0 });
});

test('settle takes a view that is all but Fit to Fit', () => {
  assert.deepEqual(settle({ scale: 1.04, x: 0, y: 3 }), FIT);
  const v = { scale: 1.06, x: 0, y: 3 };
  assert.equal(settle(v), v);
});

test('nextLevel steps through the levels, also from between two', () => {
  assert.deepEqual([1, 1.5, 2, 3, 4].map((s) => nextLevel(s, 1)), [1.5, 2, 3, 4, 4]);
  assert.deepEqual([1, 1.5, 2, 3, 4].map((s) => nextLevel(s, -1)), [1, 1, 1.5, 2, 3]);
  assert.equal(nextLevel(2.4, 1), 3);
  assert.equal(nextLevel(2.4, -1), 2);
});

test('wheelFactor: up zooms in, down out by as much, one event by a limited step', () => {
  assert.ok(wheelFactor({ deltaY: -100 }) > 1.1);
  near(wheelFactor({ deltaY: -100 }) * wheelFactor({ deltaY: 100 }), 1);
  assert.equal(wheelFactor({ deltaY: 0 }), 1);
  near(wheelFactor({ deltaY: -3, deltaMode: 1 }), wheelFactor({ deltaY: -48 }));
  assert.ok(wheelFactor({ deltaY: -5, ctrlKey: true }) > wheelFactor({ deltaY: -5 }));
  assert.ok(wheelFactor({ deltaY: -5000, ctrlKey: true }) < 1.4);
});

test('zoomLabel has one decimal at most', () => {
  assert.deepEqual([1, 1.5, 2, 2.04, 3.14159, 4].map(zoomLabel), ['Fit', '1.5×', '2×', '2×', '3.1×', '4×']);
});
