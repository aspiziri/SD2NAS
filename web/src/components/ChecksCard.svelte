<script>
  // The Archive page's Checks card (screen 01): one row per check with its
  // count, then the quarantine total and which checks run nightly.
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { formatBytes, formatWhen } from '../lib/format.js';
  import { plural } from '../lib/messages.js';
  import { checkTitle, countLabel, countClass, checkState, nightlyLine, groupCounts, orderedChecks } from '../lib/checks.js';
  import Icon from './Icon.svelte';

  let loaded = $state(null); // GET /api/checks until the stream has spoken
  $effect(() => {
    const ctl = new AbortController();
    api('/api/checks', { signal: ctl.signal }).then((st) => (loaded = st)).catch(() => {});
    return () => ctl.abort();
  });
  const st = $derived(live.checks.version !== 0 ? live.checks : loaded);
  const checks = $derived(orderedChecks(st?.checks));
  const lastRun = $derived(
    (st?.checks ?? []).map((c) => c.last?.finished_at).filter(Boolean).sort((a, b) => new Date(a) - new Date(b)).at(-1) ?? '',
  );
</script>

{#if st}
  <div class="sec">
    <h2><Icon name="shield" />Checks</h2>
    <span class="spacer"></span>
    <a class="btn link" href="/archive/checks">Open checks →</a>
  </div>
  <div class="card flush">
    <div class="cols sumgrid" aria-hidden="true"><span>Check</span><span class="num">Open</span><span>Last run</span><span></span></div>
    <ul class="sum">
      {#each checks as c (c.id)}
        {@const state = checkState(st, c.id)}
        <li>
          <a class="card-row sumgrid" href="/archive/checks/{c.id}">
            <span class="n">{checkTitle(c.id)}{#if state === 'idle' && c.open > 0 && groupCounts(c)}<span class="grp muted small">{groupCounts(c)}</span>{/if}</span>
            {#if state === 'running' || state === 'paused'}
              <span class="c acc">{state === 'paused' ? 'Paused' : 'Running…'}</span>
            {:else if state === 'queued'}
              <span class="c muted">Queued</span>
            {:else}
              <span class="c {countClass(c)}">{countLabel(c)}</span>
            {/if}
            <span class="when muted small">{c.last ? formatWhen(c.last.finished_at) : '—'}</span>
            <span class="chev" aria-hidden="true">›</span>
          </a>
        </li>
      {/each}
    </ul>
    <div class="card-foot sumfoot">
      <div>
        {#if st.quarantine.files}
          Quarantine holds {plural(st.quarantine.files, 'file', 'files')} ({formatBytes(st.quarantine.bytes)}) until you purge them.
          <a href="/archive/checks/quarantine">Open quarantine</a>
        {:else}
          Quarantine is empty.
        {/if}
      </div>
      <div>{nightlyLine(checks)}{#if lastRun}{' '}Last run {formatWhen(lastRun)}.{/if}</div>
    </div>
  </div>
{/if}

<style>
  /* Check | Open | Last run | chevron; the whole row is the link. */
  .sumgrid { grid-template-columns: minmax(0, 1fr) 170px 160px 20px; padding-left: 16px; }
  .sec h2 { flex: none; }
  .sum { list-style: none; margin: 0; padding: 0; }
  .sum li:first-child .card-row { border-top: 0; }
  .sum a { color: var(--text); text-decoration: none; min-height: 48px; }
  .sum a:hover .n { color: var(--accent); }
  .n { min-width: 0; padding: 6px 0; }
  .grp { display: block; }
  .c { text-align: right; font-variant-numeric: tabular-nums; white-space: nowrap; }
  .c.warn { color: var(--warn); } .c.bad { color: var(--bad); } .c.ok { color: var(--ok); } .c.acc { color: var(--accent); }
  .chev { color: var(--muted); }
  .sumfoot { flex-direction: column; align-items: stretch; gap: 2px; padding-top: 10px; padding-bottom: 10px; font-size: 12px; }
  /* Phone: the name on its own line, then count · last run · chevron. */
  @media (max-width: 760px) {
    .sumgrid { grid-template-columns: auto minmax(0, 1fr) 20px; row-gap: 0; padding-top: 6px; padding-bottom: 8px; }
    .n { grid-column: 1 / -1; padding-bottom: 0; }
    .c { text-align: left; }
    .when::before { content: '· '; }
  }
</style>
