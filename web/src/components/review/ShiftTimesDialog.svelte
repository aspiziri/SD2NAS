<script>
  // Shift times (MYPR-588), from a Folder/date mismatch card, or a GPS clock
  // mismatch's (action: shift_clock), where the check knows how far: one camera's
  // clock was wrong, so its files' capture dates are shifted inside the
  // files. The dialog lists the folder's dated files by camera (POST
  // /api/changes/inspect); the owner picks the camera, then one of its
  // files and when it was really taken (or types the shift). Every edit
  // asks the server for a plan (POST /api/changes/preview), shown as each
  // file's old and new capture time and name; Apply runs exactly that plan.
  // The files' contents are rewritten, so the dialog says so: the originals
  // wait in quarantine until purged, and Revert brings them back.
  import { api } from '../../lib/api.js';
  import { describeError, plural } from '../../lib/messages.js';
  import { formatBytes, formatCapture } from '../../lib/format.js';
  import { toast } from '../../lib/toast.svelte.js';
  import { parseAmount, secondsBetween, shiftWall, MAX_SHIFT } from '../../lib/shift.js';
  import { watchApply, resultOf, stallFor, WatchError } from '../../lib/applywatch.js';
  import { leaf, changeToast, formatShift, shiftCameraLine, shiftLeft, noGPSLine, clockAheadNote, planBytes, shownSteps } from '../../lib/checks.js';
  import Dialog from '../Dialog.svelte';
  import Thumb from '../Thumb.svelte';

  let { finding, action = 'shift_times', onclose, ondone } = $props();
  const clock = $derived(action === 'shift_clock');

  let info = $state(null); // the server's ShiftInspect
  let infoError = $state('');
  let camera = $state(0); // index into info.cameras
  let mode = $state('file'); // 'file' | 'amount'
  let reference = $state(''); // rel_path of the picked file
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

  // Load the folder's cameras each time the dialog opens on a finding.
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
      inspect(finding);
    }
  });

  async function inspect(f) {
    try {
      const res = await api('/api/changes/inspect', { method: 'POST', body: { action, finding_id: f.id, input: {} } });
      if (f !== finding) return;
      info = res;
      pickCamera(0);
    } catch (err) {
      if (f === finding) infoError = describeError(err);
    }
  }

  const cams = $derived(info?.cameras ?? []);
  const cam = $derived(cams[camera] ?? null);
  const shiftable = $derived((cam?.files ?? []).filter((f) => !f.left));
  const ref = $derived(shiftable.find((f) => f.rel_path === reference) ?? null);

  function pickCamera(i) {
    camera = i;
    const can = (info?.cameras?.[i]?.files ?? []).filter((f) => !f.left);
    pickReference((can.find((f) => !f.no_gps) ?? can[0])?.rel_path ?? '');
  }

  function pickReference(rel) {
    reference = rel;
    const f = shiftable.find((x) => x.rel_path === rel);
    actual = f ? shiftWall(f.capture, info.suggest ?? 0) : '';
  }

  // The shift, in seconds, or an error sentence.
  const amount = $derived.by(() => {
    if (mode === 'amount') return parseAmount({ sign, ...fields });
    if (!ref) return { error: 'Pick one of its files.' };
    const secs = actual ? secondsBetween(ref.capture, actual.length === 16 ? actual + ':00' : actual) : NaN;
    if (Number.isNaN(secs)) return { error: 'Give the date and time it was really taken.' };
    if (secs === 0) return { error: 'That is the time it already reads.', hint: 'Enter when it was really taken.' };
    if (Math.abs(secs) > MAX_SHIFT) return { error: 'Shift by at most 100 years.' };
    return { seconds: secs };
  });
  const input = $derived.by(() => {
    if (!cam || amount.seconds === undefined) return null;
    const out = { camera: cam.camera, seconds: amount.seconds };
    if (mode === 'file') Object.assign(out, { reference: ref.rel_path, actual: actual.length === 16 ? actual + ':00' : actual });
    return out;
  });
  const key = $derived(input ? JSON.stringify(input) : '');
  const current = $derived(!!plan && planKey === key && !previewing);
  // A GPS clock shift can take a photo along that was right (clockAheadNote), so its list is never cut short.
  const steps = $derived(shownSteps(plan?.steps ?? [], clock ? Infinity : 8));
  // On a GPS clock finding which files stay doesn't depend on the shift, so that shows at once.
  const left = $derived(shiftLeft(clock ? (cam?.files ?? []).filter((f) => f.left).map((f) => ({ reason: f.left })) : plan?.left));
  const renamed = $derived((plan?.steps ?? []).filter((s) => s.to !== s.from).length);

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
      const res = await api('/api/changes/preview', { method: 'POST', body: { action, finding_id: finding.id, input: body } });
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

  // Apply waits for every file, so the change is polled for how far it
  // got meanwhile; a refusal, a lost connection or a stall ends in an
  // error here, never an endless "Shifting…" (watchApply).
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
      toast(t.kind === 'bad' ? t.text : `${t.text} ${clock ? 'Run the check again to compare them with GPS time.' : "Run the check again to see the folder's new suggestion."}`, t.kind, t.kind === 'ok' ? 7000 : 12000);
      plan = null;
      ondone?.();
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

<Dialog open={!!finding} title="Shift times" sub={finding ? leaf(finding.folder) : ''} onclose={close} busy={applying}>
  {#if finding}
    <p class="muted small lead">{clock ? 'If this camera’s clock was wrong, correct it here: its' : "Pick the camera whose clock was wrong. Its"} files' capture dates are corrected inside the files, by the same amount.</p>
    {#if infoError}
      <div class="note bad" role="alert">{infoError}</div>
    {:else if !info}
      <p class="muted small">Loading the folder's files…</p>
    {:else}
      <fieldset class="dests">
        <legend class="f">Camera</legend>
        <div class="inset cams">
        {#each cams as c, i (c.camera)}
          <label class="dest"><input type="radio" name="st-camera" checked={camera === i} onchange={() => pickCamera(i)} disabled={c.shiftable === 0} />
            <span>{shiftCameraLine(c)}</span></label>
        {/each}
        </div>
      </fieldset>

      {#if cam && !shiftable.length}
        <div class="note">None of its files can be shifted here. {shiftLeft(cam.files.map((f) => ({ reason: f.left }))).map((l) => l.reason).join(' ')}</div>
      {:else if clock}
        {#each left as l (l.reason)}<p class="muted small stay">{plural(l.n, 'file is', 'files are')} left alone: {l.reason}</p>{/each}
        {#if noGPSLine(cam?.files)}<div class="note warn">{noGPSLine(cam.files)}</div>{/if}
      {/if}
      <fieldset class="dests how" disabled={!shiftable.length}>
        <legend class="f">How far</legend>
        <label class="dest"><input type="radio" bind:group={mode} value="file" /> <span>From one of its files</span></label>
        {#if mode === 'file' && shiftable.length}
          <div class="amount target">
            <div class="ref">
              {#if ref}<div class="rthumb"><Thumb sha={ref.sha256} kind={ref.kind} /></div>{/if}
              <div class="rpick">
                <label class="muted small" for="st-ref">File</label>
                <select id="st-ref" value={reference} onchange={(e) => pickReference(e.currentTarget.value)}>
                  {#each shiftable as f (f.rel_path)}<option value={f.rel_path}>{leaf(f.rel_path)} · {formatCapture(f.capture)}</option>{/each}
                </select>
                {#if ref}<p class="small" style="margin:6px 0 0">It reads <span class="mono">{formatCapture(ref.capture)}</span>. It was really taken at:</p>{/if}
                <input class="dt" type="datetime-local" step="1" bind:value={actual} aria-label="When {leaf(reference)} was really taken" />
                {#if info.suggest && amount.seconds === info.suggest}<p class="muted small" style="margin:0">Worked out from the photos’ GPS time.</p>{/if}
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

      <div class="status small" aria-live="polite">
        {#if amount.hint && ref && actual.slice(0, 19) === ref.capture.slice(0, 19)}
          <span class="muted">{amount.hint}</span>
        {:else if amount.error && (mode === 'file' || Object.values(fields).some((v) => v.trim()))}
          <span class="field-error">{amount.error}</span>
        {:else if previewing}
          <span class="muted">Working out the new times…</span>
        {:else if current}
          <span>Shift by <b>{formatShift(amount.seconds)}</b>: {plural(plan.steps.length, 'file', 'files')}{renamed ? `, ${renamed} renamed to the new time` : ''}.</span>
        {/if}
      </div>
      {#if planError}<div class="note bad" role="alert">{planError}</div>{/if}
      {#if current}
        {#if clock && clockAheadNote(amount.seconds)}<div class="note warn">{clockAheadNote(amount.seconds)}</div>{/if}
        <ul class="steps inset" aria-label="Old and new capture times">
          {#each steps.shown as s (s.seq)}
            <li>
              <span class="mono name">{leaf(s.from)}{#if s.to !== s.from}{' '}<span class="arrow" aria-label="renamed to">→</span> {leaf(s.to)}{/if}</span>
              <span class="mono muted when">{s.note}</span>
            </li>
          {/each}
        </ul>
        {#if steps.more}<p class="muted small">and {plural(steps.more, 'more', 'more')}.</p>{/if}
        {#if !clock}{#each left as l (l.reason)}<p class="muted small">{plural(l.n, 'file is', 'files are')} left alone: {l.reason}</p>{/each}{/if}
        <div class="note warn">
          The files' contents are rewritten: every date and time inside them moves by {formatShift(amount.seconds)} (GPS times stay: they come from the satellites).
          The originals ({formatBytes(planBytes(plan))}) go to quarantine as a “Shift times” batch and wait there until you purge them; until then, Revert on the Fixed tab brings them back.
        </div>
        <p class="muted small">Afterwards, run the check again{clock ? '' : ": the folder's suggestion follows the corrected dates"}. Immich and Frameleaf read the files again at their next scan. Large videos take a while.</p>
      {/if}
      {#if applying}
        <p class="small" aria-live="polite">{progress ? `${progress.done} of ${plural(progress.total, 'file', 'files')} done.` : 'Starting…'} Each file is rewritten and checked before its original goes to quarantine.</p>
      {/if}
      {#if applyError}<div class="note bad" role="alert">{applyError}</div>{/if}
    {/if}
  {/if}
  {#snippet actions()}
    <button class="btn" onclick={close} disabled={applying}>Cancel</button>
    <button class="btn primary" onclick={apply} disabled={!current || applying}>{applying ? (progress ? `Shifting ${progress.done} of ${progress.total}…` : 'Shifting…') : current ? `Shift ${plural(plan.steps.length, 'file', 'files')}` : 'Shift'}</button>
  {/snippet}
</Dialog>

<style>
  .lead { margin-top: 0; }
  .stay { margin: 0 0 6px; }
  fieldset { border: 0; padding: 0; margin: 0 0 10px; min-width: 0; }
  legend { padding: 0; margin-bottom: 2px; }
  .dests { display: grid; gap: 2px; }
  .dest { display: flex; gap: 10px; align-items: center; min-height: var(--hit); cursor: pointer; overflow-wrap: anywhere; }
  .amount { display: grid; grid-template-columns: auto repeat(4, minmax(0, 1fr)); gap: 8px; align-items: end; margin: 0 0 8px 28px; }
  .amount.target { display: block; }
  .ref { display: grid; grid-template-columns: 96px minmax(0, 1fr); gap: 12px; align-items: start; }
  .rthumb { width: 96px; }
  .rpick { display: grid; gap: 4px; min-width: 0; }
  select { width: 100%; min-width: 0; }
  .sign { display: flex; gap: 4px; }
  .sign .btn { min-width: var(--hit); justify-content: center; padding: 0; }
  .num { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
  .num input { background: var(--field); color: var(--text); border: 1px solid var(--field-line); border-radius: 8px; padding: 8px 11px; font: inherit; width: 100%; min-height: var(--hit); box-sizing: border-box; }
  .dt { background: var(--field); color: var(--text); border: 1px solid var(--field-line); border-radius: 8px; padding: 8px 11px; font: inherit; width: 100%; min-height: var(--hit); box-sizing: border-box; }
  @media (pointer: coarse) { .num input, .dt { font-size: 16px; } } /* as app.css: iOS Safari zooms into smaller fields */
  .status { min-height: 1.4em; margin: 4px 0 8px; }
  /* Tidy 2.12: the camera choice and the preview are insets. */
  .cams { padding: 0 12px; }
  .cams .dest + .dest { border-top: 1px solid var(--line-soft); }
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
