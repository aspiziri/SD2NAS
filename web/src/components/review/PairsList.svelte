<script>
  // HEIC/JPG twins (screen 03): a card per pair with both thumbnails tagged
  // Keep and Remove, grouped by folder. Swap keeps the other file.
  import Thumb from '../Thumb.svelte';
  import { formatBytes } from '../../lib/format.js';
  import { plural } from '../../lib/messages.js';
  import { pickState, toggleAll } from '../../lib/selection.js';
  import { leaf, bare, stem, extOf, swapped, dims, fileName } from '../../lib/checks.js';

  let { groups, selected, keep, ontoggle, onselect, onkeep, onview = null } = $props(); // onview(finding, member): show it full screen

  function indeterminate(node, on) {
    node.indeterminate = on;
    return { update: (v) => (node.indeterminate = v) };
  }
</script>

{#each groups as g (g.folder)}
  {@const ids = g.findings.map((f) => f.id)}
  {@const pick = pickState(selected, ids)}
  {@const possible = g.findings.filter((f) => f.possible).length}
  <div class="card flush group" class:sel={pick.state === 'all'}>
    <div class="card-head tick">
      <label class="check">
        <input type="checkbox" checked={pick.state === 'all'} use:indeterminate={pick.state === 'some'}
          onchange={() => onselect(toggleAll(selected, ids))} aria-label="Select every pair in {leaf(g.folder)}" />
      </label>
      <div class="t">
        <div class="name">{leaf(g.folder)}</div>
        <div class="line"><span class="mono">{bare(g.folder)}/</span><span>{plural(g.findings.length, 'pair', 'pairs')}{possible ? ` · ${possible} possible` : ''}</span></div>
      </div>
    </div>
    <div class="card-body pairs">
      {#each g.findings as f (f.id)}
        {@const on = selected.has(f.id)}
        {@const kept = keep[f.id]}
        {@const first = f.members[0]}
        <div class="pair" class:sel={on}>
          <div class="ptop">
            <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {stem(first.rel_path)}">
              <span class="box" class:on>✓</span>
            </button>
            <span class="pname">{stem(first.rel_path)}</span>
            {#if f.possible}<span class="pill warn">Possible</span>{/if}
            <span class="dims">{dims(first)}</span>
          </div>
          <div class="twins">
            {#each f.members as m (m.rel_path)}
              {@const keeps = m.rel_path === kept}
              <figure>
                <Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} name={fileName(m.rel_path)} onview={onview && (() => onview(f, m))} />
                <span class="verdict" class:rm={!keeps}>{keeps ? 'Keep' : 'Remove'}</span>
                <figcaption title={m.rel_path}>{extOf(m.rel_path)} · {formatBytes(m.size)}{m.note ? ` · ${m.note}` : ''}</figcaption>
              </figure>
            {/each}
          </div>
          <div class="pfoot">
            <span class="why muted small">{f.detail}</span>
            <button class="btn link" onclick={() => onkeep(f.id, swapped(f, kept))}>Swap</button>
          </div>
        </div>
      {/each}
    </div>
  </div>
{/each}
