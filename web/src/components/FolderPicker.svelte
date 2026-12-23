<script>
  // A combobox over the archive's folders, or staging's (where), in the WAI-ARIA
  // combobox pattern: a text field whose list offers every folder whose name
  // holds what's typed. Picking one fills the field; typing a name that isn't
  // there is fine too, unless allowNew is false. The list
  // is a top-layer popover placed under (or above) the field, so the dialog's
  // scrolling box doesn't clip it.
  //
  // On a phone (the width where dialogs become bottom sheets) a list
  // floating by the field fights the keyboard, so the field is a button that
  // opens a full-screen chooser instead: search on top, the folders under it
  // in the page's own flow, nothing placed by hand. Picking a row only fills
  // the field; promoting stays the sheet's button.
  import { pickerOptions, pickerKey, matchSplit, findFolder, listPlace, chooserRows } from '../lib/picker.js';
  import { formatCount } from '../lib/format.js';

  // folders: [{name, files}] or null while loading; error: why they couldn't
  // be listed (they stay null), shown in the chooser. onenter: Enter with no
  // row highlighted (the dialog's submit). input: the text field; on a phone
  // it is the chooser's, so focusing it while the chooser is shut does
  // nothing and opening the dialog doesn't raise the keyboard. where:
  // 'archive' (Promote) or 'staging' (Move to…); allowNew: a typed name that
  // isn't listed may be used (a new folder).
  let { id, value = $bindable(''), folders = null, error = '', onenter, input = $bindable(null), where = 'archive', allowNew = true } = $props();

  const WORDS = {
    archive: { title: 'Archive folder', one: 'archive folder', list: "the archive's folders", many: 'archive folders', none: 'The archive has no folders yet.', creates: 'Promoting creates it.', first: 'Promoting creates the first one.' },
    staging: { title: 'Staging folder', one: 'staging folder', list: 'the staging folders', many: 'staging folders', none: 'There are no other staging folders.', creates: 'Moving creates it.', first: 'Type a name to create one.' },
  };
  const w = $derived(WORDS[where]);

  const narrow = window.matchMedia('(max-width: 760px)');
  let phone = $state(narrow.matches);
  $effect(() => {
    const f = () => (phone = narrow.matches);
    narrow.addEventListener('change', f);
    return () => narrow.removeEventListener('change', f);
  });

  let st = $state({ open: false, forced: false, active: -1 });
  let list = $state(null);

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
    const r = pickerKey(st, e.key, options.length, !!folders && !!findFolder(folders, value));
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

  // Place the list from the field's box (listPlace). It is measured, so it
  // must be showing first.
  function position() {
    if (!input || !list) return;
    const r = input.getBoundingClientRect();
    const vv = window.visualViewport;
    const view = vv ? { top: vv.offsetTop, bottom: vv.offsetTop + vv.height } : { top: 0, bottom: window.innerHeight };
    const p = listPlace(r, view, list.scrollHeight + list.offsetHeight - list.clientHeight); // rows, padding and border
    Object.assign(list.style, { left: `${r.left}px`, width: `${r.width}px`, top: `${p.top}px`, maxHeight: `${p.maxHeight}px` });
  }
  $effect(() => {
    if (!visible || !list) return;
    if (list.showPopover && !list.matches(':popover-open')) list.showPopover();
    position();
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
  // A list above the field moves as typing changes its height.
  $effect(() => {
    void options; // runs again whenever the rows change
    if (visible) position();
  });
  // Keep the highlighted row in view.
  $effect(() => {
    if (visible && st.active >= 0) list?.querySelector('.active')?.scrollIntoView({ block: 'nearest' });
  });

  // The phone's chooser: a second modal over the sheet. It edits value
  // live (the dialog lists folders at the depth typed); Cancel puts back
  // what was there.
  let sheet = $state(null);
  let choosing = $state(false);
  let prior = '';
  const chooser = $derived(folders || error ? chooserRows(folders, value, allowNew) : { create: null, rows: [], checked: false }); // unlisted: what's typed can still be used
  const exactName = $derived(folders ? findFolder(folders, value)?.name : undefined);

  function choose() {
    prior = value;
    choosing = true;
    sheet.showModal();
    input.focus(); // in the tap itself, or iOS won't raise the keyboard
    input.setSelectionRange(value.length, value.length);
  }
  function close(name) {
    value = name;
    input?.blur();
    choosing = false;
    sheet?.close();
  }
  function onsearchkey(e) {
    if (e.key !== 'Enter') return;
    e.preventDefault(); // Done fills the field; it never promotes
    if (value.trim()) close(exactName ?? value.trim());
  }
  // Fill what the keyboard leaves of the screen (the visual viewport), so the
  // last rows can scroll above it.
  $effect(() => {
    const vv = window.visualViewport;
    if (!choosing || !sheet || !vv) return;
    const fit = () => Object.assign(sheet.style, { top: `${vv.offsetTop}px`, height: `${vv.height}px` });
    fit();
    vv.addEventListener('resize', fit);
    vv.addEventListener('scroll', fit);
    return () => {
      vv.removeEventListener('resize', fit);
      vv.removeEventListener('scroll', fit);
    };
  });
</script>

{#snippet count(n)}<span class="ct">{n === 1 ? '1 file' : `${formatCount(n)} files`}</span>{/snippet}

{#if phone}
<button {id} type="button" class="field" aria-haspopup="dialog" onclick={choose}>
  <span class="val" class:ph={!value.trim()}>{value.trim() || 'Choose or name a folder'}</span>
  <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 4l4 4-4 4" /></svg>
</button>
<dialog class="chooser" bind:this={sheet} aria-labelledby="{id}-title" oncancel={(e) => { e.preventDefault(); close(prior); }}>
  <header>
    <button type="button" class="btn link" onclick={() => close(prior)}>Cancel</button>
    <h2 id="{id}-title">{w.title}</h2>
  </header>
  <div class="search">
    <svg class="glass" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true"><circle cx="7" cy="7" r="4.5" /><path d="M10.5 10.5L14 14" /></svg>
    <input type="text" bind:this={input} bind:value aria-label="Search or name a folder" placeholder="Search or name a folder"
      spellcheck="false" autocapitalize="off" autocomplete="off" enterkeyhint="done" onkeydown={onsearchkey} />
    {#if value}
      <button type="button" class="clear" aria-label="Clear" onpointerdown={(e) => e.preventDefault()} onclick={() => { value = ''; input.focus(); }}>
        <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="7" fill="currentColor" /><path d="M5.5 5.5l5 5M10.5 5.5l-5 5" stroke="var(--bg)" stroke-width="1.6" stroke-linecap="round" /></svg>
      </button>
    {/if}
  </div>
  <div class="rows">
    {#if chooser.create}
      <button type="button" class="row new" onclick={() => close(chooser.create)}>
        <span class="plus" aria-hidden="true">+</span>
        <span class="nm">{chooser.checked ? 'New folder' : 'Use'} <b>“{chooser.create}”</b></span>
      </button>
    {/if}
    {#if folders === null && error}
      <p class="phint warn">Couldn't list {w.list}, so this can't show or check them: {error}</p>
    {:else if folders === null}
      <p class="phint">Loading {w.list}…</p>
    {:else if chooser.rows.length}
      <h3>{value.trim() ? `Existing folders · ${chooser.rows.length}` : 'Existing folders, newest first'}</h3>
      {#each chooser.rows as f (f.name)}
        {@const [b, hit, a] = matchSplit(f.name, value)}
        <button type="button" class="row" class:on={f.name === exactName} onclick={() => close(f.name)}>
          <span class="nm">{b}<mark>{hit}</mark>{a}</span>
          {@render count(f.files)}
        </button>
      {/each}
    {:else if value.trim()}
      <p class="phint">No {w.one} contains “{value.trim()}”.</p>
    {:else if where === 'archive'}
      <p class="phint">The archive has no folders yet. Type a name to create the first one.</p>
    {:else}
      <p class="phint">{w.none}{allowNew ? ` ${w.first}` : ''}</p>
    {/if}
  </div>
</dialog>
{:else}
<div class="combo" class:open={visible}>
  <input {id} type="text" bind:this={input} bind:value role="combobox" aria-autocomplete="list" aria-expanded={visible} aria-controls={listId}
    aria-activedescendant={visible && st.active >= 0 ? `${id}-o${st.active}` : undefined} spellcheck="false" autocapitalize="off" autocomplete="off"
    oninput={() => (st = { open: true, forced: false, active: -1 })} onfocus={() => (st = { ...st, open: true })}
    onblur={() => (st = { open: false, forced: false, active: -1 })} {onkeydown} />
  <button class="toggle" type="button" tabindex="-1" aria-label="Show {w.many}" onpointerdown={(e) => e.preventDefault()} onclick={toggle}>
    <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 6l4 4 4-4" /></svg>
  </button>
  <ul id={listId} class="list" role="listbox" popover="manual" bind:this={list} hidden={!visible}>
    {#if visible && !options.length}
      <li class="opt empty">{folders.length ? `No ${w.many} contain “${value.trim()}”.${allowNew ? ` ${w.creates}` : ''}` : `${w.none}${allowNew ? ` ${w.first}` : ''}`}</li>
    {/if}
    {#each visible ? options : [] as f, i (f.name)}
      {@const [before, hit, after] = matchSplit(f.name, value)}
      <!-- svelte-ignore a11y_click_events_have_key_events -->
      <li id="{id}-o{i}" class="opt" class:active={i === st.active} role="option" aria-selected={i === st.active}
        onpointerdown={(e) => e.preventDefault()} onclick={() => pick(f)} onpointermove={() => { if (st.active !== i) st = { ...st, active: i }; }}>
        <span class="nm">{before}<mark>{hit}</mark>{after}</span>
        {@render count(f.files)}
      </li>
    {/each}
  </ul>
</div>
{/if}

<style>
  .combo { position: relative; }
  .combo input { padding-right: 44px; }
  .combo.open input { border-color: var(--accent); }
  .toggle { position: absolute; right: 0; top: 0; width: 44px; height: 100%; display: grid; place-items: center; background: none; border: 0;
    color: var(--muted); cursor: pointer; border-radius: 0 7px 7px 0; }
  .toggle:hover { color: var(--text); }
  .toggle svg { transition: transform .12s; }
  .open .toggle svg { transform: rotate(180deg); }
  /* A top-layer popover: fixed, placed by position(). Without popover
     support it falls back to sitting under the field. */
  .list { position: fixed; inset: auto; margin: 0; padding: 4px; list-style: none; overflow: auto; z-index: 2; color: var(--text);
    background: var(--float); border: 1px solid var(--field-line); border-radius: 10px; box-shadow: var(--shadow); }
  .list[hidden] { display: none; }
  .opt { display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 0 10px; border-radius: 6px; cursor: pointer; }
  .nm { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  mark { background: none; color: #fff; font-weight: 600; } /* the part that matches what's typed stands out */
  .ct { color: var(--muted); font-size: 12px; font-variant-numeric: tabular-nums; flex: none; }
  .opt.active { background: rgb(var(--accent-rgb) / .15); }
  .opt.empty { cursor: default; color: var(--muted); font-size: 13px; padding: 10px; line-height: 1.4; min-height: 0; }

  /* Phone: the field opens the chooser. It reads as the text field it
     stands for (global input metrics), with a chevron for "opens a page". */
  .field { display: flex; align-items: center; gap: 8px; width: 100%; min-height: 44px; padding: 9px 10px; background: var(--field); color: var(--text);
    border: 1px solid var(--field-line); border-radius: 8px; font: inherit; font-size: 16px; text-align: left; cursor: pointer; }
  .field svg { flex: none; color: var(--muted); }
  .val { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .val.ph { color: var(--muted); }
  .chooser { position: fixed; inset: 0 0 auto; width: 100%; max-width: none; height: 100dvh; max-height: none; margin: 0; padding: 0; border: 0;
    background: var(--panel); color: var(--text); overscroll-behavior: contain; }
  .chooser[open] { display: flex; flex-direction: column; }
  .chooser::backdrop { background: var(--panel); }
  header { display: grid; grid-template-columns: 1fr auto 1fr; align-items: center; min-height: 52px; padding: env(safe-area-inset-top) 8px 0; flex: none; }
  header .btn { justify-self: start; font-size: 16px; }
  header h2 { margin: 0; font-size: 15px; }
  .search { position: relative; flex: none; padding: 0 16px 12px; border-bottom: 1px solid var(--line); }
  .search input { font-size: 16px; padding-left: 36px; padding-right: 44px; }
  .search input:focus { outline: none; border-color: var(--accent); } /* as the open combobox */
  .glass { position: absolute; left: 28px; top: 14px; color: var(--muted); pointer-events: none; }
  .clear { position: absolute; right: 16px; top: 0; width: 44px; height: 44px; display: grid; place-items: center; background: none; border: 0;
    color: var(--muted); cursor: pointer; }
  .rows { flex: 1; min-height: 0; overflow-y: auto; -webkit-overflow-scrolling: touch; padding: 4px 0 calc(16px + env(safe-area-inset-bottom)); }
  .row { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 52px; padding: 0 16px; background: none; border: 0;
    border-bottom: 1px solid var(--line); color: var(--text); font: inherit; font-size: 15px; text-align: left; cursor: pointer; }
  .row:active { background: var(--panel2); }
  .row.on { box-shadow: inset 3px 0 var(--accent); background: var(--selected); }
  .row.new { color: var(--accent); }
  .row.new b { font-weight: 600; }
  .plus { display: grid; place-items: center; width: 24px; height: 24px; flex: none; border-radius: 50%; background: rgb(var(--accent-rgb) / .15);
    font-size: 18px; line-height: 1; }
  h3 { margin: 0; padding: 16px 16px 6px; font-size: 12px; font-weight: 500; color: var(--muted); }
  .phint { margin: 0; padding: 16px; color: var(--muted); font-size: 13px; line-height: 1.4; }
  .phint.warn { color: var(--warn); }
</style>
