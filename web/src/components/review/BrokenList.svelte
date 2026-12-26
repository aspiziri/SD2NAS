<script>
  // Broken files (screen 06) and Damaged pictures: one row per file with why
  // it is listed and where it came from. Nothing is preselected.
  import Thumb from '../Thumb.svelte';
  import { problemPill, ingestLine, fileName, bare } from '../../lib/checks.js';
  import { joinList } from '../../lib/messages.js';

  let { id, findings, selected, ontoggle, onview = null } = $props(); // onview(finding, member): show it full screen
  const ext = (p) => (p.split('.').at(-1) ?? '').toUpperCase();
</script>

<div class="card flush">
  <div class="cols bgrid" aria-hidden="true"><span></span><span></span><span>File</span><span>Problem</span><span></span></div>
  <div class="rows">
    {#each findings as f (f.id)}
      {@const on = selected.has(f.id)}
      {@const m = f.members[0]}
      {@const pill = problemPill(id, f)}
      <div class="card-row bgrid" class:sel={on}>
        <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {fileName(m.rel_path)}">
          <span class="box" class:on>✓</span>
        </button>
        <span class="rthumb"><Thumb sha={m.sha256} kind={m.kind} label={ext(m.rel_path)} name={fileName(m.rel_path)} onview={onview && (() => onview(f, m))} /></span>
        <span class="file">
          <span class="top"><span class="lname">{fileName(m.rel_path)}</span>{' '}<span class="mono muted">{m.rel_path.slice(0, m.rel_path.length - fileName(m.rel_path).length)}</span></span>
          {#if f.detail}<span class="muted small">{f.detail}</span>{/if}
          {#if f.members.length > 1}<span class="muted small also">The same file is also at {joinList(f.members.slice(1).map((x) => bare(x.rel_path)))}</span>{/if}
          <span class="muted small">{ingestLine(f)}</span>
        </span>
        <span><span class="pill {pill.cls}">{pill.text}</span></span>
        <span class="end">{#if f.ingest && !f.ingest.forgotten}<a class="btn link rowact" href="/ingest/{f.ingest.id}">Open import</a>{/if}</span>
      </div>
    {/each}
  </div>
</div>

<style>
  .also { overflow-wrap: anywhere; }
</style>
