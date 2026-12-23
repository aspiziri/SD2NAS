<script>
  // A check's settings (the Settings disclosure on the checks list).
  // options: [{ key, label, help, type: 'bool' | 'int', min, max, suffix }].
  let { options, values, disabled = false, onchange } = $props();

  function setInt(o, e) {
    const n = Number(e.currentTarget.value);
    if (Number.isInteger(n) && n >= o.min && n <= o.max) onchange(o.key, n);
    else e.currentTarget.value = String(values[o.key]);
  }
</script>

{#each options as o (o.key)}
  {#if o.type === 'bool'}
    <label class="opt">
      <input type="checkbox" checked={values[o.key]} {disabled} onchange={(e) => onchange(o.key, e.currentTarget.checked)} />
      {o.label}
    </label>
  {:else}
    <label class="opt">
      {o.label}
      <input type="number" class="num" min={o.min} max={o.max} value={values[o.key]} {disabled} onchange={(e) => setInt(o, e)} />
      {#if o.suffix}<span class="muted">{o.suffix}</span>{/if}
    </label>
  {/if}
  {#if o.help}<div class="muted small">{o.help}</div>{/if}
{/each}

<style>
  .num { width: 90px; background: var(--field); color: var(--text); border: 1px solid var(--field-line); border-radius: 8px; padding: 8px 11px; font: inherit; min-height: var(--hit); }
  @media (pointer: coarse) { .num { font-size: 16px; } }
</style>
