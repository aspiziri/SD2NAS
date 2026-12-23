<script>
  import { onMount, untrack } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { navigate } from '../lib/router.svelte.js';
  import { isId } from '../lib/paths.js';
  import { formatBytes, dateRange, kindChips, extLabel, formatCapture } from '../lib/format.js';
  import { needsReload } from '../lib/views.js';
  import { loadPref, savePref, FOLDER_VIEW_KEY } from '../lib/prefs.js';
  import { clickAction, toggleKey, selectRange, dragSelection, prune } from '../lib/selection.js';
  import { plural, promoteStates } from '../lib/messages.js';
  import { MAX_SHIFT_FILES } from '../lib/shift.js';
  import { longPressSelect } from '../lib/press.js';
  import { cancel, cancelPromote } from '../lib/cancel.svelte.js';
  import Thumb from '../components/Thumb.svelte';
  import FileTile from '../components/FileTile.svelte';
  import FileActions from '../components/FileActions.svelte';
  import FolderMenu from '../components/FolderMenu.svelte';
  import FolderDialogs from '../components/FolderDialogs.svelte';
  import Lightbox from '../components/Lightbox.svelte';
  import SelectionBar from '../components/SelectionBar.svelte';
  import ViewSwitch from '../components/ViewSwitch.svelte';

  let { id } = $props();
  let kind = $state(''); // the chip asked for; '' = all
  let data = $state(null);
  let shownKind = $state(''); // the kind `data` was loaded for
  let error = $state('');
  let gone = $state(false); // the folder no longer exists (merged, promoted, discarded)
  let open = $state(-1); // index into data.files shown full screen; -1 = none
  let ctl = null;
  let reloadedOnce = false; // F10: one extra load when a load returns a version other than the live one

  const VIEWS = [{ value: 'grid', label: 'Grid' }, { value: 'list', label: 'List' }];
  let view = $state(loadPref(FOLDER_VIEW_KEY, VIEWS.map((v) => v.value), 'grid'));
  function setView(v) {
    view = v;
    savePref(FOLDER_VIEW_KEY, v);
  }

  let selected = $state(new Set()); // file hashes
  let anchor = null;
  let drag = null; // { base, anchor, adding } while a finger drag-selects

  let actions = $state(null); // FileActions: Move to…, Move to month, Shift times…, Cull
  let dialogs = $state(null); // FolderDialogs: this folder's Rename, Move to…, Move to month, Cull, Promote
  let menu = $state(false); // the title row's ⋯ menu is open
  let leaving = false; // this folder is gone (culled, moved, promoted): don't reload it

  async function load(k) {
    if (!isId(id)) {
      error = 'There is no such staging folder.';
      return;
    }
    ctl?.abort();
    const mine = (ctl = new AbortController());
    try {
      const res = await api(`/api/staging/${id}/files` + (k ? `?kind=${k}` : ''), { signal: mine.signal });
      if (mine.signal.aborted) return;
      const sha = open >= 0 ? data?.files[open]?.sha256 : null;
      data = res;
      shownKind = k;
      error = '';
      selected = prune(selected, res.files.map((f) => f.sha256));
      if (open >= 0) {
        const j = res.files.findIndex((x) => x.sha256 === sha);
        if (j >= 0) open = j;
        else hide();
      }
      // The event that announced this version may have arrived while the
      // request ran: if the stream is ahead of what we got, load once more.
      if (needsReload(res.version, live.staging.version, live.connected)) {
        if (!reloadedOnce) {
          reloadedOnce = true;
          load(k);
        }
      } else reloadedOnce = false;
    } catch (err) {
      if (err.name === 'AbortError' || mine.signal.aborted) return;
      if (err.status === 404) {
        gone = true;
        data = null;
      }
      error = err.message;
    }
  }

  // M3's triggers, plus staging.changed with a version other than the one
  // on screen (another tab or device changed this folder).
  let started = false;
  let lastKind = '';
  let wasConnected = false;
  let wasConnectedEver = false;
  let finishedSeen = 0;
  let scanSeen; // finished_at of the last archive scan; a new one may mark files as in the archive
  $effect(() => {
    const k = kind;
    const connected = live.connected;
    const finishedCount = live.finishedCount;
    const version = live.staging.version;
    const scan = live.indexer.last?.finished_at ?? null;
    untrack(() => {
      const reconnected = connected && !wasConnected && wasConnectedEver;
      if (connected) wasConnectedEver = true;
      wasConnected = connected;
      const finished = finishedCount !== finishedSeen || (scanSeen !== undefined && scan !== scanSeen);
      finishedSeen = finishedCount;
      scanSeen = scan;
      const changed = k !== lastKind;
      lastKind = k;
      const stale = data !== null && version !== data.version;
      if (!gone && (!started || changed || reconnected || finished || stale)) {
        started = true;
        load(k);
      }
    });
  });
  $effect(() => () => ctl?.abort());

  onMount(() => {
    if (history.state?.lightbox) history.back();
  });

  function show(i) {
    if (open >= 0) return;
    open = i;
    history.pushState({ lightbox: true }, '');
  }
  function hide() {
    if (history.state?.lightbox) history.back();
    else open = -1;
  }
  function onpopstate() {
    if (!history.state?.lightbox) open = -1;
  }

  const files = $derived(data?.files ?? []);
  const order = $derived(files.map((f) => f.sha256));
  const selecting = $derived(selected.size > 0);
  const inArchive = $derived(files.filter((f) => f.in_archive).map((f) => f.sha256));

  function toggle(key) {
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
  function selectInArchive() {
    selected = new Set(inArchive);
    anchor = null;
  }

  function onTileClick(e, i) {
    const key = files[i].sha256;
    const act = clickAction({ selecting, shift: e.shiftKey, toggle: e.ctrlKey || e.metaKey });
    if (act === 'open') return show(i);
    selected = act === 'range' ? selectRange(selected, order, anchor, key) : toggleKey(selected, key);
    anchor = key;
  }

  // Touch: long-press selects (or unselects) a tile; keep the finger down
  // and drag to do the same to every tile between it and the finger.
  const press = {
    onlong(key) {
      const adding = !selected.has(key);
      drag = { base: new Set(selected), anchor: key, adding };
      selected = dragSelection(drag.base, order, key, key, adding);
    },
    ondrag(key) {
      if (drag) selected = dragSelection(drag.base, order, drag.anchor, key, drag.adding);
    },
    ondragend() {
      if (drag) anchor = drag.anchor;
      drag = null;
    },
  };

  function onkeydown(e) {
    if (e.key === 'Escape' && menu) {
      menu = false;
      return;
    }
    if (actions?.isOpen() || dialogs?.isOpen() || open >= 0 || e.target.closest?.('input, textarea, select')) return;
    if (e.key === 'Escape' && selecting) clear();
    else if ((e.ctrlKey || e.metaKey) && e.key === 'a' && files.length) {
      e.preventDefault();
      selectAll();
    }
  }

  // FileActions takes files with the folder they are in.
  const withFolder = (list) => list.map((x) => ({ ...x, folder_id: data.folder.id }));
  const picked = () => withFolder(files.filter((x) => selected.has(x.sha256)));

  // After a change: leave when this folder is gone, else show what's left.
  // id, not data: a refetch may clear data while the request runs (pre-flight D13).
  function done(removed, dests = []) {
    clear();
    if (removed.includes(Number(id))) leave(dests);
    else load(shownKind);
  }
  // leave goes where this folder's files went when that is one folder
  // (Move to, Move to month), else back to Staging.
  function leave(dests) {
    leaving = true;
    navigate(dests.length === 1 ? `/staging/${dests[0]}` : '/staging', { replace: true });
  }

  // The title row acts on this folder itself (MYPR-476), as a Photos view
  // folder header does; the selection bar acts on the selected files.
  // A promote holds the folder (the server would answer 409), so while one
  // waits or runs the row says so instead, with Cancel while it's queued.
  const hold = $derived(data ? promoteStates(live.promote).get(data.folder.id) : null);
  function folderAction(what) {
    if (what === 'shift') actions.shift(withFolder(files), data.folder);
    else dialogs.open(what, [data.folder.id]);
  }
  // Culled, moved, or queued to promote: this folder is going. A move goes
  // to where its files are now; the others go to Staging, which shows a
  // promote's progress.
  function folderDone(kind, res) {
    if (kind === 'move') leave([res.folder.id]);
    else if (kind === 'month' && res.removed.includes(Number(id))) leave(res.folders.map((f) => f.id));
    else if ((kind === 'discard' && res.removed.includes(Number(id))) || kind === 'promote') leave([]);
  }
  function onwindowclick(e) {
    if (menu && !e.target.closest?.('.more')) menu = false;
  }

  const TOO_MANY = "Folders over 20,000 files can't be shifted whole; select fewer files.";
</script>

<svelte:window {onpopstate} {onkeydown} onclick={onwindowclick} />

<header class="pagehead">
  <nav class="crumbs" aria-label="Breadcrumb"><a href="/staging">Staging</a></nav>
  {#if data && !gone}
    {@const f = data.folder}
    <div class="titlerow" class:open={menu}>
      <h1>{f.name}</h1>
      <div class="acts">
        {#if hold}
          <span class="pill live">{hold.state === 'moving' ? 'Promoting…' : 'Waiting to promote'}</span>
          {#if hold.cancellable}
            <button class="btn" disabled={cancel.job === hold.job} onclick={() => cancelPromote(live.promote.queued.find((j) => j.id === hold.job))}>Cancel</button>
          {/if}
        {:else}
          <FolderMenu folder={f} open={menu} onmenu={(on) => (menu = on)} onaction={folderAction} />
        {/if}
      </div>
    </div>
    <p class="sub">{dateRange(f.dates)} · {plural(f.files, 'file', 'files')} · {formatBytes(f.bytes)}</p>
  {/if}
</header>

{#if gone}
  <div class="note warn">This folder no longer exists: it was merged, moved, promoted or culled. <a href="/staging">Back to staging</a></div>
{:else if error && !data}
  <div class="note bad">{error}</div>
{:else if !data}
  <p class="muted">Loading…</p>
{:else}
  {@const f = data.folder}
  {#if f.files > MAX_SHIFT_FILES}<p class="muted small">{TOO_MANY}</p>{/if}
  {#if error}
    <div class="note bad" role="alert">Couldn't refresh this folder: {error}</div>
  {/if}
  {#each f.warnings as w}<div class="note warn">{w}</div>{/each}
  {#if selecting}
    <SelectionBar count={selected.size} total={files.length} onclear={clear} onall={selectAll}>
      <button class="btn" onclick={() => actions.move(picked())}>Move to…</button>
      <button class="btn" onclick={() => actions.month(picked())}>Move to month</button>
      <button class="btn" onclick={() => actions.shift(picked())}>Shift times…</button>
      <button class="btn danger" onclick={() => actions.cull(picked())}>Cull</button>
    </SelectionBar>
  {/if}
  <div class="toolbar row" class:hidden-phone={selecting}>
    <div class="chips">
      {#each kindChips(f.counts) as c (c.kind)}
        <button class="chip" class:on={shownKind === c.kind} onclick={() => (kind = c.kind)}>{c.label} <span class="n">{c.count}</span></button>
      {/each}
    </div>
    <ViewSwitch label="View" options={VIEWS} value={view} onchange={setView} />
    <span class="spacer"></span>
    {#if inArchive.length && !selecting}
      <button class="btn link" onclick={selectInArchive}>Select {inArchive.length} in archive</button>
    {:else if !selecting}
      <span class="muted small only-desktop">Ctrl-click or tick files to select them</span>
      <span class="muted small only-phone">Long-press to select; drag to select more</span>
    {/if}
  </div>
  {#if files.length === 0}
    <p class="muted">No files here.</p>
  {:else}
    {#if view === 'list'}
      <div class="card flush rows selectable" class:selecting use:longPressSelect={press}>
        {#each files as file, i (file.sha256)}
          {@const on = selected.has(file.sha256)}
          <div class="lrow" class:sel={on} data-key={file.sha256}>
            <button class="lpick" onclick={() => toggle(file.sha256)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {file.name}">
              <span class="box" class:on>✓</span>
            </button>
            <button class="lbody" onclick={(e) => onTileClick(e, i)} aria-label={selecting ? `${on ? 'Unselect' : 'Select'} ${file.name}` : `Show ${file.name}`}>
              <span class="lthumb"><Thumb sha={file.sha256} kind={file.kind} label={extLabel(file)} /></span>
              <span class="linfo">
                <span class="lname">{#if file.clock_warnings?.length}<span class="warn" title={file.clock_warnings.join('; ')}>⚠{' '}</span>{/if}{file.name}</span>
                <span class="lmeta small muted">
                  {#if file.capture_time}<span>{formatCapture(file.capture_time)}</span>{/if}
                  <span>{file.kind === 'raw' ? 'RAW' : file.kind === 'video' ? 'Video' : 'JPG'}</span>
                  <span>{formatBytes(file.size)}</span>
                  {#if file.clock_warnings?.length}<span class="warn">Check the clock</span>{/if}
                  {#if file.in_archive}<span class="pill ok" title="Already in the archive: {file.in_archive}">In archive</span>{/if}
                </span>
              </span>
            </button>
          </div>
        {/each}
      </div>
    {:else}
    <div class="tiles selectable" use:longPressSelect={press}>
      {#each files as file, i (file.sha256)}
        <FileTile {file} selected={selected.has(file.sha256)} {selecting} onclick={(e) => onTileClick(e, i)} ontoggle={() => toggle(file.sha256)} />
      {/each}
    </div>
    {/if}
  {/if}
  {#if open >= 0 && open < files.length}
    <Lightbox files={data.files} bind:index={open} onclose={hide} />
  {/if}

  <FileActions bind:this={actions} folders={[f]} ondone={done} onfailed={() => load(shownKind)} />
  <FolderDialogs bind:this={dialogs} folders={[f]} ondone={folderDone} onchanged={() => !leaving && load(shownKind)} />
{/if}

<style>
  .warn { color: var(--warn); }
  /* The name, then the folder's own actions; the name wraps, the buttons don't. */
  .titlerow { position: relative; }
  .titlerow.open { z-index: 7; } /* its menu over the sticky toolbar or selection bar */
  /* List view: one card, a row per file (Tidy 2.5): tick, 84 px thumbnail, then the name and details. */
  .rows { display: flex; flex-direction: column; }
  .lrow { display: flex; align-items: center; min-height: var(--row-h); min-width: 0; border-top: 1px solid var(--line-soft); }
  .lrow:first-child { border-top: 0; }
  .lrow:hover { background: var(--hover); }
  .lrow.sel { background: var(--selected); }
  .lpick { flex: none; width: var(--hit); align-self: stretch; min-height: var(--row-h); padding: 0; border: 0; background: none; cursor: pointer; display: grid; place-items: center; }
  .box { width: 22px; height: 22px; border-radius: 50%; display: grid; place-items: center; font-size: 12px; font-weight: 700; border: 1.5px solid var(--box-line); color: transparent; }
  .box.on { background: var(--accent); border-color: var(--accent); color: var(--on-accent); }
  .lbody { flex: 1; min-width: 0; display: flex; align-items: center; gap: 12px; background: none; border: 0; padding: 6px 12px 6px 0; color: inherit; font: inherit; text-align: left; cursor: pointer; min-height: var(--row-h); }
  .lbody:hover .lname { color: var(--accent); }
  .lthumb { flex: none; width: 84px; padding: 0; }
  .linfo { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; padding: 4px 0; }
  .lname { overflow-wrap: anywhere; }
  .lmeta { display: flex; flex-wrap: wrap; gap: 0 10px; align-items: center; }
  .rows.selecting .lbody { cursor: pointer; }
  @media (max-width: 760px) {
    .hidden-phone { display: none; }
    .lthumb { width: 64px; }
  }
</style>
