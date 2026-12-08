<script>
  // Folder/date mismatch (screen 08): one row per folder with sample
  // thumbnails, how many photos fall outside its date, and a suggested
  // name to copy. SD2NAS never renames archive folders.
  import Thumb from '../Thumb.svelte';
  import { toast } from '../../lib/toast.svelte.js';
  import { leaf, bare, extOf, mismatchLine } from '../../lib/checks.js';

  let { findings, selected, ontoggle } = $props();

  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text);
      toast(`Copied “${text}”.`, 'ok');
    } catch {
      toast("Couldn't copy: select the name and copy it yourself.", 'warn');
    }
  }
</script>

<div class="rows">
  {#each findings as f (f.id)}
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
