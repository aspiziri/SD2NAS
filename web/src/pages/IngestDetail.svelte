<script>
  import { untrack } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { isId } from '../lib/paths.js';
  import { cardName, formatWhen, formatBytes, formatCount, levelClass, groupKnown, outcomeFiles } from '../lib/format.js';
  import LiveIngest from '../components/LiveIngest.svelte';
  import { navigate } from '../lib/router.svelte.js';
  import { describeError, plural, missingCopies, damagedCopies, goneCopies } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import Dialog from '../components/Dialog.svelte';
  import Icon from '../components/Icon.svelte';

  let { id } = $props();
  let ingest = $state(null);
  let error = $state('');
  const MAX = 200; // longest file list shown

  let forget = $state(null); // GET /api/ingest/{id}/forget, for finished imports
  let dialog = $state(''); // '' | 'forget' | 'reimport' | 'reimportMissing'
  // Missing files not yet asked for: what the re-import button would request.
  const toRequest = $derived(Math.max(0, (forget?.restorable ?? 0) - (forget?.restore_requested ?? 0)));
  let busy = $state(false);
  let dialogError = $state('');
  let deleteFiles = $state(false); // Decision 10: starts unticked
  // Deleting only means something while files are still in staging (the count can drop to 0 with the dialog open).
  const del = $derived(deleteFiles && (forget?.staged ?? 0) > 0);

  // What forgetting would do; fetched after every successful load of a
  // finished import. A failure only hides the two actions: the page itself
  // already shows API trouble.
  async function loadForget() {
    try {
      forget = await api(`/api/ingest/${id}/forget`);
    } catch (err) {
      forget = null;
      console.warn('could not load what forgetting this import would do', err);
    }
  }

  const importing = $derived(live.current.running !== null || live.current.queued.length > 0);

  async function run(fn) {
    busy = true;
    dialogError = '';
    try {
      await fn();
      dialog = '';
    } catch (err) {
      dialogError = describeError(err);
    } finally {
      busy = false;
      load();
    }
  }

  function doForget() {
    run(async () => {
      const res = await api(`/api/ingest/${id}/forget`, { method: 'POST', body: { deleteFiles: del } });
      const r = res.result;
      toast(del
        ? `Forgot this import and deleted ${plural(r.deleted_files, 'file', 'files')} from staging. The card imports them again next time.`
        : (forget?.staged ?? 0) > 0
          ? `Forgot this import. Its files stay in staging untracked until the next import or rescan.`
          : `Forgot this import. The card imports its culled files again next time.`, 'ok', 7000);
    });
  }

  function doReimport() {
    run(async () => {
      const res = await api(`/api/ingest/${id}/reimport-culled`, { method: 'POST' });
      toast(res.message, res.forgotten ? 'ok' : 'warn', 7000);
      if (res.started) navigate('/ingest');
    });
  }

  function doReimportMissing() {
    run(async () => {
      const res = await api(`/api/ingest/${id}/reimport-missing`, { method: 'POST' });
      toast(res.message, res.requested ? 'ok' : 'warn', 7000);
      if (res.started) navigate('/ingest');
    });
  }

  let ctl = null; // the in-flight request; starting another aborts it

  // reserve tells a Details row how wide its in-row action is (--act-w), so the
  // summary text wraps short of it; 0 while the action is hidden (narrow rows).
  function reserve(node) {
    const row = node.parentElement;
    const ro = new ResizeObserver(() => row.style.setProperty('--act-w', `${node.offsetWidth}px`));
    ro.observe(node);
    return { destroy: () => { ro.disconnect(); row.style.removeProperty('--act-w'); } };
  }

  // load keeps the last good data on screen if a refetch fails.
  async function load() {
    if (!isId(id)) {
      error = 'There is no such import.';
      return;
    }
    ctl?.abort();
    const mine = (ctl = new AbortController());
    try {
      const data = await api(`/api/ingests/${id}`, { signal: mine.signal });
      ingest = data;
      error = '';
      if (data.status !== 'queued' && data.status !== 'running') loadForget();
    } catch (err) {
      if (err.name === 'AbortError') return;
      error = err.status === 503 ? `Ingest is unavailable: ${err.message}` : err.message;
    }
  }

  // Load once, again when this import finishes, and again when the live
  // stream comes back after a drop (events missed meanwhile are not replayed).
  // The first connection of a fresh page is not a reconnect.
  let started = false;
  let wasConnected = false;
  let wasConnectedEver = false;
  let finishedSeen = 0;
  $effect(() => {
    const connected = live.connected;
    const finishedCount = live.finishedCount;
    const f = live.finished;
    untrack(() => {
      const reconnected = connected && !wasConnected && wasConnectedEver;
      if (connected) wasConnectedEver = true;
      wasConnected = connected;
      const finished = finishedCount !== finishedSeen && f && String(f.id) === id;
      finishedSeen = finishedCount;
      if (!started || reconnected || finished) {
        started = true;
        load();
      }
    });
  });
  $effect(() => () => ctl?.abort());

  const files = $derived(ingest?.files ?? []);
  const groups = $derived(groupKnown(files));
  const seenBefore = $derived(outcomeFiles(files, 'seen_before'));
  const missing = $derived(outcomeFiles(files, 'missing'));
  const failed = $derived(outcomeFiles(files, 'failed'));
  const damaged = $derived(ingest?.damaged ?? []); // archive files whose only good copy may be on this card
  const unsupported = $derived(outcomeFiles(files, 'unsupported'));
  const clock = $derived(ingest?.clock_details ?? []);
  const live_ = $derived(ingest && (ingest.status === 'queued' || ingest.status === 'running'));
</script>

{#snippet fileList(items, row)}
  <ul class="inset flist">
    {#each items.slice(0, MAX) as item, i (i)}<li>{@render row(item)}</li>{/each}
    {#if items.length > MAX}<li>…and {formatCount(items.length - MAX)} more</li>{/if}
  </ul>
{/snippet}
{#snippet pathRow(f)}<span class="mono">{f.card_path}</span>{/snippet}
{#snippet errorRow(f)}<span class="mono">{f.card_path}</span>: {f.error}{/snippet}
{#snippet missingRow(f)}<span class="mono">{f.card_path}</span> <span class="arrow">→</span> <span class="mono">{f.rel_path}</span>{/snippet}
{#snippet damagedRow(rel)}<span class="mono">{rel}</span>{/snippet}
{#snippet clockRow(w)}<span class="mono">{w.card_path}</span>: {w.detail}{/snippet}
{#snippet chev()}<span class="chev" aria-hidden="true">›</span>{/snippet}
{#snippet reimportSeen()}
  <button class="btn sm" disabled={importing} onclick={() => { dialogError = ''; dialog = 'reimport'; }}>Re-import these anyway</button>
{/snippet}
{#snippet waitLine()}<p class="muted small">Wait for the running import to finish.</p>{/snippet}
{#snippet reimportMissing()}
  <button class="btn sm" disabled={importing} onclick={() => { dialogError = ''; dialog = 'reimportMissing'; }}>Re-import {plural(toRequest, 'missing file', 'missing files')}…</button>
{/snippet}

<header class="pagehead">
  <nav class="crumbs" aria-label="Breadcrumb"><a href="/ingest">Card ingest</a></nav>
  {#if ingest}
    <div class="titlerow">
      <h1>{cardName(ingest)}</h1>
      {#if ingest.forgotten_at}<span class="pill">Forgotten {formatWhen(ingest.forgotten_at)}</span>{/if}
    </div>
    <p class="sub">
      {formatWhen(ingest.started_at)} · <span class="mono">{ingest.card_path}</span>{#if ingest.card_size}{' '}· {formatBytes(ingest.card_size)} of photos and videos{/if}
    </p>
    {#if !live_ && levelClass(ingest.level) === 'ok'}<p class="hint">{ingest.message}</p>{/if}
  {/if}
</header>

{#if error && !ingest}
  <div class="note bad">{error}</div>
{:else if !ingest}
  <p class="muted">Loading…</p>
{:else}
  {@const c = ingest.counts}
  {#if error}<div class="note bad" role="alert">Couldn't refresh this import: {error}</div>{/if}
  {#if live_}
    <LiveIngest />
  {:else if levelClass(ingest.level) !== 'ok'}
    <div class="note {levelClass(ingest.level)}">{ingest.message}</div>
  {/if}
  <div class="card flush">
    <div class="figs">
      <div class="fig ok"><b>{formatCount(c.new)}</b>new → staging</div>
      <div class="fig"><b>{formatCount(c.in_archive)}</b>already in the archive</div>
      <div class="fig"><b>{formatCount(c.in_staging)}</b>already in staging</div>
      <div class="fig warn"><b>{formatCount(c.seen_before)}</b>imported before, since removed</div>
      {#if c.missing}<div class="fig bad"><b>{formatCount(c.missing)}</b>archive copies missing</div>{/if}
      {#if c.failed}<div class="fig bad"><b>{formatCount(c.failed)}</b>failed</div>{/if}
      {#if c.unsupported}<div class="fig warn"><b>{formatCount(c.unsupported)}</b>not imported</div>{/if}
    </div>
  </div>

  {#if groups.length || seenBefore.length || missing.length || ingest.gone || damaged.length || failed.length || unsupported.length || clock.length}
    <div class="sec"><h2><Icon name="list" />Details</h2></div>
    <div class="card flush dcard">
      {#if groups.length}
        <details>
          <summary>{@render chev()}<span class="t">Where the {formatCount(c.in_archive + c.in_staging)} known files already are</span></summary>
          <div class="dbody">
            <ul class="inset flist">
              {#each groups as g (g.folder)}<li>{formatCount(g.count)} <span class="arrow">→</span> <span class="mono">{g.folder}</span></li>{/each}
            </ul>
          </div>
        </details>
      {/if}
      <!-- A row's action sits beside its summary, not inside it (no button nested in the summary's
           toggle): at the right of the row when the row is wide enough, else at the top of the opened
           row (phones, narrow windows). The summary leaves room for the action's measured width. -->
      {#if seenBefore.length}
        {@const act = !!forget?.reimportable}
        <div class="drow" class:act>
          <details>
            <summary>{@render chev()}<span class="t">{formatCount(seenBefore.length)} files were imported before but are no longer kept</span></summary>
            <div class="dbody">
              {#if act && importing}{@render waitLine()}{/if}
              {#if act}<div class="ract inbody">{@render reimportSeen()}</div>{/if}
              <p class="muted small">They were culled or discarded after an earlier import, so they're skipped and deleted shots don't come back.</p>
              {@render fileList(seenBefore, pathRow)}
            </div>
          </details>
          {#if act}<div class="ract inrow" use:reserve>{@render reimportSeen()}</div>{/if}
        </div>
      {/if}
      {#if missing.length}
        {@const act = !!forget && toRequest > 0}
        <div class="drow" class:act>
          <details open>
            <summary>{@render chev()}<span class="t bad">{missingCopies(missing.length)}</span></summary>
            <div class="dbody">
              {#if act && importing}{@render waitLine()}{/if}
              {#if act}<div class="ract inbody">{@render reimportMissing()}</div>{/if}
              <p class="muted small">SD2NAS knows these files but didn't find them in the archive, so the card isn't safe to format. They may have been moved, or their share isn't mounted. Run a scan on the <a href="/archive">Archive index</a> page, then import the card again. The scan lists the ones it can't find as missing, or asks about a folder that is suddenly empty. Files listed as missing can be re-imported from here.</p>
              {#if forget && forget.restore_requested > 0}
                <p class="small">{plural(forget.restore_requested, 'file', 'files')} will be imported again the next time you insert the card.</p>
              {/if}
              {@render fileList(missing, missingRow)}
            </div>
          </details>
          {#if act}<div class="ract inrow" use:reserve>{@render reimportMissing()}</div>{/if}
        </div>
      {/if}
      {#if ingest.gone}
        <details open>
          <summary>{@render chev()}<span class="t bad">{goneCopies(ingest.gone)}</span></summary>
          <div class="dbody">
            <p class="muted small">This card may hold the only {ingest.gone === 1 ? 'copy' : 'copies'} left, so it isn't safe to format. The <a href="/archive">Archive index</a> page lists what is missing: ignore what you deleted on purpose. To bring {ingest.gone === 1 ? 'it' : 'the others'} back, copy {ingest.gone === 1 ? 'it' : 'them'} into the archive and rescan, or import the card again and press Re-import missing {ingest.gone === 1 ? 'file' : 'files'} on that import's page.</p>
          </div>
        </details>
      {/if}
      {#if damaged.length}
        <details open>
          <summary>{@render chev()}<span class="t bad">{damagedCopies(damaged.length, ingest.damaged_missing)}</span></summary>
          <div class="dbody">
            <p class="muted small">{damaged.length === 1 ? 'Its' : 'Their'} contents changed since the import, and SD2NAS knows of no healthy copy in the archive, so this card may hold the only good {damaged.length === 1 ? 'one' : 'ones'}. The card isn't safe to format until you restore a healthy copy{#if (ingest.damaged_missing ?? 0) < damaged.length}, or accept the change{/if}.{#if ingest.damaged_missing}{' '}If the card still has a good one, import it again, then re-import the missing files.{/if}{' '}<a href="/archive/checks/silent_damage">Silent damage</a> says how.</p>
            {@render fileList(damaged, damagedRow)}
          </div>
        </details>
      {/if}
      {#if failed.length}
        <details open>
          <summary>{@render chev()}<span class="t">{formatCount(failed.length)} files failed</span></summary>
          <div class="dbody">{@render fileList(failed, errorRow)}</div>
        </details>
      {/if}
      {#if unsupported.length}
        <details open>
          <summary>{@render chev()}<span class="t">{formatCount(unsupported.length)} files not imported (format not supported)</span></summary>
          <div class="dbody">{@render fileList(unsupported, pathRow)}</div>
        </details>
      {/if}
      {#if clock.length}
        <details open>
          <summary>{@render chev()}<span class="t">{formatCount(clock.length)} suspicious capture times</span></summary>
          <div class="dbody">{@render fileList(clock, clockRow)}</div>
        </details>
      {/if}
    </div>
  {/if}
{/if}

{#if ingest}
  {#if forget && !forget.forgotten}
    <div class="sec"><h2><Icon name="trash" />Forget this import</h2></div>
    <div class="card flush forget">
      <div class="card-head">
        <p class="muted small t">SD2NAS forgets the files this import brought in or skipped as culled, so inserting the same card imports them again (to retest a card, say). Files already in the archive stay known, and the import stays in this history.</p>
        <div class="acts">
          {#if importing}<span class="muted small">Wait for the running import to finish.</span>{/if}
          <button class="btn danger" disabled={importing} onclick={() => { dialogError = ''; deleteFiles = false; dialog = 'forget'; }}>Forget this import…</button>
        </div>
      </div>
    </div>
  {/if}
{/if}

<Dialog open={dialog === 'forget'} title="Forget this import?" onclose={() => !busy && (dialog = '')} {busy} danger>
  {#if forget}
    <ul class="muted list">
      <li>{plural(forget.staged, 'file', 'files')} still in staging ({formatBytes(forget.staged_bytes)})</li>
      <li>{plural(forget.culled, 'culled file', 'culled files')}</li>
      <li>{plural(forget.archived, 'file', 'files')} already in the archive stay known</li>
      {#if forget.missing > 0}<li>{plural(forget.missing, 'file', 'files')} whose archive copy is missing stay known</li>{/if}
      {#if forget.ignored > 0}<li>{plural(forget.ignored, 'ignored missing file stays', 'ignored missing files stay')} ignored</li>{/if}
    </ul>
    {#if forget.staged}
      <label class="toggle"><input type="checkbox" bind:checked={deleteFiles} /> <span>Also delete the {plural(forget.staged, 'file', 'files')} still in staging</span></label>
    {/if}
    <div class="note warn">{del
      ? 'The files are deleted from staging and SD2NAS forgets them. The next time this card goes in, they are imported again as new.'
      : forget.staged > 0
        ? 'SD2NAS forgets these files. Their copies stay in staging, untracked, until the next import of this card or a rescan picks them up again.'
        : 'Nothing of this import is left in staging. SD2NAS forgets its culled files, so the card brings them back the next time it goes in.'}</div>
  {/if}
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={() => (dialog = '')} disabled={busy}>Cancel</button>
    <button class="btn bad" onclick={doForget} disabled={busy}>{busy ? 'Forgetting…' : del ? `Forget and delete ${plural(forget?.staged ?? 0, 'file', 'files')}` : 'Forget'}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'reimport'} title="Re-import {plural(forget?.reimportable ?? 0, 'file', 'files')}?" onclose={() => !busy && (dialog = '')} {busy}>
  <p class="muted">SD2NAS forgets that you culled {forget?.reimportable === 1 ? 'this file' : 'these files'}. If the card is still inserted they are imported right away; otherwise they come back the next time it goes in.</p>
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={() => (dialog = '')} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doReimport} disabled={busy}>{busy ? 'Working…' : 'Re-import'}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'reimportMissing'} title="Re-import {plural(toRequest, 'missing file', 'missing files')}?" onclose={() => !busy && (dialog = '')} {busy}>
  <p class="muted">SD2NAS copies these files from the card into Staging again. If an array disk dropped out, fix that first: its files come back by themselves at the next archive scan.</p>
  <p class="muted">If the card is still in the reader, this starts right away; otherwise the files are copied the next time it is inserted.</p>
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={() => (dialog = '')} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doReimportMissing} disabled={busy}>{busy ? 'Working…' : 'Re-import'}</button>
  {/snippet}
</Dialog>

<style>
  .list { margin: 0 0 10px; padding-left: 18px; }
  .toggle { display: flex; gap: 10px; align-items: center; min-height: 44px; cursor: pointer; }
  .titlerow h1 { flex: 0 1 auto; }
  /* The Details card: one disclosure per row, its list in an inset. */
  .dcard details { background: none; border-radius: 0; padding: 0; margin: 0; border-top: 1px solid var(--line-soft); }
  .dcard > details:first-child, .dcard > .drow:first-child > details { border-top: 0; }
  /* A row with an action: the action is the summary's sibling, laid over the right of the row. */
  /* A row with an action: the action is the summary's sibling, laid over the right of the row, and the
     summary keeps clear of its measured width (--act-w, set by reserve). Where the row is too narrow
     for both, the action moves to the top of the opened row instead: one copy shows at any width. */
  .drow { position: relative; container: drow / inline-size; }
  .drow.act summary { padding-right: calc(var(--act-w, 0px) + 24px); }
  .ract { display: flex; align-items: center; gap: 10px; }
  .ract.inrow { position: absolute; top: 0; right: 12px; height: 52px; }
  .ract.inbody { display: none; }
  @container drow (max-width: 540px) {
    .drow.act summary { padding-right: 12px; }
    .ract.inrow { display: none; }
    .ract.inbody { display: flex; margin: 0 0 10px; }
  }
  .dcard summary { list-style: none; display: flex; align-items: center; gap: 10px; flex-wrap: wrap; min-height: 52px; margin: 0; padding: 4px 12px 4px 16px; }
  .dcard summary::-webkit-details-marker { display: none; }
  .dcard summary .t { flex: 1; min-width: 0; }
  .dcard .t.bad { color: var(--bad); }
  .chev { color: var(--muted); width: 12px; flex: none; transition: transform .15s; }
  details[open] > summary .chev { transform: rotate(90deg); }
  .dbody { padding: 0 16px 14px 38px; }
  .dbody p { margin: 0 0 8px; }
  .flist { list-style: none; margin: 0; padding: 0; max-height: 360px; overflow: auto; }
  .flist li { padding: 6px 12px; font-size: 12px; color: var(--muted); overflow-wrap: anywhere; }
  .flist .mono { color: var(--text); }
  .forget .card-head { padding-top: 12px; padding-bottom: 12px; }
  .forget .t { margin: 0; }
  @media (max-width: 760px) {
    .dbody { padding-left: 16px; }
    .ract.inbody .btn { flex: 1 0 100%; justify-content: center; }
  }
</style>
