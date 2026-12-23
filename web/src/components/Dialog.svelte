<script>
  // A modal on the native <dialog>. Escape and a click on the backdrop
  // close it, except while busy (a request is running). sub: an optional
  // line under the title naming what the dialog acts on.
  let { open = false, title, sub = '', onclose, busy = false, danger = false, children, actions } = $props();
  let el;
  const id = `dlg-${Math.random().toString(36).slice(2)}`;

  $effect(() => {
    if (open && !el.open) el.showModal();
    else if (!open && el.open) el.close();
  });

  function oncancel(e) {
    e.preventDefault(); // Escape: we decide
    if (!busy) onclose();
  }
  // The browser can close a modal on its own: Chrome's close watcher lets a
  // second Escape through even after cancel was prevented. Keep `open` in
  // step: tell the parent, or show it again while a request runs.
  function onnativeclose() {
    if (!open) return;
    if (busy) el.showModal();
    else onclose();
  }
  function onbackdrop(e) {
    if (e.target === el && !busy) onclose(); // the backdrop, not the box
  }
</script>

<!-- Escape is handled by the cancel event; the click is only the backdrop shortcut. -->
<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<dialog bind:this={el} {oncancel} onclose={onnativeclose} onclick={onbackdrop} aria-labelledby={id} class:danger>
  <div class="box">
    <div class="dh">
      <h2 {id}>{title}</h2>
      {#if sub}<p class="dsub">{sub}</p>{/if}
    </div>
    <div class="db">{@render children?.()}</div>
    <div class="actions">{@render actions?.()}</div>
  </div>
</dialog>

<style>
  dialog { padding: 0; border: 1px solid var(--field-line); border-radius: var(--r); background: var(--float); box-shadow: var(--shadow); color: var(--text);
    width: min(520px, calc(100% - 32px)); max-height: calc(100dvh - 32px - env(safe-area-inset-top) - env(safe-area-inset-bottom)); }
  dialog::backdrop { background: rgb(0 3 8 / .72); }
  /* Tidy 2.12: header, scrolling body, footer bar with the actions. */
  dialog[open] { display: flex; flex-direction: column; }
  .box { display: flex; flex-direction: column; flex: 1 1 auto; min-height: 0; overflow: auto; }
  .dh { padding: 18px 20px 4px; }
  h2 { margin: 0; font-size: 17px; letter-spacing: -.015em; overflow-wrap: anywhere; }
  .danger h2 { color: var(--bad); }
  .dsub { margin: 4px 0 0; color: var(--muted); font-size: 13px; overflow-wrap: anywhere; }
  .db { padding: 12px 20px 16px; }
  .db > :global(:first-child) { margin-top: 0; }
  .db > :global(:last-child) { margin-bottom: 0; }
  .actions { display: flex; gap: 8px; justify-content: flex-end; flex-wrap: wrap; padding: 12px 20px; border-top: 1px solid var(--line-soft); background: var(--panel);
    position: sticky; bottom: 0; margin-top: auto; }
  .actions:empty { display: none; }
  @media (max-width: 760px) {
    dialog { width: 100%; max-width: none; margin: auto 0 0; border-radius: 14px 14px 0 0; border-bottom: 0; }
    .dh { padding: 18px 16px 4px; }
    .db { padding: 12px 16px 16px; }
    .actions { flex-direction: column-reverse; padding: 12px 16px calc(12px + env(safe-area-inset-bottom)); }
    .actions :global(.btn) { justify-content: center; width: 100%; }
  }
</style>
