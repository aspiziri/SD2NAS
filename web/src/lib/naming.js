// Folder names follow the archive: "YYYY-MM-DD - Title" (PLAN §8). This
// mirrors internal/staging/names.go, so dialogs preview exactly what the
// server will do; the server still checks everything.
const NAME_RE = /^([0-9]{4}-[0-9]{2}-[0-9]{2})(?: - (.+))?$/;
const BAD_CHARS = /[/\\<>:"|?*\u0000-\u001f\u007f-\u009f]/;
const TOKEN_RE = /\{[^{}]*\}/g;
const encoder = new TextEncoder();

export const MAX_NAME_BYTES = 200;
export const DEFAULT_PATTERN = '{name}';
export const MAX_FOLDER_DEPTH = 8; // catalog.MaxFolderDepth: GET /api/archive/folders' deepest level

// Names are text: the date is never checked as a calendar date.
export function splitName(name) {
  const m = NAME_RE.exec(name);
  return m ? { date: m[1], title: m[2] ?? '' } : { date: '', title: name };
}

// A month folder is named exactly "YYYY-MM-00" (MYPR-491), as IsMonthFolder
// in names.go; "2024-05-00 - Misc" is an ordinary folder.
export const isMonthFolder = (name) => /^[0-9]{4}-[0-9]{2}-00$/.test(name);

export function folderName(date, title) {
  if (!date) return title;
  if (!title) return date;
  return `${date} - ${title}`;
}

export function folderDate(folder) {
  return splitName(folder.name).date || (folder.dates?.[0] ?? '');
}

export function earliestDate(folders) {
  let best = '';
  for (const f of folders) {
    const d = folderDate(f);
    if (d && (!best || d < best)) best = d;
  }
  return best;
}

// The same rules and words as checkName in internal/staging/names.go.
export function nameProblem(s) {
  if (s === '') return 'is empty';
  if (s === '.' || s === '..') return 'is not a folder name';
  if (s.startsWith('.')) return 'starts with a dot (it would be hidden)';
  if (s.endsWith('.') || s.endsWith(' ')) return "ends with a dot or a space, which Windows can't use";
  if (encoder.encode(s).length > MAX_NAME_BYTES) return `is longer than ${MAX_NAME_BYTES} bytes`;
  if (!s.isWellFormed()) return 'is not valid UTF-8'; // a lone surrogate
  const m = BAD_CHARS.exec(s);
  if (m) return `contains ${JSON.stringify(m[0])}, which can't be used in a folder name`;
  return '';
}

// A whole folder name as typed, cleaned as CleanName in names.go does: a
// dangling " -" (the separator left when the title is cleared) is dropped.
export function checkFolderName(raw) {
  let name = raw.trim();
  if (name.endsWith(' -')) name = name.slice(0, -1).trim();
  if (name === '') return { name, error: '' }; // nothing typed yet: no complaint, but nothing to send
  const p = nameProblem(name);
  return { name, error: p ? `The folder name ${p}.` : '' };
}

// An archive folder as typed in the promote picker, a slash path below
// Archive/, cleaned and checked as CleanTarget in names.go does. Braces are
// kept: it is a name, not a pattern.
export function checkTarget(raw) {
  let name = raw.trim();
  if (name.endsWith(' -')) name = name.slice(0, -1).trim();
  if (name === '') return { name, error: '' };
  const els = name.split('/');
  for (const el of els) {
    const p = nameProblem(el);
    if (p) return { name, error: els.length > 1 ? `In “${name}” a folder name ${p}.` : `The folder name ${p}.` };
  }
  return { name, error: '' };
}

// mergeName is the name Merge suggests for folders: the earliest date and
// the first title, taking the folders in date order.
export function mergeName(folders) {
  const sorted = [...folders].sort((a, b) => (folderDate(a) || '9999').localeCompare(folderDate(b) || '9999') || a.id - b.id);
  const title = sorted.map((f) => (splitName(f.name).date ? splitName(f.name).title : f.name)).find(Boolean) ?? '';
  return folderName(earliestDate(folders), title);
}

// rememberedPattern is the saved promote pattern the dialog starts from.
// One without a token ({name}, {year} or {month}) sends every folder to
// the same place, so it was a one-off target typed into the pattern field,
// not a default: it would prefill every later promote with that one name.
// The default stands in for it.
export function rememberedPattern(saved) {
  return hasToken(saved) ? saved : DEFAULT_PATTERN;
}

export function hasToken(pattern) {
  return /\{(name|year|month)\}/.test(pattern ?? '');
}

// promoteStart is how the promote dialog opens for the chosen folders,
// given the saved pattern (null: none): the pattern for separate folders,
// and the picker's archive folder, which is the remembered pattern applied
// to the one folder, or for several to the name Merge would make (their
// own name when the pattern doesn't fit them).
export function promoteStart(chosen, saved) {
  const pattern = rememberedPattern(saved);
  const one = chosen.length === 1 ? chosen[0] : { name: mergeName(chosen), dates: chosen.flatMap((f) => f.dates ?? []).sort() };
  const t = promoteTarget(one, pattern);
  return { pattern, target: t.error ? one.name : t.path };
}

// rememberPattern is what a finished promote saves as the device's pattern:
// only a separate-folders promote's, and only a real pattern (hasToken),
// else null (keep what's saved).
export function rememberPattern(separate, pattern) {
  return separate && hasToken(pattern) ? pattern : null;
}

export function promoteTarget(folder, pattern) {
  const p = pattern.trim() || DEFAULT_PATTERN;
  const date = folderDate(folder);
  let error = '';
  const path = p.replace(TOKEN_RE, (tok) => {
    if (tok === '{name}') return folder.name;
    if (tok === '{year}' || tok === '{month}') {
      if (!date) {
        error ||= `${tok} needs a date, and “${folder.name}” has none`;
        return '';
      }
      if (date.length < 10 || date[4] !== '-' || date[7] !== '-') {
        error ||= `${tok} needs a YYYY-MM-DD date, and “${folder.name}” has “${date}”`;
        return '';
      }
      return tok === '{year}' ? date.slice(0, 4) : date.slice(5, 7);
    }
    error ||= `Unknown token ${tok} (use {name}, {year} or {month})`;
    return '';
  });
  if (error) return { path: '', error };
  if (/[{}]/.test(path)) return { path: '', error: 'The pattern has unbalanced braces' };
  for (const el of path.split('/')) {
    const prob = nameProblem(el);
    if (prob) return { path: '', error: `In “${path}” a folder name ${prob}` };
  }
  return { path, error: '' };
}
