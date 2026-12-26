<script>
  // Exact duplicates (screen 05): grouped by the folders that hold the
  // copies; each file lists its copies with a Keep/Remove choice, and the
  // group header sets which folder keeps its copies for every file at once.
  import Thumb from '../Thumb.svelte';
  import { formatBytes } from '../../lib/format.js';
  import { plural } from '../../lib/messages.js';
  import { pickState, toggleAll } from '../../lib/selection.js';
  import { folderPairLabel, pairFolders, keptFolder, keepIn, leaf, copyLines, fileName } from '../../lib/checks.js';

  let { groups, selected, keep, ontoggle, onselect, onkeep, onkeeps, onview = null } = $props(); // onview(finding, member): show it full screen

  const ext = (p) => (p.split('.').at(-1) ?? '').toUpperCase();

  function indeterminate(node, on) {
    node.indeterminate = on;
    return { update: (v) => (node.indeterminate = v) };
  }
</script>

{#each groups as g (g.folder)}
  {@const ids = g.findings.map((f) => f.id)}
  {@const pick = pickState(selected, ids)}
  {@const folders = pairFolders(g.folder)}
  {@const kept = keptFolder(keep, g.findings)}
  <div class="card flush group" class:sel={pick.state === 'all'}>
    <div class="card-head tick head">
      <label class="check">
        <input type="checkbox" checked={pick.state === 'all'} use:indeterminate={pick.state === 'some'}
          onchange={() => onselect(toggleAll(selected, ids))} aria-label="Select every file of {folderPairLabel(g.folder)}" />
      </label>
      <div class="t">
        <div class="name">{folderPairLabel(g.folder)}</div>
        <div class="line">
          <span>{plural(g.findings.length, 'file', 'files')}{folders.length === 2 ? ' in both folders' : ''} · {formatBytes(g.findings.reduce((n, f) => n + f.bytes, 0))}</span>
          {#if g.findings.some((f) => f.capture_one)}<span class="pill acc">Capture One session</span>{/if}
        </div>
      </div>
      {#if folders.length > 1}
        <label class="headact small muted">
          <span class="label-long">Keep copies in</span>
          <select value={kept} onchange={(e) => onkeeps(keepIn(keep, g.findings, e.currentTarget.value))} aria-label="Keep the copies in">
            {#if !kept}<option value="">Mixed</option>{/if}
            {#each folders as f (f)}<option value={f}>{leaf(f)}</option>{/each}
          </select>
        </label>
      {/if}
    </div>
    <div class="card-body rows">
      {#each g.findings as f (f.id)}
        {@const on = selected.has(f.id)}
        {@const first = f.members[0]}
        {@const lines = copyLines(f)}
        <div class="card-row dupgrid" class:sel={on}>
          <button class="lpick" onclick={() => ontoggle(f.id)} aria-pressed={on} aria-label="{on ? 'Unselect' : 'Select'} {fileName(first.rel_path)}">
            <span class="box" class:on>✓</span>
          </button>
          <span class="rthumb"><Thumb sha={first.sha256} kind={first.kind} label={ext(first.rel_path)} name={fileName(first.rel_path)} onview={onview && (() => onview(f, first))} /></span>
          <span class="file"><span class="lname">{fileName(first.rel_path)}</span><span class="muted small">{formatBytes(first.size)}</span></span>
          <div class="copycol">
            <div class="copies" class:named={lines.some((l) => l.name)} role="radiogroup" aria-label="Which copy of {fileName(first.rel_path)} to keep">
              {#each lines as m (m.rel_path)}
                {@const keeps = keep[f.id] === m.rel_path}
                <label class="copy">
                  <input type="radio" name="keep-{f.id}" checked={keeps} disabled={m.damaged && !keeps} onchange={() => onkeep(f.id, m.rel_path)} />
                  <span class="pill {keeps ? 'ok' : 'bad'}">{keeps ? 'Keep' : 'Remove'}</span>
                  <span class="p mono">{#if m.name}<span class="muted">{m.dir}</span><span class="fn">{m.name}</span>{:else}{m.dir}{/if}{#if m.damaged}<a class="dmg" href="/archive/checks/silent_damage">Damaged: see Silent damage</a>{/if}</span>
                </label>
              {/each}
            </div>
            {#if f.capture_one}<span class="muted small">In a Capture One session: Capture One will show removed copies as offline.</span>{/if}
          </div>
        </div>
      {/each}
    </div>
  </div>
{/each}
