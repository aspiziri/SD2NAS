<script>
  // Stray photos (MYPR-652): the files whose own date doesn't fit their
  // folder, grouped by that folder, each with how far off it is and the
  // folder it fits. SD2NAS moves nothing here: the path can be copied. As
  // in Bad capture dates, a folder's name folds its rows away (folded,
  // bound so the full-screen viewer skips them too), Dismiss folder
  // dismisses them all, and the Dismissed tab opens them again.
  import Thumb from '../Thumb.svelte';
  import { copyText } from '../../lib/copy.js';
  import { pickState, toggleAll } from '../../lib/selection.js';
  import { leaf, bare, fileName, extOf, captureLabel, mismatchOff, strayOff, strayFits, strayWhere } from '../../lib/checks.js';

  // onview(finding, member): show it full screen. folded: the folders folded away.
  let { groups, selected, ontoggle, onselect, ondismiss = null, onopen = null, onview = null, folded = $bindable(new Set()) } = $props();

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

{#if groups.length}
  <div class="cols tgrid" aria-hidden="true"><span></span><span></span><span>File</span><span>Date in the file</span><span>Off by</span><span>Suggested folder</span></div>
{/if}
{#each groups as g, i (g.folder)}
  {@const ids = g.findings.map((f) => f.id)}
  {@const pick = pickState(selected, ids)}
  {@const open = !folded.has(g.folder)}
  {@const off = strayOff(g.findings[0])}
  <div class="card flush group" class:sel={pick.state === 'all'} class:folded={!open}>
    <div class="card-head tick">
      <label class="check">
        <input type="checkbox" checked={pick.state === 'all'} use:indeterminate={pick.state === 'some'}
          onchange={() => onselect(toggleAll(selected, ids))} aria-label="Select every stray file in {leaf(g.folder)}" />
      </label>
      <button class="t fold" onclick={() => fold(g.folder)} aria-expanded={open} aria-controls={open ? `${uid}-rows-${i}` : undefined}>
        <span class="name">{leaf(g.folder)}</span>
        <span class="line"><span class="mono">{bare(g.folder)}/</span><span>{off.text}</span>{#if off.every}<span class="warnline">Every one is off: the folder’s name may be wrong</span>{/if}</span>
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
        {@const name = fileName(m.rel_path)}
        {@const where = strayWhere(f)}
        {@const fits = strayFits(f)}
        <div class="card-row tgrid" class:sel={on}>
          <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {name}">
            <span class="box" class:on>✓</span>
          </button>
          <span class="rthumb"><Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} {name} onview={onview && (() => onview(f, m))} /></span>
          <span class="lname">{name}{#if where}<span class="where muted small">{where}</span>{/if}</span>
          <span class="when mono">{captureLabel(m)}</span>
          <span><span class="pill warn">{mismatchOff(f)}</span></span>
          <span class="sugg">
            {#if fits.best}
              <span class="p small muted">Fits <span class="mono to">{fits.best}</span>{#if fits.also}<span class="also">{fits.also}</span>{/if}</span>
            {:else}
              <span class="p small muted">No folder matches this date</span>
            {/if}
            {#if onopen}
              <button class="btn link rowact" onclick={() => onopen([f.id])} aria-label="Open {name} again">Open again</button>
            {:else if fits.best}
              <button class="btn link rowact" onclick={() => copyText(fits.best)} aria-label="Copy the folder {name} fits">Copy</button>
            {/if}
          </span>
        </div>
      {/each}
    </div>{/if}
  </div>
{/each}
