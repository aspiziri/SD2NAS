<script>
  import { untrack } from 'svelte';
  import { formatBytes, formatCapture, formatClock, extLabel } from '../lib/format.js';
  import { classifyGesture } from '../lib/gesture.js';

  // where(file): the folder it is in, when files span several. undated: what
  // stands for a missing capture time; "" leaves it out (the archive checks,
  // whose findings may not carry one, MYPR-616).
  let { files, index = $bindable(), onclose, where = null, undated = 'No capture time' } = $props();

  const file = $derived(files[index]);
  let loaded = $state(false);
  let failed = $state(false);
  let chrome = $state(true); // top and bottom bars
  // Keyed by file rather than a flag the effect below resets: the effect runs
  // after the render that shows the next file, so a flag would mount (and
  // start loading) that file's player for one render.
  let playingSha = $state(null); // the video whose player has replaced its preview
  let unplayableSha = $state(null);
  // The player's own controls: native ones hide while playing and, filling
  // the screen, sit under the iPhone home indicator.
  let player = $state();
  let paused = $state(true);
  let time = $state(0); // bound both ways: setting it seeks
  let duration = $state(NaN);

  const sha = $derived(file.sha256);
  const video = $derived(file.kind === 'video');
  const playing = $derived(playingSha === sha);
  const unplayable = $derived(unplayableSha === sha);

  // A new file (not merely a refetched list): reset the load state and warm
  // the neighbours' previews.
  $effect(() => {
    sha;
    loaded = false;
    failed = false;
    playingSha = null; // coming back to a video shows its preview again
    unplayableSha = null;
    paused = true;
    time = 0;
    duration = NaN;
    untrack(() => {
      for (const j of [index - 1, index + 1]) {
        if (j >= 0 && j < files.length) new Image().src = `/api/preview/${files[j].sha256}`;
      }
    });
  });

  let dialog;

  // Modal: lock scroll, make the page behind inert, focus the dialog, and
  // give focus back to whatever opened it on close.
  $effect(() => {
    const opener = document.activeElement;
    const app = document.querySelector('.app');
    document.body.classList.add('noscroll');
    if (app) app.inert = true;
    dialog.focus();
    return () => {
      document.body.classList.remove('noscroll');
      if (app) app.inert = false;
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
    };
  });

  // Render the dialog directly under <body> so the inert page doesn't contain it.
  function portal(node) {
    document.body.appendChild(node);
  }

  function trapTab(e) {
    const items = [...dialog.querySelectorAll('button:not(:disabled), input')];
    if (items.length === 0) {
      e.preventDefault();
      dialog.focus();
      return;
    }
    const at = items.indexOf(document.activeElement);
    const to = e.shiftKey ? (at <= 0 ? items.length - 1 : at - 1) : at === items.length - 1 ? 0 : at + 1;
    e.preventDefault();
    items[to].focus();
  }

  function togglePlay() {
    if (player.paused) player.play().catch(() => {}); // refused: it stays paused, and the button says so
    else player.pause();
  }

  function prev() {
    if (index > 0) index -= 1;
  }
  function next() {
    if (index < files.length - 1) index += 1;
  }

  function onkeydown(e) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === 'Tab') {
      trapTab(e);
      return;
    }
    // The focused scrubber's own keys (arrows seek) win over stepping.
    if (e.target instanceof HTMLInputElement && e.key !== 'Escape') return;
    if (e.key === ' ' && player && !(e.target instanceof HTMLButtonElement)) togglePlay();
    else if (e.key === 'ArrowLeft') prev();
    else if (e.key === 'ArrowRight') next();
    else if (e.key === 'Escape') onclose();
    else return;
    e.preventDefault();
  }

  // Swipe left or right for the next or previous file, down to close. A tap
  // on the left or right third steps; in the middle (anywhere on a playing
  // video) it shows or hides the bars.
  // A gesture that ever had a second finger down (a pinch) does nothing, even
  // when that finger is the last one lifted.
  let start = null;
  let multi = false;
  const pointers = new Set();
  function onpointerdown(e) {
    if (e.target.closest('button')) return; // the play button takes its own taps
    pointers.add(e.pointerId);
    if (pointers.size > 1) multi = true;
    if (e.isPrimary) start = { x: e.clientX, y: e.clientY };
  }
  function onpointerup(e) {
    pointers.delete(e.pointerId);
    const s = start;
    const wasMulti = multi;
    if (pointers.size === 0) multi = false;
    if (!s || !e.isPrimary) return;
    start = null;
    const action = classifyGesture({
      dx: e.clientX - s.x,
      dy: e.clientY - s.y,
      x: e.clientX,
      width: e.currentTarget.clientWidth,
      multi: wasMulti,
      tapSteps: !playing,
    });
    if (action === 'next') next();
    else if (action === 'prev') prev();
    else if (action === 'close') onclose();
    else if (action === 'toggle') chrome = !chrome;
  }
  function onpointercancel(e) {
    pointers.delete(e.pointerId);
    if (pointers.size === 0) multi = false;
    if (e.isPrimary) start = null;
  }
</script>

<svelte:window {onkeydown} />

<div class="lightbox" role="dialog" aria-modal="true" aria-label={file.name} tabindex="-1" bind:this={dialog} use:portal>
  <div class="stage" role="presentation" {onpointerdown} {onpointerup} {onpointercancel}>
    {#key sha}
      {#if playing}
        <!-- svelte-ignore a11y_media_has_caption -->
        <video src="/api/video/{file.sha256}" poster="/api/preview/{file.sha256}" autoplay playsinline
          bind:this={player} bind:currentTime={time} bind:duration
          onplay={() => (paused = false)} onpause={() => (paused = true)}
          onerror={() => (unplayableSha = sha)}></video>
      {:else}
        <img src="/api/preview/{file.sha256}" alt={file.name} draggable="false" class:hidden={!loaded}
          onload={() => (loaded = true)} onerror={() => (failed = true)} />
      {/if}
    {/key}
    {#if unplayable}
      <div class="msg">This browser can’t play this video.</div>
    {:else if video && !playing}
      <button class="play" onclick={() => (playingSha = sha)} aria-label="Play video">▶</button>
    {:else if failed && !playing}
      <div class="msg">No preview for this file.</div>
    {:else if !loaded && !playing}
      <div class="msg">Loading…</div>
    {/if}
  </div>
  {#if chrome}
    <div class="top">
      <button class="icon" onclick={onclose} aria-label="Close">✕</button>
      <span>{index + 1} / {files.length}</span>
      {#if video && !playing}<span class="pill">Video · frame at 1 s</span>{/if}
    </div>
    <div class="bottom">
      {#if playing && !unplayable}
        <div class="controls">
          <button class="icon" onclick={togglePlay} aria-label={paused ? 'Play' : 'Pause'}>{paused ? '▶\uFE0E' : '❚❚'}</button>
          <span class="clock">{formatClock(time)}</span>
          <input type="range" min="0" max={duration || 0} step="any" bind:value={time} aria-label="Position" />
          <span class="clock">{formatClock(duration)}</span>
        </div>
      {/if}
      <div class="fname">{file.name}</div>
      {#if where}<div class="meta">In {where(file)}</div>{/if}
      <div class="meta">
        {#if file.capture_time || undated}{file.capture_time ? formatCapture(file.capture_time) : undated}{file.tz_offset ? ` (UTC${file.tz_offset})` : ''}{' · '}{/if}{formatBytes(file.size)} · {extLabel(file)}
      </div>
      {#each file.clock_warnings ?? [] as w}<div class="warn">⚠ {w}</div>{/each}
    </div>
    <button class="step prev" onclick={prev} disabled={index === 0} aria-label="Previous">‹</button>
    <button class="step next" onclick={next} disabled={index === files.length - 1} aria-label="Next">›</button>
  {/if}
</div>

<style>
  .lightbox:focus { outline: none; }
  .lightbox { position: fixed; inset: 0; z-index: 50; background: #000; color: var(--text); }
  .stage { position: absolute; inset: 0; display: grid; grid-template: minmax(0, 1fr) / minmax(0, 1fr); place-items: center; overflow: hidden; touch-action: none; user-select: none; }
  .stage img, .stage video { max-width: 100%; max-height: 100%; object-fit: contain; -webkit-user-drag: none; }
  .hidden { visibility: hidden; }
  .msg { position: absolute; color: var(--muted); }
  .top { position: absolute; top: 0; left: 0; right: 0; display: flex; align-items: center; gap: 12px; padding: calc(8px + env(safe-area-inset-top)) calc(12px + env(safe-area-inset-right)) 8px calc(12px + env(safe-area-inset-left)); background: linear-gradient(rgba(0,0,0,.7), transparent); }
  .bottom { position: absolute; left: 0; right: 0; bottom: 0; padding: 16px calc(16px + env(safe-area-inset-right)) calc(14px + env(safe-area-inset-bottom)) calc(16px + env(safe-area-inset-left)); background: linear-gradient(transparent, rgba(0,0,0,.75)); font-size: 13px; }
  .fname { font-weight: 600; overflow-wrap: anywhere; }
  .meta { color: var(--muted); }
  .warn { color: var(--warn); }
  .controls { display: flex; align-items: center; gap: 10px; margin-bottom: 8px; }
  .controls input { flex: 1; min-width: 0; height: 44px; margin: 0; accent-color: var(--accent); }
  .clock { font-variant-numeric: tabular-nums; }
  .play { position: absolute; background: rgba(0,0,0,.55); border: 2px solid rgba(255,255,255,.85); color: #fff; width: 72px; height: 72px; border-radius: 50%; font-size: 28px; padding-left: 6px; cursor: pointer; }
  .play:hover { background: rgba(0,0,0,.75); }
  .icon { background: rgba(255,255,255,.12); border: 0; color: #fff; width: 44px; height: 44px; border-radius: 50%; font-size: 18px; cursor: pointer; }
  .step { position: absolute; top: 50%; transform: translateY(-50%); background: rgba(255,255,255,.12); border: 0; color: #fff; width: 44px; height: 64px; font-size: 32px; border-radius: 8px; cursor: pointer; }
  .step:hover:not(:disabled) { background: rgba(255,255,255,.25); }
  .step:disabled { opacity: .25; cursor: default; }
  .prev { left: calc(8px + env(safe-area-inset-left)); }
  .next { right: calc(8px + env(safe-area-inset-right)); }
  @media (hover: none) { .step { display: none; } }
</style>
