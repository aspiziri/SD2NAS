<script>
  import { untrack } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { navigate } from '../lib/router.svelte.js';
  import { formatBytes, formatCount, dateRange } from '../lib/format.js';
  import { sortFolders, folderLine, needsReload } from '../lib/views.js';
  import { loadPref, savePref, STAGING_VIEW_KEY } from '../lib/prefs.js';
  import { clickAction, toggleKey, selectRange, prune, isTextEntry } from '../lib/selection.js';
  import { describeError, rescanSummary, plural, promoteStates } from '../lib/messages.js';
  import { folderDate, isMonthFolder } from '../lib/naming.js';
  import { longPressSelect } from '../lib/press.js';
  import { toast } from '../lib/toast.svelte.js';
  import { cancel, cancelPromote } from '../lib/cancel.svelte.js';
  import SelectionBar from '../components/SelectionBar.svelte';
  import PromoteProgress from '../components/PromoteProgress.svelte';
  import ViewSwitch from '../components/ViewSwitch.svelte';
  import FolderDialogs from '../components/FolderDialogs.svelte';
  import StagingPhotos from '../components/StagingPhotos.svelte';

  // Timeline is every file by month (StagingPhotos); its value stays 'photos',
  // its old name, so saved prefs keep working. A saved 'cards' or
  // 'timeline' (views removed in MYPR-491) falls back to the default.
  const VIEWS = [{ value: 'photos', label: 'Timeline' }, { value: 'list', label: 'List' }];
  const SORTS = [{ value: 'name', label: 'Name' }, { value: 'age', label: 'Oldest' }, { value: 'size', label: 'Largest' }, { value: 'files', label: 'Most files' }];
  const RECENT_MS = 10 * 60_000; // how long a finished promote stays on screen

  let data = $state(null); // GET /api/staging, or /api/staging/files (the listing plus files) in the Timeline view
  let error = $state('');
  let ctl = null; // the load in flight; a newer one aborts it
  let reloadedOnce = false; // F10: one extra load when a load returns a version other than the live one

  let view = $state(loadPref(STAGING_VIEW_KEY, VIEWS.map((v) => v.value), 'photos'));
  let sortBy = $state('name'); // the list view's order
  let kind = $state(''); // the Timeline view's kind chip; '' = all
  function setView(v) {
    view = v;
    savePref(STAGING_VIEW_KEY, v);
  }

  let selected = $state(new Set()); // folder ids as strings (the Timeline view selects files: StagingPhotos)
  let anchor = null; // the last clicked id, for Shift-click ranges

  let dialogs = $state(null); // FolderDialogs: Rename, Merge, Move to…, Move to month, Cull, Promote
  let dismissedJob = $state(0); // the last finished job the user dismissed
  const cancelling = $derived(cancel.job); // the queued job being cancelled
  let rescanAsked = false;
  let rescanProblemsSeen = $state(null); // finished_at of the rescan whose problems were dismissed
  let rescanSeen = null; // finished_at of the last rescan already handled

  async function load() {
    ctl?.abort();
    const mine = (ctl = new AbortController());
    const url = view === 'photos' ? '/api/staging/files' + (kind ? `?kind=${kind}` : '') : '/api/staging';
    try {
      const res = await api(url, { signal: mine.signal });
      if (mine.signal.aborted) return;
      data = res;
      shownView = view;
      shownKind = kind;
      error = '';
      selected = prune(selected, res.folders.map((f) => String(f.id)));
      // The event that announced this version may have arrived while the
      // request ran: if the stream is ahead of what we got, load once more.
      if (needsReload(res.version, live.staging.version, live.connected)) {
        if (!reloadedOnce) {
          reloadedOnce = true;
          load();
        }
      } else reloadedOnce = false;
    } catch (err) {
      if (err.name === 'AbortError' || mine.signal.aborted) return;
      error = err.message;
    }
  }

  // Load on mount, when an import finishes, when the stream comes back after
  // a real drop, and when staging.changed carries a version other than the
  // one on screen (Decision 14). Also when an archive scan finishes: it may
  // have found staged files already in the archive. The Timeline view loads
  // the files too, so moving into or out of it, or a kind chip, loads again.
  let shownView = $state(''); // the view `data` was loaded for
  let shownKind = $state(''); // the kind chip `data` was loaded for
  let started = false;
  let wantSeen = '';
  let wasConnected = false;
  let wasConnectedEver = false;
  let finishedSeen = 0;
  let scanSeen;
  $effect(() => {
    const connected = live.connected;
    const finishedCount = live.finishedCount;
    const version = live.staging.version;
    const scan = live.indexer.last?.finished_at ?? null;
    const want = view === 'photos' ? `photos:${kind}` : 'folders';
    untrack(() => {
      const switched = want !== wantSeen;
      wantSeen = want;
      const reconnected = connected && !wasConnected && wasConnectedEver;
      if (connected) wasConnectedEver = true;
      wasConnected = connected;
      const finished = finishedCount !== finishedSeen || (scanSeen !== undefined && scan !== scanSeen);
      finishedSeen = finishedCount;
      scanSeen = scan;
      const stale = data !== null && version !== data.version;
      if (!started || switched || reconnected || finished || stale) {
        started = true;
        load();
      }
    });
  });
  $effect(() => () => ctl?.abort());

  // Report a rescan this page asked for (the startup one stays quiet).
  $effect(() => {
    const r = live.staging.last_rescan;
    untrack(() => {
      if (!r || r.finished_at === rescanSeen) return;
      rescanSeen = r.finished_at;
      if (!rescanAsked) return;
      rescanAsked = false;
      toast(rescanSummary(r) + (r.errors_omitted ? ` (and ${plural(r.errors_omitted, 'more problem', 'more problems')} not listed)` : ''), r.skipped || r.errors?.length ? 'warn' : 'ok', 6000);
    });
  });

  // Folders a promote holds (queued or moving) can't be renamed, merged or
  // discarded (the server would answer 409), so they aren't selectable.
  const queue = $derived(live.promote);
  const held = $derived(promoteStates(queue));
  const folders = $derived(data?.folders ?? []);
  // Folders in the order the List view shows them (Shift-click ranges follow it).
  const sorted = $derived(sortFolders(folders, sortBy));
  const order = $derived(sorted.filter((f) => !held.has(f.id)).map((f) => String(f.id)));
  const totals = $derived({ files: folders.reduce((s, f) => s + f.files, 0), bytes: folders.reduce((s, f) => s + f.bytes, 0) });
  const showLast = $derived(!!queue?.last && queue.last.id !== dismissedJob && Date.now() - Date.parse(queue.last.finished_at) < RECENT_MS);
  const rescanProblems = $derived.by(() => {
    const r = live.staging.last_rescan;
    return r?.errors?.length && r.finished_at !== rescanProblemsSeen ? r : null;
  });
  const showQueue = $derived(!!queue && (queue.running || queue.queued.length > 0 || showLast));
  // A held folder leaves the selection as soon as its promote is queued.
  $effect(() => {
    const ids = order;
    untrack(() => (selected = prune(selected, ids)));
  });

  function toggle(key) {
    if (!order.includes(key)) return; // held by a promote
    selected = toggleKey(selected, key);
    anchor = key;
  }
  function clear() {
    selected = new Set();
    anchor = null;
  }
  function selectAll() {
    selected = new Set(order);
  }

  // Desktop: click opens, Ctrl/⌘-click toggles, Shift-click ranges; while
  // anything is selected a click toggles. Touch: tap opens, long-press
  // selects, then taps toggle (Decision 18).
  function onFolderClick(e, f) {
    if (e.target.closest('.check')) return; // the checkbox handles itself
    const key = String(f.id);
    const act = held.has(f.id) ? 'open' : clickAction({ selecting: selected.size > 0, shift: e.shiftKey, toggle: e.ctrlKey || e.metaKey });
    if (act === 'open') {
      if (selected.size && held.has(f.id)) return; // selecting: a held folder does nothing
      if (!e.target.closest('a')) navigate(`/staging/${f.id}`); // a click on the name is a link click already
      return;
    }
    e.preventDefault(); // keeps App's link handler from opening the folder
    selected = act === 'range' ? selectRange(selected, order, anchor, key) : toggleKey(selected, key);
    anchor = key;
  }
  const press = { onlong: (key) => { if (!selected.has(key)) toggle(key); } };

  function onkeydown(e) {
    if (view === 'photos' || dialogs?.isOpen() || isTextEntry(e.target)) return; // StagingPhotos has its own
    if (e.key === 'Escape' && selected.size) clear();
    else if ((e.ctrlKey || e.metaKey) && e.key === 'a' && folders.length) {
      e.preventDefault();
      selectAll();
    }
  }

  // The selection bar's Merge, Rename, Move to month, Cull and Promote act on
  // the selected folders; after a merge, the merged folder is the selection.
  // Move to month leaves out month folders and folders with no date, as the
  // folder menu does.
  const openSelected = (kind) => dialogs.open(kind, [...selected].map(Number));
  const monthable = $derived(folders.filter((f) => selected.has(String(f.id)) && !isMonthFolder(f.name) && folderDate(f)).map((f) => f.id));
  function done(kind, res) {
    if (kind === 'merge') {
      selected = new Set([String(res.folder.id)]);
      anchor = null;
    } else clear();
  }

  async function rescan() {
    rescanAsked = true;
    try {
      const res = await api('/api/staging/rescan', { method: 'POST' });
      if (!res.started) toast('A rescan is already running.', 'warn');
    } catch (err) {
      rescanAsked = false;
      toast(describeError(err), 'bad');
    }
  }
</script>

<svelte:window {onkeydown} />

<div class="row head">
  <h1>Staging</h1>
  <span class="spacer"></span>
  <button class="btn" onclick={rescan} disabled={live.staging.rescanning}>{live.staging.rescanning ? 'Rescanning…' : 'Rescan staging'}</button>
</div>
{#if error && data}
  <div class="note bad" role="alert">Couldn't refresh staging: {error}</div>
{/if}
{#if error && !data}
  <div class="note bad">Couldn't load staging: {error}</div>
{:else if !data}
  <p class="muted">Loading…</p>
{:else}
  <p class="sub">{plural(folders.length, 'folder', 'folders')} · {plural(totals.files, 'file', 'files')} · {formatBytes(totals.bytes)}</p>
  {#if showQueue}
    <PromoteProgress {queue} {showLast} {cancelling} oncancel={cancelPromote} ondismiss={(j) => (dismissedJob = j.id)} />
  {/if}
  {#if rescanProblems}
    <div class="note warn" role="status">
      <div class="row">
        <b>The last rescan had {plural(rescanProblems.errors.length + (rescanProblems.errors_omitted ?? 0), 'problem', 'problems')}:</b>
        <span class="spacer"></span>
        <button class="btn link" onclick={() => (rescanProblemsSeen = rescanProblems.finished_at)}>Dismiss</button>
      </div>
      <ul class="problems">
        {#each rescanProblems.errors as e}<li>{e}</li>{/each}
        {#if rescanProblems.errors_omitted}<li>and {formatCount(rescanProblems.errors_omitted)} more</li>{/if}
      </ul>
    </div>
  {/if}
  {#if data.stale}
    <div class="note warn">{plural(data.stale, 'folder has', 'folders have')} been in staging longer than {data.stale_after_days} days. Promote or cull {data.stale === 1 ? 'it' : 'them'}.</div>
  {/if}
  {#if data.untracked.length}
    <div class="note warn row">
      <span>Found {plural(data.untracked.length, 'folder', 'folders')} SD2NAS doesn't track yet: {data.untracked.join(', ')}.</span>
      <button class="btn" onclick={rescan} disabled={live.staging.rescanning}>Rescan to add {data.untracked.length === 1 ? 'it' : 'them'}</button>
    </div>
  {/if}
  {#if folders.length === 0}
    <div class="waiting">
      <h2>Staging is empty</h2>
      <p class="muted" style="margin:0">New imports appear here.</p>
    </div>
  {:else if view === 'photos'}
    {#if shownView === 'photos' && data.files}
      <StagingPhotos {folders} files={data.files} kind={shownKind} onkind={(k) => (kind = k)} {held} {queue} {cancelling} oncancel={cancelPromote}
        onfolder={(what, f) => dialogs.open(what, [f.id])} onreload={load} paused={!!dialogs?.isOpen()}>
        {#snippet switcher()}<ViewSwitch label="View" options={VIEWS} value={view} onchange={setView} />{/snippet}
      </StagingPhotos>
    {:else}
      <p class="muted">Loading…</p>
    {/if}
  {:else}
    {#if selected.size}
      <SelectionBar count={selected.size} total={folders.length} onclear={clear} onall={selectAll}>
        <button class="btn" disabled={selected.size < 2} onclick={() => openSelected('merge')}>Merge</button>
        <button class="btn" disabled={selected.size !== 1} onclick={() => openSelected('rename')}>Rename</button>
        <button class="btn" disabled={monthable.length === 0} title={monthable.length ? '' : 'Month folders and folders with no date stay as they are.'}
          onclick={() => dialogs.open('month', monthable)}>Move to month</button>
        <button class="btn danger" onclick={() => openSelected('discard')}>Cull</button>
        <button class="btn primary" onclick={() => openSelected('promote')}>Promote →</button>
      </SelectionBar>
    {:else}
      <div class="toolbar row">
        <ViewSwitch label="View" options={VIEWS} value={view} onchange={setView} />
        <select class="sortby" aria-label="Sort folders by" bind:value={sortBy}>
          {#each SORTS as o (o.value)}<option value={o.value}>{o.label}</option>{/each}
        </select>
        <span class="muted only-desktop">Select folders to merge, rename, move to month, cull or promote them.</span>
        <span class="muted only-phone">Long-press a folder to select it.</span>
        <span class="spacer"></span>
        <button class="btn link only-desktop" onclick={selectAll}>Select all</button>
      </div>
    {/if}

    {#snippet checkbox(f, hold)}
      <label class="check" title={hold ? 'Waiting for its promote' : 'Select'}>
        <input type="checkbox" checked={selected.has(String(f.id))} disabled={!!hold} onchange={() => toggle(String(f.id))} aria-label="Select {f.name}" />
      </label>
    {/snippet}
    {#snippet tags(f)}
      {#if f.counts.raw}<span class="tag">{f.counts.raw} RAW</span>{/if}
      {#if f.counts.jpg}<span class="tag">{f.counts.jpg} JPG</span>{/if}
      {#if f.counts.video}<span class="tag">{f.counts.video} video</span>{/if}
    {/snippet}
    {#snippet badges(f, hold)}
      {#if hold}<span class="pill live">{hold.state === 'moving' ? 'Promoting…' : 'Waiting to promote'}</span>{/if}
      {#if f.stale}<span class="pill warn" title="In staging for {f.age_days} days">{f.age_days} days</span>{/if}
      {#if f.warnings.length}<span class="pill warn" title={f.warnings.join('; ')}>⚠ {f.warnings.length === 1 ? 'Warning' : `${f.warnings.length} warnings`}</span>{/if}
      {#if f.in_archive}<span class="pill ok" title="{plural(f.in_archive, 'file is', 'files are')} already in the archive">{f.in_archive} in archive</span>{/if}
    {/snippet}
    {#snippet cancelBtn(hold)}
      {#if hold?.cancellable}
        <button class="btn" disabled={cancelling === hold.job} onclick={(e) => { e.stopPropagation(); cancelPromote(queue.queued.find((j) => j.id === hold.job)); }}>Cancel</button>
      {/if}
    {/snippet}

    <!-- The name link is the keyboard path; a click anywhere on a row is a mouse/touch shortcut. -->
    <div class="selectable" use:longPressSelect={press}>
      <div class="rows">
        {#each sorted as f (f.id)}
          {@const key = String(f.id)}
          {@const hold = held.get(f.id)}
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
          <div class="item" class:sel={selected.has(key)} class:held={!!hold} data-key={key} onclick={(e) => onFolderClick(e, f)}>
            {@render checkbox(f, hold)}
            <div class="main">
              <a class="name" href="/staging/{f.id}">{f.name}</a>
              <div class="muted small">{dateRange(f.dates)}</div>
            </div>
            <div class="meta small">
              <span class="muted">{folderLine(f)}</span>
              <span>{@render tags(f)}</span>
              <span class="muted">{f.age_days === 1 ? '1 day' : `${f.age_days} days`} old</span>
              {@render badges(f, hold)}
              {@render cancelBtn(hold)}
            </div>
          </div>
        {/each}
      </div>
    </div>
  {/if}
{/if}

<FolderDialogs bind:this={dialogs} {folders} onchanged={load} ondone={done} />


<style>
  .head { margin-bottom: 4px; }
  .head h1 { margin: 0; }
  .check { display: grid; place-items: center; width: var(--hit); height: var(--hit); flex: none; cursor: pointer; }
  .name { font-weight: 600; color: var(--text); text-decoration: none; overflow-wrap: anywhere; }
  .name:hover { color: var(--accent); text-decoration: underline; }
  .warn { color: var(--warn); }
  .sortby { width: auto; min-width: 0; max-width: 100%; }
  /* List view: one row per folder; the details wrap onto a second line on a phone. */
  .rows { display: flex; flex-direction: column; gap: 8px; }
  .item { display: grid; grid-template-columns: var(--hit) minmax(0, 1fr) minmax(0, 1.6fr); column-gap: 4px; align-items: center; min-height: var(--row-h);
    background: var(--panel); border: 1px solid var(--line); border-radius: var(--r); padding: 4px 12px 4px 2px; cursor: pointer; transition: border-color .1s; min-width: 0; }
  .item:hover { border-color: var(--hover-line); }
  .item.sel { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent); }
  .item.held { opacity: .75; }
  .item .main { min-width: 0; padding: 6px 0; }
  .meta { display: flex; flex-wrap: wrap; gap: 4px 10px; align-items: center; justify-content: flex-end; min-width: 0; }
  .problems { margin: 6px 0 0; padding-left: 18px; overflow-wrap: anywhere; }
  @media (max-width: 760px) {
    .item { grid-template-columns: var(--hit) minmax(0, 1fr); }
    .meta { grid-column: 2; justify-content: flex-start; padding: 0 0 8px; }
  }
</style>
