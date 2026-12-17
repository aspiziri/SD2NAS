import { toastLife } from './messages.js';

// Short confirmations of finished actions (the mockup's toast). A red one
// stays until it's closed (toastLife).
export const toasts = $state({ items: [] });
let seq = 0;

export function toast(text, kind = 'ok', ms = 4000) {
  const id = ++seq;
  const life = toastLife(kind, ms);
  toasts.items.push({ id, text, kind, sticky: life === null });
  if (life !== null) setTimeout(() => dismiss(id), life);
}

export function dismiss(id) {
  toasts.items = toasts.items.filter((t) => t.id !== id);
}
