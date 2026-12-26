<script>
  // Folder/date mismatch (screen 08): the folders in sections by how far
  // off they are (wrong year first, off by one day in UTC last), one row per
  // folder with sample thumbnails, how many photos fall outside its date,
  // its dated files by camera (is the name wrong, or one camera's clock?)
  // and a suggested name. With archive changes on, Rename folder… opens the
  // check's dialog (onaction); otherwise the name can be copied. Shift
  // times… (MYPR-588) corrects one camera's clock: shown for any folder
  // with dated files, since a trip shot on one camera with a reset clock
  // needs it as much as a mixed one, but not where the folder's date can't
  // exist: there is nothing to compare the cameras with. On the Dismissed tab (MYPR-606) each
  // folder's Open again (onopen) brings it back.
  import Thumb from '../Thumb.svelte';
  import { copyText } from '../../lib/copy.js';
  import { formatCount } from '../../lib/format.js';
  import { plural } from '../../lib/messages.js';
  import { leaf, bare, extOf, fileName, mismatchLine, mismatchGroups, mismatchOff, cameraMatches } from '../../lib/checks.js';

  // days: the check's "A dated folder covers" option, for the cameras' Status
  // column (display only); without it the column is left out.
  let { findings, selected, ontoggle, actions = [], onaction = null, onopen = null, days = undefined, onview = null } = $props(); // onview(finding, member): show it full screen
  const status = $derived(Number.isInteger(days));
  const sections = $derived(mismatchGroups(findings));
  const rename = $derived(onaction ? actions.find((a) => a.id === 'rename_folder') : null);
  const shift = $derived(onaction ? actions.find((a) => a.id === 'shift_times') : null);
</script>

{#each sections as sec (sec.key)}
  <section class="mmgroup" aria-labelledby="grp-{sec.key || 'other'}">
    <div class="sec">
      <h2 id="grp-{sec.key || 'other'}">{sec.title} <span class="count">· {formatCount(sec.findings.length)}</span></h2>
      <span class="muted small">{sec.note}</span>
    </div>
    {#each sec.findings as f (f.id)}
      {@const on = selected.has(f.id)}
      {@const cams = f.cameras ?? []}
      {@const off = mismatchOff(f)}
      {@const impossible = f.reason === 'impossible'}
      {@const matched = status && !impossible}
      <div class="card flush mm" class:sel={on}>
        <div class="card-head tick">
          <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {leaf(f.folder)}">
            <span class="box" class:on>✓</span>
          </button>
          <div class="t">
            <div class="name">{leaf(f.folder)}</div>
            <div class="line"><span class="mono">{bare(f.folder)}/</span></div>
          </div>
          {#if off}<span class="pill warn off">{off}</span>{/if}
        </div>
        <div class="card-body mmbody">
          <div class="mleft">
            <div class="strip">
              {#each f.samples ?? [] as m (m.sha256)}<Thumb sha={m.sha256} kind={m.kind} label={extOf(m.rel_path)} name={fileName(m.rel_path)} onview={onview && (() => onview(f, m))} />{/each}
            </div>
            <span class="small">{mismatchLine(f)}</span>
            {#if !impossible}<div class="mbar" role="img" aria-label="{f.outside} of {f.total} outside the folder's date"><i style:width="{Math.round((100 * f.outside) / f.total)}%"></i></div>{/if}
          </div>
          {#if cams.length}
            <table class="cams" aria-label="Dated files by camera" class:nostatus={!matched}>
              <thead><tr><th>Camera</th><th class="num">Files</th><th>Dates in the files</th>{#if matched}<th>Status</th>{/if}</tr></thead>
              <tbody>
                {#each cams as c, ci (ci)}
                  {@const match = matched ? cameraMatches(f, c, days) : null}
                  <tr>
                    <td class="cam">{c.camera || 'Unknown camera'}</td>
                    <td class="num">{plural(c.files, 'file', 'files')}</td>
                    <td class="mono">{c.from === c.to ? c.from : `${c.from} – ${c.to}`}</td>
                    {#if matched}<td>{#if match !== null}<span class="st" class:ok={match}>● {match ? 'Matches folder' : 'Off'}</span>{/if}</td>{/if}
                  </tr>
                {/each}
              </tbody>
            </table>
          {/if}
        </div>
        <div class="card-foot">
          {#if !f.suggest}
            <span>No suggestion: none of its files carry a date</span>
          {:else}<span>Suggested name</span><span class="mono sugg">{f.suggest}</span>{/if}
          {#if !f.suggest}<!-- nothing to rename it to -->
          {:else if rename}
            <button class="btn sm accent" onclick={() => onaction(rename.id, f)}>{rename.title}…</button>
          {:else}
            <button class="btn link" onclick={() => copyText(f.suggest)}>Copy</button>
          {/if}
          <span class="spacer"></span>
          {#if shift && cams.length && !impossible}
            <span>A camera's clock wrong?</span>
            <button class="btn sm" onclick={() => onaction(shift.id, f)}>{shift.title}…</button>
          {/if}
          {#if onopen}<button class="btn link rowact" onclick={() => onopen([f.id])} aria-label="Open {leaf(f.folder)} again">Open again</button>{/if}
        </div>
      </div>
    {/each}
  </section>
{/each}
