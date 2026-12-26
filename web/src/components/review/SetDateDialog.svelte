<script>
  // Set date (MYPR-608), from Bad capture dates: the owner says when a
  // photo was really taken, and its capture date is corrected inside the
  // file. It is Shift times with an anchor: for several photos (one
  // folder's) the owner gives one of them its real time and every photo
  // moves by the same amount, so their order and the gaps between them are
  // kept. The dialog lists the selection (POST /api/changes/inspect), asks
  // for a plan a moment after each edit (POST /api/changes/preview), shown
  // as each photo's old and new capture time and name; that preview is the
  // confirmation, and Apply runs exactly it. The originals wait in
  // quarantine and Revert on the Fixed tab brings them back.
  //
  // Photos with no date (MYPR-611) have nothing to move: the owner says
  // when they were taken (prefilled with the folder's date at noon), and
  // that date is written into them, a second apart in name order.
  import { api } from '../../lib/api.js';
  import { describeError, plural } from '../../lib/messages.js';
  import { formatBytes, formatCapture } from '../../lib/format.js';
  import { toast } from '../../lib/toast.svelte.js';
  import { parseAmount, secondsBetween, MAX_SHIFT } from '../../lib/shift.js';
  import { watchApply, resultOf, stallFor, WatchError } from '../../lib/applywatch.js';
  import { leaf, changeToast, formatShift, shiftLeft, planBytes, shownSteps, dateReason, setDatePrefill, setDateWritePrefill, setDateCameras, mediaNoun }
    from '../../lib/checks.js';
  import Dialog from '../Dialog.svelte';
  import Thumb from '../Thumb.svelte';

  // finding: the one the dialog opened on (the API's finding_id); findings: the whole selection, it included.
  let { finding, findings = [], onclose, ondone } = $props();

  let info = $state(null); // the server's SetDateInspect
  let infoError = $state('');
  let mode = $state('file'); // 'file' | 'amount'
  let reference = $state(''); // rel_path of the anchor photo
  let actual = $state(''); // when it was really taken, "YYYY-MM-DDTHH:MM:SS"
  let sign = $state('+');
  let fields = $state({ days: '', hours: '', minutes: '', seconds: '' });
  let plan = $state(null);
  let planKey = $state('');
  let planError = $state('');
  let previewing = $state(false);
  let applying = $state(false);
  let applyError = $state('');
  let progress = $state(null); // { done, total } while applying
  let timer = null;
  let seq = 0;

  const ids = $derived((findings.length ? findings : finding ? [finding] : []).map((f) => f.id));

  // What to call the selection: photos, videos, or files when both.
  const noun = $derived(mediaNoun((findings.length ? findings : finding ? [finding] : []).map((f) => f.members[0])));

  // Load the selection each time the dialog opens on a finding.
  let shownFor = null;
  $effect(() => {
    if (finding && finding !== shownFor) {
      shownFor = finding;
      info = null;
      infoError = '';
      plan = null;
      planKey = '';
      planError = '';
      applyError = '';
      mode = 'file';
      sign = '+';
      fields = { days: '', hours: '', minutes: '', seconds: '' };
      inspect(finding, ids);
    }
  });

  async function inspect(f, picked) {
    try {
      const res = await api('/api/changes/inspect', { method: 'POST', body: { action: 'set_date', finding_id: f.id, input: { ids: picked } } });
      if (f !== finding) return;
      info = res;
      const first = res.files.find((x) => !x.left);
      if (first?.no_date) {
        reference = '';
        actual = setDateWritePrefill(res.folder_date);
      } else pickReference(first?.rel_path ?? '');
    } catch (err) {
      if (f === finding) infoError = describeError(err);
    }
  }

  const files = $derived(info?.files ?? []);
  const settable = $derived(files.filter((f) => !f.left));
  // writing: every photo that can be set has no date, so one is written; mixed: some have one (the server refuses those together).
  const writing = $derived(settable.length > 0 && settable.every((f) => f.no_date));
  const mixed = $derived(settable.some((f) => f.no_date) && !writing);
  const single = $derived(files.length === 1);
  const ref = $derived(settable.find((f) => f.rel_path === reference) ?? null);
  const cameras = $derived(setDateCameras(files));
  const folderName = $derived(leaf(info?.folder ?? finding?.folder ?? ''));
  const reasonOf = $derived(new Map((findings.length ? findings : [finding]).filter(Boolean).map((f) => [f.id, f])));

  function pickReference(rel) {
    reference = rel;
    const f = (info?.files ?? []).find((x) => x.rel_path === rel && !x.left);
    actual = f ? setDatePrefill(info.folder_date, f.capture) : '';
  }

  const full = (v) => (v.length === 16 ? v + ':00' : v);
  // The shift, in seconds, or an error sentence.
  const amount = $derived.by(() => {
    if (mode === 'amount') return parseAmount({ sign, ...fields });
    if (!ref) return { error: single ? `This ${noun[0]}'s date can't be set here.` : `Pick one of the ${noun[1]}.` };
    const secs = actual ? secondsBetween(ref.capture, full(actual)) : NaN;
    if (Number.isNaN(secs)) return { error: 'Give the date and time it was really taken.' };
    if (secs === 0) return { error: 'That is the time it already reads.', hint: 'Enter when it was really taken.' };
    if (Math.abs(secs) > MAX_SHIFT) return { error: 'Shift by at most 100 years.' };
    return { seconds: secs };
  });
  const writeError = $derived(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$/.test(actual) ? '' : 'Give the date and time it was taken.');
  const input = $derived.by(() => {
    if (!info || !settable.length || mixed) return null;
    if (writing) return writeError ? null : { ids, date: full(actual) };
    if (amount.seconds === undefined) return null;
    const out = { ids, seconds: amount.seconds };
    if (mode === 'file') Object.assign(out, { reference: ref.rel_path, actual: full(actual) });
    return out;
  });
  const key = $derived(input ? JSON.stringify(input) : '');
  const current = $derived(!!plan && planKey === key && !previewing);
  const steps = $derived(shownSteps(plan?.steps ?? [], 8));
  const left = $derived(shiftLeft(plan?.left));
  const renamed = $derived((plan?.steps ?? []).filter((s) => s.to !== s.from).length);
  const n = $derived(plan?.steps.length ?? settable.length);

  // Ask for a plan a moment after the last edit.
  $effect(() => {
    const k = key;
    const body = input;
    clearTimeout(timer);
    if (!body) {
      plan = null;
      planError = '';
      return;
    }
    timer = setTimeout(() => preview(k, body), 300);
    return () => clearTimeout(timer);
  });

  async function preview(k, body) {
    const mine = ++seq;
    previewing = true;
    planError = '';
    try {
      const res = await api('/api/changes/preview', { method: 'POST', body: { action: 'set_date', finding_id: finding.id, input: body } });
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

  // Apply waits for every photo, so the change is polled for how far it
  // got meanwhile; a refusal, a lost connection or a stall ends in an
  // error here, never an endless "Setting…" (watchApply). A change that
  // did nothing keeps the dialog open with why; its plan can't be applied
  // again.
  async function apply() {
    applying = true;
    applyError = '';
    progress = null;
    const id = plan.id;
    try {
      const out = await watchApply({
        start: () => api(`/api/changes/${id}/apply`, { method: 'POST' }),
        poll: () => api(`/api/changes/${id}`),
        onProgress: (p) => (progress = p),
        stallMs: stallFor(Math.max(0, ...plan.steps.map((s) => s.size ?? 0))),
      });
      const res = out.result ?? resultOf(out.changeset);
      const t = changeToast('Applied', res);
      plan = null;
      ondone?.();
      if (t.kind === 'bad') {
        applyError = t.text;
        return;
      }
      toast(t.text, t.kind, t.kind === 'ok' ? 7000 : 12000);
      onclose();
    } catch (err) {
      applyError = describeError(err);
      // It may still be running, or the server has settled it already
      // (a 5xx): either way this preview can't be applied again.
      if (err instanceof WatchError || err?.status >= 500) plan = null;
    } finally {
      applying = false;
      progress = null;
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

<Dialog open={!!finding} title={ids.length === 1 ? 'Set capture date' : 'Set capture dates'} onclose={close} busy={applying}>
  {#if finding}
    {#if !single}
      <p class="muted small lead">{plural(ids.length, ...noun)} in {folderName}.
        {writing ? 'They get the date you give, a second apart in name order, so they keep their order.' : `Every ${noun[0]} moves by the same amount, so the time between them is kept.`}</p>
    {/if}
    {#if infoError}
      <div class="note bad" role="alert">{infoError}</div>
    {:else if !info}
      <p class="muted small">Loading the {single ? noun[0] : noun[1]}…</p>
    {:else}
      {#if writing}
        <div class="ref write">
          <div class="rthumb"><Thumb sha={settable[0].sha256} kind={settable[0].kind} /></div>
          <div class="rpick">
            <span class="mono name">{settable.length === 1 ? leaf(settable[0].rel_path) : `${leaf(settable[0].rel_path)} and ${plural(settable.length - 1, 'more', 'more')}`}</span>
            <p class="small reads">{settable.length === 1 ? 'It has no date inside it.' : 'They have no date inside them.'} <span class="pill warn">No date</span></p>
            <p class="small reads">{settable.length === 1 ? 'It was taken at:' : 'The first, by name, was taken at:'}</p>
            <input class="dt" type="datetime-local" step="1" bind:value={actual} aria-label={settable.length === 1 ? `When ${leaf(settable[0].rel_path)} was taken` : 'When the first photo was taken'} />
            {#if info.folder_date}<p class="muted small reads">Prefilled with the folder's date at noon.</p>{/if}
          </div>
        </div>
      {:else}
        <fieldset class="dests how">
          <legend class="f">How far</legend>
          <label class="dest"><input type="radio" bind:group={mode} value="file" /> <span>{single ? 'When it was really taken' : `From one of these ${noun[1]}`}</span></label>
          {#if mode === 'file' && settable.length}
            <div class="amount target">
              <div class="ref">
                {#if ref}<div class="rthumb"><Thumb sha={ref.sha256} kind={ref.kind} /></div>{/if}
                <div class="rpick">
                  {#if single}
                    <span class="mono name">{leaf(ref?.rel_path ?? '')}</span>
                  {:else}
                    <label class="muted small" for="sd-ref">{noun[0] === 'photo' ? 'Photo' : noun[0] === 'video' ? 'Video' : 'File'}</label>
                    <select id="sd-ref" value={reference} onchange={(e) => pickReference(e.currentTarget.value)}>
                      {#each settable as f (f.rel_path)}<option value={f.rel_path}>{leaf(f.rel_path)} · {formatCapture(f.capture)}</option>{/each}
                    </select>
                  {/if}
                  {#if ref}
                    <p class="small reads">It reads <span class="mono">{formatCapture(ref.capture)}</span>
                      {#if reasonOf.get(ref.finding_id)}{' '}<span class="pill warn">{dateReason(reasonOf.get(ref.finding_id))}</span>{/if}</p>
                    <p class="small reads">It was really taken at:</p>
                  {/if}
                  <input class="dt" type="datetime-local" step="1" bind:value={actual} aria-label="When {leaf(reference)} was really taken" />
                  {#if info.folder_date}<p class="muted small reads">Prefilled with the folder's date and the {noun[0]}'s own time.</p>{/if}
                </div>
              </div>
            </div>
          {/if}
          <label class="dest"><input type="radio" bind:group={mode} value="amount" /> <span>By an amount</span></label>
          {#if mode === 'amount'}
            <div class="amount">
              <div class="sign" role="group" aria-label="Direction">
                <button class="btn" class:primary={sign === '+'} aria-pressed={sign === '+'} onclick={() => (sign = '+')} aria-label="+ (later)">+</button>
                <button class="btn" class:primary={sign === '-'} aria-pressed={sign === '-'} onclick={() => (sign = '-')} aria-label="− (earlier)">−</button>
              </div>
              {#each [['days', 'Days'], ['hours', 'Hours'], ['minutes', 'Minutes'], ['seconds', 'Seconds']] as [k, label] (k)}
                <label class="num"><span class="muted small">{label}</span>
                  <input type="text" inputmode="numeric" placeholder="0" bind:value={fields[k]} /></label>
              {/each}
            </div>
          {/if}
        </fieldset>
      {/if}

      {#if !writing && cameras.length > 1}
        <div class="note warn">These come from {cameras.length} cameras ({cameras.join(', ')}). One shift fits {cameras.length === 2 ? 'both only if both clocks were' : 'them all only if every clock was'} off by the same amount.</div>
      {/if}

      <div class="status small" aria-live="polite">
        {#if !settable.length}
          <span class="field-error">{single ? `This ${noun[0]}'s date can't be set here.` : `None of these ${noun[1]}' dates can be set here.`}</span>
        {:else if mixed}
          <span class="field-error">Set photos with no date apart from photos that have one: select only one kind.</span>
        {:else if writing && writeError}
          <span class="field-error">{writeError}</span>
        {:else if !writing && amount.hint && ref && actual.slice(0, 19) === ref.capture.slice(0, 19)}
          <span class="muted">{amount.hint}</span>
        {:else if !writing && amount.error && (mode === 'file' || Object.values(fields).some((v) => v.trim()))}
          <span class="field-error">{amount.error}</span>
        {:else if previewing}
          <span class="muted">Working out the new {single ? 'date' : 'dates'}…</span>
        {:else if current && writing}
          <span>Dated <b>{formatCapture(full(actual))}</b>{plan.steps.length > 1 ? ', a second apart' : ''}: {plural(plan.steps.length, 'photo', 'photos')}.</span>
        {:else if current}
          <span>Set by <b>{formatShift(amount.seconds)}</b>: {plural(plan.steps.length, ...noun)}{renamed ? `, ${renamed} renamed to the new time` : ''}.</span>
        {/if}
      </div>
      {#if planError}<div class="note bad" role="alert">{planError}</div>{/if}
      {#if current}
        <ul class="steps inset" aria-label="Old and new capture dates">
          {#each steps.shown as s (s.seq)}
            <li>
              <span class="mono name">{leaf(s.from)}{#if s.to !== s.from}{' '}<span class="arrow" aria-label="renamed to">→</span> {leaf(s.to)}{/if}</span>
              <span class="mono muted when">{s.note}</span>
            </li>
          {/each}
        </ul>
        {#if steps.more}<p class="muted small">and {plural(steps.more, 'more', 'more')}.</p>{/if}
        {#each left as l (l.reason)}<p class="muted small">{plural(l.n, 'file is', 'files are')} left alone: {l.reason}</p>{/each}
        <div class="note warn">
          {#if writing}
            {plan.steps.length === 1 ? 'The file’s contents are' : 'The files’ contents are'} rewritten: a capture date (EXIF DateTimeOriginal and CreateDate) is written into {plan.steps.length === 1 ? 'it' : 'each'}, and nothing else in {plan.steps.length === 1 ? 'it' : 'them'} changes.
          {:else}
            {plan.steps.length === 1 ? 'The file’s contents are' : 'The files’ contents are'} rewritten: every date and time inside {plan.steps.length === 1 ? 'it' : 'them'} moves by {formatShift(amount.seconds)} (GPS times stay: they come from the satellites).
          {/if}
          {#if plan.steps.length === 1}
            The original ({formatBytes(planBytes(plan))}) goes to quarantine as a “Set date” batch and waits there until you purge it; until then, Revert on the Fixed tab brings it back.
          {:else}
            The originals ({formatBytes(planBytes(plan))}) go to quarantine as a “Set date” batch and wait there until you purge them; until then, Revert on the Fixed tab brings them back.
          {/if}
        </div>
        <p class="muted small">If the new dates fall outside {folderName}'s date, Folder/date mismatch lists the folder at its next run.</p>
      {/if}
      {#if applying}
        <p class="small" aria-live="polite">{progress ? `${progress.done} of ${plural(progress.total, ...noun)} done.` : 'Starting…'} Each file is rewritten and checked before its original goes to quarantine.</p>
      {/if}
      {#if applyError}<div class="note bad" role="alert">{applyError}</div>{/if}
    {/if}
  {/if}
  {#snippet actions()}
    <button class="btn" onclick={close} disabled={applying}>Cancel</button>
    <button class="btn primary" onclick={apply} disabled={!current || applying}>{applying ? (progress ? `Setting ${progress.done} of ${progress.total}…` : 'Setting…') : n === 1 ? 'Set date' : `Set ${n} dates`}</button>
  {/snippet}
</Dialog>

<style>
  .lead { margin-top: 0; }
  fieldset { border: 0; padding: 0; margin: 0 0 10px; min-width: 0; }
  legend { padding: 0; margin-bottom: 2px; }
  .dests { display: grid; gap: 2px; }
  .dest { display: flex; gap: 10px; align-items: center; min-height: var(--hit); cursor: pointer; overflow-wrap: anywhere; }
  .amount { display: grid; grid-template-columns: auto repeat(4, minmax(0, 1fr)); gap: 8px; align-items: end; margin: 0 0 8px 28px; }
  .amount.target { display: block; }
  .ref.write { margin-bottom: 10px; }
  .ref { display: grid; grid-template-columns: 96px minmax(0, 1fr); gap: 12px; align-items: start; }
  .rthumb { width: 96px; }
  .rpick { display: grid; gap: 4px; min-width: 0; }
  .rpick .name { overflow-wrap: anywhere; font-size: 13px; }
  .reads { margin: 2px 0 0; }
  select { width: 100%; min-width: 0; }
  .sign { display: flex; gap: 4px; }
  .sign .btn { min-width: var(--hit); justify-content: center; padding: 0; }
  .num { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
  .num input { background: var(--field); color: var(--text); border: 1px solid var(--field-line); border-radius: 8px; padding: 8px 11px; font: inherit; width: 100%; min-height: var(--hit); box-sizing: border-box; }
  .dt { background: var(--field); color: var(--text); border: 1px solid var(--field-line); border-radius: 8px; padding: 8px 11px; font: inherit; width: 100%; min-height: var(--hit); box-sizing: border-box; }
  @media (pointer: coarse) { .num input, .dt { font-size: 16px; } } /* as app.css: iOS Safari zooms into smaller fields */
  .status { min-height: 1.4em; margin: 4px 0 8px; }
  .steps { list-style: none; padding: 0; margin: 0 0 6px; max-height: 32dvh; overflow: auto; }
  .steps li { display: grid; gap: 2px; padding: 6px 12px; }
  .steps .name, .steps .when { overflow-wrap: anywhere; font-size: 12px; }
  @media (max-width: 760px) {
    .amount { grid-template-columns: repeat(2, minmax(0, 1fr)); margin-left: 0; }
    .sign { grid-column: 1 / -1; }
    .sign .btn { flex: 1; }
    .ref { grid-template-columns: 72px minmax(0, 1fr); }
    .rthumb { width: 72px; }
  }
</style>
