// Copying text for the owner to paste elsewhere, with a toast either way
// (over plain http the browser may refuse).
import { toast } from './toast.svelte.js';

export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast(`Copied “${text}”.`, 'ok');
  } catch {
    toast("Couldn't copy: select the name and copy it yourself.", 'warn');
  }
}
