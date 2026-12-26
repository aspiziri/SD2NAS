<script>
  // Unsupported formats (MYPR-652): a section per extension, one row per
  // folder with how many files it holds and their size. They aren't in the
  // catalog, so there is no thumbnail and no viewer: a few names instead.
  import { formatBytes, formatCount } from '../../lib/format.js';
  import { plural } from '../../lib/messages.js';
  import { formatSections, formatFiles, sessionOf, leaf, bare } from '../../lib/checks.js';

  let { findings, selected, ontoggle } = $props();
  const sections = $derived(formatSections(findings));
</script>

{#each sections as sec (sec.key)}
  <section class="mmgroup" aria-labelledby="grp-{sec.key}">
    <div class="sec">
      <h2 id="grp-{sec.key}">{sec.title} <span class="count">· {plural(sec.files, 'file', 'files')}</span></h2>
      <span class="muted small">{sec.note}</span>
    </div>
    <div class="card flush">
      <div class="cols ugrid" aria-hidden="true"><span></span><span>Folder</span><span class="num">Files</span><span class="num">Size</span></div>
      <div class="rows">
        {#each sec.findings as f (f.id)}
          {@const on = selected.has(f.id)}
          {@const name = leaf(sessionOf(`${f.folder}/x`))}
          <div class="card-row ugrid" class:sel={on}>
            <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} the {sec.title} files in {bare(f.folder)}">
              <span class="box" class:on>✓</span>
            </button>
            <span class="file">
              <span class="lname">{name}</span>
              <span class="mono small muted">{bare(f.folder)}/</span>
              <span class="small muted">{formatFiles(f)}</span>
              <span class="small narrow">{plural(f.total, 'file', 'files')} · {formatBytes(f.bytes)}</span>
            </span>
            <span class="num" aria-label={plural(f.total, 'file', 'files')}>{formatCount(f.total)}</span>
            <span class="num">{formatBytes(f.bytes)}</span>
          </div>
        {/each}
      </div>
    </div>
  </section>
{/each}
