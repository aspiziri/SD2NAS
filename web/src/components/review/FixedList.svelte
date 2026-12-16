<script>
  // The Fixed tab (MYPR-586), for any check: each finding a change to the
  // archive fixed, with what the change did (its steps' old and new paths),
  // when, its undo log, and Revert. It knows no check: a change's title and
  // steps say everything.
  import { bare, fixedLine, revertLeft, shownSteps } from '../../lib/checks.js';
  import { plural } from '../../lib/messages.js';

  let { findings, canRevert = false, onrevert } = $props();
</script>

<div class="rows">
  {#each findings as f (f.id)}
    {@const c = f.change}
    {@const left = revertLeft(c)}
    {@const done = shownSteps((c?.steps ?? []).filter((s) => s.state === 'done'))}
    <div class="lrow fixed">
      <div class="lbody">
        <div class="linfo">
          <span class="lname"><b>{c?.title ?? f.folder}</b></span>
          {#each done.shown as s (s.seq)}
            <span class="mono small step"><span class="muted">{bare(s.from)}</span> <span aria-label="renamed to">→</span> {bare(s.to)}</span>
          {/each}
          {#if done.more}<span class="muted small">and {plural(done.more, 'more', 'more')} (all in the undo log)</span>{/if}
          <span class="muted small">{fixedLine(c)}</span>
          {#if left}<div class="note warn small">The last revert left it as it is: {left}</div>{/if}
        </div>
        {#if canRevert && c}
          <button class="btn" onclick={() => onrevert(f)}>Revert</button>
        {/if}
      </div>
    </div>
  {/each}
</div>
