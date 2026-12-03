<script>
  // Staging's Photos view: the timeline with every file of every folder, to
  // triage photos without going in and out of folders (MYPR-474). A selection
  // holds files only, so the selection bar has the file actions (FileActions);
  // what acts on a folder itself sits in its header: Rename, Promote →, and
  // ⋯ (Shift all times…, Discard folder, Open folder). Promoting several
  // folders at once stays in Cards, List and Timeline.
  import { onMount, untrack } from 'svelte';
  import { formatBytes, dateRange, kindChips } from '../lib/format.js';
  import { photoSections } from '../lib/views.js';
  import { clickAction, toggleKey, selectRange, dragSelection, prune, pickState, toggleAll, isTextEntry } from '../lib/selection.js';
  import { plural } from '../lib/messages.js';
  import { MAX_SHIFT_FILES } from '../lib/shift.js';
  import { longPressSelect } from '../lib/press.js';
  import FileTile from './FileTile.svelte';
  import FileActions from './FileActions.svelte';
  import Lightbox from './Lightbox.svelte';
  import SelectionBar from './SelectionBar.svelte';

  // folders, files: GET /api/staging/files. kind: the chip files were loaded
  // for ('' = all). held: promoteStates. paused: a Staging dialog is open.
  let { folders, files, kind, onkind, held, queue, cancelling, oncancel, onfolder, onreload, paused = false, switcher } = $props();

  const sections = $derived(photoSections(folders, files, kind !== ''));
  // Every file in the order shown: what the lightbox steps through and
  // Shift-click and drag ranges follow, across folders.
  const shown = $derived(sections.flatMap((g) => g.folders.flatMap((x) => x.files)));
  const index = $derived(new Map(shown.map((x, i) => [x.sha256, i])));
  // Files of a folder a promote holds can't be selected (the server would answer 409).
  const order = $derived(shown.filter((x) => !held.has(x.folder_id)).map((x) => x.sha256));
  const byName = $derived(new Map(folders.map((f) => [f.id, f.name])));
  const counts = $derived(folders.reduce((c, f) => ({ jpg: c.jpg + f.counts.jpg, raw: c.raw + f.counts.raw, video: c.video + f.counts.video }), { jpg: 0, raw: 0, video: 0 }));
  const inArchive = $derived(shown.filter((x) => x.in_archive && !held.has(x.folder_id)).map((x) => x.sha256));

  let selected = $state(new Set()); // file hashes
  let anchor = null;
  let drag = null; // { base, anchor, adding } while a finger drag-selects
  let actions = $state(null); // FileActions
  let open = $state(-1); // index into shown in the lightbox; -1 = none
  let menu = $state(0); // the folder whose ⋯ menu is open; 0 = none

  const selecting = $derived(selected.size > 0);
  const selFolders = $derived(new Set(shown.filter((x) => selected.has(x.sha256)).map((x) => x.folder_id)).size);

  // A reload drops files that are gone, and files a promote now holds.
  $effect(() => {
    const keys = order;
    untrack(() => (selected = prune(selected, keys)));
  });
  // The lightbox keeps the photo it shows, not its place: a reload that
  // removes an earlier file would otherwise show the next one instead,
  // unannounced. Find it again by hash, as the Folder page does; close the
  // lightbox when it's gone.
  let before = []; // shown as the lightbox last saw it
  $effect(() => {
    const list = shown;
    untrack(() => {
      if (open >= 0) {
        const sha = before[open]?.sha256;
        const j = list.findIndex((x) => x.sha256 === sha);
        if (j >= 0) open = j;
        else hide();
      }
      before = list;
    });
  });

  function clear() {
    selected = new Set();
    anchor = null;
  }
  function selectAll() {
    selected = new Set(order);
  }
  function toggle(key) {
    selected = toggleKey(selected, key);
    anchor = key;
  }
  // A checkbox's "some" state is a DOM property only.
  function indeterminate(node, on) {
    node.indeterminate = on;
    return { update: (v) => (node.indeterminate = v) };
  }
  function toggleFolder(keys) {
    selected = toggleAll(selected, keys);
    anchor = null;
  }

  // Desktop: click opens, Ctrl/⌘-click toggles, Shift-click ranges; while
  // anything is selected a click toggles. Touch: tap opens, long-press
  // selects, then taps toggle (Decision 18). A held folder's files only open.
  function onTileClick(e, x) {
    const act = held.has(x.folder_id) ? 'open' : clickAction({ selecting, shift: e.shiftKey, toggle: e.ctrlKey || e.metaKey });
    if (act === 'open') {
      if (!selecting) show(index.get(x.sha256));
      return;
    }
    selected = act === 'range' ? selectRange(selected, order, anchor, x.sha256) : toggleKey(selected, x.sha256);
    anchor = x.sha256;
  }

  const press = {
    onlong(key) {
      if (!order.includes(key)) return;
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

  // The lightbox, as on the Folder page: Back closes it.
  onMount(() => {
    if (history.state?.lightbox) history.back();
  });
  function show(i) {
    if (open >= 0 || i === undefined) return;
    open = i;
    history.pushState({ lightbox: true }, '');
  }
  function hide() {
    open = -1; // at once: never a frame of another photo while Back runs
    if (history.state?.lightbox) history.back();
  }
  function onpopstate() {
    if (!history.state?.lightbox) open = -1;
  }

  function onkeydown(e) {
    if (e.key === 'Escape' && menu) {
      menu = 0;
      return;
    }
    if (paused || actions?.isOpen() || open >= 0 || isTextEntry(e.target)) return;
    if (e.key === 'Escape' && selecting) clear();
    else if ((e.ctrlKey || e.metaKey) && e.key === 'a' && order.length) {
      e.preventDefault();
      selectAll();
    }
  }
  function onwindowclick(e) {
    if (menu && !e.target.closest?.('.more')) menu = 0;
  }

  const picked = () => shown.filter((x) => selected.has(x.sha256));
  function done() {
    clear();
    onreload();
  }
  // A Shift that stopped partway: its shifted files leave the selection, so
  // pressing Shift times… again only shifts the rest.
  function failed(shifted) {
    if (shifted.length) {
      const gone = new Set(shifted);
      selected = new Set([...selected].filter((k) => !gone.has(k)));
      anchor = null;
    }
    onreload();
  }
  function folderAction(what, f) {
    menu = 0;
    if (what === 'shift') actions.shift(shown.filter((x) => x.folder_id === f.id), f);
    else onfolder(what, f);
  }

  // The folder headers stick under the toolbar (or the selection bar), whose
  // height changes as it wraps: measure it. On a phone the selection bar sits
  // at the bottom, so nothing is above the headers but the page.
  let stick = $state(0);
  function measure(node) {
    const ro = new ResizeObserver(() => {
      const bar = node.firstElementChild;
      stick = bar && getComputedStyle(bar).position === 'sticky' ? bar.offsetHeight : 0;
    });
    const watch = () => {
      ro.disconnect();
      if (node.firstElementChild) ro.observe(node.firstElementChild);
    };
    const mo = new MutationObserver(watch);
    mo.observe(node, { childList: true });
    watch();
    return { destroy: () => (ro.disconnect(), mo.disconnect()) };
  }
</script>

<svelte:window {onpopstate} {onkeydown} onclick={onwindowclick} />

<div class="bars" use:measure>
  {#if selecting}
    <SelectionBar count={selected.size} total={order.length} note={plural(selFolders, 'folder', 'folders')} onclear={clear} onall={selectAll}>
      <button class="btn" onclick={() => actions.move(picked())}>Move to…</button>
      <button class="btn" onclick={() => actions.shift(picked())}>Shift times…</button>
      <button class="btn danger" onclick={() => actions.cull(picked())}>Cull</button>
    </SelectionBar>
  {:else}
    <div class="toolbar row">
      {@render switcher()}
      <div class="chips">
        {#each kindChips(counts) as c (c.kind)}
          <button class="chip" class:on={kind === c.kind} onclick={() => onkind(c.kind)}>{c.label} {c.count}</button>
        {/each}
      </div>
      <span class="spacer"></span>
      <span class="muted small only-desktop">Ctrl-click or tick files to select them</span>
      <span class="muted small only-phone">Long-press to select; drag to select more</span>
      {#if inArchive.length}<button class="btn" onclick={() => (selected = new Set(inArchive))}>Select {inArchive.length} in archive</button>{/if}
    </div>
  {/if}
</div>

{#if sections.length === 0}
  <p class="muted">No {kindChips(counts).find((c) => c.kind === kind)?.label ?? ''} files in staging.</p>
{/if}
<div class="photos selectable" style="--stick: {stick}px" use:longPressSelect={press}>
  {#each sections as g (g.key)}
    <section class="month">
      <h2>{g.label}</h2>
      <div class="tl">
        {#each g.folders as { folder: f, files: ff } (f.id)}
          {@const hold = held.get(f.id)}
          {@const keys = hold ? [] : ff.map((x) => x.sha256)}
          {@const pick = pickState(selected, keys)}
          <div class="pf" class:held={!!hold}>
            <div class="head" class:all={pick.state === 'all'} class:open={menu === f.id}>
              <label class="check" title={hold ? 'Waiting for its promote' : `Select every file of ${f.name}`}>
                <input type="checkbox" checked={pick.state === 'all'} use:indeterminate={pick.state === 'some'} disabled={!!hold || keys.length === 0}
                  onchange={() => toggleFolder(keys)} aria-label="Select every file of {f.name}" />
              </label>
              <div class="title">
                <a class="name" href="/staging/{f.id}">{f.name}</a>
                <div class="line small">
                  <span class="muted">{[dateRange(f.dates), plural(f.files, 'file', 'files'), formatBytes(f.bytes)].filter(Boolean).join(' · ')}</span>
                  {#if hold}<span class="pill live">{hold.state === 'moving' ? 'Promoting…' : 'Waiting to promote'}</span>{/if}
                  {#if f.stale}<span class="pill warn" title="In staging for {f.age_days} days">{f.age_days} days</span>{/if}
                  {#if f.warnings.length}<span class="pill warn" title={f.warnings.join('; ')}>⚠ {f.warnings.length === 1 ? 'Warning' : `${f.warnings.length} warnings`}</span>{/if}
                  {#if f.in_archive}<span class="pill ok" title="{plural(f.in_archive, 'file is', 'files are')} already in the archive">{f.in_archive} in archive</span>{/if}
                </div>
              </div>
              {#if pick.state !== 'none'}<span class="muted small count">{pick.state === 'all' ? `all ${pick.n}` : `${pick.n} of ${keys.length}`}</span>{/if}
              {#if hold}
                {#if hold.cancellable}
                  <button class="btn" disabled={cancelling === hold.job} onclick={() => oncancel(queue.queued.find((j) => j.id === hold.job))}>Cancel</button>
                {/if}
              {:else}
                <button class="btn wide" onclick={() => folderAction('rename', f)}>Rename</button>
                <button class="btn wide" onclick={() => folderAction('promote', f)}>Promote →</button>
                <div class="more">
                  <button class="btn" aria-label="More for {f.name}" aria-haspopup="menu" aria-expanded={menu === f.id} onclick={() => (menu = menu === f.id ? 0 : f.id)}>⋯</button>
                  {#if menu === f.id}
                    <div class="menu" role="menu">
                      <button class="narrow" role="menuitem" onclick={() => folderAction('rename', f)}>Rename</button>
                      <button class="narrow" role="menuitem" onclick={() => folderAction('promote', f)}>Promote →</button>
                      <button role="menuitem" onclick={() => folderAction('shift', f)} disabled={f.files > MAX_SHIFT_FILES}
                        title={f.files > MAX_SHIFT_FILES ? "Folders over 20,000 files can't be shifted whole." : ''}>Shift all times…</button>
                      <button role="menuitem" class="danger" onclick={() => folderAction('discard', f)}>Discard folder</button>
                      <a role="menuitem" href="/staging/{f.id}" onclick={() => (menu = 0)}>Open folder</a>
                    </div>
                  {/if}
                </div>
              {/if}
            </div>
            {#if ff.length}
              <div class="tiles">
                {#each ff as x (x.sha256)}
                  <FileTile file={x} selected={selected.has(x.sha256)} selecting={selecting && !hold} onclick={(e) => onTileClick(e, x)}
                    ontoggle={hold ? null : () => toggle(x.sha256)} />
                {/each}
              </div>
            {:else}
              <p class="muted small empty">No files.</p>
            {/if}
          </div>
        {/each}
      </div>
    </section>
  {/each}
</div>

{#if open >= 0 && open < shown.length}
  <Lightbox files={shown} bind:index={open} onclose={hide} where={(x) => byName.get(x.folder_id) ?? ''} />
{/if}
<FileActions bind:this={actions} {folders} ondone={done} onfailed={failed} />

<style>
  .bars { display: contents; }
  /* As Timeline: a heading per month, a rule down the side, a dot per folder. */
  .month h2 { font-size: 15px; margin: 18px 0 8px; color: var(--muted); font-weight: 600; }
  .month:first-child h2 { margin-top: 0; }
  .tl { border-left: 2px solid var(--line); margin-left: 8px; padding-left: 16px; display: flex; flex-direction: column; gap: 14px; min-width: 0; }
  .pf { position: relative; min-width: 0; }
  .pf::before { content: ''; position: absolute; left: -24px; top: 21px; width: 10px; height: 10px; border-radius: 50%; background: var(--accent); border: 2px solid var(--bg); box-sizing: content-box; }
  .pf.held { opacity: .75; }
  /* The header sticks under the toolbar while its folder is on screen. */
  .head { position: sticky; top: calc(env(safe-area-inset-top) + var(--stick)); z-index: 4; display: flex; align-items: center; gap: 6px; min-height: var(--row-h);
    background: var(--panel); border: 1px solid var(--line); border-radius: var(--r); padding: 4px 8px 4px 2px; margin-bottom: 8px; }
  .head.all { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent); }
  .head.open { z-index: 5; } /* its menu over the next folder's header */
  .check { display: grid; place-items: center; width: var(--hit); height: var(--hit); flex: none; cursor: pointer; }
  .title { flex: 1; min-width: 0; padding: 4px 0; }
  .name { font-weight: 600; color: var(--text); text-decoration: none; overflow-wrap: anywhere; }
  .name:hover { color: var(--accent); text-decoration: underline; }
  .line { display: flex; flex-wrap: wrap; gap: 2px 8px; align-items: center; }
  .count { flex: none; white-space: nowrap; }
  .more { position: relative; flex: none; }
  .more > .btn { min-width: var(--hit); justify-content: center; }
  .menu { position: absolute; right: 0; top: calc(100% + 4px); min-width: 190px; display: flex; flex-direction: column; padding: 4px;
    background: var(--panel2); border: 1px solid var(--line); border-radius: 8px; box-shadow: 0 8px 24px rgba(0,0,0,.4); }
  .menu > * { display: flex; align-items: center; min-height: var(--hit); padding: 0 12px; border: 0; border-radius: 6px; background: none;
    color: var(--text); font: inherit; text-align: left; text-decoration: none; cursor: pointer; white-space: nowrap; }
  .menu > *:hover:not(:disabled) { background: var(--panel); }
  .menu > :disabled { opacity: .4; cursor: not-allowed; }
  .menu .danger { color: var(--bad); }
  .menu .narrow { display: none; }
  /* Thumbnails off screen skip layout and paint (2,000-file staging areas).
     The padding keeps the selection ring inside the box that clips it. */
  .tiles { content-visibility: auto; contain-intrinsic-size: auto 300px; padding: 4px; margin: -4px -4px 0; }
  .empty { margin: 0 0 0 12px; }
  @media (max-width: 760px) {
    .tl { padding-left: 12px; }
    .pf::before { left: -20px; }
    .wide { display: none; }
    .menu .narrow { display: flex; }
  }
</style>
