<script>
  import { untrack } from 'svelte';
  import { formatBytes, formatCapture, formatClock, extLabel } from '../lib/format.js';
  import { classifyGesture, TAP_SLOP } from '../lib/gesture.js';
  import { FIT, MAX_ZOOM, clampPan, zoomAt, panBy, pinch, settle, nextLevel, wheelFactor, zoomLabel } from '../lib/zoom.js';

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

  // Zoom, photos only (MYPR-707). view is clamped again whenever the window
  // (and with it the photo at Fit) changes size.
  let zoom = $state.raw(FIT);
  let eased = $state(false); // animate the change: buttons, keys and double-tap
  let dragging = $state(false);
  let stageWidth = $state(0);
  let stageHeight = $state(0);
  let imgWidth = $state(0);
  let imgHeight = $state(0);

  const sha = $derived(file.sha256);
  const video = $derived(file.kind === 'video');
  const playing = $derived(playingSha === sha);
  const unplayable = $derived(unplayableSha === sha);
  const canZoom = $derived(!video && loaded && !failed);
  const box = $derived({ width: stageWidth, height: stageHeight, imgWidth, imgHeight });
  const view = $derived(clampPan(zoom, box));
  const zoomed = $derived(view.scale > 1);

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
    zoom = FIT;
    eased = false; // the next photo opens at Fit, it doesn't shrink to it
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
    // Without those a touch screen hides (‹ ›, − +): they can't take the focus.
    const items = [...dialog.querySelectorAll('button:not(:disabled), input')].filter((x) => x.getClientRects().length > 0);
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

  function setView(next, ease = false) {
    eased = ease;
    zoom = next;
  }
  const CENTRE = { x: 0, y: 0 };
  function zoomTo(scale, point = CENTRE) {
    setView(zoomAt(view, scale, point, box), true);
  }
  // The − Fit + buttons. At either end the one pressed goes disabled, and
  // some browsers send no keys from a disabled button: focus the dialog.
  function pressZoom(scale) {
    zoomTo(scale);
    if (scale === 1 || scale === MAX_ZOOM) dialog.focus();
  }

  // zoomKey handles a key that zooms or pans, and says whether it did.
  function zoomKey(key) {
    if (!canZoom) return false;
    if (key === '+' || key === '=') zoomTo(nextLevel(view.scale, 1));
    else if (key === '-') zoomTo(nextLevel(view.scale, -1));
    else if (key === '0') zoomTo(1);
    else if (!zoomed) return false;
    else if (key === 'ArrowLeft') setView(panBy(view, 0.15 * stageWidth, 0, box), true);
    else if (key === 'ArrowRight') setView(panBy(view, -0.15 * stageWidth, 0, box), true);
    else if (key === 'ArrowUp') setView(panBy(view, 0, 0.15 * stageHeight, box), true);
    else if (key === 'ArrowDown') setView(panBy(view, 0, -0.15 * stageHeight, box), true);
    else return false;
    return true;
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
    else if (zoomKey(e.key)) { /* done */ }
    else if (e.key === 'ArrowLeft') prev();
    else if (e.key === 'ArrowRight') next();
    else if (e.key === 'Escape') onclose();
    else return;
    e.preventDefault();
  }

  // A point on the screen as zoom.js measures it, from the stage's centre.
  let stage;
  function fromCentre(e) {
    const r = stage.getBoundingClientRect();
    return { x: e.clientX - r.left - r.width / 2, y: e.clientY - r.top - r.height / 2 };
  }

  // On the whole dialog, bars included. Over a photo the page itself must
  // never zoom, also while the photo is still loading.
  function onwheel(e) {
    if (video) return;
    e.preventDefault();
    if (canZoom) zoomBy(wheelFactor(e), e);
  }
  function zoomBy(factor, e) {
    const next = zoomAt(view, view.scale * factor, fromCentre(e), box);
    setView(factor < 1 ? settle(next) : next);
  }
  // Safari on a Mac sends a trackpad pinch as gesture events instead. On an
  // iPhone they come with the fingers' pointer events, which already zoom.
  let gestureScale = 1;
  function ongesturestart(e) {
    if (video) return;
    e.preventDefault();
    gestureScale = e.scale;
  }
  function ongesturechange(e) {
    if (video) return;
    e.preventDefault();
    if (canZoom && pointers.size === 0) zoomBy(e.scale / gestureScale, e);
    gestureScale = e.scale;
  }

  // At Fit, swipe left or right for the next or previous file, down to close.
  // A tap on the left or right third steps; in the middle (anywhere on a
  // playing video) it shows or hides the bars. Zoomed, a drag pans and every
  // tap is a middle one. A double-tap in the middle zooms in, or back to Fit.
  // Two fingers zoom and pan. A gesture that ever had a second finger down
  // never steps, closes or toggles, even when that finger is the last one
  // lifted; the finger left over still pans.
  const DOUBLE_TAP_MS = 250;
  let start = null; // { x, y, zoomed, moved }: where the first finger went down, and whether since then the photo was ever zoomed, and a pan ever went past a tap
  let multi = false;
  const pointers = new Map(); // pointerId → where it is, from the stage's centre
  let tapTimer = 0; // a middle tap waiting to be a double-tap, before it toggles the bars
  let second = false; // this press came while one waited
  $effect(() => () => clearTimeout(tapTimer));

  function onpointerdown(e) {
    if (e.target.closest('button')) return; // the play button takes its own taps
    if (e.button !== 0) return;
    stage.setPointerCapture(e.pointerId); // a drag may end over a bar
    pointers.set(e.pointerId, fromCentre(e));
    if (pointers.size > 1) {
      multi = true;
      return;
    }
    start = { x: e.clientX, y: e.clientY, zoomed, moved: false };
    dragging = true;
    if (tapTimer) {
      clearTimeout(tapTimer);
      tapTimer = 0;
      second = true;
    }
  }
  // On the whole dialog, after the stage's own: a finger on a bar or a button
  // isn't the stage's, but with one on the photo it makes two.
  function onanypointerdown(e) {
    if (!e.isPrimary && pointers.size > 0) multi = true;
  }
  function onpointermove(e) {
    if (!pointers.has(e.pointerId)) return;
    if (e.buttons === 0) { // released where we weren't told, such as in a context menu
      onpointercancel(e);
      return;
    }
    const before = [...pointers.values()];
    pointers.set(e.pointerId, fromCentre(e));
    if (!canZoom) return;
    const now = [...pointers.values()];
    if (now.length > 1) setView(pinch(view, before, now, box));
    else if (zoomed) {
      start.zoomed = true;
      if (Math.abs(e.clientX - start.x) >= TAP_SLOP || Math.abs(e.clientY - start.y) >= TAP_SLOP) start.moved = true;
      setView(panBy(view, now[0].x - before[0].x, now[0].y - before[0].y, box));
    }
  }
  function onpointerup(e) {
    if (!pointers.delete(e.pointerId) || pointers.size > 0) return;
    const action = classifyGesture({
      dx: e.clientX - start.x,
      dy: e.clientY - start.y,
      x: e.clientX,
      width: stageWidth,
      multi,
      tapSteps: !playing,
      zoomed: zoomed || start.zoomed,
      moved: start.moved,
    });
    const double = second && action === 'toggle' && canZoom;
    endGesture(double);
    if (action === 'next') next();
    else if (action === 'prev') prev();
    else if (action === 'close') onclose();
    else if (double) zoomTo(zoomed ? 1 : 2, fromCentre(e));
    else if (action === 'toggle' && canZoom) tapTimer = setTimeout(toggleBars, DOUBLE_TAP_MS);
    else if (action === 'toggle') toggleBars();
  }
  function onpointercancel(e) {
    if (pointers.delete(e.pointerId) && pointers.size === 0) endGesture(false);
  }
  function endGesture(double) {
    if (second && !double) toggleBars(); // the tap before was a single one after all
    second = false;
    if (multi) setView(settle(view));
    multi = false;
    dragging = false;
  }
  function toggleBars() {
    tapTimer = 0;
    chrome = !chrome;
  }
</script>

<svelte:window {onkeydown} />

<div class="lightbox" role="dialog" aria-modal="true" aria-label={file.name} tabindex="-1" bind:this={dialog} use:portal
  onpointerdown={onanypointerdown} {onwheel} {ongesturestart} {ongesturechange}>
  <div class="stage" class:zoomed class:dragging role="presentation" bind:this={stage} bind:clientWidth={stageWidth} bind:clientHeight={stageHeight}
    {onpointerdown} {onpointermove} {onpointerup} {onpointercancel}>
    {#key sha}
      {#if playing}
        <!-- svelte-ignore a11y_media_has_caption -->
        <video src="/api/video/{file.sha256}" poster="/api/preview/{file.sha256}" autoplay playsinline
          bind:this={player} bind:currentTime={time} bind:duration
          onplay={() => (paused = false)} onpause={() => (paused = true)}
          onerror={() => (unplayableSha = sha)}></video>
      {:else}
        <img src="/api/preview/{file.sha256}" alt={file.name} draggable="false" class:hidden={!loaded} class:eased
          bind:offsetWidth={imgWidth} bind:offsetHeight={imgHeight}
          style:transform={zoomed ? `translate(${view.x}px, ${view.y}px) scale(${view.scale})` : null}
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
      {#if canZoom}
        <div class="zoom">
          <button class="icon by" onclick={() => pressZoom(nextLevel(view.scale, -1))} disabled={!zoomed} aria-label="Zoom out">−</button>
          <button class="level" onclick={() => pressZoom(1)} disabled={!zoomed} aria-label="Reset zoom">{zoomLabel(view.scale)}</button>
          <button class="icon by" onclick={() => pressZoom(nextLevel(view.scale, 1))} disabled={view.scale >= MAX_ZOOM} aria-label="Zoom in">+</button>
        </div>
      {/if}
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
  .lightbox { position: fixed; inset: 0; z-index: 50; background: #000; color: var(--text); touch-action: none; }
  .stage { position: absolute; inset: 0; display: grid; grid-template: minmax(0, 1fr) / minmax(0, 1fr); place-items: center; overflow: hidden; touch-action: none; user-select: none; }
  .stage img, .stage video { max-width: 100%; max-height: 100%; object-fit: contain; -webkit-user-drag: none; }
  .stage.zoomed { cursor: grab; }
  .stage.zoomed.dragging { cursor: grabbing; }
  .stage img.eased { transition: transform .15s ease-out; }
  @media (prefers-reduced-motion: reduce) { .stage img.eased { transition: none; } }
  .hidden { visibility: hidden; }
  .msg { position: absolute; color: var(--muted); }
  .top { position: absolute; top: 0; left: 0; right: 0; display: flex; align-items: center; gap: 12px; padding: calc(8px + env(safe-area-inset-top)) calc(12px + env(safe-area-inset-right)) 8px calc(12px + env(safe-area-inset-left)); background: linear-gradient(rgba(0,0,0,.7) calc(100% - 24px), transparent); }
  .bottom { position: absolute; left: 0; right: 0; bottom: 0; padding: 16px calc(16px + env(safe-area-inset-right)) calc(14px + env(safe-area-inset-bottom)) calc(16px + env(safe-area-inset-left)); background: linear-gradient(transparent, rgba(0,0,0,.7) 16px, rgba(0,0,0,.75)); font-size: 13px; }
  .fname { font-weight: 600; overflow-wrap: anywhere; }
  .meta { color: #c5d0d6; } /* lighter than --muted: a bright photo may be behind it */
  .warn { color: var(--warn); }
  .controls { display: flex; align-items: center; gap: 10px; margin-bottom: 8px; }
  .controls input { flex: 1; min-width: 0; height: 44px; margin: 0; accent-color: var(--accent); }
  .clock { font-variant-numeric: tabular-nums; }
  .play { position: absolute; background: rgba(0,0,0,.55); border: 2px solid rgba(255,255,255,.85); color: #fff; width: 72px; height: 72px; border-radius: 50%; font-size: 28px; padding-left: 6px; cursor: pointer; }
  .play:hover { background: rgba(0,0,0,.75); }
  /* Dark, with an outline: a zoomed photo runs under them, and may be bright. */
  .icon, .step, .level { background: rgba(0,0,0,.55); border: 1px solid rgba(255,255,255,.25); color: #fff; cursor: pointer; }
  .icon:hover:not(:disabled), .step:hover:not(:disabled), .level:hover:not(:disabled) { background: rgba(0,0,0,.75); }
  .icon:disabled, .step:disabled { opacity: .25; cursor: default; }
  .icon { width: 44px; height: 44px; border-radius: 50%; font-size: 18px; }
  .zoom { margin-left: auto; display: flex; gap: 4px; }
  .level { min-width: 60px; height: 44px; padding: 0 12px; border-radius: 999px; font-family: inherit; font-size: 13px; font-weight: 500; font-variant-numeric: tabular-nums; }
  .level:disabled { cursor: default; }
  .step { position: absolute; top: 50%; transform: translateY(-50%); width: 44px; height: 64px; font-size: 32px; border-radius: 8px; }
  .prev { left: calc(8px + env(safe-area-inset-left)); }
  .next { right: calc(8px + env(safe-area-inset-right)); }
  @media (hover: none) { .step, .by, .level:disabled { display: none; } }
</style>
