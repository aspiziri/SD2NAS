<script>
  // The Fixed tab (MYPR-586), for any check: each finding a change to the
  // archive fixed, with what the change did (its steps' old and new paths),
  // when, its undo log, and Revert. It knows no check: a change's title and
  // steps say everything. A change that fixed several findings (Set date on
  // many photos, MYPR-608) shows each finding its own step; its Revert
  // reverts them all.
  import { bare, fixedLine, revertLeft, shownSteps, stepsOf, changeFindings } from '../../lib/checks.js';
  import { plural } from '../../lib/messages.js';

  let { findings, canRevert = false, onrevert } = $props();
</script>

<div class="rows">
  {#each findings as f (f.id)}
    {@const c = f.change}
    {@const left = revertLeft(c)}
    {@const done = shownSteps(stepsOf(c, f.id).filter((s) => s.state === 'done'))}
    {@const together = changeFindings(c)}
    <div class="lrow fixed">
      <div class="lbody">
        <div class="linfo">
          <span class="lname"><b>{c?.title ?? f.folder}</b></span>
          {#each done.shown as s (s.seq)}
            {#if s.op === 'rewrite'}
              <span class="mono small step">{#if s.to !== s.from}<span class="muted">{bare(s.from)}</span> <span aria-label="renamed to">→</span>{' '}{/if}{bare(s.to)} <span class="muted">({s.note})</span></span>
            {:else}
              <span class="mono small step"><span class="muted">{bare(s.from)}</span> <span aria-label="renamed to">→</span> {bare(s.to)}</span>
            {/if}
          {/each}
          {#if done.more}<span class="muted small">and {plural(done.more, 'more', 'more')} (all in the undo log)</span>{/if}
          <span class="muted small">{fixedLine(c)}</span>
          {#if together > 1}<span class="muted small">Changed together with {plural(together - 1, 'other', 'others')}: Revert brings them all back.</span>{/if}
          {#if left}<div class="note warn small">The last revert left it as it is: {left}</div>{/if}
        </div>
        {#if canRevert && c}
          <button class="btn" onclick={() => onrevert(f)}>Revert</button>
        {/if}
      </div>
    </div>
  {/each}
</div>
