<script>
  // What a file selection can do: Move to…, Move to month, Shift times… and
  // Cull, with their dialogs. Used by the Folder page (one folder) and
  // Staging's Timeline view (files from many). The page calls move(files),
  // month(files), shift(files) or cull(files) through bind:this; files carry
  // folder_id, and folders are the summaries they come from. Move, Move to
  // month and Cull are one request; Shift is one per folder (the server
  // shifts one folder at a time) and stops at the first failure.
  // ondone(removed, dests) follows a success (removed: the ids of folders left
  // empty and removed; dests: the ids of the folders the files went to, for
  // Move and Move to month); onfailed(shifted) follows a failure, after which
  // the page reloads. shifted holds the hashes of files a Shift that stopped partway
  // already shifted: the page must unselect them, or a retry of the same
  // selection shifts them a second time (a shift keeps each file's hash).
  import { tick } from 'svelte';
  import { api } from '../lib/api.js';
  import { formatCapture } from '../lib/format.js';
  import { folderName, earliestDate, checkFolderName } from '../lib/naming.js';
  import { findFolder } from '../lib/picker.js';
  import { describeError, plural, shiftSummary } from '../lib/messages.js';
  import { parseAmount, secondsBetween, shiftGroups, shiftOrder, previewShiftGroups, MAX_SHIFT } from '../lib/shift.js';
  import { toast } from '../lib/toast.svelte.js';
  import Dialog from './Dialog.svelte';
  import FolderPicker from './FolderPicker.svelte';
  import MoveToMonth from './MoveToMonth.svelte';

  let { folders, ondone, onfailed } = $props();

  let dialog = $state(''); // '' | 'move' | 'cull' | 'shift'
  let busy = $state(false);
  let dialogError = $state('');
  let picked = $state([]); // the files the open dialog acts on

  let monthDialog = $state(null); // MoveToMonth

  export const isOpen = () => dialog !== '' || !!monthDialog?.isOpen();

  // The folders the picked files come from, in the order of folders.
  const sources = $derived.by(() => {
    const ids = new Set(picked.map((x) => x.folder_id));
    return folders.filter((f) => ids.has(f.id));
  });
  const pickedInArchive = $derived(picked.filter((x) => x.in_archive).length);

  // Move: to a staging folder picked from the list, or to a new folder by
  // the name typed (MYPR-491: the Promote dialog's picker over staging).
  let others = $state(null); // where the files can go: the other staging folders; null while loading
  let othersError = $state('');
  let destRaw = $state(''); // the destination as typed
  let destInput = $state(null);
  const prefix = $derived(earliestDate(sources));
  const destHit = $derived(others && destRaw.trim() ? findFolder(others, destRaw) : null);
  const nameCheck = $derived(checkFolderName(destRaw));
  // A new folder can't take a source folder's name (the server would say
  // it's taken); files from one folder can't go back into it either. Until
  // the list loads, a typed name can't be told from an existing folder's.
  const inSource = $derived(!destHit && !!nameCheck.name && sources.some((f) => f.name.toLowerCase() === nameCheck.name.toLowerCase()));
  const moveReady = $derived(!!destHit || ((others !== null || !!othersError) && !!nameCheck.name && !nameCheck.error && !inSource));

  export async function move(files) {
    picked = files;
    dialogError = '';
    destRaw = '';
    others = null;
    othersError = '';
    dialog = 'move';
    tick().then(() => dialog === 'move' && destInput?.focus());
    // Files from one folder can't go to that folder; files from several can
    // go to any of them (the ones already there stay).
    const only = sources.length === 1 ? sources[0].id : 0;
    try {
      const res = await api('/api/staging');
      others = res.folders.filter((f) => f.id !== only);
    } catch (err) {
      othersError = describeError(err);
    }
  }

  // Move to month: MoveToMonth asks the server and confirms.
  export function month(files) {
    monthDialog.open({ fileShas: files.map((x) => x.sha256) });
  }

  async function doMove() {
    const shas = picked.map((x) => x.sha256);
    const body = destHit ? { fileShas: shas, toId: destHit.id } : { fileShas: shas, newName: nameCheck.name };
    busy = true;
    dialogError = '';
    try {
      const res = await api('/api/staging/move', { method: 'POST', body });
      toast(`Moved ${plural(res.moved, 'file', 'files')} to “${res.folder.name}”`);
      dialog = '';
      ondone(res.removed, [res.folder.id]);
    } catch (err) {
      dialogError = describeError(err);
      onfailed([]);
    } finally {
      busy = false;
    }
  }

  // Cull
  export function cull(files) {
    picked = files;
    dialogError = '';
    dialog = 'cull';
  }

  async function doCull() {
    busy = true;
    dialogError = '';
    try {
      const res = await api('/api/staging/cull', { method: 'POST', body: { fileShas: picked.map((x) => x.sha256) } });
      toast(`Culled ${plural(res.culled, 'file', 'files')}`);
      dialog = '';
      ondone(res.removed, []);
    } catch (err) {
      dialogError = describeError(err);
      onfailed([]);
    } finally {
      busy = false;
    }
  }

  // Shift times. picked are the files the shift is about: the selection, or
  // every staged file of one folder whatever the kind chips show (PF23).
  let shiftWhole = $state(false); // the "Shift all times…" of one folder
  let shiftLoading = $state(false);
  let shiftMode = $state('amount'); // 'amount' | 'target'
  let shiftSign = $state('+');
  let shiftFields = $state({ days: '', hours: '', minutes: '', seconds: '' });
  let shiftTarget = $state('');
  let shiftTouched = $state(false); // the user changed something: only then is a "not yet" error shown
  let dayStartsAt = $state('');
  let previewNote = $state('');

  const groups = $derived(shiftGroups(picked, folders));
  const shiftFirst = $derived(
    picked.reduce((best, x) => (x.capture_time && (!best || x.capture_time < best.capture_time) ? x : best), null),
  );
  const shiftAmount = $derived.by(() => {
    if (shiftMode === 'amount') return parseAmount({ sign: shiftSign, ...shiftFields });
    if (!shiftFirst) return { error: 'None of these files has a capture time.' };
    const secs = shiftTarget ? secondsBetween(shiftFirst.capture_time, shiftTarget) : NaN;
    if (Number.isNaN(secs)) return { error: 'Enter the time this file should read.' };
    if (secs === 0) return { error: 'Shift by at least one second.' };
    if (Math.abs(secs) > MAX_SHIFT) return { error: 'Shift by at most 100 years.' };
    return { seconds: secs };
  });
  const shiftPreview = $derived(shiftAmount.seconds !== undefined ? previewShiftGroups(groups, shiftAmount.seconds, { dayStartsAt }) : null);

  // shift(files) shifts the files; shift(files, folder) shifts every staged
  // file of folder, loading them when files may be only some (a kind chip).
  export async function shift(files, whole = null) {
    dialogError = '';
    previewNote = '';
    shiftWhole = !!whole;
    shiftTouched = false;
    shiftMode = 'amount';
    shiftSign = '+';
    shiftFields = { days: '', hours: '', minutes: '', seconds: '' };
    shiftTarget = '';
    shiftLoading = !!whole && files.length !== whole.files;
    picked = shiftLoading ? [] : files;
    dialog = 'shift';
    const jobs = [];
    if (shiftLoading) {
      jobs.push(
        api(`/api/staging/${whole.id}/files`).then(
          (res) => (picked = res.files.map((x) => ({ ...x, folder_id: whole.id }))),
          (err) => (dialogError = `Couldn't list every file of this folder: ${describeError(err)}`),
        ),
      );
    }
    if (!dayStartsAt) {
      jobs.push(
        api('/api/settings').then(
          (res) => (dayStartsAt = res.settings.day_starts_at),
          (err) => (previewNote = `The new folder dates can't be previewed: ${describeError(err)}`),
        ),
      );
    }
    await Promise.all(jobs);
    shiftLoading = false;
    if (!shiftTarget) shiftTarget = shiftFirst?.capture_time.slice(0, 19) ?? '';
  }

  // A 4xx answer to the first request means nothing was shifted, so the
  // dialog stays for a retry. Any other failure may have shifted some files
  // already (an earlier folder, or a 500 "shifted N of M files: ..."): the
  // dialog's file list is then stale, so close it, say what happened, and
  // reload; a second submit from it must never happen. The folders already
  // shifted leave the selection (onfailed), so a retry doesn't repeat them.
  async function doShift() {
    const seconds = shiftAmount.seconds;
    const list = shiftOrder(groups, seconds);
    const done = [];
    busy = true;
    dialogError = '';
    try {
      for (const g of list) {
        const res = await api('/api/staging/shift', { method: 'POST', body: { fileShas: g.files.map((x) => x.sha256), seconds } });
        done.push({ ...res, folder: res.removed ? g.folder : res.folder, id: g.folder.id });
      }
      toast(shiftSummary(done));
      dialog = '';
      ondone(done.filter((r) => r.removed).map((r) => r.id), []);
    } catch (err) {
      if (done.length === 0 && err.status >= 400 && err.status < 500) dialogError = describeError(err);
      else {
        dialog = '';
        const msg = describeError(err);
        toast(done.length ? `${shiftSummary(done)} (now unselected). Then ${list[done.length].folder.name} failed, so the rest weren't shifted: ${msg}` : msg, 'bad', 10000);
      }
      onfailed(list.slice(0, done.length).flatMap((g) => g.files.map((x) => x.sha256)));
    } finally {
      busy = false;
    }
  }
</script>

<Dialog open={dialog === 'move'} title="Move {plural(picked.length, 'file', 'files')}" onclose={() => !busy && (dialog = '')} {busy}>
  <label class="f" for="move-dest">Move to</label>
  <FolderPicker id="move-dest" where="staging" bind:value={destRaw} bind:input={destInput} folders={others} error={othersError}
    onenter={() => !busy && moveReady && doMove()} />
  <div class="status" aria-live="polite">
    {#if !destRaw.trim()}
      <span>Pick a folder, or type a new folder's name such as <span class="mono">{folderName(prefix, 'Picks')}</span>.</span>
    {:else if destHit}
      <span class="pill acc">Existing folder</span><span>{plural(destHit.files, 'file', 'files')} there.</span>
    {:else if nameCheck.error}
      <span class="field-error">{nameCheck.error}</span>
    {:else if inSource}
      <span class="field-error">{sources.length === 1 ? 'The files are already in that folder.' : 'That is one of the folders the files come from; pick it from the list.'}</span>
    {:else}
      <span class="pill">New folder</span><span class="mono">{nameCheck.name}</span>
    {/if}
  </div>
  <p class="muted small">Files keep their names and their <span class="mono">Capture/</span> or <span class="mono">Videos/</span> subfolder; a clash gets a -1 suffix.</p>
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={() => (dialog = '')} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doMove} disabled={busy || !moveReady}>{busy ? 'Moving…' : destHit || !nameCheck.name ? 'Move' : 'Move to new folder'}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'shift'} title={shiftWhole ? 'Shift all times' : `Shift ${plural(picked.length, 'file', 'files')}`} onclose={() => !busy && (dialog = '')} {busy}>
  {#if groups.length > 1}
    <p class="muted small" style="margin-top:0">These files are in {groups.length} folders; each folder is shifted in turn.</p>
  {/if}
  <div class="dests" role="radiogroup" aria-label="How to shift">
    <label class="dest"><input type="radio" bind:group={shiftMode} value="amount" /> <span>By an amount</span></label>
    {#if shiftMode === 'amount'}
      <div class="amount">
        <div class="sign" role="group" aria-label="Direction">
          <button class="btn" class:primary={shiftSign === '+'} aria-pressed={shiftSign === '+'} onclick={() => { shiftSign = '+'; shiftTouched = true; }} aria-label="+ (later)">+</button>
          <button class="btn" class:primary={shiftSign === '-'} aria-pressed={shiftSign === '-'} onclick={() => { shiftSign = '-'; shiftTouched = true; }} aria-label="− (earlier)">−</button>
        </div>
        {#each [['days', 'Days'], ['hours', 'Hours'], ['minutes', 'Minutes'], ['seconds', 'Seconds']] as [key, label] (key)}
          <label class="num"><span class="muted small">{label}</span>
            <input type="text" inputmode="numeric" placeholder="0" bind:value={shiftFields[key]} oninput={() => (shiftTouched = true)} /></label>
        {/each}
      </div>
    {/if}
    <label class="dest"><input type="radio" bind:group={shiftMode} value="target" /> <span>So that a file reads…</span></label>
    {#if shiftMode === 'target' && shiftFirst}
      <div class="amount target">
        <p class="small" style="margin:0"><span class="mono">{shiftFirst.name}</span> now reads <span class="mono">{formatCapture(shiftFirst.capture_time)}</span>. It should read:</p>
        <input class="dt" type="datetime-local" step="1" bind:value={shiftTarget} oninput={() => (shiftTouched = true)} aria-label="Correct time for {shiftFirst.name}" />
      </div>
    {/if}
  </div>
  {#if shiftLoading}
    <p class="muted small">Loading files…</p>
  {:else if shiftAmount.error}
    {#if shiftTouched || shiftAmount.error !== 'Shift by at least one second.'}<div class="field-error">{shiftAmount.error}</div>{/if}
  {:else if shiftPreview?.error}
    <div class="field-error">{shiftPreview.error}</div>
  {:else if shiftPreview}
    <div class="note preview">
      {#if shiftPreview.first}
        <div>First: <span class="mono">{shiftPreview.first.from}</span> → <span class="mono">{shiftPreview.first.to}</span></div>
        {#if shiftPreview.count > 1}<div>Last: <span class="mono">{shiftPreview.last.from}</span> → <span class="mono">{shiftPreview.last.to}</span></div>{/if}
      {/if}
      {#if groups.length === 1 && shiftPreview.renames}
        {@const r = shiftPreview.renames[0]}
        <div>{r.name === r.folder.name ? 'The folder keeps its name:' : 'The folder is renamed:'} <span class="mono">{r.name}</span></div>
      {:else}
        {#each shiftPreview.renames ?? [] as r (r.folder.id)}
          <div>{#if r.name === r.folder.name}<span class="mono">{r.folder.name}</span> keeps its name.{:else}<span class="mono">{r.folder.name}</span> is renamed: <span class="mono">{r.name}</span>{/if}</div>
        {/each}
        {#if shiftPreview.moved}<div>{plural(shiftPreview.moved, 'file leaves', 'files leave')} {groups.length === 1 ? 'this folder' : 'their folders'}.</div>{/if}
      {/if}
      {#if shiftPreview.skipped}<div>{plural(shiftPreview.skipped, 'file has', 'files have')} no capture time and stays as it is.</div>{/if}
    </div>
  {/if}
  {#if previewNote}<p class="muted small">{previewNote}</p>{/if}
  <p class="muted small">Only names and capture times change; the files' contents stay as they are. Files whose new date isn't one of {groups.length > 1 ? 'their' : 'this'} folder's dates move to the folder for that date.</p>
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={() => (dialog = '')} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={doShift} disabled={busy || shiftLoading || picked.length === 0 || shiftAmount.seconds === undefined || !!shiftPreview?.error}>{busy ? 'Shifting…' : 'Shift'}</button>
  {/snippet}
</Dialog>

<Dialog open={dialog === 'cull'} title="Cull {plural(picked.length, 'file', 'files')}?" onclose={() => !busy && (dialog = '')} {busy} danger>
  <p class="muted">They are deleted from staging.</p>
  <div class="note">They stay in the ingest history, so they won't be re-imported the next time this card goes in.</div>
  {#if pickedInArchive}
    <div class="note">{pickedInArchive === picked.length ? (picked.length === 1 ? 'It is' : 'They are') : `${pickedInArchive} of them are`} already in the archive. Those archive copies stay, and the next archive scan records them as archived.</div>
  {/if}
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={() => (dialog = '')} disabled={busy}>Cancel</button>
    <button class="btn bad" onclick={doCull} disabled={busy}>{busy ? 'Culling…' : `Cull ${plural(picked.length, 'file', 'files')}`}</button>
  {/snippet}
</Dialog>

<MoveToMonth bind:this={monthDialog} ondone={(res) => ondone(res.removed, res.folders.map((f) => f.id))} onfailed={() => onfailed([])} />

<style>
  .status { display: flex; align-items: baseline; flex-wrap: wrap; gap: 8px; margin-top: 6px; font-size: 12px; color: var(--muted); min-height: 18px; }
  .status .pill { flex: none; }
  .status .field-error { margin: 0; }
  .amount { display: grid; grid-template-columns: auto repeat(4, minmax(0, 1fr)); gap: 8px; align-items: end; margin: 0 0 8px 28px; }
  .amount.target { display: block; }
  .amount.target > p { margin-bottom: 8px; }
  .sign { display: flex; gap: 4px; }
  .sign .btn { min-width: var(--hit); justify-content: center; padding: 0; }
  .num { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
  .num input { background: var(--field); color: var(--text); border: 1px solid var(--field-line); border-radius: 8px; padding: 8px 11px; font: inherit; width: 100%; min-height: var(--hit); box-sizing: border-box; }
  .dt { background: var(--field); color: var(--text); border: 1px solid var(--field-line); border-radius: 8px; padding: 8px 11px; font: inherit; width: 100%; min-height: var(--hit); box-sizing: border-box; }
  @media (pointer: coarse) { .num input, .dt { font-size: 16px; } } /* as app.css: iOS Safari zooms into smaller fields */
  .preview div { overflow-wrap: anywhere; }
  .dests { display: grid; gap: 2px; max-height: 50dvh; overflow: auto; margin: 0 -4px; padding: 0 4px; }
  .dest { display: flex; gap: 10px; align-items: center; min-height: var(--hit); cursor: pointer; overflow-wrap: anywhere; }
  @media (max-width: 760px) {
    .amount { grid-template-columns: repeat(2, minmax(0, 1fr)); margin-left: 0; }
    .sign { grid-column: 1 / -1; }
    .sign .btn { flex: 1; }
  }
</style>
