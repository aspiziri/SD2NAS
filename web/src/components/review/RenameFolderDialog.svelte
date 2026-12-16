<script>
  // Rename folder (MYPR-586), from a Folder/date mismatch card: the date
  // starts at the suggestion and the title at the folder's own; both can be
  // edited. Every edit asks the server for a plan (POST /api/changes/preview),
  // which the dialog shows as the old and new paths; Apply runs exactly that
  // plan. A name that is taken is refused there: that would be a merge.
  import { api } from '../../lib/api.js';
  import { describeError, plural } from '../../lib/messages.js';
  import { formatBytes } from '../../lib/format.js';
  import { toast } from '../../lib/toast.svelte.js';
  import { nameProblem } from '../../lib/naming.js';
  import { bare, leaf, renameStart, renamedFolder, renamedPath, validFolderDate, changeToast } from '../../lib/checks.js';
  import Dialog from '../Dialog.svelte';

  let { finding, onclose, ondone } = $props();

  let date = $state('');
  let title = $state('');
  let plan = $state(null); // the server's planned changeset for planKey
  let planKey = $state('');
  let planError = $state('');
  let previewing = $state(false);
  let applying = $state(false);
  let applyError = $state('');
  let timer = null;
  let seq = 0;

  // Start from the suggestion each time the dialog opens on a finding.
  let shownFor = null;
  $effect(() => {
    if (finding && finding !== shownFor) {
      shownFor = finding;
      ({ date, title } = renameStart(finding));
      plan = null;
      planKey = '';
      planError = '';
      applyError = '';
    }
  });

  const name = $derived(finding ? renamedFolder(leaf(finding.folder), finding.folder_date, date.trim(), title.trim()) : '');
  const dateError = $derived(date.trim() && !validFolderDate(date.trim()) ? 'Use a date such as 2015-06-18, or 2015-06 for a month folder.' : '');
  const titleError = $derived.by(() => {
    if (!title.trim()) return '';
    const p = nameProblem(name);
    return p ? `The folder name ${p}.` : '';
  });
  const key = $derived(`${date.trim()}\n${title.trim()}`);
  const ready = $derived(!!finding && !!date.trim() && !dateError && !titleError && name !== leaf(finding.folder));
  const step = $derived(plan?.steps?.[0] ?? null);
  const current = $derived(!!plan && planKey === key && !previewing);

  // Ask for a plan a moment after the last edit.
  $effect(() => {
    const k = key;
    const ok = ready;
    clearTimeout(timer);
    if (!ok) {
      plan = null;
      planError = '';
      return;
    }
    timer = setTimeout(() => preview(k), 250);
    return () => clearTimeout(timer);
  });

  async function preview(k) {
    const mine = ++seq;
    previewing = true;
    planError = '';
    try {
      const res = await api('/api/changes/preview', {
        method: 'POST',
        body: { action: 'rename_folder', finding_id: finding.id, input: { date: date.trim(), title: title.trim() } },
      });
      if (mine !== seq) return;
      plan = res;
      planKey = k;
    } catch (err) {
      if (mine !== seq) return;
      plan = null;
      planKey = '';
      planError = describeError(err);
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
    clearTimeout(timer);
    seq++;
    if (plan?.id) api(`/api/changes/${plan.id}`, { method: 'DELETE' }).catch(() => {}); // the server drops old previews anyway
    plan = null;
    onclose();
  }
</script>

<Dialog open={!!finding} title="Rename folder" onclose={close} busy={applying}>
  {#if finding}
    <div class="form2">
      <div>
        <label class="f" for="rf-date">Date</label>
        <input id="rf-date" type="text" inputmode="numeric" autocomplete="off" spellcheck="false" bind:value={date} placeholder="YYYY-MM-DD"
          aria-invalid={!!dateError} onkeydown={(e) => e.key === 'Enter' && current && !applying && apply()} />
      </div>
      <div>
        <label class="f" for="rf-title">Title</label>
        <input id="rf-title" type="text" autocomplete="off" bind:value={title} aria-invalid={!!titleError}
          onkeydown={(e) => e.key === 'Enter' && current && !applying && apply()} />
      </div>
    </div>
    {#if dateError}<div class="field-error" role="alert">{dateError}</div>{/if}
    {#if titleError}<div class="field-error" role="alert">{titleError}</div>{/if}
    <p class="muted small">Starts from the suggestion: {finding.suggest}.</p>

    <dl class="paths">
      <dt>Old path</dt>
      <dd class="mono">{bare(finding.folder)}/</dd>
      <dt>New path</dt>
      <dd class="mono" class:muted={!current}>{step ? bare(step.to) : renamedPath(finding.folder, name)}/</dd>
    </dl>
    <div class="status small" aria-live="polite">
      {#if previewing}
        <span class="muted">Checking the new name…</span>
      {:else if current && step}
        <span>{plural(step.files, 'file', 'files')} ({formatBytes(step.size)}) move with the folder, along with everything else in it, such as Capture One files and sidecars.</span>
      {/if}
    </div>
    {#if planError}<div class="note bad" role="alert">{planError}</div>{/if}
    <div class="note">Nothing moves until you press Rename. Revert it at any time from the Fixed tab. Immich and Frameleaf see the files as removed and added again at their next scan.</div>
    {#if applyError}<div class="note bad" role="alert">{applyError}</div>{/if}
  {/if}
  {#snippet actions()}
    <button class="btn" onclick={close} disabled={applying}>Cancel</button>
    <button class="btn primary" onclick={apply} disabled={!current || applying}>{applying ? 'Renaming…' : 'Rename'}</button>
  {/snippet}
</Dialog>

<style>
  .form2 { display: grid; grid-template-columns: 9.5em 1fr; gap: 0 12px; }
  .form2 > div { min-width: 0; }
  input { width: 100%; min-width: 0; box-sizing: border-box; }
  .paths { display: grid; grid-template-columns: max-content 1fr; gap: 4px 12px; margin: 14px 0 6px; }
  .paths dt { color: var(--muted); }
  .paths dd { margin: 0; overflow-wrap: anywhere; }
  .status { min-height: 1.4em; margin-bottom: 8px; }
  @media (max-width: 760px) {
    .form2 { grid-template-columns: minmax(0, 1fr); }
    .paths { grid-template-columns: minmax(0, 1fr); gap: 0; }
    .paths dd + dt { margin-top: 6px; }
  }
</style>
