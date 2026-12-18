<script>
  // Bad capture dates (screen 07): photos grouped by folder, with their date
  // and why it looks wrong. Dismiss folder dismisses a whole group; on the
  // Dismissed tab (MYPR-606) Open folder again and each photo's Open again
  // bring them back. A folder's name folds its photos away (MYPR-607) so a long
  // one can be skipped; that's this list's state only, gone on a reload.
  // With archive changes on, each photo whose date can be set has Set date…
  // (onsetdate, MYPR-608); photos with no date and RAW files have none.
  import Thumb from '../Thumb.svelte';
  import { plural } from '../../lib/messages.js';
  import { pickState, toggleAll } from '../../lib/selection.js';
  import { leaf, bare, fileName, extOf, dateReason, captureLabel, setDateEligible } from '../../lib/checks.js';

  let { groups, selected, ontoggle, onselect, ondismiss = null, onopen = null, onsetdate = null } = $props();

  const uid = $props.id();
  let folded = $state(new Set());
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

{#each groups as g, i (g.folder)}
  {@const ids = g.findings.map((f) => f.id)}
  {@const pick = pickState(selected, ids)}
  {@const open = !folded.has(g.folder)}
  <div class="group" class:folded={!open}>
    <div class="head" class:all={pick.state === 'all'}>
      <label class="check">
        <input type="checkbox" checked={pick.state === 'all'} use:indeterminate={pick.state === 'some'}
          onchange={() => onselect(toggleAll(selected, ids))} aria-label="Select every photo in {leaf(g.folder)}" />
      </label>
      <button class="title fold" onclick={() => fold(g.folder)} aria-expanded={open} aria-controls={open ? `${uid}-rows-${i}` : undefined}>
        <span class="name">{leaf(g.folder)}</span>
        <span class="line small muted"><span class="mono">{bare(g.folder)}/</span><span>{plural(g.findings.length, 'photo', 'photos')}</span></span>
        <span class="chev" aria-hidden="true">▾</span>
      </button>
      {#if ondismiss}<button class="btn link headact" onclick={() => ondismiss(ids)}>Dismiss folder</button>{/if}
      {#if onopen}<button class="btn link headact" onclick={() => onopen(ids)}>Open folder again</button>{/if}
    </div>
    {#if open}<div class="rows" id="{uid}-rows-{i}">
      {#each g.findings as f (f.id)}
        {@const on = selected.has(f.id)}
        {@const m = f.members[0]}
        <div class="lrow" class:sel={on}>
          <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {fileName(m.rel_path)}">
            <span class="box" class:on>✓</span>
          </button>
          <div class="lbody">
            <span class="lthumb"><Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} /></span>
            <div class="linfo">
              <span class="lname">{fileName(m.rel_path)}</span>
              <span class="lmeta"><span class:mono={!!m.capture_time}>{captureLabel(m)}</span><span class="pill warn">{dateReason(f)}</span></span>
            </div>
            {#if onopen}<button class="btn link rowact" onclick={() => onopen([f.id])} aria-label="Open {fileName(m.rel_path)} again">Open again</button>{/if}
            {#if onsetdate && setDateEligible(f)}<button class="btn link rowact" onclick={() => onsetdate([f])} aria-label="Set the capture date of {fileName(m.rel_path)}">Set date…</button>{/if}
          </div>
        </div>
      {/each}
    </div>{/if}
  </div>
{/each}
