<script>
  // Archive → Checks (screen 02): the quarantine, then one card per check
  // with Run now, Review, Run nightly, its settings and the running check's
  // progress.
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { formatBytes } from '../lib/format.js';
  import { describeError, plural } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import { CHECKS, PURGE, checkTitle, checkSections, checkState, statusPill, runLine, runProblem, phaseSteps, progressPercent, progressLine,
    coverageLine, coveragePercent, unreadLine, problemClass, runLabel, longRunNote, uncheckedLine } from '../lib/checks.js';
  import CheckOptions from '../components/CheckOptions.svelte';
  import Icon from '../components/Icon.svelte';

  let loaded = $state(null);
  let error = $state('');
  let busy = $state(''); // the check a request is running for

  async function load() {
    try {
      loaded = await api('/api/checks');
      error = '';
    } catch (err) {
      error = describeError(err);
    }
  }
  $effect(() => {
    load();
  });
  const st = $derived(live.checks.version !== 0 ? live.checks : loaded);
  // No check that reads file headers has run yet: the first one reads every file.
  const firstHeaders = $derived(!(st?.checks ?? []).some((c) => CHECKS[c.id]?.headers && c.last));
  // The first-run note, once under the title: when a check card would have shown it (not run yet,
  // needs headers, not running now, and no headers check has run).
  const firstRunHint = $derived(firstHeaders && (st?.checks ?? []).some((c) => !c.last && CHECKS[c.id]?.headers && st.running?.check !== c.id));
  const purging = $derived(checkState(st, PURGE)); // idle, queued, running or paused
  const nightlyAt = $derived(live.indexer.next_scan ? live.indexer.next_scan.slice(11, 16) : '03:00');

  async function call(id, path, method = 'POST', body = undefined) {
    busy = id;
    try {
      return await api(path, { method, body });
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
      load();
      return null;
    } finally {
      busy = '';
    }
  }

  async function runNow(id) {
    const res = await call(id, `/api/checks/${id}/run`);
    if (res && !res.queued) toast(`${checkTitle(id)} is already queued or running.`, 'warn');
  }
  const cancel = (id) => call(id, `/api/checks/${id}/run`, 'DELETE');
  const pause = (id) => call(id, '/api/checks/pause');
  const resume = (id) => call(id, '/api/checks/resume');

  async function setNightly(c, on) {
    const res = await call(c.id, `/api/checks/${c.id}`, 'PUT', { nightly: on });
    if (res) toast(on ? `${checkTitle(c.id)} runs after the nightly archive scan.` : `${checkTitle(c.id)} no longer runs nightly.`, 'ok');
  }

  async function setOption(c, key, value) {
    await call(c.id, `/api/checks/${c.id}`, 'PUT', { options: { [key]: value } });
  }
</script>

<header class="pagehead">
  <nav class="crumbs" aria-label="Breadcrumb"><a href="/archive">Archive</a></nav>
  <h1>Archive checks</h1>
  <p class="sub">Each check looks for one kind of problem. Nothing is deleted until you purge it from Quarantine.</p>
  <!-- Once for the page (Tidy), shown when any check would have shown it on its card. -->
  {#if firstRunHint}
    <p class="hint">The first check that needs file details reads every archive file's header once. For about 150,000 files that's likely under an hour. Imports and promotes still go first.</p>
  {/if}
</header>

{#if error && !st}
  <div class="note bad" role="alert">Couldn't load the checks: {error}</div>
{:else if !st}
  <p class="muted">Loading…</p>
{:else}
  {#if error}<div class="note bad" role="alert">Couldn't refresh the checks: {error}</div>{/if}
  <div class="card flush quar">
    <div class="card-head">
      <div class="t"><b>Quarantine</b>
        <span class="muted">
          {#if st.quarantine.files}{' '}· {plural(st.quarantine.files, 'file', 'files')} · {formatBytes(st.quarantine.bytes)}, {purging === 'idle' ? 'waiting for you to purge' : purging === 'queued' ? 'purge queued' : 'purging'}{:else}{' '}· empty{/if}
        </span>
      </div>
      <div class="acts"><a class="btn sm" href="/archive/checks/quarantine">Open quarantine →</a></div>
    </div>
  </div>

  {#each checkSections(st.checks) as sec (sec.key)}
    <div class="sec"><h2><Icon name={sec.icon} />{sec.title}</h2><span class="count">{sec.checks.length}</span></div>

    {#each sec.checks as c (c.id)}
      {@const state = checkState(st, c.id)}
      {@const pill = statusPill(st, c)}
      {@const meta = CHECKS[c.id] ?? {}}
      {@const run = st.running && st.running.check === c.id ? st.running : null}
      {@const problem = runProblem(c)}
      {@const covered = coverageLine(c)}
      {@const unread = unreadLine(c)}
      {@const longRun = longRunNote(c, run)}
      {@const unchecked = uncheckedLine(c)}
      <section class="card flush chk">
        <div class="card-head">
          <div class="t">
            <h3 class="name">{checkTitle(c.id)}{#if pill}<span class="pill {pill.cls}">{pill.text}</span>{/if}</h3>
            <p class="muted small">{meta.blurb ?? ''}</p>
          </div>
          <div class="acts">
            {#if state === 'running'}
              <button class="btn sm" disabled={busy === c.id} onclick={() => pause(c.id)}>Pause</button>
              <button class="btn sm" disabled={busy === c.id} onclick={() => cancel(c.id)}>Stop</button>
            {:else if state === 'paused'}
              {#if run?.paused_by === 'user'}
                <button class="btn sm primary" disabled={busy === c.id} onclick={() => resume(c.id)}>Resume</button>
              {/if}
              <button class="btn sm" disabled={busy === c.id} onclick={() => cancel(c.id)}>Stop</button>
            {:else if state === 'queued'}
              <button class="btn sm" disabled={busy === c.id} onclick={() => cancel(c.id)}>Cancel</button>
            {:else}
              <button class="btn sm" class:primary={!c.last && !c.open} disabled={busy === c.id} onclick={() => runNow(c.id)}>{runLabel(c)}</button>
              {#if c.open + c.dismissed > 0 || c.last}
                <a class="btn sm" class:primary={c.open > 0} href="/archive/checks/{c.id}">{c.open > 0 ? `Review ${c.open.toLocaleString('en-US')} →` : 'Review →'}</a>
              {/if}
            {/if}
          </div>
        </div>

        {#if run || problem || covered || unread || longRun || unchecked}<div class="card-body">
        {#if run}
          <div class="run">
            <div class="phases">
              {#each phaseSteps(run) as s (s.label)}
                <span class="phase" class:current={s.state === 'current'} class:done={s.state === 'done'}>{s.state === 'done' ? '✓ ' : ''}{s.label}</span>
              {/each}
            </div>
            <div class="bar" role="progressbar" aria-label="{checkTitle(c.id)} progress" aria-valuemin="0" aria-valuemax="100" aria-valuenow={progressPercent(run) ?? undefined}>
              <i style:width={progressPercent(run) === null ? '0%' : `${progressPercent(run)}%`}></i>
            </div>
            <div class="line">{progressLine(run)}{#if meta.resumes && c.open > 0 && !run.paused_by}{' · '}<a href="/archive/checks/{c.id}">{c.open.toLocaleString('en-US')} found so far</a>{/if}</div>
            {#if run.phase === 'headers'}<div class="muted small">The first run reads every file's header once, and so does the first one after some updates. Other runs only read new files.</div>{/if}
            {#if longRun}<div class="muted small">{longRun}</div>{/if}
            {#if run.current}<div class="mono muted">{run.current}</div>{/if}
          </div>
        {/if}
        {#if longRun && !run}<p class="muted small first">{longRun}</p>{/if}
        {#if covered && !(run && (meta.resumes || meta.rereads))}
          <div class="run cover">
            {#if !run}<div class="bar" aria-hidden="true"><i style:width="{coveragePercent(c)}%"></i></div>{/if}
            <div class="line" class:muted={!!run}>{covered}</div>
            {#if meta.partial && !c.nightly}<div class="muted small">Each run checks only part of the archive. Turn on Run nightly to cover all of it.</div>{/if}
          </div>
        {/if}
        {#if unchecked && !run}<p class="muted small first">{unchecked}</p>{/if}
        {#if problem}<div class="note {problemClass(c)}">{problem}</div>{/if}
        {#if unread}<div class="note warn">{unread}</div>{/if}
        </div>{/if}

        <div class="card-foot chk-foot">
          <label class="nightly">
            <input type="checkbox" role="switch" checked={c.nightly} disabled={busy === c.id} onchange={(e) => setNightly(c, e.currentTarget.checked)} />
            Run nightly
          </label>
          <span>{state === 'queued' && run === null ? st.running?.check === PURGE ? 'Waiting for the purge to finish.' : 'Waiting for the check before it.' : runLine(c, nightlyAt)}</span>
          <span class="spacer"></span>
          {#if meta.options?.length}
            <details class="set">
              <summary>Settings</summary>
              <div class="setbox">
                <CheckOptions options={meta.options} values={c.options} disabled={busy === c.id} onchange={(k, v) => setOption(c, k, v)} />
              </div>
            </details>
          {/if}
        </div>
      </section>
    {/each}
  {/each}
{/if}

<style>
  .first { margin: 0; }
</style>
