<script>
  // Quarantine (screens 09–11): files the checks moved out of the archive,
  // by day and check. Restore puts them back; Purge deletes them for good
  // after a red confirmation that checks every kept copy is still there.
  import { untrack } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { formatBytes, formatCount } from '../lib/format.js';
  import { describeError, plural } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import { prune, toggleKey } from '../lib/selection.js';
  import { batchTitle, batchLine, purgeTitle, purgeNotes, actionToast, fileName, leaf, sessionOf } from '../lib/checks.js';
  import Thumb from '../components/Thumb.svelte';
  import SelectionBar from '../components/SelectionBar.svelte';
  import Dialog from '../components/Dialog.svelte';

  const SHOW = 12; // thumbnails per batch until "Show all"

  let data = $state(null);
  let error = $state('');
  let selected = $state(new Set()); // quarantine row ids
  let expanded = $state(new Set()); // batch keys showing every file
  let working = $state(false);
  let ctl = null;

  let purge = $state(null); // { ids, plan } while the purge dialog is open
  let purgeError = $state('');

  async function load() {
    ctl?.abort();
    const mine = (ctl = new AbortController());
    try {
      const res = await api('/api/quarantine', { signal: mine.signal });
      if (mine.signal.aborted) return;
      data = res;
      error = '';
      selected = prune(selected, res.batches.flatMap((b) => b.files.map((f) => f.id)));
    } catch (err) {
      if (err.name === 'AbortError' || mine.signal.aborted) return;
      error = describeError(err);
    }
  }
  $effect(() => {
    const version = live.checks.version;
    untrack(() => {
      if (data === null || (version !== 0 && version !== data.version)) load();
    });
  });
  $effect(() => () => ctl?.abort());

  const batches = $derived(data?.batches ?? []);
  const allIds = $derived(batches.flatMap((b) => b.files.map((f) => f.id)));
  const key = (b) => `${b.day}/${b.check_id}/${b.changeset_id ?? 0}`;
  const selectedBytes = $derived(batches.flatMap((b) => b.files).filter((f) => selected.has(f.id)).reduce((n, f) => n + f.size, 0));
  const ext = (p) => (p.split('.').at(-1) ?? '').toUpperCase();

  async function restore(ids) {
    working = true;
    try {
      const res = await api('/api/quarantine/restore', { method: 'POST', body: { ids } });
      const t = actionToast('Restored', res);
      toast(res.left.length ? t.text : `Restored ${plural(res.done, 'file', 'files')} to their folders.`, t.kind, t.kind === 'ok' ? 4000 : 9000);
      selected = new Set();
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    } finally {
      working = false;
      load();
    }
  }

  async function askPurge(ids) {
    working = true;
    purgeError = '';
    try {
      const plan = await api('/api/quarantine/purge/preview', { method: 'POST', body: { ids } });
      const want = new Set(ids);
      const files = batches.flatMap((b) => b.files).filter((f) => want.has(f.id));
      purge = { ids, plan, culled: files.some((f) => f.asset_culled), changes: files.filter((f) => f.changeset_id).length };
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    } finally {
      working = false;
    }
  }

  async function doPurge() {
    working = true;
    purgeError = '';
    try {
      const res = await api('/api/quarantine/purge', { method: 'POST', body: { ids: purge.ids } });
      const t = actionToast('Purged', res);
      toast(res.left.length ? t.text : `Purged ${plural(res.done, 'file', 'files')}, freeing ${formatBytes(res.bytes)}.`, t.kind, t.kind === 'ok' ? 4000 : 9000);
      purge = null;
      selected = new Set();
    } catch (err) {
      purgeError = describeError(err);
    } finally {
      working = false;
      load();
    }
  }

  function toggleExpanded(k) {
    const s = new Set(expanded);
    if (s.has(k)) s.delete(k);
    else s.add(k);
    expanded = s;
  }
</script>

<header class="pagehead">
  <nav class="crumbs" aria-label="Breadcrumb"><a href="/archive">Archive</a><span aria-hidden="true">/</span><a href="/archive/checks">Checks</a></nav>
  <div class="titlerow">
    <h1>Quarantine</h1>
    {#if allIds.length}<div class="acts"><button class="btn danger" disabled={working} onclick={() => askPurge(allIds)}>Purge all…</button></div>{/if}
  </div>
  <p class="sub">{#if data}{plural(data.files, 'file', 'files')} · {formatBytes(data.bytes)} in{' '}{/if}<span class="mono">Management/SD2NAS/Quarantine/</span>.</p>
  <p class="hint">They're outside Archive/, so the index and Capture One don't see them. Nothing is deleted until you purge.</p>
</header>

{#if error}<div class="note bad" role="alert">{data ? "Couldn't refresh the quarantine: " : "Couldn't load the quarantine: "}{error}</div>{/if}

{#if data && batches.length === 0}
  <div class="waiting">
    <h2>Quarantine is empty</h2>
    <p class="muted">Files you quarantine from a check wait here until you purge or restore them.</p>
  </div>
{:else if data}
  {#if selected.size > 0}
    <SelectionBar count={selected.size} total={allIds.length} note={formatBytes(selectedBytes)}
      onclear={() => (selected = new Set())} onall={() => (selected = new Set(allIds))}>
      <button class="btn" disabled={working} onclick={() => restore([...selected])}>Restore</button>
      <button class="btn danger" disabled={working} onclick={() => askPurge([...selected])}>Purge…</button>
    </SelectionBar>
  {/if}
  {#each batches as b (key(b))}
    {@const ids = b.files.map((f) => f.id)}
    {@const open = expanded.has(key(b))}
    <section class="card flush batch">
      <div class="card-head">
        <div class="t">
          <h2 class="name">{b.day} · {batchTitle(b)}</h2>
          <div class="line">{batchLine(b)}</div>
        </div>
        <div class="acts">
          {#if !b.changeset_id}<button class="btn sm" disabled={working} onclick={() => restore(ids)}>Restore all</button>{/if}
          <button class="btn sm danger" disabled={working} onclick={() => askPurge(ids)}>Purge…</button>
        </div>
      </div>
      <div class="card-body">
      {#if b.changeset_id}
        <p class="hint">The originals of a Shift times change (or the shifted files its revert set aside). Revert the change on Folder/date mismatch's Fixed tab to put the originals back; once purged, they can't come back.</p>
      {/if}
      <div class="tiles">
        {#each open ? b.files : b.files.slice(0, SHOW) as f (f.id)}
          {@const on = selected.has(f.id)}
          <div class="cell q" class:sel={on}>
            <button class="tile" onclick={() => (selected = toggleKey(selected, f.id))} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {fileName(f.rel_path)}">
              <Thumb sha={f.sha256} kind={f.kind} label={ext(f.rel_path)} />
              <span class="fn">{fileName(f.rel_path)}</span>
              <span class="orig">{leaf(sessionOf(f.rel_path))}</span>
            </button>
            {#if on}<span class="pick" aria-hidden="true"><span>✓</span></span>{/if}
          </div>
        {/each}
      </div>
      </div>
      {#if b.files.length > SHOW}
        <div class="card-foot">
          {#if open}<button class="btn link" onclick={() => toggleExpanded(key(b))}>Show fewer</button>
          {:else}<span>…and {formatCount(b.files.length - SHOW)} more.</span><button class="btn link" onclick={() => toggleExpanded(key(b))}>Show all</button>{/if}
        </div>
      {/if}
    </section>
  {/each}
{:else if !error}
  <p class="muted">Loading…</p>
{/if}

<Dialog open={purge !== null} title={purge ? purgeTitle(purge.plan) : ''} danger onclose={() => !working && (purge = null)} busy={working}>
  {#if purge}
    {#if purge.plan.purgeable}
      <p class="muted">They're deleted from the NAS for good, freeing {formatBytes(purge.plan.bytes)}. This can't be undone.</p>
    {:else}
      <p class="muted">Nothing here can be purged.</p>
    {/if}
    {#each purgeNotes(purge.plan) as n (n.text)}<div class="note {n.cls}">{n.text}</div>{/each}
    {#if purge.changes}<div class="note warn">{plural(purge.changes, 'of these is', 'of these are')} from a Shift times change: once purged, Revert can't bring {purge.changes === 1 ? 'that original' : 'those originals'} back.</div>{/if}
    {#if purge.culled}<div class="note">SD2NAS remembers them as culled, so a card or OneDrive that still holds them won't import them again.</div>{/if}
    {#if purgeError}<div class="note bad" role="alert">{purgeError}</div>{/if}
  {/if}
  {#snippet actions()}
    <button class="btn" onclick={() => (purge = null)} disabled={working}>Cancel</button>
    {#if purge && (purge.plan.purgeable || purge.plan.missing)}
      <button class="btn bad" onclick={doPurge} disabled={working}>{working ? 'Purging…' : purge.plan.purgeable ? `Purge ${plural(purge.plan.purgeable, 'file', 'files')}` : 'Take them off the list'}</button>
    {/if}
  {/snippet}
</Dialog>


