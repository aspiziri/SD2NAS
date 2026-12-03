<script>
  // What acts on one folder itself: Rename, Promote → and ⋯ (Shift all
  // times…, Discard folder, and Open folder when href is given). Used by a
  // Photos view folder header and the Folder page's title row (MYPR-476).
  // Plain .btn, not .primary: a page of folders would be a column of blue.
  // On a phone only ⋯ shows, with Rename and Promote in it, so the name
  // keeps the width. The page owns which menu is open (open, onmenu) and
  // closes it on Escape or a click outside .more.
  import { MAX_SHIFT_FILES } from '../lib/shift.js';

  let { folder: f, open = false, onmenu, onaction, href = '' } = $props();

  function act(what) {
    onmenu(false);
    onaction(what);
  }
</script>

<button class="btn wide" onclick={() => act('rename')}>Rename</button>
<button class="btn wide" onclick={() => act('promote')}>Promote →</button>
<div class="more">
  <button class="btn" aria-label="More for {f.name}" aria-haspopup="menu" aria-expanded={open} onclick={() => onmenu(!open)}>⋯</button>
  {#if open}
    <div class="menu" role="menu">
      <button class="narrow" role="menuitem" onclick={() => act('rename')}>Rename</button>
      <button class="narrow" role="menuitem" onclick={() => act('promote')}>Promote →</button>
      <button role="menuitem" onclick={() => act('shift')} disabled={f.files > MAX_SHIFT_FILES}
        title={f.files > MAX_SHIFT_FILES ? "Folders over 20,000 files can't be shifted whole." : ''}>Shift all times…</button>
      <button role="menuitem" class="danger" onclick={() => act('discard')}>Discard folder</button>
      {#if href}<a role="menuitem" {href} onclick={() => onmenu(false)}>Open folder</a>{/if}
    </div>
  {/if}
</div>

<style>
  .more { position: relative; flex: none; }
  .more > .btn { min-width: var(--hit); justify-content: center; }
  .menu { position: absolute; right: 0; top: calc(100% + 4px); min-width: 190px; display: flex; flex-direction: column; padding: 4px;
    background: var(--panel2); border: 1px solid var(--line); border-radius: 8px; box-shadow: 0 8px 24px rgba(0,0,0,.4); }
  .menu > * { display: flex; align-items: center; min-height: var(--hit); padding: 0 12px; border: 0; border-radius: 6px; background: none;
    color: var(--text); font: inherit; text-align: left; text-decoration: none; cursor: pointer; white-space: nowrap; }
  .menu > *:hover:not(:disabled) { background: var(--panel); }
  .menu > :disabled { opacity: .4; cursor: not-allowed; }
  .menu .danger { color: var(--bad); }
  .menu .narrow { display: none; }
  @media (max-width: 760px) {
    .wide { display: none; }
    .menu .narrow { display: flex; }
  }
</style>
