<script>
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { describeError, plural } from '../lib/messages.js';
  import { toast } from '../lib/toast.svelte.js';
  import { FIELDS, changedKeys, fieldOfError, checkField } from '../lib/settings.js';
  import { loadPref, savePref, PATTERN_KEY } from '../lib/prefs.js';
  import { promoteTarget, rememberedPattern, hasToken, DEFAULT_PATTERN } from '../lib/naming.js';
  import Icon from '../components/Icon.svelte';

  let loaded = $state(null); // settings as the server has them
  let defaults = $state({});
  let form = $state({});
  let loadError = $state('');
  let saving = $state(false);
  let saveError = $state(''); // a 400 sentence that names no field
  let serverErrors = $state({}); // key -> the server's sentence
  let authRequired = $state(false);
  let signingOut = $state(false);

  let pattern = $state(rememberedPattern(loadPref(PATTERN_KEY, null, null))); // what Staging starts from
  let patternSaved = $state(pattern);

  const changed = $derived(loaded ? changedKeys(loaded, form) : {});
  const dirty = $derived(Object.keys(changed).length > 0);
  const sample = { name: '2024-05-01 - Yosemite' };
  const patternTarget = $derived(promoteTarget(sample, pattern));
  const patternError = $derived(patternTarget.error || (hasToken(pattern.trim() || DEFAULT_PATTERN) ? '' : 'Use at least one token: without one, every folder would go to the same place'));
  const backupIsDefault = $derived(loaded !== null && loaded.backup_dir === defaults.backup_dir);

  function adopt(res) {
    loaded = { ...res.settings };
    defaults = { ...res.defaults };
    form = { ...res.settings };
    serverErrors = {};
    saveError = '';
  }

  let ctl = null; // the load in flight; a newer one aborts it
  async function load() {
    ctl?.abort();
    const mine = (ctl = new AbortController());
    try {
      const res = await api('/api/settings', { signal: mine.signal });
      if (mine.signal.aborted) return;
      adopt(res);
      loadError = '';
    } catch (err) {
      if (err.name === 'AbortError' || mine.signal.aborted) return;
      loadError = describeError(err); // the last good data stays on screen
    }
  }

  onMount(() => {
    load();
    return () => ctl?.abort();
  });
  onMount(() => {
    api('/api/auth').then((a) => { authRequired = !!a?.required; }).catch(() => { authRequired = false; });
  });

  // The message under a field: the server's sentence if it refused this
  // value, else the advisory check (which never blocks Save).
  function problem(key) {
    if (serverErrors[key]) return serverErrors[key];
    return changed[key] !== undefined ? checkField(key, form[key]) : '';
  }

  function edit(key) {
    if (serverErrors[key]) {
      const rest = { ...serverErrors };
      delete rest[key];
      serverErrors = rest;
    }
  }

  async function save() {
    saving = true;
    saveError = '';
    serverErrors = {};
    try {
      await api('/api/settings', { method: 'PUT', body: changed });
      toast('Settings saved');
      await load();
    } catch (err) {
      const key = err.status === 400 ? fieldOfError(err.message) : '';
      if (key && key in form) serverErrors = { [key]: err.message };
      else saveError = describeError(err);
    } finally {
      saving = false;
    }
  }

  function discard() {
    form = { ...loaded };
    serverErrors = {};
    saveError = '';
  }

  function savePattern() {
    const p = pattern.trim() || DEFAULT_PATTERN;
    if (savePref(PATTERN_KEY, p)) {
      pattern = patternSaved = p;
      toast('Default promote pattern saved on this device');
    } else {
      toast('This browser would not store the pattern. It lasts until the page closes.', 'warn');
    }
  }

  async function signOut() {
    signingOut = true;
    try {
      await api('/api/logout', { method: 'POST' });
      location.reload();
    } catch (err) {
      signingOut = false;
      toast(describeError(err), 'bad');
    }
  }
</script>

{#snippet saveButtons()}
  <button class="btn" onclick={discard} disabled={!dirty || saving}>Discard</button>
  <button class="btn primary" onclick={save} disabled={!dirty || saving}>{saving ? 'Saving…' : 'Save changes'}</button>
{/snippet}

<header class="pagehead">
  <div class="titlerow">
    <h1>Settings</h1>
    {#if loaded}
      <div class="acts many">
        {#if dirty}<span class="muted small unsaved">{plural(Object.keys(changed).length, 'unsaved change', 'unsaved changes')}</span>{/if}
        {@render saveButtons()}
      </div>
    {/if}
  </div>
  <p class="sub">Changes apply at once. Save sends only what you changed.</p>
</header>

<!-- One row per setting (Tidy 2.13): label and help | the control | its default, and "Changed" while it differs from what's saved. -->
{#snippet label(key)}
  <div class="lbl"><label for="s-{key}">{FIELDS[key].label}</label><span class="help">{FIELDS[key].help}</span></div>
{/snippet}
{#snippet state(key)}
  <div class="state"><span>Default {defaults[key]}</span>{#if key in changed}<span class="changed">● Changed</span>{/if}</div>
{/snippet}
{#snippet error(key)}
  {@const msg = problem(key)}
  {#if msg}<div class="field-error" role="alert">{msg}</div>{/if}
{/snippet}

{#if loadError}
  <div class="note bad" role="alert">{loaded ? "Could not refresh the settings: " : ""}{loadError} <button class="btn sm" onclick={load}>Retry</button></div>
{/if}
{#if !loaded}
  {#if !loadError}<p class="muted">Loading…</p>{/if}
{:else}
  <fieldset class="plain" disabled={saving}>
  <div class="sec"><h2><Icon name="card" />Imports</h2></div>
  <div class="card flush">
    <div class="srow">
      {@render label('day_starts_at')}
      <div class="ctl"><input id="s-day_starts_at" type="time" bind:value={form.day_starts_at} oninput={() => edit('day_starts_at')} />{@render error('day_starts_at')}</div>
      {@render state('day_starts_at')}
    </div>
    <div class="srow">
      {@render label('verify_known')}
      <div class="ctl">
        <select id="s-verify_known" bind:value={form.verify_known} onchange={() => edit('verify_known')}>
          <option value="quick">Quick</option>
          <option value="full">Full</option>
        </select>
        {@render error('verify_known')}
      </div>
      {@render state('verify_known')}
    </div>
    <div class="srow">
      {@render label('free_space_reserve_gb')}
      <div class="ctl"><input id="s-free_space_reserve_gb" type="text" inputmode="numeric" bind:value={form.free_space_reserve_gb} oninput={() => edit('free_space_reserve_gb')} />{@render error('free_space_reserve_gb')}</div>
      {@render state('free_space_reserve_gb')}
    </div>
  </div>

  <div class="sec"><h2><Icon name="folder" />Staging</h2></div>
  <div class="card flush">
    <div class="srow">
      {@render label('staging_warn_days')}
      <div class="ctl"><input id="s-staging_warn_days" type="text" inputmode="numeric" bind:value={form.staging_warn_days} oninput={() => edit('staging_warn_days')} />{@render error('staging_warn_days')}</div>
      {@render state('staging_warn_days')}
    </div>
    <div class="srow">
      {@render label('staging_notice_at')}
      <div class="ctl"><input id="s-staging_notice_at" type="time" bind:value={form.staging_notice_at} oninput={() => edit('staging_notice_at')} />{@render error('staging_notice_at')}</div>
      {@render state('staging_notice_at')}
    </div>
  </div>

  <div class="sec"><h2><Icon name="archive" />Archive index</h2></div>
  <div class="card flush">
    <div class="srow">
      {@render label('archive_rescan_at')}
      <div class="ctl"><input id="s-archive_rescan_at" type="time" bind:value={form.archive_rescan_at} oninput={() => edit('archive_rescan_at')} />{@render error('archive_rescan_at')}</div>
      {@render state('archive_rescan_at')}
    </div>
    <div class="srow">
      <div class="lbl">
        <label for="s-backup_dir">{FIELDS.backup_dir.label}</label>{#if backupIsDefault && form.backup_dir === loaded.backup_dir}{' '}<span class="pill">(default)</span>{/if}
        <span class="help">{FIELDS.backup_dir.help}</span>
      </div>
      <div class="ctl">
        <div class="row nowrap">
          <input id="s-backup_dir" type="text" bind:value={form.backup_dir} oninput={() => edit('backup_dir')} spellcheck="false" autocapitalize="off" />
          <button class="btn" type="button" onclick={() => { form.backup_dir = ''; edit('backup_dir'); }} disabled={form.backup_dir === ''}>Use default</button>
        </div>
        {#if form.backup_dir === ''}<div class="muted small">Saving an empty folder puts the backups in the default place.</div>{/if}
        {@render error('backup_dir')}
      </div>
      {@render state('backup_dir')}
    </div>
    <div class="srow">
      {@render label('archive_skip')}
      <div class="ctl"><textarea id="s-archive_skip" rows="3" bind:value={form.archive_skip} oninput={() => edit('archive_skip')} spellcheck="false" autocapitalize="off"></textarea>{@render error('archive_skip')}</div>
      {@render state('archive_skip')}
    </div>
  </div>

  <div class="sec"><h2><Icon name="pen" />Archive changes</h2></div>
  <div class="card flush">
    <div class="srow">
      <div class="lbl">
        <label for="s-archive_changes">{FIELDS.archive_changes.label}</label>
        <span class="help">{FIELDS.archive_changes.help} Off by default: with it off, the checks only list what they find.</span>
      </div>
      <div class="ctl">
        <label class="switch" for="s-archive_changes">
          <input id="s-archive_changes" type="checkbox" role="switch" checked={form.archive_changes === 'on'}
            onchange={(e) => { form.archive_changes = e.currentTarget.checked ? 'on' : 'off'; edit('archive_changes'); }} />
        </label>
        {@render error('archive_changes')}
      </div>
      {@render state('archive_changes')}
    </div>
  </div>

  {#if saveError}<div class="note bad" role="alert">{saveError}</div>{/if}
  </fieldset>
  <!-- On a phone the title row scrolls away: Save stays reachable here too. -->
  <div class="row savebar">{@render saveButtons()}</div>
{/if}

<div class="sec"><h2><Icon name="device" />This device</h2><span class="count">Kept in this browser only.</span></div>
<div class="card flush">
  <div class="srow">
    <div class="lbl">
      <label for="s-pattern">Default promote pattern</label>
      <span class="help">Tokens: <span class="mono">{'{year}'}</span> <span class="mono">{'{month}'}</span> <span class="mono">{'{name}'}</span>. The Staging promote dialog starts from it.</span>
    </div>
    <div class="ctl">
      <div class="row nowrap">
        <input id="s-pattern" type="text" bind:value={pattern} spellcheck="false" autocapitalize="off" />
        <button class="btn" type="button" onclick={savePattern} disabled={!!patternError || pattern.trim() === patternSaved}>Save pattern</button>
      </div>
    </div>
    <div class="state">
      {#if patternError}
        <div class="field-error" role="alert">{patternError}</div>
      {:else}
        <div>Example: <span class="mono">Archive/{patternTarget.path}/</span></div>
      {/if}
    </div>
  </div>
  {#if authRequired}
    <div class="srow">
      <div></div>
      <div class="ctl"><button class="btn danger" onclick={signOut} disabled={signingOut}>{signingOut ? 'Signing out…' : 'Sign out on this device'}</button></div>
    </div>
  {/if}
</div>

<style>
  .plain { border: 0; padding: 0; margin: 0; min-width: 0; max-width: 100%; inline-size: auto; }
  .srow .small, .field-error, .lbl { overflow-wrap: anywhere; }
  .lbl .pill { font-weight: 400; }
  input, textarea, select { width: 100%; min-width: 0; box-sizing: border-box; }
  .ctl .muted.small { margin-top: 4px; }
  .nowrap { flex-wrap: nowrap; }
  .nowrap input { flex: 1; min-width: 0; }
  .state .field-error { margin-top: 0; }
  .switch { display: flex; align-items: center; min-height: var(--hit); cursor: pointer; }
  .unsaved { white-space: nowrap; }
  .savebar { display: none; margin: 4px 0 16px; }
  @media (max-width: 760px) {
    .savebar { display: flex; position: sticky; bottom: calc(var(--tabbar) + env(safe-area-inset-bottom)); z-index: 5; background: var(--bg);
      padding: 10px 0; border-top: 1px solid var(--line); }
    .savebar :global(.btn) { flex: 1; justify-content: center; }
    .srow .lbl .help { margin-top: 2px; }
  }
</style>
