<script>
  // Bad capture dates (screen 07): photos and videos grouped by folder, with their date
  // and why it looks wrong. Dismiss folder dismisses a whole group; on the
  // Dismissed tab (MYPR-606) Open folder again and each photo's Open again
  // bring them back. A folder's name folds its photos away (MYPR-607) so a long
  // one can be skipped; that's the page's state only (folded, bound so the
  // full-screen viewer skips them too), gone on a reload.
  // With archive changes on, each photo whose date can be set has Set date…
  // (onsetdate, MYPR-608); photos with no date and RAW files have none.
  import Thumb from '../Thumb.svelte';
  import { plural } from '../../lib/messages.js';
  import { pickState, toggleAll } from '../../lib/selection.js';
  import { leaf, bare, fileName, extOf, dateReason, captureLabel, setDateEligible } from '../../lib/checks.js';

  // onview(finding, member): show it full screen. folded: the folders folded away.
  let { groups, selected, ontoggle, onselect, ondismiss = null, onopen = null, onsetdate = null, onview = null, folded = $bindable(new Set()) } = $props();

  const uid = $props.id();
  function fold(folder) {
    const next = new Set(folded);
    if (!next.delete(folder)) next.add(folder);
    folded = next;
  }

  function indeterminate(node, on) {
    node.indeterminate = on;
    return { update: (v) => (node.indeterminate = v) };
  }
</script>

<!-- One card per folder (Tidy): its header folds the rows away; the rows line up in columns across cards. -->
{#if groups.length}
  <div class="cols dgrid" aria-hidden="true"><span></span><span></span><span>File</span><span>Date in the file</span><span>Problem</span><span></span></div>
{/if}
{#each groups as g, i (g.folder)}
  {@const ids = g.findings.map((f) => f.id)}
  {@const pick = pickState(selected, ids)}
  {@const open = !folded.has(g.folder)}
  <div class="card flush group" class:sel={pick.state === 'all'} class:folded={!open}>
    <div class="card-head tick">
      <label class="check">
        <input type="checkbox" checked={pick.state === 'all'} use:indeterminate={pick.state === 'some'}
          onchange={() => onselect(toggleAll(selected, ids))} aria-label="Select every file in {leaf(g.folder)}" />
      </label>
      <button class="t fold" onclick={() => fold(g.folder)} aria-expanded={open} aria-controls={open ? `${uid}-rows-${i}` : undefined}>
        <span class="name">{leaf(g.folder)}</span>
        <span class="line"><span class="mono">{bare(g.folder)}/</span><span>{plural(g.findings.length, 'file', 'files')}</span></span>
        <span class="chev" aria-hidden="true">▾</span>
      </button>
      {#if ondismiss || onopen}
        <div class="acts">
          {#if ondismiss}<button class="btn link headact" onclick={() => ondismiss(ids)}>Dismiss folder</button>{/if}
          {#if onopen}<button class="btn link headact" onclick={() => onopen(ids)}>Open folder again</button>{/if}
        </div>
      {/if}
    </div>
    {#if open}<div class="card-body rows" id="{uid}-rows-{i}">
      {#each g.findings as f (f.id)}
        {@const on = selected.has(f.id)}
        {@const m = f.members[0]}
        <div class="card-row dgrid" class:sel={on}>
          <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {fileName(m.rel_path)}">
            <span class="box" class:on>✓</span>
          </button>
          <span class="rthumb"><Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} name={fileName(m.rel_path)} onview={onview && (() => onview(f, m))} /></span>
          <span class="lname">{fileName(m.rel_path)}</span>
          <!-- No date: the pill says so; the column shows a dash rather than repeating it. -->
          <span class="when" class:mono={!!m.capture_time}>{m.capture_time ? captureLabel(m) : '—'}</span>
          <span><span class="pill warn">{dateReason(f)}</span></span>
          <span class="end">
            {#if onopen}<button class="btn link rowact" onclick={() => onopen([f.id])} aria-label="Open {fileName(m.rel_path)} again">Open again</button>{/if}
            {#if onsetdate && setDateEligible(f)}<button class="btn link rowact" onclick={() => onsetdate([f])} aria-label="Set the capture date of {fileName(m.rel_path)}">Set date…</button>{/if}
          </span>
        </div>
      {/each}
    </div>{/if}
  </div>
{/each}
