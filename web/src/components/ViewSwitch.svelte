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
  /* The segmented look of .chips and .tabset (app.css). Neutral: accent is for primary actions. */
  .seg { display: inline-flex; gap: 2px; border-radius: 10px; padding: 3px; background: var(--panel2); flex: none; }
  button { background: none; border: 1px solid transparent; border-radius: 7px; color: var(--muted); font: inherit; font-size: 13px; font-weight: 500; transition: color .15s; padding: 0 12px;
    min-height: var(--hit); min-width: 44px; cursor: pointer; }
  button:hover { color: var(--text); }
  button.on { background: var(--field); border-color: var(--field-line); color: var(--text); }
  @media (min-width: 761px) and (pointer: fine) {
    button { min-height: 28px; }
  }
</style>
