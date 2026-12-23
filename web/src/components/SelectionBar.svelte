<script>
  // While anything is selected: a sticky toolbar under the page header on a
  // desktop, a bar above the tab bar on a phone (Global Constraints). On a
  // phone it also gives the page more bottom padding (body.selecting, in
  // app.css), so the last row scrolls clear of the bar (pre-flight D4).
  let { count, total, onclear, onall, note = '', children } = $props(); // note: after the count, e.g. "2 folders"
  $effect(() => {
    document.body.classList.add('selecting');
    return () => document.body.classList.remove('selecting');
  });
</script>

<div class="selbar" role="toolbar" aria-label="Selection">
  <span><span class="count">{count} selected</span>{#if note}<span class="muted">{' '}· {note}</span>{/if}</span>
  {#if count < total}<button class="btn link" onclick={onall}>Select all</button>{/if}
  <button class="btn link" onclick={onclear}>Clear</button>
  <span class="spacer"></span>
  <div class="acts">{@render children()}</div>
</div>

<style>
  /* Desktop (Tidy 2.9): a carded bar, still sticky; the actions are small buttons. */
  .selbar { position: sticky; top: env(safe-area-inset-top); z-index: 6; display: flex; align-items: center; gap: 10px; flex-wrap: wrap;
    background: var(--float); border: 1px solid rgb(var(--accent-rgb) / .45); border-radius: 12px; box-shadow: var(--shadow); padding: 6px 8px 6px 14px; margin-bottom: 14px; }
  .count { font-weight: 600; }
  .muted { font-size: 13px; }
  .acts { display: flex; gap: 8px; flex-wrap: wrap; }
  .acts :global(.btn) { font-size: 13px; padding: 0 12px; }
  @media (min-width: 761px) and (pointer: fine) {
    .acts :global(.btn) { min-height: 32px; }
  }
  /* Phone: two rows (count, Select all, Clear / the actions, sharing the width),
     so no action is ever scrolled out of sight. The bar is about 112 px tall;
     app.css (body.selecting main) and Toast.svelte leave room for that. */
  @media (max-width: 760px) {
    .selbar { position: fixed; top: auto; left: 0; right: 0; bottom: calc(var(--tabbar) + env(safe-area-inset-bottom)); margin: 0;
      padding: 8px calc(12px + env(safe-area-inset-right)) 8px calc(12px + env(safe-area-inset-left));
      background: var(--panel); border: 0; border-top: 1px solid rgb(var(--accent-rgb) / .45); border-radius: 0; box-shadow: none; gap: 0 10px; }
    .spacer { display: none; }
    .acts { flex: 1 0 100%; flex-wrap: nowrap; gap: 6px; }
    .acts :global(.btn) { flex: 1 1 auto; min-width: 0; justify-content: center; padding-left: 8px; padding-right: 8px; font-size: 14px; }
  }
</style>
