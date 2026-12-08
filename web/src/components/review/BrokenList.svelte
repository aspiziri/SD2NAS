<script>
  // Broken files (screen 06): one row per file with why it looks broken and
  // where it came from. Nothing is preselected.
  import Thumb from '../Thumb.svelte';
  import { brokenLabel, ingestLine, fileName } from '../../lib/checks.js';

  let { findings, selected, ontoggle } = $props();
  const ext = (p) => (p.split('.').at(-1) ?? '').toUpperCase();
</script>

<div class="rows">
  {#each findings as f (f.id)}
    {@const on = selected.has(f.id)}
    {@const m = f.members[0]}
    <div class="lrow" class:sel={on}>
      <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {fileName(m.rel_path)}">
        <span class="box" class:on>✓</span>
      </button>
      <div class="lbody">
        <span class="lthumb"><Thumb sha={m.sha256} kind={m.kind} label={ext(m.rel_path)} /></span>
        <div class="linfo">
          <span class="lname">{fileName(m.rel_path)}{' '}<span class="pill bad">{brokenLabel(f)}</span></span>
          <span class="mono muted">{m.rel_path.slice(0, m.rel_path.length - fileName(m.rel_path).length)}</span>
          {#if f.detail}<span class="muted small">{f.detail}</span>{/if}
          <span class="muted small">{ingestLine(f)}{#if f.ingest && !f.ingest.forgotten}{' '}<a href="/ingest/{f.ingest.id}">Open import</a>{/if}</span>
        </div>
      </div>
    </div>
  {/each}
</div>
