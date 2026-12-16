<script>
  // Old file names (MYPR-587): one row per session folder, with its files
  // by tier (iPhone and camera files ready to rename, files that need your
  // decision and why, files with no capture time), a few example renames,
  // and, when the check's Rename buttons are on, Rename files… / Rename
  // anyway… (onaction) and Never rename files here (onnever). A folder you
  // said never to rename says so, with Allow renaming again.
  import Thumb from '../Thumb.svelte';
  import { leaf, bare, fileName, extOf, namesLine, namesDecideLine, namesSkipLine, namesUnindexedLine } from '../../lib/checks.js';

  let { findings, selected, ontoggle, actions = [], onaction = null, onnever = null } = $props();
  const renameFiles = $derived(onaction ? actions.find((a) => a.id === 'rename_files') : null);
  const renameAnyway = $derived(onaction ? actions.find((a) => a.id === 'rename_files_anyway') : null);
</script>

<div class="rows">
  {#each findings as f (f.id)}
    {@const on = selected.has(f.id)}
    {@const n = f.names ?? {}}
    {@const ready = (n.iphone ?? 0) + (n.camera ?? 0)}
    <div class="lrow nm" class:sel={on}>
      <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {leaf(f.folder)}">
        <span class="box" class:on>✓</span>
      </button>
      <div class="lbody">
        <div class="linfo">
          <span class="lname"><b>{leaf(f.folder) || f.folder}</b></span>
          <span class="mono muted">{bare(f.folder)}/</span>
          <span class="small">{namesLine(f)}</span>
          {#if n.decide}<span class="small warnline">{namesDecideLine(f)}</span>{/if}
          {#if n.no_date}<span class="small muted">{namesSkipLine(f)}</span>{/if}
          {#if n.unindexed}<span class="small muted">{namesUnindexedLine(f)}</span>{/if}
          {#if f.samples?.length}
            <ul class="examples" aria-label="Example renames">
              {#each f.samples as m (m.rel_path)}
                <li>
                  <Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} />
                  <span class="mono small ex"><span class="muted">{fileName(m.rel_path)}</span> <span aria-label="becomes">→</span> {m.new_name}</span>
                </li>
              {/each}
            </ul>
          {/if}
          {#if n.never}
            <div class="note small">You chose never to rename files in this folder.</div>
          {/if}
          <div class="acts">
            {#if n.never}
              {#if onnever}<button class="btn" onclick={() => onnever(f, false)}>Allow renaming again</button>{/if}
            {:else}
              {#if renameFiles && ready > 0}
                <button class="btn primary" onclick={() => onaction(renameFiles.id, f)}>{renameFiles.title}…</button>
              {/if}
              {#if renameAnyway && n.decide > 0}
                <button class="btn" onclick={() => onaction(renameAnyway.id, f)}>{renameAnyway.title}…</button>
              {/if}
              {#if onnever && (renameFiles || renameAnyway)}
                <button class="btn link" onclick={() => onnever(f, true)}>Never rename files here</button>
              {/if}
            {/if}
          </div>
        </div>
      </div>
    </div>
  {/each}
</div>

<style>
  .examples { list-style: none; margin: 6px 0 2px; padding: 0; display: grid; gap: 6px; }
  .examples li { display: flex; align-items: center; gap: 10px; min-width: 0; }
  .examples :global(.thumb) { flex: none; width: 64px; }
  .ex { overflow-wrap: anywhere; min-width: 0; }
  .warnline { color: var(--warn); }
  .acts { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
  .acts:empty { display: none; }
</style>
