<script>
  // GPS clock mismatch: a card per folder and camera whose clock disagreed
  // with the GPS time in the same photos, laid out as Folder/date mismatch's
  // without the name: sample thumbnails, by how much, and the camera with
  // its photos' dates. Shift times… corrects that camera's clock, unless none
  // of the photos can be shifted: the card says so instead.
  import Thumb from '../Thumb.svelte';
  import { plural } from '../../lib/messages.js';
  import { leaf, bare, extOf, fileName, clockOff, clockLine, clockStuck } from '../../lib/checks.js';

  let { findings, selected, ontoggle, actions = [], onaction = null, onopen = null, onview = null } = $props(); // onview(finding, member): show it full screen
  const shift = $derived(onaction ? actions.find((a) => a.id === 'shift_clock') : null);
</script>

{#each findings as f (f.id)}
  {@const on = selected.has(f.id)}
  {@const cam = f.cameras?.[0]}
  {@const name = `${leaf(f.folder)}, ${cam?.camera || 'Unknown camera'}`}
  {@const stuck = clockStuck(f)}
  <div class="card flush mm" class:sel={on}>
    <div class="card-head tick">
      <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {name}">
        <span class="box" class:on>✓</span>
      </button>
      <div class="t">
        <div class="name">{leaf(f.folder)}</div>
        <div class="line"><span class="mono">{bare(f.folder)}/</span></div>
      </div>
      <span class="pill warn off">{clockOff(f)}</span>
    </div>
    <div class="card-body mmbody">
      <div class="mleft">
        <div class="strip">
          {#each f.samples ?? [] as m (m.sha256)}<Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} name={fileName(m.rel_path)} onview={onview && (() => onview(f, m))} />{/each}
        </div>
        <span class="small">{clockLine(f)}</span>
      </div>
      {#if cam}
        <table class="cams nostatus" aria-label="Photos with GPS time by camera">
          <thead><tr><th>Camera</th><th class="num">Files</th><th>Dates in the files</th></tr></thead>
          <tbody>
            <tr>
              <td class="cam">{cam.camera || 'Unknown camera'}</td>
              <td class="num">{plural(cam.files, 'file', 'files')}</td>
              <td class="mono">{cam.from === cam.to ? cam.from : `${cam.from} – ${cam.to}`}</td>
            </tr>
          </tbody>
        </table>
      {/if}
    </div>
    {#if shift || stuck || onopen}
      <div class="card-foot">
        <span class="spacer"></span>
        {#if stuck}
          <span>{stuck}</span>
        {:else if shift}
          <span>{f.possible ? 'A camera’s clock wrong?' : 'Correct this camera’s clock'}</span>
          <button class="btn sm" onclick={() => onaction(shift.id, f)} aria-label="{shift.title}: {name}">{shift.title}…</button>
        {/if}
        {#if onopen}<button class="btn link rowact" onclick={() => onopen([f.id])} aria-label="Open {name} again">Open again</button>{/if}
      </div>
    {/if}
  </div>
{/each}
