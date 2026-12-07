<script>
  // What acts on whole staging folders, with its dialogs: Rename, Merge, Move
  // to… (one folder into another), Move to month, Cull (kind 'discard') and
  // Promote. Used by Staging (the selected folders, or one Timeline folder
  // header) and the Folder page (the folder shown, MYPR-476). The page calls
  // open(kind, folderIds) through bind:this; folders are the summaries those
  // ids are found in, so the dialogs follow a reload. ondone(kind, res)
  // follows a success (discard: { removed: ids }; move: merge's { folder };
  // month: move-to-month's answer), onchanged() every attempt, after which
  // the page reloads.
  import { untrack, tick } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { formatBytes } from '../lib/format.js';
  import { loadPromoteQueue } from '../lib/views.js';
  import { loadPref, savePref, PATTERN_KEY } from '../lib/prefs.js';
  import { splitName, folderName, folderDate, earliestDate, checkFolderName, checkTarget, promoteTarget, promoteStart, rememberPattern, DEFAULT_PATTERN } from '../lib/naming.js';
  import { findFolder, archiveMatch, folderDepth } from '../lib/picker.js';
  import { describeError, plural, promoteToast, promoteStates } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import Dialog from './Dialog.svelte';
  import ViewSwitch from './ViewSwitch.svelte';
  import FolderPicker from './FolderPicker.svelte';
  import MoveToMonth from './MoveToMonth.svelte';

  const PROMOTE_MODES = [{ value: 'separate', label: 'Separate folders' }, { value: 'one', label: 'One folder' }];

  let { folders, ondone, onchanged } = $props();

  let dialog = $state(''); // '' | 'rename' | 'merge' | 'move' | 'discard' | 'promote' (Move to month: MoveToMonth)
  let ids = $state([]); // the folders the open dialog acts on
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
  let moveRaw = $state(''); // Move to…'s destination, as typed
  let moveInput = $state(null);
  let moveFolders = $state(null); // the staging folders it can go to, loaded once per dialog
  let moveError = $state('');
  let month = $state(null); // MoveToMonth

  export const isOpen = () => dialog !== '' || !!month?.isOpen();
  const queue = $derived(live.promote);
  const chosen = $derived(folders.filter((f) => ids.includes(f.id)));

  // open(kind, folderIds) opens kind's dialog on those folders.
  export function open(kind, folderIds) {
    ids = folderIds;
    dialogError = '';
    if (kind === 'month') {
      month.open({ folderIds });
      return;
    }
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
    } else if (kind === 'move') {
      moveRaw = '';
      loadMoveFolders(chosen[0]);
    }
    dialog = kind;
    if (kind === 'rename' || kind === 'merge' || kind === 'move' || (kind === 'promote' && chosen.length === 1)) {
      tick().then(() => {
        const el = { rename: renameInput, merge: mergeInput, move: moveInput, promote: targetInput }[kind];
        const text = kind === 'promote' ? targetRaw : kind === 'move' ? moveRaw : nameRaw;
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
    const kind = dialog;
    busy = true;
    dialogError = '';
    try {
      const res = await fn();
      dialog = '';
      ondone(kind, res);
    } catch (err) {
      dialogError = describeError(err);
    } finally {
      busy = false;
      onchanged();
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
      return res;
    });
  }

  // Merge
  const mergeSorted = $derived([...chosen].sort((a, b) => (folderDate(a) || '9999').localeCompare(folderDate(b) || '9999') || a.id - b.id));
  const mergeFiles = $derived(chosen.reduce((s, f) => s + f.files, 0));
  function doMerge() {
    run(async () => {
      const res = await api('/api/staging/merge', { method: 'POST', body: { ids: chosen.map((f) => f.id), name: nameCheck.name } });
      toast(`Merged into “${res.folder.name}”`);
      return res;
    });
  }

  // Move to…: one folder into another staging folder, which keeps its name
  // and row: a merge under the destination's own name (mergeTarget). Only
  // existing folders, and not one a promote holds (the server would say busy).
  const moving = $derived(chosen.length === 1 ? chosen[0] : null);
  const moveHit = $derived(moveFolders && moveRaw.trim() ? findFolder(moveFolders, moveRaw) : null);
  async function loadMoveFolders(src) {
    moveFolders = null;
    moveError = '';
    try {
      const res = await api('/api/staging');
      const held = promoteStates(live.promote);
      moveFolders = res.folders.filter((f) => f.id !== src.id && !held.has(f.id));
    } catch (err) {
      moveError = describeError(err);
    }
  }
  function doMove() {
    const f = moving;
    const to = moveHit;
    run(async () => {
      const res = await api('/api/staging/merge', { method: 'POST', body: { ids: [f.id, to.id], name: to.name } });
      toast(`Moved “${f.name}” into “${res.folder.name}”`);
      return res;
    });
  }

  // Cull (kind 'discard'; one request per folder; stops at the first failure)
  function doDiscard() {
    const list = [...chosen];
    run(async () => {
      let files = 0;
      const removed = [];
      const kept = [];
      try {
        for (const f of list) {
          const res = await api(`/api/staging/${f.id}`, { method: 'DELETE' });
          files += res.culled;
          if (res.removed) removed.push(f.id);
          else kept.push(`“${f.name}” (${res.kept.join(', ')})`);
        }
      } finally {
        if (removed.length || files) toast(`Culled ${plural(removed.length, 'folder', 'folders')} (${plural(files, 'file', 'files')})`);
        if (kept.length) toast(`Kept ${kept.join('; ')}: SD2NAS doesn't track those files. Rescan, then cull again.`, 'warn', 9000);
      }
      return { removed };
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
      toast(promoteToast(res.job, before));
      // Show the queue now; promote.progress events take over.
      await loadPromoteQueue(live, () => api('/api/staging/promote'));
      return res;
    });
  }
</script>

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

<Dialog open={dialog === 'move'} title="Move folder" onclose={closeDialog} {busy}>
  {#if moving}
    <label class="f" for="move-target">Move “{moving.name}” into</label>
    <FolderPicker id="move-target" where="staging" allowNew={false} bind:value={moveRaw} bind:input={moveInput} folders={moveFolders} error={moveError}
      onenter={() => !busy && moveHit && doMove()} />
    <div class="status" aria-live="polite">
      {#if !moveRaw.trim()}
        <span>Pick a staging folder.</span>
      {:else if moveHit}
        <span class="pill acc">Existing folder</span><span>{plural(moveHit.files, 'file', 'files')} there; it keeps its name.</span>
      {:else if moveFolders}
        <span class="field-error">No staging folder is named “{moveRaw.trim()}”.</span>
      {/if}
    </div>
    {#if moveError}<div class="note warn">Couldn't list the staging folders: {moveError}</div>{/if}
    <div class="note">{plural(moving.files, 'file moves', 'files move')} into {moveHit ? `“${moveHit.name}”` : 'that folder'} and “{moving.name}” is removed. Files keep their <span class="mono">Capture/</span> or <span class="mono">Videos/</span> subfolder; if two names clash, the second gets a -1 suffix.</div>
  {/if}
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={closeDialog} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doMove} disabled={busy || !moveHit}>{busy ? 'Moving…' : 'Move'}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'discard'} title={chosen.length === 1 ? 'Cull folder?' : `Cull ${chosen.length} folders?`} onclose={closeDialog} {busy} danger>
  <p class="muted">{plural(mergeFiles, 'file is', 'files are')} deleted from staging: {chosen.map((f) => f.name).join(', ')}.</p>
  <div class="note warn">These files stay in the ingest history and won't be re-imported from the card. To get them back, use “Re-import anyway” on that import's page.</div>
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={closeDialog} disabled={busy}>Cancel</button>
    <button class="btn bad" onclick={doDiscard} disabled={busy}>{busy ? 'Culling…' : chosen.length === 1 ? 'Cull folder' : `Cull ${chosen.length} folders`}</button>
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

<MoveToMonth bind:this={month} ondone={(res) => { ondone('month', res); onchanged(); }} onfailed={onchanged} />

<style>
  .list { margin: 0; padding-left: 18px; }
  .modes { margin-top: 10px; }
  .status { display: flex; align-items: baseline; gap: 8px; margin-top: 6px; font-size: 12px; color: var(--muted); min-height: 18px; }
  .status .pill { flex: none; }
  .status .field-error { margin: 0; }
  .prow { display: flex; align-items: center; justify-content: space-between; gap: 10px; min-height: 22px; }
  .prow .pill { font-family: system-ui, sans-serif; }
</style>
