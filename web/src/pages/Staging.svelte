<script>
  import { untrack, tick } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { navigate } from '../lib/router.svelte.js';
  import { formatBytes, formatCount, dateRange } from '../lib/format.js';
  import { sortFolders, groupByMonth, folderLine, needsReload, loadPromoteQueue } from '../lib/views.js';
  import { loadPref, savePref, PATTERN_KEY, STAGING_VIEW_KEY } from '../lib/prefs.js';
  import { clickAction, toggleKey, selectRange, prune, isTextEntry } from '../lib/selection.js';
  import { splitName, folderName, folderDate, earliestDate, checkFolderName, checkTarget, promoteTarget, promoteStart, rememberPattern, DEFAULT_PATTERN } from '../lib/naming.js';
  import { findFolder, archiveMatch, folderDepth } from '../lib/picker.js';
  import { describeError, rescanSummary, plural, promoteStates, promoteToast } from '../lib/messages.js';
  import { longPressSelect } from '../lib/press.js';
  import { toast } from '../lib/toast.svelte.js';
  import Thumb from '../components/Thumb.svelte';
  import Dialog from '../components/Dialog.svelte';
  import SelectionBar from '../components/SelectionBar.svelte';
  import PromoteProgress from '../components/PromoteProgress.svelte';
  import ViewSwitch from '../components/ViewSwitch.svelte';
  import FolderPicker from '../components/FolderPicker.svelte';
  import StagingPhotos from '../components/StagingPhotos.svelte';

  const VIEWS = [{ value: 'cards', label: 'Cards' }, { value: 'list', label: 'List' }, { value: 'timeline', label: 'Timeline' }, { value: 'photos', label: 'Photos' }];
  const SORTS = [{ value: 'name', label: 'Name' }, { value: 'age', label: 'Oldest' }, { value: 'size', label: 'Largest' }, { value: 'files', label: 'Most files' }];
  const RECENT_MS = 10 * 60_000; // how long a finished promote stays on screen
  const PROMOTE_MODES = [{ value: 'separate', label: 'Separate folders' }, { value: 'one', label: 'One folder' }];

  let data = $state(null); // GET /api/staging, or /api/staging/files (the listing plus files) in the Photos view
  let error = $state('');
  let ctl = null; // the load in flight; a newer one aborts it
  let reloadedOnce = false; // F10: one extra load when a load returns a version other than the live one

  let view = $state(loadPref(STAGING_VIEW_KEY, VIEWS.map((v) => v.value), 'cards'));
  let sortBy = $state('name'); // the list view's order
  let kind = $state(''); // the Photos view's kind chip; '' = all
  function setView(v) {
    view = v;
    savePref(STAGING_VIEW_KEY, v);
  }

  let selected = $state(new Set()); // folder ids as strings (the Photos view selects files: StagingPhotos)
  let anchor = null; // the last clicked id, for Shift-click ranges

  let dialog = $state(''); // '' | 'rename' | 'merge' | 'discard' | 'promote'
  let headerId = $state(0); // the Photos view folder header the dialog was opened from; 0 = the selection
  let busy = $state(false);
  let dialogError = $state('');
  let nameRaw = $state(''); // the rename or merge dialog's whole folder name, as typed
  let renameInput = $state(null);
  let mergeInput = $state(null);
  let pattern = $state(DEFAULT_PATTERN);
  let promoteMode = $state('separate'); // several folders: 'separate' (the pattern) or 'one' (the picker)
  let targetRaw = $state(''); // the picker's archive folder, as typed
  let targetInput = $state(null);
  let archive = $state({}); // depth → GET /api/archive/folders' list, loaded once per promote dialog
  let archiveError = $state('');
  let archiveLoading = new Set();
  let dismissedJob = $state(0); // the last finished job the user dismissed
  let cancelling = $state(0); // the queued job being cancelled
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
  // have found staged files already in the archive. The Photos view loads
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
  // Folders in the order the current view shows them (Shift-click ranges follow it).
  const sorted = $derived(sortFolders(folders, sortBy));
  const months = $derived(groupByMonth(folders));
  const shown = $derived(view === 'list' ? sorted : view === 'timeline' ? months.flatMap((g) => g.folders) : folders);
  const order = $derived(shown.filter((f) => !held.has(f.id)).map((f) => String(f.id)));
  const chosen = $derived(headerId ? folders.filter((f) => f.id === headerId) : folders.filter((f) => selected.has(String(f.id))));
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
    if (view === 'photos' || dialog || isTextEntry(e.target)) return; // StagingPhotos has its own
    if (e.key === 'Escape' && selected.size) clear();
    else if ((e.ctrlKey || e.metaKey) && e.key === 'a' && folders.length) {
      e.preventDefault();
      selectAll();
    }
  }

  // openDialog(kind) acts on the selected folders; openDialog(kind, f) on
  // folder f alone (a Photos view folder header).
  function openDialog(kind, f = null) {
    headerId = f?.id ?? 0;
    dialogError = '';
    // Rename and merge edit one whole name: the date, then the title (or an
    // empty title after " - "), with the caret at the end to type it.
    const titleOf = (f) => (splitName(f.name).date ? splitName(f.name).title : f.name);
    const editable = (date, t) => (date ? `${date} - ${t}` : t);
    if (kind === 'rename') {
      nameRaw = editable(folderDate(chosen[0]), titleOf(chosen[0]));
    } else if (kind === 'merge') {
      nameRaw = editable(earliestDate(chosen), mergeSorted.map(titleOf).find(Boolean) ?? '');
    } else if (kind === 'promote') {
      promoteMode = 'separate';
      // Each promote starts from the chosen folders, never the last target.
      ({ pattern, target: targetRaw } = promoteStart(chosen, loadPref(PATTERN_KEY, null, null)));
      archive = {};
      archiveError = '';
      archiveLoading = new Set();
    }
    dialog = kind;
    if (kind === 'rename' || kind === 'merge' || (kind === 'promote' && chosen.length === 1)) {
      tick().then(() => {
        const el = kind === 'rename' ? renameInput : kind === 'merge' ? mergeInput : targetInput;
        const text = kind === 'promote' ? targetRaw : nameRaw;
        if (dialog !== kind || !el) return;
        el.focus();
        el.setSelectionRange(text.length, text.length);
      });
    }
  }
  function closeDialog() {
    if (!busy) dialog = '';
  }

  // run sends one action; on success the dialog closes, on failure it stays
  // open with the reason (409s name the busy folder).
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

  // The rename or merge dialog's name, cleaned and checked as the server does.
  const nameCheck = $derived(checkFolderName(nameRaw));

  // Rename
  const renaming = $derived(chosen.length === 1 ? chosen[0] : null);
  const canRename = $derived(!!renaming && !nameCheck.error && !!nameCheck.name && nameCheck.name !== renaming.name);
  function doRename() {
    const f = renaming;
    run(async () => {
      const res = await api(`/api/staging/${f.id}`, { method: 'PATCH', body: { name: nameCheck.name } });
      toast(`Renamed to “${res.folder.name}”`);
      clear();
    });
  }

  // Merge
  const mergeSorted = $derived([...chosen].sort((a, b) => (folderDate(a) || '9999').localeCompare(folderDate(b) || '9999') || a.id - b.id));
  const mergeFiles = $derived(chosen.reduce((s, f) => s + f.files, 0));
  function doMerge() {
    run(async () => {
      const res = await api('/api/staging/merge', { method: 'POST', body: { ids: chosen.map((f) => f.id), name: nameCheck.name } });
      toast(`Merged into “${res.folder.name}”`);
      selected = new Set([String(res.folder.id)]);
      anchor = null;
    });
  }

  // Discard (one request per folder; stops at the first failure)
  function doDiscard() {
    const list = [...chosen];
    run(async () => {
      let files = 0;
      let removed = 0;
      const kept = [];
      try {
        for (const f of list) {
          const res = await api(`/api/staging/${f.id}`, { method: 'DELETE' });
          files += res.culled;
          if (res.removed) removed++;
          else kept.push(`“${f.name}” (${res.kept.join(', ')})`);
        }
      } finally {
        if (removed || files) toast(`Discarded ${plural(removed, 'folder', 'folders')} (${plural(files, 'file', 'files')})`);
        if (kept.length) toast(`Kept ${kept.join('; ')}: SD2NAS doesn't track those files. Rescan, then discard again.`, 'warn', 9000);
      }
      clear();
    });
  }

  // Promote: one folder, or several as one, goes where the picker says;
  // several as separate folders go through the pattern.
  const targets = $derived(chosen.map((f) => ({ f, ...promoteTarget(f, pattern) })));
  const patternError = $derived(targets.find((t) => t.error)?.error ?? '');
  const undated = $derived(chosen.filter((f) => !splitName(f.name).title || !splitName(f.name).date));
  const promoteBytes = $derived(chosen.reduce((s, f) => s + f.bytes, 0));
  const picking = $derived(chosen.length === 1 || promoteMode === 'one');
  const target = $derived(checkTarget(targetRaw));
  const pickerFolders = $derived(archive[folderDepth(targetRaw)] ?? null);
  const targetHit = $derived(pickerFolders && target.name && !target.error ? findFolder(pickerFolders, target.name) : null);
  // Separate folders: how each target meets the archive (null while not
  // known). These names go to the server as they are and its check is
  // exact, so a case-only match would become a case twin (F14): say so.
  const existing = $derived(targets.map((t) => (!t.error && archive[folderDepth(t.path)] ? archiveMatch(archive[folderDepth(t.path)], t.path) : null)));
  const existingCount = $derived(existing.filter((m) => m?.kind === 'existing').length);
  const caseClashes = $derived(targets.flatMap((t, i) => (existing[i]?.kind === 'case' ? [{ t, folder: existing[i].folder }] : [])));
  const promoteLabel = $derived(queue?.running || queue?.queued.length ? 'Add to the queue'
    : picking && targetHit ? 'Promote into existing' : picking && chosen.length > 1 ? 'Promote as one folder' : 'Promote');
  const canPromote = $derived(picking ? !!target.name && !target.error : !patternError);

  // The picker's list, and the separate-folders pills, need the archive's
  // folders at each depth shown; each depth loads once per dialog.
  async function loadArchive(depth) {
    if (archive[depth] || archiveLoading.has(depth)) return;
    archiveLoading.add(depth);
    try {
      const res = await api(`/api/archive/folders?depth=${depth}`);
      archive = { ...archive, [depth]: res.folders };
    } catch (err) {
      archiveError = describeError(err); // not retried on every keystroke: the next dialog tries again
      return;
    }
    archiveLoading.delete(depth);
  }
  $effect(() => {
    if (dialog !== 'promote') return;
    const depths = picking ? [folderDepth(targetRaw)] : targets.filter((t) => !t.error).map((t) => folderDepth(t.path));
    untrack(() => new Set(depths).forEach(loadArchive));
  });

  function doPromote() {
    const p = pattern.trim() || DEFAULT_PATTERN;
    // A case-only match is the existing folder (SMB): send its real name.
    const body = picking ? { ids: chosen.map((f) => f.id), target: targetHit?.name ?? target.name } : { ids: chosen.map((f) => f.id), pattern: p };
    const remember = rememberPattern(!picking, p); // now: once the promote is queued, the selection can change
    run(async () => {
      const before = live.promote; // the queue as it was, to tell whether anything is ahead
      const res = await api('/api/staging/promote', { method: 'POST', body });
      if (remember) savePref(PATTERN_KEY, remember); // a failure only means the next promote starts from the default
      clear();
      toast(promoteToast(res.job, before));
      // Show the queue now; promote.progress events take over.
      await loadPromoteQueue(live, () => api('/api/staging/promote'));
    });
  }

  // Cancel a queued promote: its folders stay in staging and can be changed again.
  async function cancelPromote(job) {
    cancelling = job.id;
    try {
      const res = await api(`/api/staging/promote/${job.id}`, { method: 'DELETE' });
      toast(`Cancelled the promote of ${res.job.folders.map((f) => `“${f.name}”`).join(', ')}.`);
      await loadPromoteQueue(live, () => api('/api/staging/promote'));
    } catch (err) {
      toast(describeError(err), 'bad');
    } finally {
      cancelling = 0;
    }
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
    <div class="note warn">{plural(data.stale, 'folder has', 'folders have')} been in staging longer than {data.stale_after_days} days. Promote or discard {data.stale === 1 ? 'it' : 'them'}.</div>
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
        onfolder={(what, f) => openDialog(what, f)} onreload={load} paused={!!dialog}>
        {#snippet switcher()}<ViewSwitch label="View" options={VIEWS} value={view} onchange={setView} />{/snippet}
      </StagingPhotos>
    {:else}
      <p class="muted">Loading…</p>
    {/if}
  {:else}
    {#if selected.size}
      <SelectionBar count={selected.size} total={folders.length} onclear={clear} onall={selectAll}>
        <button class="btn" disabled={selected.size < 2} onclick={() => openDialog('merge')}>Merge</button>
        <button class="btn" disabled={selected.size !== 1} onclick={() => openDialog('rename')}>Rename</button>
        <button class="btn danger" onclick={() => openDialog('discard')}>Discard</button>
        <button class="btn primary" onclick={() => openDialog('promote')}>Promote →</button>
      </SelectionBar>
    {:else}
      <div class="toolbar row">
        <ViewSwitch label="View" options={VIEWS} value={view} onchange={setView} />
        {#if view === 'list'}
          <select class="sortby" aria-label="Sort folders by" bind:value={sortBy}>
            {#each SORTS as o (o.value)}<option value={o.value}>{o.label}</option>{/each}
          </select>
        {/if}
        <span class="muted only-desktop">Select folders to merge, rename, discard or promote them.</span>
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

    <!-- The name link is the keyboard path; a click anywhere on a card, row or entry is a mouse/touch shortcut. -->
    <div class="selectable" use:longPressSelect={press}>
      {#if view === 'cards'}
        <div class="folders">
          {#each folders as f (f.id)}
            {@const key = String(f.id)}
            {@const hold = held.get(f.id)}
            <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
            <div class="folder" class:sel={selected.has(key)} class:held={!!hold} data-key={key} onclick={(e) => onFolderClick(e, f)}>
              <div class="top">
                {@render checkbox(f, hold)}
                <div class="title">
                  <a class="name" href="/staging/{f.id}">{f.name}</a>
                  <div class="muted small">{dateRange(f.dates)}</div>
                </div>
                {#if f.stale}<span class="pill warn" title="In staging for {f.age_days} days">{f.age_days} days</span>{/if}
              </div>
              {#if hold}
                <div class="row small hold">
                  <span class="pill live">{hold.state === 'moving' ? 'Promoting…' : 'Waiting to promote'}</span>
                  {@render cancelBtn(hold)}
                </div>
              {/if}
              {#if f.samples.length}
                <div class="strip">
                  {#each f.samples as s (s.sha256)}<Thumb sha={s.sha256} kind={s.kind} />{/each}
                </div>
              {/if}
              <div class="row small">
                <span>{@render tags(f)}</span>
                <span class="spacer"></span>
                <span class="muted">{folderLine(f)}</span>
              </div>
              {#each f.warnings as w}<div class="warn small">⚠ {w}</div>{/each}
            </div>
          {/each}
        </div>
      {:else if view === 'list'}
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
      {:else}
        {#each months as g (g.key)}
          <section class="month">
            <h2>{g.label}</h2>
            <div class="tl">
              {#each g.folders as f (f.id)}
                {@const key = String(f.id)}
                {@const hold = held.get(f.id)}
                <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
                <div class="entry" class:sel={selected.has(key)} class:held={!!hold} data-key={key} onclick={(e) => onFolderClick(e, f)}>
                  <div class="top">
                    {@render checkbox(f, hold)}
                    <div class="title">
                      <div class="muted small mono">{dateRange(f.dates) || 'No date'}</div>
                      <a class="name" href="/staging/{f.id}">{f.name}</a>
                      <div class="muted small">{folderLine(f)}</div>
                    </div>
                  </div>
                  {#if f.samples.length}
                    <div class="strip">
                      {#each f.samples.slice(0, 5) as s (s.sha256)}<Thumb sha={s.sha256} kind={s.kind} />{/each}
                    </div>
                  {/if}
                  <div class="row small">
                    {@render badges(f, hold)}
                    {@render cancelBtn(hold)}
                  </div>
                </div>
              {/each}
            </div>
          </section>
        {/each}
      {/if}
    </div>
  {/if}
{/if}

<Dialog open={dialog === 'rename'} title="Rename folder" onclose={closeDialog} {busy}>
  {#if renaming}
    <label class="f" for="rename-name">Folder name</label>
    <input id="rename-name" type="text" bind:this={renameInput} bind:value={nameRaw} placeholder={folderName(folderDate(renaming), 'Yosemite')}
      onkeydown={(e) => e.key === 'Enter' && !busy && canRename && doRename()} />
    {#if nameCheck.error}<div class="field-error">{nameCheck.error}</div>{/if}
    <p class="muted small">Keep the date at the front so the archive stays sorted, e.g. <span class="mono">2007-11-10 - SMU Homecoming</span>.</p>
    {#if nameCheck.name && nameCheck.name !== nameRaw.trim()}<p class="small">New name: <span class="mono">{nameCheck.name}</span></p>{/if}
  {/if}
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={closeDialog} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doRename} disabled={busy || !canRename}>{busy ? 'Renaming…' : 'Rename'}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'merge'} title="Merge {chosen.length} folders" onclose={closeDialog} {busy}>
  <ul class="muted list">
    {#each mergeSorted as f (f.id)}<li>{f.name} <span class="small">({plural(f.files, 'file', 'files')})</span></li>{/each}
  </ul>
  <label class="f" for="merge-name">Folder name</label>
  <input id="merge-name" type="text" bind:this={mergeInput} bind:value={nameRaw} placeholder={folderName(earliestDate(chosen), 'Yosemite')}
    onkeydown={(e) => e.key === 'Enter' && !busy && !nameCheck.error && nameCheck.name && doMerge()} />
  {#if nameCheck.error}<div class="field-error">{nameCheck.error}</div>{/if}
  <p class="muted small">Starts with the earliest date so the archive stays sorted; change it if this set belongs to another day.</p>
  {#if nameCheck.name && nameCheck.name !== nameRaw.trim()}<p class="small">Merged folder: <span class="mono">{nameCheck.name}</span></p>{/if}
  <div class="note">{plural(mergeFiles, 'file ends', 'files end')} up in one folder, still sorted into <span class="mono">Capture/</span> and <span class="mono">Videos/</span>. Filenames keep their timestamps; if two names clash, the second gets a -1 suffix.</div>
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={closeDialog} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doMerge} disabled={busy || !!nameCheck.error || !nameCheck.name}>{busy ? 'Merging…' : 'Merge'}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'discard'} title="Discard {plural(chosen.length, 'folder', 'folders')}?" onclose={closeDialog} {busy} danger>
  <p class="muted">{plural(mergeFiles, 'file is', 'files are')} deleted from staging: {chosen.map((f) => f.name).join(', ')}.</p>
  <div class="note warn">These files stay in the ingest history and won't be re-imported from the card. To get them back, use “Re-import anyway” on that import's page.</div>
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={closeDialog} disabled={busy}>Cancel</button>
    <button class="btn bad" onclick={doDiscard} disabled={busy}>{busy ? 'Discarding…' : `Discard ${plural(mergeFiles, 'file', 'files')}`}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'promote'} title="Promote {plural(chosen.length, 'folder', 'folders')} to the archive" onclose={closeDialog} {busy}>
  {#if chosen.length > 1}
    <ul class="muted list small">
      {#each mergeSorted as f (f.id)}<li>{f.name} <span>({plural(f.files, 'file', 'files')})</span></li>{/each}
    </ul>
    <div class="modes"><ViewSwitch label="Where they go" options={PROMOTE_MODES} value={promoteMode} onchange={(v) => (promoteMode = v)} /></div>
  {/if}
  {#if picking}
    <label class="f" for="promote-target">Archive folder</label>
    <FolderPicker id="promote-target" bind:value={targetRaw} bind:input={targetInput} folders={pickerFolders} error={archiveError}
      onenter={() => !busy && canPromote && doPromote()} />
    <div class="status" aria-live="polite">
      {#if !target.name}
        <span class="field-error">Type a folder name.</span>
      {:else if target.error}
        <span class="field-error">{target.error}</span>
      {:else if targetHit}
        <span class="pill acc">Existing folder</span>
        <span>{targetHit.name === target.name ? `${plural(targetHit.files, 'file', 'files')} already there. Promoting merges into it.` : `Same as “${targetHit.name}”, ${plural(targetHit.files, 'file', 'files')}.`}</span>
      {:else if pickerFolders}
        <span class="pill">New folder</span><span class="mono">Archive/{target.name}/</span>
      {:else if archiveError}
        <span class="pill">Folder</span><span><span class="mono">Archive/{target.name}/</span>{' '}(couldn't check whether it exists)</span>
      {:else}
        <span>Checking the archive…</span>
      {/if}
    </div>
    {#if archiveError}<div class="note warn">Couldn't list the archive's folders, so this can't say whether the folder exists: {archiveError}</div>{/if}
    {#if chosen.length === 1}
      <div class="note">{targetHit
        ? `${plural(mergeFiles, 'file', 'files')} (${formatBytes(promoteBytes)}) merge into “${targetHit.name}” file by file. Files already there are skipped; a different file with the same name gets a -1 suffix.`
        : `${plural(mergeFiles, 'file', 'files')} (${formatBytes(promoteBytes)}) move into the archive. Within the photos share that is an instant rename.`}</div>
    {:else}
      <div class="note">{targetHit
        ? `${chosen.length} folders (${plural(mergeFiles, 'file', 'files')}, ${formatBytes(promoteBytes)}) merge into “${targetHit.name}” in the archive, file by file. Files already there are skipped; a different file with the same name gets a -1 suffix.`
        : `${chosen.length} folders (${plural(mergeFiles, 'file', 'files')}, ${formatBytes(promoteBytes)}) become one archive folder, sorted into Capture/ and Videos/ exactly as Merge would. Same-name files get a -1 suffix.`}</div>
    {/if}
  {:else}
    <label class="f" for="promote-pattern">Destination pattern</label>
    <input id="promote-pattern" type="text" bind:value={pattern} spellcheck="false" autocapitalize="off" />
    <p class="muted small" style="margin:4px 0 0">Tokens: <span class="mono">{'{year}'}</span> <span class="mono">{'{month}'}</span> <span class="mono">{'{name}'}</span></p>
    <div class="preview mono">
      {#each targets as t, i (t.f.id)}
        <div class="prow">
          <span>{t.error ? `${t.f.name}: ${t.error}` : `Archive/${t.path}/`}</span>
          {#if existing[i]?.kind === 'case'}
            <span class="pill warn" title="The archive has “{existing[i].folder.name}”: promoting makes a second folder whose name differs only in case">Case differs from “{existing[i].folder.name}”</span>
          {:else if existing[i]}
            <span class="pill" class:acc={existing[i].kind === 'existing'}>{existing[i].kind === 'existing' ? 'Existing' : 'New'}</span>
          {/if}
        </div>
      {/each}
    </div>
    {#if caseClashes.length}
      <div class="note warn">{caseClashes.map((c) => `“${c.t.path}”`).join(', ')} {caseClashes.length === 1 ? 'differs' : 'differ'} only in case from {caseClashes.map((c) => `“${c.folder.name}”`).join(', ')} in the archive, so promoting makes a second folder that Windows and macOS show under the same name. Rename to match first, or promote {caseClashes.length === 1 ? 'that folder' : 'those folders'} on {caseClashes.length === 1 ? 'its' : 'their'} own to pick the existing folder.</div>
    {/if}
    {#if undated.length}
      <div class="note warn">{plural(undated.length, 'folder has', 'folders have')} only a date or only a title for a name. Rename first if you want “date - title” in the archive.</div>
    {/if}
    <div class="note">{plural(mergeFiles, 'file', 'files')} ({formatBytes(promoteBytes)}) move into the archive{chosen.length > 1 ? ` as ${chosen.length} folders` : ''}.{existingCount
      ? ` ${existingCount === 1 ? '1 folder already exists there and is' : `${existingCount} folders already exist there and are`} merged file by file.`
      : ' Within the photos share that is an instant rename.'}</div>
  {/if}
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={closeDialog} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doPromote} disabled={busy || !canPromote}>{busy ? 'Queueing…' : promoteLabel}</button>
  {/snippet}
</Dialog>

<style>
  .head { margin-bottom: 4px; }
  .head h1 { margin: 0; }
  .folders { display: grid; grid-template-columns: repeat(auto-fill, minmax(300px, 1fr)); gap: 14px; }
  .folder { display: flex; flex-direction: column; gap: 4px; background: var(--panel); border: 1px solid var(--line); border-radius: var(--r);
    padding: 8px 12px 12px; color: var(--text); min-width: 0; cursor: pointer; transition: border-color .1s; }
  .folder:hover { border-color: var(--hover-line); }
  .folder.sel { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent); }
  .folder.held { opacity: .75; }
  .hold { margin: 2px 0 4px; }
  .top { display: flex; gap: 4px; align-items: flex-start; }
  .check { display: grid; place-items: center; width: var(--hit); height: var(--hit); margin: -2px 0 0 -10px; flex: none; cursor: pointer; }
  .title { flex: 1; min-width: 0; padding-top: 10px; }
  .name { font-weight: 600; color: var(--text); text-decoration: none; overflow-wrap: anywhere; }
  .name:hover { color: var(--accent); text-decoration: underline; }
  .top .pill { margin-top: 12px; }
  .strip { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); gap: 4px; margin: 6px 0; }
  .warn { color: var(--warn); }
  .sortby { width: auto; min-width: 0; max-width: 100%; }
  /* List view: one row per folder; the details wrap onto a second line on a phone. */
  .rows { display: flex; flex-direction: column; gap: 8px; }
  .item { display: grid; grid-template-columns: var(--hit) minmax(0, 1fr) minmax(0, 1.6fr); column-gap: 4px; align-items: center; min-height: var(--row-h);
    background: var(--panel); border: 1px solid var(--line); border-radius: var(--r); padding: 4px 12px 4px 2px; cursor: pointer; transition: border-color .1s; min-width: 0; }
  .item:hover { border-color: var(--hover-line); }
  .item.sel { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent); }
  .item.held, .entry.held { opacity: .75; }
  .item .check { margin: 0; }
  .item .main { min-width: 0; padding: 6px 0; }
  .meta { display: flex; flex-wrap: wrap; gap: 4px 10px; align-items: center; justify-content: flex-end; min-width: 0; }
  /* Timeline view: a vertical rule per month with one entry per folder. */
  .month h2 { font-size: 15px; margin: 18px 0 8px; color: var(--muted); font-weight: 600; }
  .tl { border-left: 2px solid var(--line); margin-left: 8px; padding-left: 16px; display: flex; flex-direction: column; gap: 10px; min-width: 0; }
  .entry { position: relative; display: flex; flex-direction: column; gap: 4px; min-width: 0; min-height: var(--row-h); background: var(--panel); border: 1px solid var(--line);
    border-radius: var(--r); padding: 4px 12px 10px; cursor: pointer; transition: border-color .1s; }
  .entry::before { content: ''; position: absolute; left: -24px; top: 22px; width: 10px; height: 10px; border-radius: 50%; background: var(--accent); border: 2px solid var(--bg); box-sizing: content-box; }
  .entry:hover { border-color: var(--hover-line); }
  .entry.sel { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent); }
  .entry .title { padding-top: 4px; }
  .entry .strip { max-width: 380px; margin: 4px 0 4px 38px; }
  .entry > .row { margin-left: 38px; }
  .list { margin: 0; padding-left: 18px; }
  .modes { margin-top: 10px; }
  .status { display: flex; align-items: baseline; gap: 8px; margin-top: 6px; font-size: 12px; color: var(--muted); min-height: 18px; }
  .status .pill { flex: none; }
  .status .field-error { margin: 0; }
  .prow { display: flex; align-items: center; justify-content: space-between; gap: 10px; min-height: 22px; }
  .prow .pill { font-family: system-ui, sans-serif; }
  .problems { margin: 6px 0 0; padding-left: 18px; overflow-wrap: anywhere; }
  @media (max-width: 760px) {
    .folders { grid-template-columns: minmax(0, 1fr); }
    .item { grid-template-columns: var(--hit) minmax(0, 1fr); }
    .meta { grid-column: 2; justify-content: flex-start; padding: 0 0 8px; }
    .entry .strip { margin-left: 0; }
    .entry > .row { margin-left: 0; }
  }
</style>
