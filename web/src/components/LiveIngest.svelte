<script>
  import { live } from '../lib/live.svelte.js';
  import { phaseSteps, progressFraction, formatCount, formatBytes, cardName, knownCount, levelClass, addSample, copyEstimate, formatTimeLeft } from '../lib/format.js';
  import { copyDetail, waitingText } from '../lib/messages.js';
  import Icon from './Icon.svelte';

  const running = $derived(live.current.running);
  const queued = $derived(live.current.queued);
  const p = $derived(running?.progress ?? null);
  const steps = $derived(phaseSteps(p?.phase ?? 'queued'));
  const pct = $derived(Math.round(progressFraction(p) * 100));
  const last = $derived(live.finished);
  const detail = $derived(copyDetail(p));

  // Copy speed and time left, from the progress events of the current job.
  // The samples are plain variables: only the estimate is shown.
  let samples = [];
  let sampledJob = null;
  let estimate = $state(null);
  $effect(() => {
    if (!running || p?.phase !== 'copying') {
      samples = [];
      sampledJob = null;
      estimate = null;
      return;
    }
    if (running.id !== sampledJob) {
      samples = [];
      sampledJob = running.id;
    }
    samples = addSample(samples, Date.now(), p.bytes_done);
    estimate = copyEstimate(samples, p.bytes_total - p.bytes_done);
  });
</script>

{#if running}
  <div class="sec"><h2><Icon name="card" />Importing now</h2></div>
  <div class="card flush">
    <div class="card-head">
      <div class="t">
        <div class="name">{cardName(running)} <span class="pill live">live</span></div>
        <div class="line"><span class="mono">{running.card_path}</span>{#if running.card_size}<span>· {formatBytes(running.card_size)}</span>{/if}</div>
      </div>
    </div>
    <div class="card-body">
      <div class="phases">
        {#each steps as s (s.key)}
          <span class="phase {s.state}">{s.state === 'done' ? '✓' : s.state === 'current' ? '●' : '○'} {s.label}</span>
        {/each}
      </div>
      <div class="bar thin" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow={pct}><i style:width="{pct}%"></i></div>
      <div class="small muted">
        {#if p?.phase === 'classifying'}
          {formatCount(p.files_done)} / {formatCount(p.files_total)} files checked
        {:else if p?.phase === 'copying'}
          <div class="prog">
            <span>{formatCount(p.files_done)} / {formatCount(p.files_total)} new files copied · {formatBytes(p.bytes_done)} of {formatBytes(p.bytes_total)}</span>
            {#if estimate}<span class="eta">{formatBytes(estimate.rate)}/s · {formatTimeLeft(estimate.seconds)}</span>{/if}
          </div>
        {:else if p?.phase === 'scanning'}
          Reading the card's file list…
        {:else}
          Finishing…
        {/if}
        {#if detail}<div class="detail">{detail}</div>{/if}
        {#if p?.waiting_folder}<div class="detail">{waitingText(p.waiting_folder, p.waiting_holder)}</div>{/if}
      </div>
      {#if queued.length}
        <p class="small muted">Waiting: {queued.map(cardName).join(', ')}</p>
      {/if}
      {#if !live.connected}<p class="small muted">Reconnecting to live updates…</p>{/if}
    </div>
    {#if p}
      <div class="figs foot">
        <div class="fig acc"><b>{formatCount(p.counts.new)}</b>new</div>
        <div class="fig"><b>{formatCount(knownCount(p.counts))}</b>already known</div>
        {#if p.counts.failed}<div class="fig bad"><b>{formatCount(p.counts.failed)}</b>failed</div>{/if}
        {#if p.counts.unsupported}<div class="fig warn"><b>{formatCount(p.counts.unsupported)}</b>not imported</div>{/if}
      </div>
    {/if}
  </div>
{:else}
  <div class="waiting">
    <h2 style="margin:0 0 4px">No card importing</h2>
    <p class="muted" style="margin:0">Insert an SD card into the NAS. Unassigned Devices mounts it and the import starts on its own.</p>
  </div>
  {#if queued.length}
    <p class="small muted">Waiting: {queued.map(cardName).join(', ')}</p>
  {/if}
  {#if last}
    <div class="note {levelClass(last.level)}">
      <b>Last import:</b> {last.message} <a href="/ingest/{last.id}">Details</a>
    </div>
  {/if}
  {#if !live.connected}<p class="small muted">Reconnecting to live updates…</p>{/if}
{/if}

<style>
  .detail { overflow-wrap: anywhere; }
  .phases { margin-top: 0; }
  .bar.thin { height: 6px; }
  .prog { display: flex; flex-wrap: wrap; gap: 2px 16px; }
  .eta { margin-left: auto; }
  .foot { border-top: 1px solid var(--line-soft); }
</style>
