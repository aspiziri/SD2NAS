<script>
  // One check's findings (screens 03, 05–08): Open/Possible/Dismissed chips,
  // the selection bar, and the check's own layout (components/review/*).
  import { untrack } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { formatBytes, formatCount, formatWhen } from '../lib/format.js';
  import { describeError, plural } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import { prune } from '../lib/selection.js';
  import {
    CHECKS, checkTitle, checkState, progressPercent, runProblem, groupByFolder, defaultKeep, removals, removalBytes,
    removalCount, actionToast, localDay,
  } from '../lib/checks.js';
  import SelectionBar from '../components/SelectionBar.svelte';
  import Dialog from '../components/Dialog.svelte';
  import DuplicatesList from '../components/review/DuplicatesList.svelte';
  import BrokenList from '../components/review/BrokenList.svelte';
  import PairsList from '../components/review/PairsList.svelte';
  import DatesList from '../components/review/DatesList.svelte';
  import MismatchList from '../components/review/MismatchList.svelte';

  let { id } = $props();
  const meta = $derived(CHECKS[id]);

  let chip = $state('open'); // open | possible | dismissed
  let data = $state(null); // GET /api/checks/{id}/findings
  let shownChip = $state('open');
  let error = $state('');
  let gone = $state(false);
  let selected = $state(new Set()); // finding ids
  let keep = $state({}); // finding id → the rel_path kept (duplicates; HEIC/JPG Swap)
  let preselected = false;
  let ctl = null;

  let confirm = $state(false); // the quarantine dialog
  let working = $state(false);
  let dialogError = $state('');

  async function load(c) {
    ctl?.abort();
    const mine = (ctl = new AbortController());
    try {
      const state = c === 'dismissed' ? 'dismissed' : 'open';
      const res = await api(`/api/checks/${id}/findings?state=${state}`, { signal: mine.signal });
      if (mine.signal.aborted) return;
      const fresh = data === null || shownChip !== c;
      data = res;
      shownChip = c;
      error = '';
      const ids = res.findings.map((f) => f.id);
      const next = { ...defaultKeep(res.findings) };
      for (const f of res.findings) if (keep[f.id] && f.members.some((m) => m.rel_path === keep[f.id])) next[f.id] = keep[f.id];
      keep = next;
      selected = prune(selected, ids);
      if (fresh && !preselected && c === 'open' && meta?.preselect) {
        preselected = true;
        selected = new Set(res.findings.filter((f) => !f.possible).map((f) => f.id));
      }
    } catch (err) {
      if (err.name === 'AbortError' || mine.signal.aborted) return;
      if (err.status === 404) gone = true;
      error = describeError(err);
    }
  }

  // Load on mount, when the chip changes, and whenever the checks' version moves on.
  let lastChip = '';
  $effect(() => {
    const c = chip;
    const version = live.checks.version;
    untrack(() => {
      if (c !== lastChip || data === null || (version !== 0 && version !== data.version)) {
        if (c !== lastChip) selected = new Set();
        lastChip = c;
        load(c);
      }
    });
  });
  $effect(() => () => ctl?.abort());

  const sum = $derived(live.checks.checks.find((c) => c.id === id) ?? data?.check ?? null);
  const st = $derived(live.checks.version !== 0 ? live.checks : null);
  const state = $derived(checkState(st, id));
  const running = $derived(st?.running?.check === id ? st.running : null);
  const all = $derived(data?.findings ?? []);
  const shown = $derived(shownChip === 'possible' ? all.filter((f) => f.possible) : all);
  const order = $derived(shown.map((f) => f.id));
  const groups = $derived(groupByFolder(shown));
  const items = $derived(removals(shown, selected, keep));
  const bytes = $derived(removalBytes(shown, items));
  const count = $derived(selected.size);
  const canQuarantine = $derived(!!meta?.quarantine && shownChip !== 'dismissed');
  const problem = $derived(sum ? runProblem(sum) : '');

  function toggle(fid) {
    const s = new Set(selected);
    if (s.has(fid)) s.delete(fid);
    else s.add(fid);
    selected = s;
  }
  function setSelected(s) {
    selected = s;
  }
  function setKeep(fid, rel) {
    keep = { ...keep, [fid]: rel };
  }
  function setKeeps(next) {
    keep = next;
  }

  async function runNow() {
    try {
      const res = await api(`/api/checks/${id}/run`, { method: 'POST' });
      toast(res?.queued ? `${checkTitle(id)} is running. The list refreshes when it finishes.` : 'It is already queued or running.', res?.queued ? 'ok' : 'warn');
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    }
  }

  async function setState(path, verb) {
    working = true;
    try {
      const res = await api(`/api/checks/${id}/${path}`, { method: 'POST', body: { ids: [...selected] } });
      toast(`${verb} ${plural(res.changed, 'finding', 'findings')}.`, 'ok');
      selected = new Set();
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    } finally {
      working = false;
      load(shownChip);
    }
  }

  // dismissIds dismisses findings without touching the selection (Dismiss folder).
  async function dismissIds(ids) {
    try {
      const res = await api(`/api/checks/${id}/dismiss`, { method: 'POST', body: { ids } });
      toast(`Dismissed ${plural(res.changed, 'finding', 'findings')}.`, 'ok');
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    } finally {
      load(shownChip);
    }
  }

  async function quarantine() {
    working = true;
    dialogError = '';
    try {
      const res = await api(`/api/checks/${id}/quarantine`, { method: 'POST', body: { items } });
      const t = actionToast('Quarantined', res, noun);
      toast(t.text, t.kind, t.kind === 'ok' ? 4000 : 9000);
      confirm = false;
      selected = new Set();
    } catch (err) {
      dialogError = describeError(err);
    } finally {
      working = false;
      load(shownChip);
    }
  }

  const moving = $derived(removalCount(items));
  const noun = $derived(meta?.nounFor ? meta.nounFor(items) : (meta?.noun ?? ['file', 'files']));
  const nounN = (n) => plural(n, ...noun);
  const inSession = $derived(shown.filter((f) => selected.has(f.id) && f.capture_one).length);
</script>

<div class="back"><a class="btn" href="/archive/checks">← Checks</a></div>
{#if !meta}
  <h1>No such check</h1>
  <p class="sub">There is no check called <span class="mono">{id}</span>. <a href="/archive/checks">See the checks</a></p>
{:else}
  <div class="titlerow">
    <h1>{checkTitle(id)}</h1>
    <button class="btn" disabled={state !== 'idle'} onclick={runNow}>{state === 'queued' ? 'Queued' : state === 'idle' ? 'Run now' : 'Running…'}</button>
  </div>
  <p class="sub">
    {#if sum?.last}
      {meta.summary ? meta.summary(sum, all) : plural(sum.open, ...meta.unit)} · last run {formatWhen(sum.last.finished_at)}
    {:else}
      This check hasn't run yet.
    {/if}
  </p>

  {#if meta.lead}<div class="note {meta.leadClass ?? ''}">{meta.lead}</div>{/if}
  {#if meta.aside}<p class="muted small">{meta.aside}</p>{/if}
  {#if running}
    <div class="note">This check is running{progressPercent(running) !== null ? ` (${progressPercent(running)}%)` : ''}. The list below is from the last run and refreshes when it finishes.</div>
  {/if}
  {#if problem}<div class="note bad">{problem}</div>{/if}
  {#if error && !gone}<div class="note bad" role="alert">{data ? "Couldn't refresh the list: " : ''}{error}</div>{/if}

  <div class="chips filters" role="group" aria-label="Show">
    <button class="chip" class:on={chip === 'open'} onclick={() => (chip = 'open')}>Open {formatCount(sum?.open ?? 0)}</button>
    {#if meta.possible}
      <button class="chip" class:on={chip === 'possible'} onclick={() => (chip = 'possible')}>Possible {formatCount(sum?.possible ?? 0)}</button>
    {/if}
    <button class="chip" class:on={chip === 'dismissed'} onclick={() => (chip = 'dismissed')}>Dismissed {formatCount(sum?.dismissed ?? 0)}</button>
  </div>

  {#if !data}
    {#if !error}<p class="muted">Loading…</p>{/if}
  {:else if shown.length === 0}
    <div class="waiting">
      {#if !sum?.last}
        <h2>Not run yet</h2>
        <p class="muted">Run it to see what it finds.</p>
        <button class="btn primary" disabled={state !== 'idle'} onclick={runNow}>Run now</button>
      {:else if shownChip === 'dismissed'}
        <h2>Nothing dismissed</h2>
      {:else if sum.resolved + sum.dismissed > 0}
        <h2>All {formatCount(sum.resolved + sum.dismissed)} handled</h2>
        <p class="muted">{formatCount(sum.resolved)} quarantined, {formatCount(sum.dismissed)} dismissed.</p>
        <a class="btn" href="/archive/checks/quarantine">Open quarantine →</a>
      {:else}
        <h2>No {meta.title.toLowerCase()} found</h2>
        <p class="muted">Last run {formatWhen(sum.last.finished_at)} checked {plural(sum.last.checked, 'file', 'files')}.</p>
      {/if}
    </div>
  {:else}
    {#if count > 0}
      <SelectionBar {count} total={order.length} note={canQuarantine && bytes ? formatBytes(bytes) : ''}
        onclear={() => (selected = new Set())} onall={() => (selected = new Set(order))}>
        {#if shownChip === 'dismissed'}
          <button class="btn" disabled={working} onclick={() => setState('undismiss', 'Opened again')}>Open again</button>
        {:else}
          <button class="btn" disabled={working} onclick={() => setState('dismiss', 'Dismissed')}>Dismiss</button>
          {#if canQuarantine}
            <button class="btn primary" disabled={working || moving === 0} onclick={() => { dialogError = ''; confirm = true; }}>Quarantine {nounN(moving)}</button>
          {/if}
        {/if}
      </SelectionBar>
    {:else}
      <div class="toolbar row">
        <span class="muted">{shownChip === 'dismissed' ? 'Select findings to open them again.' : canQuarantine ? 'Select findings to dismiss or quarantine them.' : 'Select findings to dismiss them.'}</span>
        <span class="spacer"></span>
        <button class="btn link" onclick={() => (selected = new Set(order))}>Select all</button>
      </div>
    {/if}

    <div class="review">
      {#if id === 'heic_jpg'}
        <PairsList {groups} {selected} {keep} ontoggle={toggle} onselect={setSelected} onkeep={setKeep} />
      {:else if id === 'duplicates'}
        <DuplicatesList {groups} {selected} {keep} ontoggle={toggle} onselect={setSelected} onkeep={setKeep} onkeeps={setKeeps} />
      {:else if id === 'broken'}
        <BrokenList findings={shown} {selected} ontoggle={toggle} />
      {:else if id === 'bad_dates'}
        <DatesList {groups} {selected} ontoggle={toggle} onselect={setSelected} ondismiss={shownChip === 'dismissed' ? null : dismissIds} />
      {:else if id === 'folder_dates'}
        <MismatchList findings={shown} {selected} ontoggle={toggle} />
      {/if}
    </div>
    {#if data.total > all.length}<p class="muted">Showing the first {formatCount(all.length)} of {formatCount(data.total)}. Handle these and the rest appear.</p>{/if}
  {/if}

  <Dialog open={confirm} title="Quarantine {nounN(moving)}?" onclose={() => !working && (confirm = false)} busy={working}>
    <p class="muted">They move out of the archive to <span class="mono">Management/SD2NAS/Quarantine/{localDay()}/</span>, keeping their folder paths. {meta.keepLine ?? ''}</p>
    <div class="note">You can restore them from Quarantine at any time. Nothing is deleted, and no space is freed, until you purge them there ({formatBytes(bytes)}).</div>
    {#if inSession}<div class="note warn">{plural(inSession, 'of these sits', 'of these sit')} in a Capture One session: Capture One will show the removed copies as offline.</div>{/if}
    {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
    {#snippet actions()}
      <button class="btn" onclick={() => (confirm = false)} disabled={working}>Cancel</button>
      <button class="btn primary" onclick={quarantine} disabled={working}>{working ? 'Moving…' : `Quarantine ${plural(moving, 'file', 'files')}`}</button>
    {/snippet}
  </Dialog>
{/if}
