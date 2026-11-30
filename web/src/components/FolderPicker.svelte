<script>
  // A combobox over the archive's folders (WAI-ARIA combobox pattern): a text
  // field whose list offers every folder whose name holds what's typed. Picking
  // one fills the field; typing a name that isn't there is fine too. The list
  // is a top-layer popover placed under (or above) the field, so the dialog's
  // scrolling box doesn't clip it.
  import { pickerOptions, pickerKey, matchSplit } from '../lib/picker.js';
  import { formatCount } from '../lib/format.js';

  // folders: [{name, files}] or null while loading. onenter: Enter with no
  // row highlighted (the dialog's submit).
  let { id, value = $bindable(''), folders = null, onenter, input = $bindable(null) } = $props();

  let st = $state({ open: false, forced: false, active: -1 });
  let list = $state(null);
  let place = $state('');

  const options = $derived(folders ? pickerOptions(folders, value, st.forced) : []);
  const visible = $derived(st.open && folders !== null && (options.length > 0 || st.forced));
  const listId = $derived(`${id}-list`);

  function pick(f) {
    value = f.name;
    st = { open: false, forced: false, active: -1 };
    input?.focus();
    input?.setSelectionRange(f.name.length, f.name.length);
  }
  function onkeydown(e) {
    const r = pickerKey(st, e.key, options.length);
    st = r.state;
    if (r.handled) {
      e.preventDefault(); // Esc: keeps the dialog open; Enter: doesn't submit
      e.stopPropagation();
    }
    if (r.pick >= 0) pick(options[r.pick]);
    else if (e.key === 'Enter' && !r.handled) onenter?.();
  }
  function toggle() {
    st = visible ? { open: false, forced: false, active: -1 } : { open: true, forced: true, active: -1 };
    input?.focus();
  }

  // Place the list from the field's box: below it, or above when there's
  // less room below than the list needs (a phone with the keyboard up).
  const LIST_MAX = 228;
  function position() {
    if (!input || !list) return;
    const r = input.getBoundingClientRect();
    const vv = window.visualViewport;
    const bottom = vv ? vv.offsetTop + vv.height : window.innerHeight;
    const below = bottom - r.bottom - 8;
    const above = r.top - (vv ? vv.offsetTop : 0) - 8;
    const up = below < LIST_MAX && above > below;
    const room = Math.max(up ? above : below, 88);
    place = `left:${r.left}px;width:${r.width}px;max-height:min(${LIST_MAX}px, ${room}px);` +
      (up ? `top:auto;bottom:${window.innerHeight - r.top + 4}px` : `bottom:auto;top:${r.bottom + 4}px`);
  }
  $effect(() => {
    if (!visible || !list) return;
    position();
    if (list.showPopover && !list.matches(':popover-open')) list.showPopover();
    const vv = window.visualViewport;
    window.addEventListener('resize', position);
    window.addEventListener('scroll', position, true); // the dialog's box scrolls too
    vv?.addEventListener('resize', position);
    vv?.addEventListener('scroll', position);
    return () => {
      window.removeEventListener('resize', position);
      window.removeEventListener('scroll', position, true);
      vv?.removeEventListener('resize', position);
      vv?.removeEventListener('scroll', position);
      if (list?.hidePopover && list.matches(':popover-open')) list.hidePopover();
    };
  });
  // Keep the highlighted row in view.
  $effect(() => {
    if (visible && st.active >= 0) list?.querySelector('.active')?.scrollIntoView({ block: 'nearest' });
  });
</script>

<div class="combo" class:open={visible}>
  <input {id} type="text" bind:this={input} bind:value role="combobox" aria-autocomplete="list" aria-expanded={visible} aria-controls={listId}
    aria-activedescendant={visible && st.active >= 0 ? `${id}-o${st.active}` : undefined} spellcheck="false" autocapitalize="off" autocomplete="off"
    oninput={() => (st = { open: true, forced: false, active: -1 })} onfocus={() => (st = { ...st, open: true })}
    onblur={() => (st = { open: false, forced: false, active: -1 })} {onkeydown} />
  <button class="toggle" type="button" tabindex="-1" aria-label="Show archive folders" onpointerdown={(e) => e.preventDefault()} onclick={toggle}>
    <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 6l4 4 4-4" /></svg>
  </button>
  <ul id={listId} class="list" role="listbox" popover="manual" bind:this={list} hidden={!visible} style={place}>
    {#if visible && !options.length}
      <li class="opt empty">{folders.length ? `No archive folders contain “${value.trim()}”. Promoting creates it.` : 'The archive has no folders yet. Promoting creates the first one.'}</li>
    {/if}
    {#each visible ? options : [] as f, i (f.name)}
      {@const [before, hit, after] = matchSplit(f.name, value)}
      <!-- svelte-ignore a11y_click_events_have_key_events -->
      <li id="{id}-o{i}" class="opt" class:active={i === st.active} role="option" aria-selected={i === st.active}
        onpointerdown={(e) => e.preventDefault()} onclick={() => pick(f)} onpointermove={() => { if (st.active !== i) st = { ...st, active: i }; }}>
        <span class="nm"><span class="rest">{before}</span><span class="typed">{hit}</span><span class="rest">{after}</span></span>
        <span class="ct">{f.files === 1 ? '1 file' : `${formatCount(f.files)} files`}</span>
      </li>
    {/each}
  </ul>
</div>

<style>
  .combo { position: relative; }
  .combo input { padding-right: 44px; }
  .combo.open input { border-color: var(--accent); }
  .toggle { position: absolute; right: 0; top: 0; width: 44px; height: 44px; display: grid; place-items: center; background: none; border: 0;
    color: var(--muted); cursor: pointer; border-radius: 0 7px 7px 0; }
  .toggle:hover { color: var(--text); }
  .toggle svg { transition: transform .12s; }
  .open .toggle svg { transform: rotate(180deg); }
  /* A top-layer popover: fixed, placed by position(). Without popover
     support it falls back to sitting under the field. */
  .list { position: fixed; inset: auto; margin: 0; padding: 4px; list-style: none; overflow: auto; z-index: 2; color: var(--text);
    background: var(--panel2); border: 1px solid var(--line); border-radius: 8px; box-shadow: 0 8px 24px rgba(5, 9, 15, .6); }
  .list[hidden] { display: none; }
  .opt { display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 0 10px; border-radius: 6px; cursor: pointer; }
  .nm { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .typed { color: var(--muted); } /* the typed part steps back… */
  .rest { color: var(--text); font-weight: 500; } /* …the part that differs leads */
  .ct { color: var(--muted); font-size: 12px; font-variant-numeric: tabular-nums; flex: none; }
  .opt.active { background: rgba(79, 156, 249, .15); }
  .opt.active .rest { color: #fff; }
  .opt.empty { cursor: default; color: var(--muted); font-size: 13px; padding: 10px; line-height: 1.4; min-height: 0; }
</style>
