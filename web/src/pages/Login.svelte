<script>
  import { api } from '../lib/api.js';
  import { describeError } from '../lib/messages.js';

  let password = $state('');
  let busy = $state(false);
  let error = $state('');

  async function submit(e) {
    e.preventDefault();
    if (busy) return;
    busy = true;
    error = '';
    try {
      await api('/api/login', { method: 'POST', body: { token: password } });
      location.reload();
    } catch (err) {
      error = err.status === 401 ? 'That password is not right.' : describeError(err);
      busy = false;
    }
  }
</script>

<div class="wrap">
  <form class="card login" onsubmit={submit}>
    <div class="brand"><span class="dot" aria-hidden="true"></span>SD2NAS</div>
    <h1>Sign in</h1>
    <p class="sub">This SD2NAS is protected by a password. Enter it once; this browser remembers it for a year.</p>
    <label class="f" for="pw">Password</label>
    <input id="pw" type="password" autocomplete="current-password" bind:value={password} aria-describedby="pw-hint" aria-invalid={error ? 'true' : undefined} />
    {#if error}<div class="field-error" role="alert">{error}</div>{/if}
    <div class="pwhint" id="pw-hint">It's the SD2NAS_TOKEN value in the container's settings.</div>
    <button class="btn primary" type="submit" disabled={busy}>{busy ? 'Signing in…' : 'Sign in'}</button>
  </form>
</div>

<style>
  .wrap { min-height: 100vh; min-height: 100dvh; display: flex; align-items: center; justify-content: center; padding: 16px; box-sizing: border-box; }
  .login { width: 100%; max-width: 400px; margin: 0; padding: 28px; display: flex; flex-direction: column; }
  /* The brand line as in the nav; the h1 says what the page is (Tidy). */
  .brand { display: flex; align-items: center; gap: 8px; font-weight: 700; font-size: 15px; margin-bottom: 18px; }
  .dot { width: 10px; height: 10px; border-radius: 50%; background: var(--ok); box-shadow: 0 0 8px var(--ok); }
  h1 { margin: 0 0 4px; }
  .sub { margin: 0 0 6px; }
  input { background: var(--bg); color: var(--text); border: 1px solid var(--line); border-radius: 7px; padding: 9px 10px; font: inherit; width: 100%; min-height: 44px; box-sizing: border-box; }
  input[aria-invalid='true'] { border-color: var(--bad); }
  .pwhint { color: var(--muted); font-size: 12px; margin: 6px 0 18px; }
  .field-error { margin: 6px 0 0; }
  .btn { justify-content: center; }
  @media (pointer: coarse) { input { font-size: 16px; } } /* as app.css: iOS Safari zooms into smaller fields */
</style>
