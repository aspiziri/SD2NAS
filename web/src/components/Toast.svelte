<script>
  import { toasts, dismiss } from '../lib/toast.svelte.js';
</script>

<div class="toasts" aria-live="polite">
  {#each toasts.items as t (t.id)}
    <button class="toast {t.kind}" class:sticky={t.sticky} onclick={() => dismiss(t.id)} title={t.sticky ? 'Close' : undefined}>{t.text}{#if t.sticky}<span class="x" aria-hidden="true">×</span>{/if}</button>
  {/each}
</div>

<style>
  .toasts { position: fixed; left: 50%; transform: translateX(-50%); bottom: calc(20px + env(safe-area-inset-bottom)); z-index: 40;
    display: flex; flex-direction: column; gap: 8px; width: min(480px, calc(100% - 32px)); pointer-events: none; }
  /* A dark panel with its kind on the edge, so a toast doesn't outshine the page. */
  .toast { pointer-events: auto; border: 1px solid rgb(var(--kind) / .4); border-left: 3px solid rgb(var(--kind)); border-radius: 10px; padding: 10px 16px; font: inherit; font-weight: 500; text-align: left;
    background: linear-gradient(rgb(var(--kind) / .1), rgb(var(--kind) / .1)), var(--float); color: var(--text); box-shadow: var(--shadow); min-height: 44px; cursor: pointer; --kind: var(--ok-rgb); }
  .toast.warn { --kind: var(--warn-rgb); }
  .toast.bad { --kind: var(--bad-rgb); }
  .toast.sticky { position: relative; padding-right: 40px; }
  .x { position: absolute; top: 6px; right: 12px; font-size: 20px; line-height: 1; opacity: .85; }
  @media (max-width: 760px) {
    .toasts { bottom: calc(var(--tabbar) + 116px + env(safe-area-inset-bottom)); } /* above the tab bar and a selection bar */
  }
</style>
