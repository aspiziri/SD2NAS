<script>
  // One file in a thumbnail grid (.tiles): Folder's grid and Staging's Photos
  // view. A click on the thumbnail is the page's (open or select, Decision 18);
  // the tick toggles. data-key is the file's hash, for long-press (press.js).
  // Without ontoggle the file can't be selected: no tick.
  import Thumb from './Thumb.svelte';
  import { extLabel } from '../lib/format.js';

  let { file, selected = false, selecting = false, onclick, ontoggle = null } = $props();
</script>

<div class="cell" class:sel={selected} class:selecting data-key={file.sha256}>
  <button class="tile" {onclick} aria-label={selecting && ontoggle ? `${selected ? 'Unselect' : 'Select'} ${file.name}` : `Show ${file.name}`}>
    <Thumb sha={file.sha256} kind={file.kind} label={extLabel(file)} />
    <span class="fn">{#if file.clock_warnings?.length}<span class="warn" title={file.clock_warnings.join('; ')}>⚠{' '}</span>{/if}{file.name}</span>
    {#if file.in_archive}<span class="inarch" title="Already in the archive: {file.in_archive}">In archive</span>{/if}
  </button>
  {#if ontoggle}
    <button class="pick" class:on={selected} onclick={ontoggle} aria-pressed={selected} aria-label="{selected ? 'Unselect' : 'Select'} {file.name}"><span>✓</span></button>
  {/if}
</div>

<style>
  .cell { position: relative; min-width: 0; border-radius: 6px; }
  .tile { display: block; width: 100%; background: none; border: 0; padding: 0; color: inherit; font: inherit; text-align: left; cursor: pointer; border-radius: 6px; }
  .tile:hover { outline: 2px solid var(--accent); outline-offset: 1px; }
  .cell.sel :global(.thumb) { outline: var(--sel-ring); outline-offset: 1px; }
  .cell.sel .tile :global(img) { opacity: .8; }
  .fn { display: block; font-size: 11px; color: var(--muted); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; margin-top: 3px; }
  .warn { color: var(--warn); }
  /* "In archive": top-right on the thumbnail (the tick is top-left); taps go through to the tile. */
  .inarch { position: absolute; top: 4px; right: 4px; pointer-events: none; font-size: 10px; font-weight: 600; line-height: 1;
    padding: 3px 6px; border-radius: 999px; background: rgba(0,0,0,.6); color: #fff; border: 1px solid var(--ok); }
  /* The tick: a 44 px hit area with a 24 px circle, top-left on the thumbnail.
     Shown on hover with a mouse, and always while selecting. */
  .pick { position: absolute; top: 0; left: 0; width: var(--hit); height: var(--hit); padding: 0; border: 0; background: none; cursor: pointer;
    display: grid; place-items: center; opacity: 0; transition: opacity .1s; }
  .pick span { width: 24px; height: 24px; border-radius: 50%; display: grid; place-items: center; font-size: 13px; font-weight: 700;
    background: rgba(0,0,0,.45); border: 2px solid #fff; color: transparent; }
  .pick.on span { background: var(--accent); border-color: var(--accent); color: var(--on-accent); }
  .selecting .pick, .pick.on, .pick:focus-visible { opacity: 1; }
  @media (hover: hover) { .cell:hover .pick { opacity: 1; } }
  /* On touch the invisible tick must not swallow taps meant for the tile. */
  @media (hover: none) { .cell:not(.selecting) .pick { pointer-events: none; } }
</style>
