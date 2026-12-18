<script>
  // A segmented control: one button per view, the current one aria-pressed.
  let { options, value, label, onchange } = $props(); // options: [{ value, label }]
</script>

<div class="seg" role="group" aria-label={label}>
  {#each options as o (o.value)}
    <button type="button" class:on={value === o.value} aria-pressed={value === o.value} onclick={() => onchange(o.value)}>{o.label}</button>
  {/each}
</div>

<style>
  /* Neutral (Tidy 2.2): the active view is --panel2, not an accent fill. Accent is for primary actions. */
  .seg { display: inline-flex; gap: 2px; border: 1px solid var(--line); border-radius: 8px; padding: 2px; background: none; flex: none; }
  button { background: none; border: 0; border-radius: 6px; color: var(--muted); font: inherit; font-size: 13px; padding: 0 12px;
    min-height: var(--hit); min-width: 44px; cursor: pointer; }
  button:hover { color: var(--text); }
  button.on { background: var(--panel2); color: var(--text); }
  @media (min-width: 761px) and (pointer: fine) {
    button { min-height: 32px; }
  }
</style>
