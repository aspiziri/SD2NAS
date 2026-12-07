<script>
  // Move to month's confirm dialog (MYPR-491), shared by FolderDialogs (whole
  // folders) and FileActions (a file selection). The page calls open(body)
  // through bind:this with { folderIds } or { fileShas }; the dialog asks the
  // server what would happen (POST /api/staging/move-to-month/preview) and
  // shows it: how many files move, each month folder as new or existing, and
  // the titled folders that are emptied, whose titles are lost. ondone(res)
  // follows a success; onfailed() a failed move, after which the page reloads.
  import { api } from '../lib/api.js';
  import { describeError, plural, monthSummary, lostTitles, joinList } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import Dialog from './Dialog.svelte';

  let { ondone, onfailed } = $props();

  let shown = $state(false);
  let body = null; // what open() was given, sent again to move
  let plan = $state(null); // the preview; null while it loads
  let busy = $state(false);
  let dialogError = $state('');
  let seq = 0; // the preview in flight; a newer open() wins

  export const isOpen = () => shown;

  export async function open(b) {
    body = b;
    plan = null;
    dialogError = '';
    shown = true;
    const mine = ++seq;
    try {
      const res = await api('/api/staging/move-to-month/preview', { method: 'POST', body: b });
      if (mine === seq) plan = res;
    } catch (err) {
      if (mine === seq) dialogError = describeError(err);
    }
  }
  function close() {
    if (!busy) shown = false;
  }

  // 409 name_taken: a directory in Staging/ that SD2NAS doesn't track has a
  // new month folder's name, and only a rescan adopts it.
  function reason(err) {
    if (err.data?.code !== 'name_taken') return describeError(err);
    const fresh = plan?.targets.filter((t) => t.new).map((t) => `“${t.name}”`) ?? [];
    const what = fresh.length === 1 ? `A folder named ${fresh[0]} is` : 'A folder with one of these names is';
    return `${what} already in Staging/, but SD2NAS doesn't track it yet. Rescan staging, then try again.`;
  }

  async function run() {
    busy = true;
    dialogError = '';
    try {
      const res = await api('/api/staging/move-to-month', { method: 'POST', body });
      toast(monthSummary(res));
      shown = false;
      ondone(res);
    } catch (err) {
      dialogError = reason(err);
      onfailed();
    } finally {
      busy = false;
    }
  }

  const warning = $derived(plan ? lostTitles(plan.emptied) : '');
  const untitled = $derived(plan?.emptied.filter((f) => !f.title) ?? []);
</script>

<Dialog open={shown} title="Move to month" onclose={close} {busy}>
  {#if plan}
    {#if plan.moving}
      <p style="margin-top:0">{plural(plan.moving, 'file moves', 'files move')} by the date {plan.moving === 1 ? 'it was' : 'each was'} taken into:</p>
      <ul class="targets">
        {#each plan.targets as t (t.name)}
          <li>
            <span class="mono">{t.name}</span>
            <span class="pill" class:acc={!t.new}>{t.new ? 'New' : 'Existing'}</span>
            <span class="muted small">{plural(t.files, 'file', 'files')}</span>
          </li>
        {/each}
      </ul>
    {:else}
      <p style="margin-top:0">Nothing to move.</p>
    {/if}
    {#if plan.in_place}<p class="muted small">{plural(plan.in_place, 'file is', 'files are')} already in {plan.in_place === 1 ? 'its' : 'their'} month folder.</p>{/if}
    {#if plan.skipped}<p class="muted small">{plural(plan.skipped, 'file has', 'files have')} no capture time and no folder date, so {plan.skipped === 1 ? 'it stays' : 'they stay'} where {plan.skipped === 1 ? 'it is' : 'they are'}.</p>{/if}
    {#if warning}<div class="note warn">{warning}</div>{/if}
    {#if untitled.length}<p class="muted small">Left empty and removed: {joinList(untitled.map((f) => f.name))}.</p>{/if}
  {:else if !dialogError}
    <p class="muted" style="margin-top:0">Working out where the files go…</p>
  {/if}
  {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
  {#snippet actions()}
    <button class="btn" onclick={close} disabled={busy}>Cancel</button>
    <button class="btn primary" onclick={run} disabled={busy || !plan?.moving}>{busy ? 'Moving…' : plan?.moving ? `Move ${plural(plan.moving, 'file', 'files')}` : 'Move'}</button>
  {/snippet}
</Dialog>

<style>
  .targets { list-style: none; margin: 0 0 10px; padding: 0; display: grid; gap: 4px; }
  .targets li { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; min-height: 28px; }
</style>
