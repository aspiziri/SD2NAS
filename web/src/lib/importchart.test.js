import { test } from 'node:test';
import assert from 'node:assert/strict';
import { importBars, barParts, labelStep } from './importchart.js';

const ing = (id, counts, status = 'done') => ({ id, status, card_label: `CARD${id}`, card_path: `/cards/CARD${id}`, started_at: `2026-11-0${id}T10:00:00Z`, counts });

test('importBars: oldest first, known adds up, unfinished imports are left out', () => {
  const r = importBars([
    ing(3, { new: 0 }, 'running'),
    ing(2, { new: 5, in_archive: 1, in_staging: 2, seen_before: 3, failed: 1 }),
    ing(1, { new: 10, in_archive: 0, in_staging: 0, seen_before: 0, failed: 0 }),
  ]);
  assert.deepEqual(r.bars.map((b) => b.id), [1, 2]);
  assert.deepEqual(r.bars[1].counts, { new: 5, known: 6, failed: 1 });
  assert.deepEqual(r.totals, { new: 15, known: 6, failed: 1 });
  assert.equal(r.peak, 12);
});

test('importBars keeps the newest when there are too many', () => {
  const r = importBars([ing(3, { new: 1 }), ing(2, { new: 1 }), ing(1, { new: 1 })], 2);
  assert.deepEqual(r.bars.map((b) => b.id), [2, 3]);
});

test('importBars with nothing to show', () => {
  assert.deepEqual(importBars([]), { bars: [], totals: { new: 0, known: 0, failed: 0 }, peak: 0 });
});

test('barParts: to scale, never invisible, no empty segments', () => {
  assert.deepEqual(barParts({ counts: { new: 50, known: 0, failed: 1 } }, 1000, 80), [{ key: 'new', px: 4 }, { key: 'failed', px: 2 }]);
  assert.deepEqual(barParts({ counts: { new: 0, known: 0, failed: 0 } }, 0, 80), []);
});

test('labelStep leaves room for each date', () => {
  assert.equal(labelStep(7, 1100), 1);
  assert.equal(labelStep(20, 320), 4);
  assert.equal(labelStep(20, 0), 20);
});
