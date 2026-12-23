<script>
  // "Files per import": one stacked bar per finished import, oldest on the
  // left, above the Recent imports table. It draws only what the table has
  // already loaded. The table is its text version, so the bars themselves are
  // hidden from screen readers and skipped by Tab.
  import { formatCount, formatWhen } from '../lib/format.js';
  import { plural } from '../lib/messages.js';
  import { SERIES, importBars, barParts, labelStep } from '../lib/importchart.js';

  let { ingests } = $props();
  const HEIGHT = 72;
  const chart = $derived(importBars(ingests));
  const shown = $derived(SERIES.filter((s) => s.key !== 'failed' || chart.totals.failed));
  let width = $state(0);
  const step = $derived(labelStep(chart.bars.length, width));
  let over = $state(-1);
  const tip = $derived(chart.bars[over] ?? null);
  // The middle of the hovered bar, kept far enough in for the tooltip to fit.
  const tipX = $derived(Math.min(Math.max(((over + 0.5) / chart.bars.length) * width, 92), Math.max(92, width - 92)));

  const day = (iso) => new Date(iso).toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
</script>

{#if chart.bars.length > 1 && chart.peak > 0}
  <div class="chart">
    <div class="top">
      <span class="ttl">Files per import</span>
      {#each shown as s (s.key)}
        <span class="key"><i class={s.key}></i>{s.label} <b>{formatCount(chart.totals[s.key])}</b></span>
      {/each}
      <span class="spacer"></span>
      <span class="span">Last {plural(chart.bars.length, 'import', 'imports')}</span>
    </div>
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="plot" aria-hidden="true" bind:clientWidth={width} onpointerleave={() => (over = -1)}>
      {#each chart.bars as b, i (b.id)}
        <a class="slot" class:over={over === i} href="/ingest/{b.id}" tabindex="-1" draggable="false" onpointerenter={() => (over = i)}>
          <span class="col" style:height="{HEIGHT + 6}px">
            {#each barParts(b, chart.peak, HEIGHT) as p (p.key)}<i class={p.key} style:height="{p.px}px"></i>{/each}
          </span>
          <span class="day">{(chart.bars.length - 1 - i) % step === 0 ? day(b.at) : ''}</span>
        </a>
      {/each}
      {#if tip}
        <div class="tip" style:left="{tipX}px">
          <div class="who">{tip.name}</div>
          <div class="when">{formatWhen(tip.at)}</div>
          {#each shown as s (s.key)}
            <div class="val"><i class={s.key}></i><b>{formatCount(tip.counts[s.key])}</b>{s.label.toLowerCase()}</div>
          {/each}
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  .chart { padding: 14px 16px 10px; border-bottom: 1px solid var(--line-soft); }
  .top { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 18px; margin-bottom: 10px; font-size: 13px; color: var(--muted); }
  .ttl { font-size: 11px; font-weight: 600; letter-spacing: .05em; text-transform: uppercase; }
  .key { display: inline-flex; align-items: center; gap: 6px; }
  .key b { color: var(--text); font-weight: 600; }
  .key i { width: 10px; height: 10px; border-radius: 3px; }
  .span { font-size: 12px; }
  i.new { background: var(--series-new); } i.known { background: var(--series-known); } i.failed { background: var(--series-failed); }
  .plot { position: relative; display: flex; }
  .slot { flex: 1 1 0; min-width: 0; display: flex; flex-direction: column; align-items: center; color: inherit; text-decoration: none; }
  /* Column-reverse: the first series stands on the baseline. The 2px gap is the card showing through. */
  .col { display: flex; flex-direction: column-reverse; gap: 2px; width: 100%; padding: 0 1px; align-items: center; border-bottom: 1px solid var(--line); }
  .col i { display: block; width: 100%; max-width: 24px; flex: none; }
  .col i:last-child { border-radius: 3px 3px 0 0; }
  .slot.over .col i { filter: brightness(1.25); }
  .day { height: 20px; padding-top: 5px; font-size: 11px; line-height: 15px; color: var(--faint); white-space: nowrap; }
  .tip { position: absolute; bottom: calc(100% + 4px); transform: translateX(-50%); z-index: 6; min-width: 150px; max-width: 184px; padding: 9px 12px; pointer-events: none;
    background: var(--float); border: 1px solid var(--field-line); border-radius: 10px; box-shadow: var(--shadow); font-size: 12px; color: var(--muted); }
  .who { color: var(--text); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .when { margin-bottom: 4px; }
  .val { display: flex; align-items: center; gap: 7px; }
  .val i { width: 10px; height: 3px; border-radius: 2px; }
  .val b { color: var(--text); font-weight: 600; font-variant-numeric: tabular-nums; }
  @media (max-width: 760px) {
    .top { gap: 4px 14px; }
    .ttl { flex-basis: 100%; }
  }
</style>
