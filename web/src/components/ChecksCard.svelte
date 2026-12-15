<script>
  // The Archive page's Checks card (screen 01): one row per check with its
  // count, then the quarantine total and which checks run nightly.
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { formatBytes, formatWhen } from '../lib/format.js';
  import { plural } from '../lib/messages.js';
  import { checkTitle, countLabel, countClass, checkState, nightlyLine, groupCounts } from '../lib/checks.js';

  let loaded = $state(null); // GET /api/checks until the stream has spoken
  $effect(() => {
    const ctl = new AbortController();
    api('/api/checks', { signal: ctl.signal }).then((st) => (loaded = st)).catch(() => {});
    return () => ctl.abort();
  });
  const st = $derived(live.checks.version !== 0 ? live.checks : loaded);
  const lastRun = $derived(
    (st?.checks ?? []).map((c) => c.last?.finished_at).filter(Boolean).sort((a, b) => new Date(a) - new Date(b)).at(-1) ?? '',
  );
</script>

{#if st}
  <div class="card">
    <div class="ctitle">
      <h2>Checks</h2>
      <a class="btn" href="/archive/checks">Open checks →</a>
    </div>
    <ul class="plain sum">
      {#each st.checks as c (c.id)}
        {@const state = checkState(st, c.id)}
        <li>
          <a href="/archive/checks/{c.id}">
            <span class="n">{checkTitle(c.id)}{#if state === 'idle' && c.open > 0 && groupCounts(c)}<span class="grp muted small">{groupCounts(c)}</span>{/if}</span>
            {#if state === 'running' || state === 'paused'}
              <span class="c acc">{state === 'paused' ? 'Paused' : 'Running…'}</span>
            {:else if state === 'queued'}
              <span class="c muted">Queued</span>
            {:else}
              <span class="c {countClass(c)}">{countLabel(c)}</span>
            {/if}
            <span class="chev" aria-hidden="true">›</span>
          </a>
        </li>
      {/each}
    </ul>
    <div class="sumfoot muted small">
      <div>
        {#if st.quarantine.files}
          Quarantine holds {plural(st.quarantine.files, 'file', 'files')} ({formatBytes(st.quarantine.bytes)}) until you purge them.
          <a href="/archive/checks/quarantine">Open quarantine</a>
        {:else}
          Quarantine is empty.
        {/if}
      </div>
      <div>{nightlyLine(st.checks)}{#if lastRun}{' '}Last run {formatWhen(lastRun)}.{/if}</div>
    </div>
  </div>
{/if}

<style>
  ul.plain { list-style: none; margin: 0; padding: 0; }
  ul.plain li { border-bottom: 1px solid var(--line); }
  ul.plain li:last-child { border-bottom: 0; }
</style>
