<script>
  // Rename files… and Rename anyway… (MYPR-587), from an Old file names
  // card: the server plans the folder's renames as soon as the dialog
  // opens (POST /api/changes/preview), and the dialog lists every old and
  // new name, pairs together; Rename applies exactly that plan. Rename
  // anyway also takes the files that need your decision, so it says why
  // they were left out and asks you to confirm.
  import { api } from '../../lib/api.js';
  import { describeError, plural } from '../../lib/messages.js';
  import { formatBytes } from '../../lib/format.js';
  import { toast } from '../../lib/toast.svelte.js';
  import { bare, fileName, renameGroups, namesDecideLine, anywayNotes, changeToast } from '../../lib/checks.js';
  import Dialog from '../Dialog.svelte';

  let { finding, action, onclose, ondone } = $props();

  let plan = $state(null);
  let planError = $state('');
  let previewing = $state(false);
  let applying = $state(false);
  let applyError = $state('');
  let confirmed = $state(false);
  let seq = 0;

  const anyway = $derived(action === 'rename_files_anyway');
  const groups = $derived(renameGroups(plan?.steps));
  const files = $derived(plan?.steps?.length ?? 0);
  const bytes = $derived((plan?.steps ?? []).reduce((n, s) => n + s.size, 0));

  // Plan each time the dialog opens on a finding.
  let shownFor = null;
  $effect(() => {
    if (finding && finding !== shownFor) {
      shownFor = finding;
      plan = null;
      planError = '';
      applyError = '';
      confirmed = false;
      preview();
    }
  });

  async function preview() {
    const mine = ++seq;
    previewing = true;
    try {
      const res = await api('/api/changes/preview', { method: 'POST', body: { action, finding_id: finding.id } });
      if (mine === seq) plan = res;
    } catch (err) {
      if (mine === seq) planError = describeError(err);
    } finally {
      if (mine === seq) previewing = false;
    }
  }

  async function apply() {
    applying = true;
    applyError = '';
    try {
      const res = await api(`/api/changes/${plan.id}/apply`, { method: 'POST' });
      const t = changeToast('Applied', res);
      toast(t.text, t.kind, t.kind === 'ok' ? 5000 : 9000);
      plan = null;
      ondone?.();
      onclose();
    } catch (err) {
      applyError = describeError(err);
    } finally {
      applying = false;
    }
  }

  function close() {
    if (applying) return;
    seq++;
    if (plan?.id) api(`/api/changes/${plan.id}`, { method: 'DELETE' }).catch(() => {}); // the server drops old previews anyway
    plan = null;
    onclose();
  }
</script>

<Dialog open={!!finding} title={anyway ? 'Rename anyway' : 'Rename files'} onclose={close} busy={applying}>
  {#if finding}
    <p class="muted small">In <span class="mono">{bare(finding.folder)}/</span>. Each new name is the file’s capture time, the way an import names it.</p>
    {#if anyway}
      <div class="note warn">{namesDecideLine(finding)}. Rename files leaves these out on purpose. {anywayNotes(finding)}</div>
    {/if}
    <div class="status small" aria-live="polite">
      {#if previewing}
        <span class="muted">Planning the new names…</span>
      {:else if plan}
        <span>{plural(files, 'file', 'files')} ({formatBytes(bytes)}){groups.length < files ? `, pairs renamed together` : ''}.</span>
      {/if}
    </div>
    {#if planError}<div class="note bad" role="alert">{planError}</div>{/if}
    {#if plan}
      <ul class="renames" aria-label="Old and new names">
        {#each groups as g (g[0].seq)}
          <li class:pair={g.length > 1}>
            {#each g as s (s.seq)}
              <span class="mono small row"><span class="muted">{fileName(s.from)}</span> <span aria-label="becomes">→</span> {fileName(s.to)}</span>
            {/each}
          </li>
        {/each}
      </ul>
    {/if}
    {#if anyway && plan}
      <label class="confirm small"><input type="checkbox" bind:checked={confirmed} /> I’ve read why these were left out. Rename them anyway.</label>
    {/if}
    <div class="note">Nothing moves until you press Rename. Revert it at any time from the Fixed tab. Immich and Frameleaf see the files as removed and added again at their next scan.</div>
    {#if applyError}<div class="note bad" role="alert">{applyError}</div>{/if}
  {/if}
  {#snippet actions()}
    <button class="btn" onclick={close} disabled={applying}>Cancel</button>
    <button class="btn primary" onclick={apply} disabled={!plan || previewing || applying || (anyway && !confirmed)}>
      {applying ? 'Renaming…' : plan ? `Rename ${plural(files, 'file', 'files')}` : 'Rename'}
    </button>
  {/snippet}
</Dialog>

<style>
  .status { min-height: 1.4em; margin: 6px 0; }
  .renames { list-style: none; margin: 0 0 10px; padding: 0; max-height: min(46vh, 420px); overflow: auto; border: 1px solid var(--line); border-radius: 8px; }
  .renames li { display: flex; flex-direction: column; gap: 2px; padding: 6px 10px; }
  .renames li + li { border-top: 1px solid var(--line); }
  .renames li.pair { border-left: 3px solid var(--accent); }
  .row { overflow-wrap: anywhere; }
  .confirm { display: flex; gap: 8px; align-items: flex-start; margin: 4px 0 10px; }
</style>
