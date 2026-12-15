<script>
  // Folder/date mismatch (screen 08): the folders in sections by how far
  // off they are (wrong year first, off by one day in UTC last), one row per
  // folder with sample thumbnails, how many photos fall outside its date,
  // and a suggested name to copy. SD2NAS never renames archive folders.
  import Thumb from '../Thumb.svelte';
  import { toast } from '../../lib/toast.svelte.js';
  import { formatCount } from '../../lib/format.js';
  import { leaf, bare, extOf, mismatchLine, mismatchGroups } from '../../lib/checks.js';

  let { findings, selected, ontoggle } = $props();
  const sections = $derived(mismatchGroups(findings));

  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text);
      toast(`Copied “${text}”.`, 'ok');
    } catch {
      toast("Couldn't copy: select the name and copy it yourself.", 'warn');
    }
  }
</script>

{#each sections as sec (sec.key)}
  <section class="mmgroup" aria-labelledby="mmg-{sec.key || 'other'}">
    <h2 id="mmg-{sec.key || 'other'}">{sec.title} <span class="muted">· {formatCount(sec.findings.length)}</span></h2>
    <p class="muted small">{sec.note}</p>
    <div class="rows">
      {#each sec.findings as f (f.id)}
        {@const on = selected.has(f.id)}
        <div class="lrow mm" class:sel={on}>
          <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {leaf(f.folder)}">
            <span class="box" class:on>✓</span>
          </button>
          <div class="lbody">
            <div class="linfo">
              <span class="lname"><b>{leaf(f.folder)}</b></span>
              <span class="mono muted">{bare(f.folder)}/</span>
              <div class="strip">
                {#each f.samples ?? [] as m (m.sha256)}<Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} />{/each}
              </div>
              <div class="mbar" role="img" aria-label="{f.outside} of {f.total} outside the folder's date"><i style:width="{Math.round((100 * f.outside) / f.total)}%"></i></div>
              <span class="small">{mismatchLine(f)}</span>
              <span class="sugg small"><span class="muted">Suggested name</span><span class="mono">{f.suggest}</span><button class="btn link" onclick={() => copy(f.suggest)}>Copy</button></span>
            </div>
          </div>
        </div>
      {/each}
    </div>
  </section>
{/each}
