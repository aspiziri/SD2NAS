<!-- The mark (the app icon's memory card, as lines) and the name. Nav and Login. -->
<div class="brand">
  <svg viewBox="0 0 32 32" aria-hidden="true">
    <path class="card" d="M8 3h11.5L26 9.5V27a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z" />
    <path class="pins" d="M11 7.5v4M15 7.5v4M19 7.5v4" />
    <path class="arrow" d="M16 15.5v8.5M12 20l4 4 4-4" />
  </svg>
  <span class="word">SD<span class="two">2</span>NAS</span>
</div>

<style>
  .brand { display: flex; align-items: center; gap: 11px; }
  svg { width: 32px; height: 32px; flex: none; fill: none; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
  .card { stroke: var(--text); fill: rgb(var(--accent-rgb) / .08); }
  .pins { stroke: var(--muted); }
  .arrow { stroke: var(--accent); stroke-width: 2.4; }
  .word { font-weight: 650; font-size: 19px; letter-spacing: .09em; line-height: 1; }
  .two { color: var(--accent); }
</style>
