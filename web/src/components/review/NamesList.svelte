<script>
  // Old file names (MYPR-587): one row per session folder, with its files
  // by tier (iPhone and camera files ready to rename, files that need your
  // decision and why, files with no capture time), a few example renames,
  // and, when the check's Rename buttons are on, Rename files… / Rename
  // anyway… (onaction) and Never rename files here (onnever). A folder you
  // said never to rename says so, with Allow renaming again.
  import Thumb from '../Thumb.svelte';
  import { leaf, bare, fileName, extOf, namesLine, namesDecideLine, namesSkipLine, namesUnindexedLine } from '../../lib/checks.js';

  let { findings, selected, ontoggle, actions = [], onaction = null, onnever = null, onview = null } = $props(); // onview(finding, member): show it full screen
  const renameFiles = $derived(onaction ? actions.find((a) => a.id === 'rename_files') : null);
  const renameAnyway = $derived(onaction ? actions.find((a) => a.id === 'rename_files_anyway') : null);
</script>

{#each findings as f (f.id)}
  {@const on = selected.has(f.id)}
  {@const n = f.names ?? {}}
  {@const ready = (n.iphone ?? 0) + (n.camera ?? 0)}
  {@const never = !n.never && onnever && (renameFiles || renameAnyway)}
  <div class="card flush nm" class:sel={on}>
    <div class="card-head tick">
      <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {leaf(f.folder)}">
        <span class="box" class:on>✓</span>
      </button>
      <div class="t">
        <div class="name">{leaf(f.folder) || f.folder}</div>
        <div class="line"><span class="mono">{bare(f.folder)}/</span></div>
      </div>
      <div class="acts">
        {#if n.never}
          {#if onnever}<button class="btn sm" onclick={() => onnever(f, false)}>Allow renaming again</button>{/if}
        {:else}
          {#if renameAnyway && n.decide > 0}
            <button class="btn sm" onclick={() => onaction(renameAnyway.id, f)}>{renameAnyway.title}…</button>
          {/if}
          {#if renameFiles && ready > 0}
            <button class="btn sm accent" onclick={() => onaction(renameFiles.id, f)}>{renameFiles.title}…</button>
          {/if}
        {/if}
      </div>
    </div>
    <div class="card-body nmbody" class:one={!f.samples?.length}>
      <div class="nmleft">
        <span class="small">{namesLine(f)}</span>
        {#if n.decide}<span class="small warnline">{namesDecideLine(f)}</span>{/if}
        {#if n.no_date}<span class="small muted">{namesSkipLine(f)}</span>{/if}
        {#if n.unindexed}<span class="small muted">{namesUnindexedLine(f)}</span>{/if}
        {#if n.never}
          <div class="note small">You chose never to rename files in this folder.</div>
        {/if}
      </div>
      {#if f.samples?.length}
        <ul class="examples inset" aria-label="Example renames">
          {#each f.samples as m (m.rel_path)}
            <li>
              <Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} name={fileName(m.rel_path)} onview={onview && (() => onview(f, m))} />
              <span class="mono small ex"><span class="muted">{fileName(m.rel_path)}</span> <span class="arrow" aria-label="becomes">→</span> {m.new_name}</span>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
    {#if never}
      <div class="card-foot">
        <button class="btn link" onclick={() => onnever(f, true)}>Never rename files here</button>
      </div>
    {/if}
  </div>
{/each}

<style>
  /* Counts and decisions on the left, example renames on the right (Tidy). */
  .nmbody { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr); gap: 16px; align-items: start; }
  .nmbody.one { grid-template-columns: minmax(0, 1fr); }
  .nmleft { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
  .nmleft .note { margin: 8px 0 0; }
  .examples { list-style: none; margin: 0; padding: 0; }
  .examples li { display: flex; align-items: center; gap: 10px; min-width: 0; padding: 6px 10px; }
  .examples :global(.thumb) { flex: none; width: 40px; border-radius: 4px; }
  .ex { overflow-wrap: anywhere; min-width: 0; }
  .warnline { color: var(--warn); }
  @media (max-width: 760px) {
    .nmbody { grid-template-columns: minmax(0, 1fr); }
  }
</style>
