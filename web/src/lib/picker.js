// Pure helpers for the promote dialog's archive folder picker (a WAI-ARIA
// combobox): no DOM and no Svelte, tested with node --test. `folders` is
// GET /api/archive/folders' list, [{name, files}] sorted by name, so oldest
// first for date-named folders.
import { MAX_FOLDER_DEPTH } from './naming.js';

const fold = (s) => s.trim().toLowerCase();

// matchFolders is every folder whose name holds what's typed anywhere
// ("bir" finds "2026-11-12 - Birthday"), ignoring case: the share is SMB,
// where case-only differences are the same folder.
export function matchFolders(folders, typed) {
  const q = fold(typed);
  return folders.filter((f) => f.name.toLowerCase().includes(q));
}

// matchSplit cuts name around the first place it holds what's typed,
// ignoring case: [before, match, after], so the list can set the typed part
// apart. Nothing typed, or no match, is ['', '', name].
export function matchSplit(name, typed) {
  const q = fold(typed);
  if (q) {
    for (let i = 0; i + q.length <= name.length; i++) {
      // Compared on name's own characters, so the cuts land in name even
      // where lowercasing would change a string's length.
      if (name.slice(i, i + q.length).toLowerCase() === q) return [name.slice(0, i), name.slice(i, i + q.length), name.slice(i + q.length)];
    }
  }
  return ['', '', name];
}

// findFolder is the folder named what's typed, ignoring case, or null.
export function findFolder(folders, typed) {
  const q = fold(typed);
  if (!q) return null;
  return folders.find((f) => f.name.toLowerCase() === q) ?? null;
}

// archiveMatch says how a name the server will use as typed (a pattern's
// target) meets the archive: 'existing' (same name), 'case' (only a folder
// whose name differs in case, `folder`, which the server's exact check
// misses, so it would make a case twin), or 'new'.
export function archiveMatch(folders, name) {
  if (folders.some((f) => f.name === name)) return { kind: 'existing', folder: null };
  const twin = findFolder(folders, name);
  return twin ? { kind: 'case', folder: twin } : { kind: 'new', folder: null };
}

// pickerOptions is what the list offers: the matching folders newest first
// (newestFirst), as the phone's chooser lists them. A list whose only entry
// is what's already typed has nothing to offer, unless the user asked for
// the list.
export function pickerOptions(folders, typed, forced) {
  const m = matchFolders(folders, typed);
  return m.length === 1 && !forced && findFolder(folders, typed) ? [] : newestFirst(m);
}

// chooserRows is what the phone's full-screen folder chooser lists:
// `create`, the typed name to offer as a new folder (null when nothing is
// typed, a folder already has that name, or allowNew is false), and `rows`,
// the matching folders newest first (newestFirst). folders null means they
// couldn't be listed: no rows, and `checked` false, since nothing says
// whether `create` exists.
export function chooserRows(folders, typed, allowNew = true) {
  const name = typed.trim();
  return {
    create: allowNew && name && !(folders && findFolder(folders, name)) ? name : null,
    rows: folders ? newestFirst(matchFolders(folders, typed)) : [],
    checked: !!folders,
  };
}

// newestFirst orders matching folders for both the list and the chooser:
// the folder you want is usually a recent one, and the list starts at the
// top. Only folders whose own name starts with a date have an age, so those
// come first, by that date (one day's in reverse name order), and the
// others follow in the list's own (name) order.
function newestFirst(m) {
  const dated = m.filter(dateOf).reverse().sort((a, b) => dateOf(b).localeCompare(dateOf(a))); // sort is stable
  return [...dated, ...m.filter((f) => !dateOf(f))];
}

// dateOf is the YYYY-MM-DD a folder's own name (its last path element)
// starts with, or '': "2025/2025-05-30 - Trip" and "2019-07-04_Picnic" are
// dated, "2025/Scans" isn't.
const dateOf = (f) => /^\d{4}-\d{2}-\d{2}/.exec(f.name.slice(f.name.lastIndexOf('/') + 1))?.[0] ?? '';

// folderDepth is how many levels below Archive/ a typed folder is: the
// depth to list folders at. "2025/2025-05-30 - Trip" is 2.
export function folderDepth(typed) {
  const n = typed.trim().split('/').length;
  return Math.min(Math.max(n, 1), MAX_FOLDER_DEPTH);
}

// listPlace places the list (a fixed popover) against the field: below
// it, or above when there's less room below than the list needs (a phone
// with the keyboard up). field is the input's bounding rect, view the
// visible area {top, bottom} in the same coordinates (the visual
// viewport), natural the list's full height. Both ways it returns a top,
// never a bottom: a fixed box's bottom is measured from a viewport height
// that iOS Safari doesn't give as window.innerHeight with the keyboard up,
// which left a list placed above the field floating off screen.
export const LIST_MAX = 228;
export function listPlace(field, view, natural) {
  const below = view.bottom - field.bottom - 8;
  const above = field.top - view.top - 8;
  const up = below < LIST_MAX && above > below;
  const maxHeight = Math.min(LIST_MAX, Math.max(up ? above : below, 88));
  const height = Math.min(natural, maxHeight);
  return { up, top: up ? field.top - 4 - height : field.bottom + 4, maxHeight };
}

// pickerKey is the combobox's keyboard: the next {open, forced, active}
// for key, given count options; `pick` is the index chosen with Enter (-1:
// none), and `handled` says the key was the list's (so preventDefault: Esc
// must not also close the dialog, and Enter must not also submit). open
// means the list may show; forced that ↓ or the chevron asked for it, so
// it shows even with no options. exact says what's typed names an archive
// folder (findFolder).
export function pickerKey(st, key, count, exact = false) {
  const shown = st.open && (count > 0 || st.forced);
  const out = { state: st, pick: -1, handled: false };
  switch (key) {
    case 'ArrowDown':
      out.handled = true;
      if (!shown) out.state = { open: true, forced: true, active: count ? 0 : -1 };
      else if (count) out.state = { ...st, active: Math.min(st.active + 1, count - 1) }; // stops at the last row
      return out;
    case 'ArrowUp':
      if (!shown) return out;
      out.handled = true;
      out.state = { ...st, active: Math.max(st.active - 1, -1) }; // above the first row: back to the text
      return out;
    case 'Enter':
      if (shown && st.active >= 0 && st.active < count) {
        out.handled = true;
        out.pick = st.active;
        out.state = { open: false, forced: false, active: -1 };
      } else if (shown && count && !exact) {
        // Part of a name with folders showing: the first Enter only closes
        // the list, so "bir" ⏎ doesn't promote into a new Archive/bir/.
        out.handled = true;
        out.state = { open: false, forced: false, active: -1 };
      }
      return out; // otherwise Enter submits, as in the other dialogs
    case 'Escape':
      if (!shown) return out; // the dialog's own Escape closes it
      out.handled = true;
      out.state = { open: false, forced: false, active: -1 };
      return out;
    case 'Tab':
      out.state = { open: false, forced: false, active: -1 };
      return out;
  }
  return out;
}
