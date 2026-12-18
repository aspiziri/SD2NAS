<script>
  // Folder/date mismatch (screen 08): the folders in sections by how far
  // off they are (wrong year first, off by one day in UTC last), one row per
  // folder with sample thumbnails, how many photos fall outside its date,
  // its dated files by camera (is the name wrong, or one camera's clock?)
  // and a suggested name. With archive changes on, Rename folder… opens the
  // check's dialog (onaction); otherwise the name can be copied. Shift
  // times… (MYPR-588) corrects one camera's clock: shown for any folder
  // with dated files, since a trip shot on one camera with a reset clock
  // needs it as much as a mixed one. On the Dismissed tab (MYPR-606) each
  // folder's Open again (onopen) brings it back.
  import Thumb from '../Thumb.svelte';
  import { toast } from '../../lib/toast.svelte.js';
  import { formatCount } from '../../lib/format.js';
  import { leaf, bare, extOf, mismatchLine, mismatchGroups, cameraLines } from '../../lib/checks.js';

  let { findings, selected, ontoggle, actions = [], onaction = null, onopen = null } = $props();
  const sections = $derived(mismatchGroups(findings));
  const rename = $derived(onaction ? actions.find((a) => a.id === 'rename_folder') : null);
  const shift = $derived(onaction ? actions.find((a) => a.id === 'shift_times') : null);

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
        {@const cams = cameraLines(f)}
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
              {#if cams.length}
                <ul class="cams small" aria-label="Dated files by camera">
                  {#each cams as line (line)}<li>{line}</li>{/each}
                </ul>
              {/if}
              {#if shift && cams.length}
                <span class="sugg small">
                  <span class="muted">A camera's clock wrong?</span>
                  <button class="btn" onclick={() => onaction(shift.id, f)}>{shift.title}…</button>
                </span>
              {/if}
              <span class="sugg small">
                <span class="muted">Suggested name</span><span class="mono">{f.suggest}</span>
                {#if rename}
                  <button class="btn" onclick={() => onaction(rename.id, f)}>{rename.title}…</button>
                {:else}
                  <button class="btn link" onclick={() => copy(f.suggest)}>Copy</button>
                {/if}
              </span>
            </div>
            {#if onopen}<button class="btn link rowact" onclick={() => onopen([f.id])} aria-label="Open {leaf(f.folder)} again">Open again</button>{/if}
          </div>
        </div>
      {/each}
    </div>
  </section>
{/each}
