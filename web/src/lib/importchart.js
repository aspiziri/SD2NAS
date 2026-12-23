// The bars of the Card ingest page's "Files per import" chart: no DOM and no
// Svelte, tested with node --test.
import { cardName, knownCount } from './format.js';

export const MAX_BARS = 60; // the newest imports; more would be thinner than a pointer can hit

// SERIES, bottom to top. The colours are app.css's --series-* tokens.
export const SERIES = [
  { key: 'new', label: 'New' },
  { key: 'known', label: 'Known' },
  { key: 'failed', label: 'Failed' },
];

// importBars turns the history (newest first, as the API lists it) into bars,
// oldest first. An import still waiting or running has no final counts yet.
export function importBars(ingests, max = MAX_BARS) {
  const bars = ingests
    .filter((i) => i.status !== 'queued' && i.status !== 'running')
    .slice(0, max)
    .reverse()
    .map((i) => {
      const counts = { new: i.counts.new ?? 0, known: knownCount(i.counts), failed: i.counts.failed ?? 0 };
      return { id: i.id, name: cardName(i), at: i.started_at, counts, total: counts.new + counts.known + counts.failed };
    });
  const totals = { new: 0, known: 0, failed: 0 };
  for (const b of bars) for (const s of SERIES) totals[s.key] += b.counts[s.key];
  return { bars, totals, peak: Math.max(0, ...bars.map((b) => b.total)) };
}

// barParts are one bar's segments with their heights in px, bottom to top. A
// series with any files at all is at least 2 px, so one failed file among
// thousands still shows.
export function barParts(bar, peak, height) {
  if (!(peak > 0)) return [];
  return SERIES.filter((s) => bar.counts[s.key] > 0)
    .map((s) => ({ key: s.key, px: Math.max(2, Math.round((bar.counts[s.key] / peak) * height)) }));
}

// labelStep is how many bars apart the dates go, so they don't collide.
export function labelStep(count, width, labelWidth = 64) {
  const fit = Math.max(1, Math.floor(width / labelWidth));
  return Math.max(1, Math.ceil(count / fit));
}
