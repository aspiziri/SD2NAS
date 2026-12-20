<script>
  // onview: with it the thumbnail is a button that shows the photo full screen
  // (the archive checks' lists, MYPR-616); name labels that button.
  let { sha, kind, label = '', onview = null, name = '' } = $props();
  let failed = $state(false); // /api/thumbs answered an error: show the placeholder, never retry
  const badge = $derived(label || (kind === 'raw' ? 'RAW' : kind === 'video' ? 'VIDEO' : 'JPG'));
  const icon = $derived(kind === 'raw' ? 'RAW' : kind === 'video' ? '🎞' : '🖼');
</script>

{#snippet inside()}
  {#if failed}
    <span class="ph" aria-hidden="true">{icon}</span>
  {:else}
    <img src="/api/thumbs/{sha}" alt="" draggable="false" loading="lazy" decoding="async" onerror={() => (failed = true)} />
  {/if}
  {#if kind === 'video'}<span class="play" aria-hidden="true">▶</span>{/if}
  <span class="b">{badge}</span>
{/snippet}

{#if onview}
  <button type="button" class="thumb view" onclick={onview} aria-label="Show {name || 'this file'} full screen" title="Show full screen">{@render inside()}</button>
{:else}
  <div class="thumb">{@render inside()}</div>
{/if}

<style>
  .thumb { aspect-ratio: 3 / 2; border-radius: 5px; position: relative; overflow: hidden; background: var(--panel2); }
  /* Fills its slot like the div does; :where so a list's own width (NamesList's 40px) wins. */
  :where(.view) { width: 100%; }
  .view { display: block; border: 0; padding: 0; margin: 0; color: inherit; font: inherit; cursor: zoom-in; }
  .view:hover img { filter: brightness(1.12); }
  .view:focus-visible { outline: var(--sel-ring); outline-offset: 1px; }
  img { width: 100%; height: 100%; object-fit: cover; display: block; }
  .ph { position: absolute; inset: 0; display: grid; place-items: center; font-size: 15px; font-weight: 700; color: var(--muted); }
  .b { position: absolute; left: 4px; bottom: 3px; font-size: 9px; font-weight: 700; background: rgba(0,0,0,.55); color: #fff; padding: 0 4px; border-radius: 3px; }
  .play { position: absolute; inset: 0; display: grid; place-items: center; font-size: 16px; color: #fff; opacity: .85; }
</style>
