<script>
  // What acts on one folder itself (MYPR-491): Rename, Move to…, Move to
  // month, Promote →, Cull and Shift times…, plus Open folder when href is
  // given. Used by a Timeline folder header and the Folder page's title row
  // (MYPR-476). Rename and Promote → are buttons on a desktop, the rest sit in
  // ⋯; on a phone only ⋯ shows, with everything in it, so the name keeps the
  // width. Promote → is accent-bordered, not .primary: a page of folders
  // would be a column of blue. The page owns which menu is open (open, onmenu) and closes it on
  // Escape or a click outside .more.
  import { MAX_SHIFT_FILES } from '../lib/shift.js';
  import { folderDate, isMonthFolder } from '../lib/naming.js';

  let { folder: f, open = false, onmenu, onaction, href = '' } = $props();

  // Move to month needs a date to file by, and a month folder is already one;
  // like Shift times…, it takes at most 20,000 files at once.
  const monthOff = $derived(isMonthFolder(f.name) ? 'This is a month folder already.' : !folderDate(f) ? 'This folder has no date.'
    : f.files > MAX_SHIFT_FILES ? "Folders over 20,000 files can't be moved to month at once." : '');

  function act(what) {
    onmenu(false);
    onaction(what);
  }
</script>

<button class="btn wide" onclick={() => act('rename')}>Rename</button>
<button class="btn wide accent" onclick={() => act('promote')}>Promote →</button>
<div class="more">
  <button class="btn" aria-label="More for {f.name}" aria-haspopup="menu" aria-expanded={open} onclick={() => onmenu(!open)}>⋯</button>
  {#if open}
    <div class="menu" role="menu">
      <button class="narrow" role="menuitem" onclick={() => act('rename')}>Rename</button>
      <button role="menuitem" onclick={() => act('move')}>Move to…</button>
      <button role="menuitem" onclick={() => act('month')} disabled={!!monthOff} title={monthOff}>Move to month</button>
      <button class="narrow" role="menuitem" onclick={() => act('promote')}>Promote →</button>
      <button role="menuitem" class="danger" onclick={() => act('discard')}>Cull folder</button>
      <button role="menuitem" onclick={() => act('shift')} disabled={f.files > MAX_SHIFT_FILES}
        title={f.files > MAX_SHIFT_FILES ? "Folders over 20,000 files can't be shifted whole." : ''}>Shift times…</button>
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
