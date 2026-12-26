<script>
  // One check's findings (screens 03, 05–08): Open/Possible/Dismissed/Fixed
  // chips, the selection bar, and the check's own layout
  // (components/review/*). A check's actions (MYPR-586: the findings list
  // them while archive changes are on) open their dialog from ACTION_DIALOGS;
  // the Fixed tab and Revert are the same for every check.
  import { onMount, untrack } from 'svelte';
  import { api } from '../lib/api.js';
  import { live } from '../lib/live.svelte.js';
  import { formatBytes, formatCount, formatWhen } from '../lib/format.js';
  import { describeError, plural } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import { prune } from '../lib/selection.js';
  import {
    CHECKS, checkTitle, checkState, progressPercent, runProblem, groupByFolder, defaultKeep, removals, removalBytes,
    removalCount, actionToast, localDay, leadOf, handledCount, changeToast, bare, setDatePick, setDateNote, changeFindings, revertSteps,
    openGroups, handledLine, reviewPhotos, photoKey, dirOf, emptyLine, emptyTitle, noVerdict, unreadLine, problemClass, runLabel, coverageLine, uncheckedLine,
  } from '../lib/checks.js';
  import SelectionBar from '../components/SelectionBar.svelte';
  import Dialog from '../components/Dialog.svelte';
  import Lightbox from '../components/Lightbox.svelte';
  import DuplicatesList from '../components/review/DuplicatesList.svelte';
  import BrokenList from '../components/review/BrokenList.svelte';
  import SilentList from '../components/review/SilentList.svelte';
  import PairsList from '../components/review/PairsList.svelte';
  import DatesList from '../components/review/DatesList.svelte';
  import FormatsList from '../components/review/FormatsList.svelte';
  import StrayList from '../components/review/StrayList.svelte';
  import MismatchList from '../components/review/MismatchList.svelte';
  import ClockList from '../components/review/ClockList.svelte';
  import FixedList from '../components/review/FixedList.svelte';
  import RenameFolderDialog from '../components/review/RenameFolderDialog.svelte';
  import NamesList from '../components/review/NamesList.svelte';
  import RenameFilesDialog from '../components/review/RenameFilesDialog.svelte';
  import ShiftTimesDialog from '../components/review/ShiftTimesDialog.svelte';
  import SetDateDialog from '../components/review/SetDateDialog.svelte';

  // Each action's dialog, by action id: a new action adds its dialog here.
  const ACTION_DIALOGS = { rename_folder: RenameFolderDialog, rename_files: RenameFilesDialog, rename_files_anyway: RenameFilesDialog, shift_times: ShiftTimesDialog, shift_clock: ShiftTimesDialog,
    set_date: SetDateDialog };

  let { id } = $props();
  const meta = $derived(CHECKS[id]);

  let chip = $state('open'); // open | possible | dismissed | fixed
  let data = $state(null); // GET /api/checks/{id}/findings
  let shownChip = $state('open');
  let error = $state('');
  let gone = $state(false);
  let selected = $state(new Set()); // finding ids
  let keep = $state({}); // finding id → the rel_path kept (duplicates; HEIC/JPG Swap)
  let preselected = false;
  let ctl = null;

  let confirm = $state(false); // the quarantine dialog
  let working = $state(false);
  let dialogError = $state('');
  let action = $state(null); // { id, finding, findings? }: the open action dialog (findings: Set date's selection)
  let reverting = $state(null); // the fixed finding whose Revert is being confirmed
  let report = $state(''); // Old file names: the dry-run report, once opened
  let reportError = $state('');

  async function load(c) {
    ctl?.abort();
    const mine = (ctl = new AbortController());
    try {
      const state = c === 'dismissed' || c === 'fixed' ? c : 'open';
      const res = await api(`/api/checks/${id}/findings?state=${state}`, { signal: mine.signal });
      if (mine.signal.aborted) return;
      const fresh = data === null || shownChip !== c;
      data = res;
      shownChip = c;
      error = '';
      const ids = res.findings.map((f) => f.id);
      const next = { ...defaultKeep(res.findings) };
      for (const f of res.findings) if (keep[f.id] && f.members.some((m) => m.rel_path === keep[f.id])) next[f.id] = keep[f.id];
      keep = next;
      selected = prune(selected, ids);
      if (fresh && !preselected && c === 'open' && meta?.preselect) {
        preselected = true;
        selected = new Set(res.findings.filter((f) => !f.possible).map((f) => f.id));
      }
    } catch (err) {
      if (err.name === 'AbortError' || mine.signal.aborted) return;
      if (err.status === 404) gone = true;
      error = describeError(err);
    }
  }

  // Load on mount, when the chip changes, and whenever the checks' version moves on.
  let lastChip = '';
  $effect(() => {
    const c = chip;
    const version = live.checks.version;
    untrack(() => {
      if (c !== lastChip || data === null || (version !== 0 && version !== data.version)) {
        if (c !== lastChip) selected = new Set();
        lastChip = c;
        load(c);
      }
    });
  });
  $effect(() => () => ctl?.abort());

  const sum = $derived(live.checks.checks.find((c) => c.id === id) ?? data?.check ?? null);
  const st = $derived(live.checks.version !== 0 ? live.checks : null);
  const state = $derived(checkState(st, id));
  const running = $derived(st?.running?.check === id ? st.running : null);
  const all = $derived(data?.findings ?? []);
  const shown = $derived(shownChip === 'possible' ? all.filter((f) => f.possible) : all);
  const order = $derived(shown.map((f) => f.id));
  const groups = $derived(groupByFolder(shown));
  const items = $derived(removals(shown, selected, keep));
  const bytes = $derived(removalBytes(shown, items));
  const count = $derived(selected.size);
  const canQuarantine = $derived(!!meta?.quarantine && shownChip !== 'dismissed' && shownChip !== 'fixed');
  const checkActions = $derived(data?.actions ?? []);
  const changes = $derived(!!data?.changes);
  const showFixed = $derived((sum?.fixed ?? 0) > 0 || checkActions.length > 0 || chip === 'fixed');
  const ActionDialog = $derived(action ? ACTION_DIALOGS[action.id] : null);
  const problem = $derived(sum ? runProblem(sum) : '');
  // Set date (MYPR-608): on the Open tab while changes are on, one photo's row or one folder's selection.
  const setDate = $derived(id === 'bad_dates' && shownChip === 'open' ? (checkActions.find((a) => a.id === 'set_date') ?? null) : null);
  const datePick = $derived(setDate ? setDatePick(shown, selected) : null);

  function toggle(fid) {
    const s = new Set(selected);
    if (s.has(fid)) s.delete(fid);
    else s.add(fid);
    selected = s;
  }
  function setSelected(s) {
    selected = s;
  }
  function setKeep(fid, rel) {
    keep = { ...keep, [fid]: rel };
  }
  function setKeeps(next) {
    keep = next;
  }

  async function runNow() {
    try {
      const res = await api(`/api/checks/${id}/run`, { method: 'POST' });
      toast(res?.queued ? `${checkTitle(id)} is running. ${meta.resumes ? 'What it finds shows up here as it goes.' : 'The list refreshes when it finishes.'}` : 'It is already queued or running.', res?.queued ? 'ok' : 'warn');
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    }
  }

  async function setState(path, verb) {
    working = true;
    try {
      const res = await api(`/api/checks/${id}/${path}`, { method: 'POST', body: { ids: [...selected] } });
      toast(`${verb} ${plural(res.changed, 'finding', 'findings')}.`, 'ok');
      selected = new Set();
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    } finally {
      working = false;
      load(shownChip);
    }
  }

  // setIds dismisses (or opens again) findings without touching the selection:
  // Dismiss folder, and the Dismissed tab's Open folder again and Open again.
  async function setIds(path, verb, ids) {
    try {
      const res = await api(`/api/checks/${id}/${path}`, { method: 'POST', body: { ids } });
      toast(`${verb} ${plural(res.changed, 'finding', 'findings')}.`, 'ok');
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    } finally {
      load(shownChip);
    }
  }

  const dismissIds = (ids) => setIds('dismiss', 'Dismissed', ids);
  const openIds = (ids) => setIds('undismiss', 'Opened again', ids);

  async function quarantine() {
    working = true;
    dialogError = '';
    try {
      const res = await api(`/api/checks/${id}/quarantine`, { method: 'POST', body: { items } });
      const t = actionToast('Quarantined', res, noun);
      toast(t.text, t.kind, t.kind === 'ok' ? 4000 : 9000);
      confirm = false;
      selected = new Set();
    } catch (err) {
      dialogError = describeError(err);
    } finally {
      working = false;
      load(shownChip);
    }
  }

  function openAction(actionId, finding) {
    if (ACTION_DIALOGS[actionId]) action = { id: actionId, finding };
  }
  const openSetDate = (findings) => (action = { id: 'set_date', finding: findings[0], findings });

  // setNever records (or forgets) "never rename files in this folder" for an Old file names finding.
  async function setNever(f, never) {
    try {
      await api('/api/checks/old_names/never', { method: 'POST', body: { id: f.id, never } });
      toast(never ? 'Files in this folder won’t be renamed. It moved to Dismissed.' : 'Files in this folder can be renamed again.', 'ok');
    } catch (err) {
      toast(describeError(err), 'warn', 6000);
    } finally {
      load(shownChip);
    }
  }

  async function loadReport(e) {
    if (!e.currentTarget.open) return;
    reportError = '';
    try {
      report = (await api('/api/checks/old_names/report')).report;
    } catch (err) {
      reportError = describeError(err);
    }
  }

  async function revert() {
    working = true;
    dialogError = '';
    try {
      const res = await api(`/api/changes/${reverting.change.id}/revert`, { method: 'POST' });
      const t = changeToast('Reverted', res);
      toast(t.text, t.kind, t.kind === 'ok' ? 4000 : 9000);
      reverting = null;
    } catch (err) {
      dialogError = describeError(err);
    } finally {
      working = false;
      load(shownChip);
    }
  }

  const moving = $derived(removalCount(items));
  const noun = $derived(meta?.nounFor ? meta.nounFor(items) : (meta?.noun ?? ['file', 'files']));
  const nounN = (n) => plural(n, ...noun);
  const inSession = $derived(shown.filter((f) => selected.has(f.id) && f.capture_one).length);

  // A check whose findings are grouped: the summary's group counts as links to their sections (the list's grp-* ids).
  const jumps = $derived(sum ? openGroups(sum) : []);
  function jump(e, key) {
    const el = document.getElementById(`grp-${key}`);
    if (!el) return; // that section isn't on this tab: let the link do nothing
    e.preventDefault();
    el.scrollIntoView({ block: 'start' });
  }
  const lead = $derived(meta ? leadOf(meta, changes, checkActions) : '');

  // A thumbnail shows its photo full screen (MYPR-616), stepping through the
  // list's photos as they were when it opened: a refresh doesn't move it.
  // As on the Folder page, Back closes it.
  let viewing = $state([]); // reviewPhotos when the viewer opened
  let folded = $state(new Set()); // Bad capture dates, Stray photos: the folders folded away
  let open = $state(-1); // index into viewing; -1 = none
  onMount(() => {
    if (history.state?.lightbox) history.back();
  });
  function view(f, m) {
    if (open >= 0) return;
    const photos = reviewPhotos(id, shown, folded);
    const i = photos.findIndex((x) => x.key === photoKey(f, m));
    if (i < 0) return;
    viewing = photos;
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
</script>

<svelte:window {onpopstate} />

{#snippet crumbs()}<nav class="crumbs" aria-label="Breadcrumb"><a href="/archive">Archive</a><span aria-hidden="true">/</span><a href="/archive/checks">Checks</a></nav>{/snippet}
{#if !meta}
  <header class="pagehead">
    {@render crumbs()}
    <h1>No such check</h1>
    <p class="sub">There is no check called <span class="mono">{id}</span>. <a href="/archive/checks">See the checks</a></p>
  </header>
{:else}
  <header class="pagehead">
  {@render crumbs()}
  <div class="titlerow">
    <h1>{checkTitle(id)}</h1>
    <div class="acts">
      <button class="btn" disabled={state !== 'idle'} onclick={runNow}>{state === 'queued' ? 'Queued' : state === 'idle' ? runLabel(sum) : 'Running…'}</button>
    </div>
  </div>
  <p class="sub">
    {#if sum && !sum.open && noVerdict(sum)}
      {noVerdict(sum)} {formatWhen(sum.last.finished_at)}
    {:else if sum?.last || sum?.open}
      {#if jumps.length}
        {plural(sum.open, ...meta.unit)}:{' '}{#each jumps as x, i (x.key)}{#if i}{' · '}{/if}<a class="jump" href="#grp-{x.key}" onclick={(e) => jump(e, x.key)}>{x.title}&nbsp;{formatCount(x.n)}</a>{/each}
      {:else}
        {meta.summary ? meta.summary(sum, all) : plural(sum.open, ...meta.unit)}
      {/if}
      · {sum.last ? `last run ${formatWhen(sum.last.finished_at)}` : 'not run yet'}
    {:else}
      This check hasn't run yet.
    {/if}
  </p>
  {#if lead && meta.leadClass !== 'warn'}<p class="hint">{lead}</p>{/if}
</header>

  {#if lead && meta.leadClass === 'warn'}<div class="note warn">{lead}</div>{/if}
  {#if id === 'old_names' && sum?.last}
    <details class="card flush report" ontoggle={loadReport}>
      <summary>
        <span class="chev" aria-hidden="true">›</span>
        <span class="t">Dry-run report: tiers, the name patterns found, and every folder</span>
        {#if report}<a class="btn link" href="/api/checks/old_names/report?download=1" download>Download as text</a>{/if}
      </summary>
      <div class="card-body">
        {#if reportError}<div class="note bad" role="alert">{reportError}</div>{/if}
        {#if report}
          <pre class="mono small">{report}</pre>
        {:else if !reportError}
          <p class="muted small">Loading…</p>
        {/if}
      </div>
    </details>
  {/if}
  {#if running}
    <div class="note">This check is running{progressPercent(running) !== null ? ` (${progressPercent(running)}%)` : ''}. {meta.resumes ? 'What it has found so far is listed below.' : 'The list below is from the last run and refreshes when it finishes.'}</div>
  {:else if (meta.resumes || meta.rereads) && sum && coverageLine(sum)}
    <div class="note">{coverageLine(sum)}</div>
  {/if}
  {#if !running && uncheckedLine(sum)}<p class="hint">{uncheckedLine(sum)}</p>{/if}
  {#if problem}<div class="note {problemClass(sum)}">{problem}</div>{/if}
  {#if unreadLine(sum)}<div class="note warn">{unreadLine(sum)}</div>{/if}
  {#if error && !gone}<div class="note bad" role="alert">{data ? "Couldn't refresh the list: " : ''}{error}</div>{/if}

  <!-- The views of the list (Tidy 2.2): tabs, with the selection prompt and Select all on the
       same row. It stays at the top while scrolling, until the selection bar takes its place. -->
  {@const prompting = !!data && shown.length > 0 && shownChip !== 'fixed' && count === 0}
  <div class="tabs" class:stick={count === 0}>
    <div class="tabset" role="group" aria-label="Show">
    <button class="tab" class:on={chip === 'open'} aria-pressed={chip === 'open'} onclick={() => (chip = 'open')}>Open <span class="n">{formatCount(sum?.open ?? 0)}</span></button>
    {#if meta.possible}
      <button class="tab" class:on={chip === 'possible'} aria-pressed={chip === 'possible'} onclick={() => (chip = 'possible')}>Possible <span class="n">{formatCount(sum?.possible ?? 0)}</span></button>
    {/if}
    <button class="tab" class:on={chip === 'dismissed'} aria-pressed={chip === 'dismissed'} onclick={() => (chip = 'dismissed')}>Dismissed <span class="n">{formatCount(sum?.dismissed ?? 0)}</span></button>
    {#if showFixed}
      <button class="tab" class:on={chip === 'fixed'} aria-pressed={chip === 'fixed'} onclick={() => (chip = 'fixed')}>Fixed <span class="n">{formatCount(sum?.fixed ?? 0)}</span></button>
    {/if}
    </div>
    {#if prompting}
      <span class="spacer"></span>
      <span class="prompt">{shownChip === 'dismissed' ? 'Select findings to open them again.' : canQuarantine ? 'Select findings to dismiss or quarantine them.' : 'Select findings to dismiss them.'}</span>
      <button class="btn link" onclick={() => (selected = new Set(order))}>Select all</button>
    {/if}
  </div>
  {#if meta.aside}<p class="muted small aside">{meta.aside}</p>{/if}

  {#if !data}
    {#if !error}<p class="muted">Loading…</p>{/if}
  {:else if shown.length === 0}
    <div class="waiting">
      {#if running && meta.resumes && !sum?.open}
        <h2>{emptyTitle(sum, true)}</h2>
      {:else if shownChip === 'possible' && sum?.open > 0}
        <h2>Nothing possible</h2>
        <p class="muted">What is open is listed under Open.</p>
      {:else if !sum?.last}
        <h2>Not run yet</h2>
        <p class="muted">Run it to see what it finds.</p>
        <button class="btn primary" disabled={state !== 'idle'} onclick={runNow}>Run now</button>
      {:else if shownChip === 'dismissed'}
        <h2>Nothing dismissed</h2>
      {:else if shownChip === 'fixed'}
        <h2>Nothing fixed yet</h2>
        <p class="muted">Changes you make from the Open list show up here, each with Revert.</p>
      {:else if handledCount(sum) > 0}
        <h2>All {formatCount(handledCount(sum))} handled</h2>
        <p class="muted">{handledLine(sum)}.</p>
        {#if sum.resolved}<a class="btn" href="/archive/checks/quarantine">Open quarantine →</a>{/if}
        {#if sum.dismissed}<button class="btn" onclick={() => (chip = 'dismissed')}>See dismissed →</button>{/if}
      {:else}
        <h2>{emptyTitle(sum)}</h2>
        <p class="muted">{emptyLine(sum)}</p>
      {/if}
    </div>
  {:else if shownChip === 'fixed'}
    {#if !changes}<p class="muted small">Turn on “Let SD2NAS change the archive” in Settings to revert these from here.</p>{/if}
    <div class="review">
      <FixedList findings={shown} canRevert={changes} onrevert={(f) => { dialogError = ''; reverting = f; }} />
    </div>
  {:else}
    {#if count > 0}
      <SelectionBar {count} total={order.length} note={canQuarantine && bytes ? formatBytes(bytes) : datePick ? setDateNote(datePick) : ''}
        onclear={() => (selected = new Set())} onall={() => (selected = new Set(order))}>
        {#if shownChip === 'dismissed'}
          <button class="btn" disabled={working} onclick={() => setState('undismiss', 'Opened again')}>Open again</button>
        {:else}
          {#if setDate}
            <button class="btn" disabled={working || !datePick.ok} title={datePick.why || null} onclick={() => openSetDate(datePick.picked)}>{setDate.title}…</button>
          {/if}
          <button class="btn" disabled={working} onclick={() => setState('dismiss', 'Dismissed')}>Dismiss</button>
          {#if canQuarantine}
            <button class="btn primary" disabled={working || moving === 0} onclick={() => { dialogError = ''; confirm = true; }}>Quarantine {nounN(moving)}</button>
          {/if}
        {/if}
      </SelectionBar>
    {/if}

    <div class="review">
      {#if id === 'heic_jpg'}
        <PairsList {groups} {selected} {keep} ontoggle={toggle} onselect={setSelected} onkeep={setKeep} onview={view} />
      {:else if id === 'duplicates'}
        <DuplicatesList {groups} {selected} {keep} ontoggle={toggle} onselect={setSelected} onkeep={setKeep} onkeeps={setKeeps} onview={view} />
      {:else if id === 'broken' || id === 'damaged_pictures'}
        <BrokenList {id} findings={shown} {selected} ontoggle={toggle} onview={view} />
      {:else if id === 'silent_damage'}
        <SilentList findings={shown} {selected} ontoggle={toggle} onview={view} />
      {:else if id === 'unsupported_formats'}
        <FormatsList findings={shown} {selected} ontoggle={toggle} />
      {:else if id === 'bad_dates'}
        <DatesList {groups} {selected} ontoggle={toggle} onselect={setSelected} ondismiss={shownChip === 'dismissed' ? null : dismissIds}
          onopen={shownChip === 'dismissed' ? openIds : null} onsetdate={setDate ? openSetDate : null} onview={view} bind:folded />
      {:else if id === 'stray_photos'}
        <StrayList {groups} {selected} ontoggle={toggle} onselect={setSelected} ondismiss={shownChip === 'dismissed' ? null : dismissIds}
          onopen={shownChip === 'dismissed' ? openIds : null} onview={view} bind:folded />
      {:else if id === 'folder_dates'}
        <MismatchList findings={shown} {selected} ontoggle={toggle} actions={checkActions} onaction={shownChip === 'open' || shownChip === 'possible' ? openAction : null}
          onopen={shownChip === 'dismissed' ? openIds : null} days={sum?.options?.span_days} onview={view} />
      {:else if id === 'gps_clock'}
        <ClockList findings={shown} {selected} ontoggle={toggle} actions={checkActions} onaction={shownChip === 'open' || shownChip === 'possible' ? openAction : null}
          onopen={shownChip === 'dismissed' ? openIds : null} onview={view} />
      {:else if id === 'old_names'}
        <NamesList findings={shown} {selected} ontoggle={toggle} actions={checkActions} onaction={shownChip === 'open' ? openAction : null} onnever={setNever} onview={view} />
      {/if}
    </div>
    {#if data.total > all.length}<p class="muted">Showing the first {formatCount(all.length)} of {formatCount(data.total)}. Handle these and the rest appear.</p>{/if}
  {/if}

  {#if open >= 0 && open < viewing.length}
    <Lightbox files={viewing} bind:index={open} onclose={hide} where={(x) => dirOf(x.rel_path)} undated="" />
  {/if}

  {#if ActionDialog}
    <ActionDialog finding={action.finding} findings={action.findings} action={action.id} onclose={() => (action = null)} ondone={() => load(shownChip)} />
  {/if}

  <Dialog open={!!reverting} title="Revert this change?" onclose={() => !working && (reverting = null)} busy={working}>
    {#if reverting?.change}
      <p class="muted">{reverting.change.title}.</p>
      {@const done = revertSteps(reverting.change, 8)}
      {#each done.shown as s (s.seq)}
        {#if s.op === 'rewrite' && s.to === s.from}
          <p class="mono small revert-step">{bare(s.from)} <span class="muted">(the original comes back)</span></p>
        {:else}
          <p class="mono small revert-step">{bare(s.to)} <span aria-label="goes back to">→</span> {bare(s.from)}</p>
        {/if}
      {/each}
      {#if done.more}<p class="muted small">and {plural(done.more, 'more', 'more')}.</p>{/if}
      {@const opens = changeFindings(reverting.change) > 1 ? `Its ${changeFindings(reverting.change)} findings open again.` : 'The finding opens again.'}
      {#if reverting.change.steps.some((s) => s.op === 'rewrite')}
        <div class="note">Each file's original comes back from quarantine and the shifted file goes to quarantine in its place, only if it is still as the change left it and its original wasn't purged; anything else stays as it is, and you can try again later. {opens}</div>
      {:else}
        <div class="note">Each part goes back only if it is still as the change left it; anything that changed since stays as it is, and you can try again later. {opens}</div>
      {/if}
    {/if}
    {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
    {#snippet actions()}
      <button class="btn" onclick={() => (reverting = null)} disabled={working}>Cancel</button>
      <button class="btn primary" onclick={revert} disabled={working}>{working ? 'Reverting…' : 'Revert'}</button>
    {/snippet}
  </Dialog>

  <Dialog open={confirm} title="Quarantine {nounN(moving)}?" onclose={() => !working && (confirm = false)} busy={working}>
    <p class="muted">They move out of the archive to <span class="mono">Management/SD2NAS/Quarantine/{localDay()}/</span>, keeping their folder paths. {meta.keepLine ?? ''}</p>
    <div class="note">You can restore them from Quarantine at any time. Nothing is deleted, and no space is freed, until you purge them there ({formatBytes(bytes)}).</div>
    {#if inSession}<div class="note warn">{plural(inSession, 'of these sits', 'of these sit')} in a Capture One session: Capture One will show the removed copies as offline.</div>{/if}
    {#if dialogError}<div class="note bad" role="alert">{dialogError}</div>{/if}
    {#snippet actions()}
      <button class="btn" onclick={() => (confirm = false)} disabled={working}>Cancel</button>
      <button class="btn primary" onclick={quarantine} disabled={working}>{working ? 'Moving…' : `Quarantine ${plural(moving, 'file', 'files')}`}</button>
    {/snippet}
  </Dialog>
{/if}

<style>
  .revert-step { overflow-wrap: anywhere; margin: 4px 0; }
  .jump { color: inherit; text-decoration: underline; text-decoration-color: var(--faint); text-underline-offset: 3px; white-space: nowrap; }
  .jump:hover { color: var(--text); text-decoration-color: currentColor; }
  .tabs.stick { position: sticky; top: env(safe-area-inset-top); z-index: 5; background: var(--bg); }
  .aside { margin: -4px 0 14px; }
  /* The old-names report: a one-row disclosure card. */
  .report { margin: 14px 0 0; }
  .report > summary { list-style: none; display: flex; align-items: center; gap: 10px; min-height: 52px; margin: 0; padding: 4px 12px 4px 16px; }
  .report > summary::-webkit-details-marker { display: none; }
  .report > summary .t { flex: 1; min-width: 0; }
  .report .chev { color: var(--muted); width: 12px; transition: transform .15s; }
  .report[open] .chev { transform: rotate(90deg); }
  .report .card-body { padding-top: 10px; }
  .report pre { white-space: pre; overflow: auto; max-height: 60vh; background: var(--bg); border: 1px solid var(--line); border-radius: 8px; padding: 10px 12px; margin: 0; }
</style>
