<script>
  // Silent damage (MYPR-652): the damaged files in two sections, those with
  // no healthy copy first. One row per file: when the damage was found,
  // where the file came from, and every path that should hold the same
  // contents with what is known of it. One thumbnail only: a damaged file
  // and its healthy copy would show the same one.
  import Thumb from '../Thumb.svelte';
  import { formatCount } from '../../lib/format.js';
  import { silentGroups, silentCopies, silentFound, ingestLine, fileName, extOf } from '../../lib/checks.js';

  let { findings, selected, ontoggle, onview = null } = $props(); // onview(finding, member): show it full screen
  const sections = $derived(silentGroups(findings));
</script>

{#each sections as sec (sec.key)}
  <section class="mmgroup" aria-labelledby="grp-{sec.key}">
    <div class="sec">
      <h2 id="grp-{sec.key}">{sec.title} <span class="count">· {formatCount(sec.findings.length)}</span></h2>
      <span class="muted small">{sec.note}</span>
    </div>
    <div class="card flush">
      <div class="cols sgrid" aria-hidden="true"><span></span><span></span><span>File</span><span>Copies in the archive</span><span></span></div>
      <div class="rows">
        {#each sec.findings as f (f.id)}
          {@const on = selected.has(f.id)}
          {@const m = f.members[0]}
          {@const name = fileName(m.rel_path)}
          <div class="card-row sgrid" class:sel={on}>
            <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {name}">
              <span class="box" class:on>✓</span>
            </button>
            <span class="rthumb"><Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} {name} onview={onview && (() => onview(f, m))} /></span>
            <span class="file">
              <span class="lname">{name}</span>
              <span class="muted small">{silentFound(f)}</span>
              <span class="muted small">{ingestLine(f)}</span>
            </span>
            <ul class="states" aria-label="Copies of {name}">
              {#each silentCopies(f) as c (`${c.quarantined} ${c.rel_path}`)}
                <li class="state">
                  <span class="pill {c.cls}">{c.label}</span>
                  <span class="p"><span class="mono">{c.dir}{c.name}</span>{#if c.quarantined || c.read}<span class="again muted small">{#if c.quarantined}<a href="/archive/checks/quarantine">In quarantine</a>{#if c.read}{' '}· read again {c.read}{/if}{:else}Read again {c.read}{/if}</span>{/if}</span>
                </li>
              {/each}
            </ul>
            <span class="end">{#if f.ingest && !f.ingest.forgotten}<a class="btn link rowact" href="/ingest/{f.ingest.id}">Open import</a>{/if}</span>
          </div>
        {/each}
      </div>
    </div>
  </section>
{/each}
