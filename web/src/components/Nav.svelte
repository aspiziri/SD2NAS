<script>
  import { live } from '../lib/live.svelte.js';
  import { damagedOpen, badgeText } from '../lib/checks.js';
  import Brand from './Brand.svelte';
  import Icon from './Icon.svelte';

  let { tab, version } = $props();
  const importing = $derived(live.current.running !== null || live.current.queued.length > 0);
  // Changed since indexed, plus open broken and silently damaged files (the checks that may mean a lost photo).
  const archiveBadge = $derived((live.indexer.changed ?? 0) + damagedOpen(live.checks));
</script>

<nav class="nav" aria-label="Main">
  <div class="brand"><Brand /></div>
  <a href="/ingest" class="tab" class:active={tab === 'ingest'} aria-current={tab === 'ingest' ? 'page' : undefined}>
    <Icon name="card" />
    <span class="label">Card ingest</span>
    {#if importing}<span class="pill live">live</span>{/if}
  </a>
  <a href="/staging" class="tab" class:active={tab === 'staging'} aria-current={tab === 'staging' ? 'page' : undefined}>
    <Icon name="folder" />
    <span class="label">Staging</span>
  </a>
  <a href="/archive" class="tab" class:active={tab === 'archive'} aria-current={tab === 'archive' ? 'page' : undefined}>
    <Icon name="archive" />
    <span class="label">Archive</span>
    {#if archiveBadge}<span class="pill warn" title="Changed since indexed, broken files and silent damage">{badgeText(archiveBadge)}</span>{/if}
  </a>
  <hr />
  <a href="/settings" class="tab" class:active={tab === 'settings'} aria-current={tab === 'settings' ? 'page' : undefined}>
    <Icon name="sliders" />
    <span class="label">Settings</span>
  </a>
  <div class="foot">
    <span class="conn"><span class="dot" class:off={!live.connected}></span>{live.connected ? 'Live updates on' : 'Reconnecting…'}</span>
    {#if version}<span class="ver">Version <span class="mono">{version}</span></span>{/if}
  </div>
</nav>

<style>
  .nav { background: var(--nav); border-right: 1px solid var(--line-soft); padding: 16px 10px 12px; display: flex; flex-direction: column; gap: 2px; position: sticky; top: env(safe-area-inset-top); height: 100vh; height: calc(100dvh - env(safe-area-inset-top)); }
  .brand { padding: 2px 10px 16px; margin: 0 0 12px; border-bottom: 1px solid var(--line-soft); }
  hr { width: calc(100% - 20px); margin: 10px; border: 0; border-top: 1px solid var(--line-soft); }
  .tab { position: relative; color: var(--muted); text-decoration: none; padding: 0 12px; border-radius: 8px; display: flex; align-items: center; gap: 11px; min-height: 40px; font-weight: 500; transition: background .15s, color .15s; }
  .tab:hover { background: rgb(255 255 255 / .03); color: var(--text); }
  .tab.active { background: var(--panel2); color: var(--text); }
  .tab.active :global(svg) { color: var(--accent); filter: drop-shadow(0 0 5px rgb(var(--accent-rgb) / .45)); }
  /* The lit edge of the current page. */
  .tab.active::before { content: ''; position: absolute; left: 0; top: 50%; width: 3px; height: 20px; margin-top: -10px; border-radius: 0 3px 3px 0; background: var(--accent); box-shadow: 0 0 8px var(--accent); }
  .label { flex: 1; }
  .foot { margin-top: auto; display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--muted); padding: 11px 12px; border: 1px solid var(--line); border-radius: 10px; background: rgb(255 255 255 / .015); }
  .conn { display: flex; align-items: center; gap: 9px; font-size: 11px; font-weight: 500; letter-spacing: .05em; text-transform: uppercase; color: var(--text); }
  .dot { position: relative; width: 8px; height: 8px; flex: none; border-radius: 50%; background: var(--accent); box-shadow: 0 0 0 3px rgb(var(--accent-rgb) / .2); }
  .dot::after { content: ''; position: absolute; inset: 0; border-radius: 50%; background: var(--accent); animation: ping 2.4s cubic-bezier(0, 0, .2, 1) infinite; }
  .dot.off { background: var(--warn); box-shadow: 0 0 0 3px rgb(var(--warn-rgb) / .2); }
  .dot.off::after { content: none; }
  @keyframes ping { 60%, 100% { transform: scale(2.4); opacity: 0; } }
  @media (prefers-reduced-motion: reduce) { .dot::after { animation: none; } }
  @media (min-width: 761px) and (pointer: coarse) { .tab { min-height: 44px; } }
  @media (max-width: 760px) {
    .nav { position: fixed; top: auto; left: 0; right: 0; bottom: 0; height: auto; z-index: 10; flex-direction: row; justify-content: space-around; gap: 0; padding: 6px calc(8px + env(safe-area-inset-right)) calc(6px + env(safe-area-inset-bottom)) calc(8px + env(safe-area-inset-left)); border-right: 0; border-top: 1px solid var(--line); }
    .brand, .foot, hr { display: none; }
    .nav { width: auto; max-width: 100vw; overflow: hidden; }
    .tab { flex: 1 1 0; min-width: 0; max-width: 160px; flex-direction: column; justify-content: center; gap: 3px; padding: 6px 4px; min-height: 52px; font-size: 11px; }
    .label { flex: none; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .tab.active, .tab:hover { background: none; }
    .tab.active { color: var(--accent); }
    .tab.active::before { left: 50%; top: -6px; width: 28px; height: 3px; margin: 0 0 0 -14px; border-radius: 0 0 3px 3px; }
    .pill { position: absolute; top: 2px; left: calc(50% + 8px); }
  }
</style>
