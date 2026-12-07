// The Shift dialog's preview. A preview only (Decision 27): the server decides.
// Capture times are naive wall clocks ("2025-05-31T01:30:12"), so all the
// arithmetic is on UTC fields, never through the browser's zone or its DST
// (Go's shiftWall does the same). Rules mirror internal/staging/shift.go.
import { splitName, folderName, isMonthFolder } from './naming.js';

export const MAX_SHIFT = 3155760000; // seconds: 100 years of 365.25 days
export const MAX_SHIFT_FILES = 20000; // staging.MaxFiles

const WALL = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?/;
const pad = (n, w = 2) => String(n).padStart(w, '0');

// A capture wall clock (seconds optional) as milliseconds on the UTC clock; NaN if it isn't one.
function wallMs(s) {
  const m = WALL.exec(s ?? '');
  if (!m) return NaN;
  return Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], m[6] ? +m[6] : 0);
}

function wallText(ms) {
  const d = new Date(ms);
  return `${pad(d.getUTCFullYear(), 4)}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}T${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())}`;
}

// parseAmount turns the dialog's four fields into signed seconds, or an error sentence.
export function parseAmount({ sign, days, hours, minutes, seconds }) {
  const parts = [days, hours, minutes, seconds].map((v) => (v ?? '').trim());
  if (parts.some((v) => !/^\d*$/.test(v))) return { error: 'Use whole numbers.' };
  const [d, h, m, s] = parts.map((v) => (v === '' ? 0 : Number(v)));
  const total = d * 86400 + h * 3600 + m * 60 + s;
  if (total === 0) return { error: 'Shift by at least one second.' };
  if (total > MAX_SHIFT) return { error: 'Shift by at most 100 years.' };
  return { seconds: sign === '-' ? -total : total };
}

// secondsBetween is how far to shift a file so that its time `from` reads `to`.
export function secondsBetween(from, to) {
  return (wallMs(to) - wallMs(from)) / 1000;
}

export function shiftWall(capture, seconds) {
  return wallText(wallMs(capture) + seconds * 1000);
}

// shiftedName replaces the leading "YYYY-MM-DD HH.MM.SS" of name when it is
// the file's old capture time; anything else is left as it is.
export function shiftedName(name, capture, seconds) {
  const stamp = (iso) => iso.slice(0, 10) + ' ' + iso.slice(11, 19).replaceAll(':', '.');
  const old = stamp(wallText(wallMs(capture)));
  if (!name.startsWith(old)) return name;
  return stamp(shiftWall(capture, seconds)) + name.slice(old.length);
}

// folderDateOf is the folder date of a capture time: before dayStartsAt ("HH:MM") it still counts as the day before.
export function folderDateOf(capture, dayStartsAt) {
  const [h, m] = dayStartsAt.split(':').map(Number);
  const ms = wallMs(capture) - (h * 3600 + m * 60) * 1000;
  return wallText(ms).slice(0, 10);
}

// wholeFolderName is the name a folder takes when all its files are shifted
// and now cover `dates`: a dated name takes the earliest, title kept; a
// month folder keeps its name.
export function wholeFolderName(name, dates) {
  const { date, title } = splitName(name);
  if (!date || dates.length === 0 || isMonthFolder(name)) return name;
  return folderName([...dates].sort()[0], title);
}

// shiftGroups splits files ({folder_id, …}) by folder, in the order of folders:
// the server shifts one folder per request. whole is the server's rule
// (planShift): the group holds every staged file of its folder.
export function shiftGroups(files, folders) {
  const by = new Map();
  for (const f of files) {
    if (!by.has(f.folder_id)) by.set(f.folder_id, []);
    by.get(f.folder_id).push(f);
  }
  return folders.filter((f) => by.has(f.id)).map((folder) => ({ folder, files: by.get(folder.id), whole: by.get(folder.id).length === folder.files }));
}

// previewShift works out, for the files that have a capture time, what a shift
// by `seconds` would do. files: [{name, capture_time}]; folder: {name, dates};
// whole: the shift covers every staged file of the folder.
export function previewShift(files, seconds, { dayStartsAt, folder, whole }) {
  const timed = files.filter((f) => f.capture_time).sort((a, b) => (a.capture_time < b.capture_time ? -1 : a.capture_time > b.capture_time ? 1 : 0));
  const skipped = files.length - timed.length;
  const shift = (f) => shiftedName(f.name, f.capture_time, seconds);
  const out = { skipped, count: timed.length, first: null, last: null, moved: null, folderName: null };
  for (const f of timed) {
    const y = Number(shiftWall(f.capture_time, seconds).slice(0, 4));
    if (y < 1970 || y > 2099) {
      out.error = `Shifting by that much would put ${f.name} outside 1970–2099.`;
      return out;
    }
  }
  if (timed.length) {
    out.first = { from: timed[0].name, to: shift(timed[0]), capture: shiftWall(timed[0].capture_time, seconds) };
    const l = timed[timed.length - 1];
    out.last = { from: l.name, to: shift(l), capture: shiftWall(l.capture_time, seconds) };
  }
  if (dayStartsAt && timed.length) {
    const dates = timed.map((f) => folderDateOf(shiftWall(f.capture_time, seconds), dayStartsAt));
    if (whole) out.folderName = wholeFolderName(folder.name, [...new Set(dates)]);
    else {
      // A month folder also keeps the files whose new date is in its month.
      const month = isMonthFolder(folder.name) ? folder.name.slice(0, 7) : null;
      out.moved = dates.filter((d) => !folder.dates.includes(d) && d.slice(0, 7) !== month).length;
    }
  }
  return out;
}

// shiftOrder is the order to send shiftGroups in, one request each, so that
// a whole folder's new name is free when its turn comes. That name is the
// folder's earliest date plus the shift (wholeFolderName), so folders go by
// their earliest capture time: latest first for a positive shift, earliest
// first for a negative one. Shifting "05-30" and "05-31" by +1 day in name
// order would leave "05-30" unrenamed, because "05-31" still has that name;
// the same holds when "05-30" also covers later days (a merged folder), which
// is why the latest capture is the wrong key. Folders whose files have no
// capture time go last: the server shifts none of their files, so they
// neither take nor free a name.
export function shiftOrder(groups, seconds) {
  const later = seconds > 0;
  const key = (g) => g.files.map((f) => f.capture_time).filter(Boolean).sort()[0];
  const keyed = groups.map((g) => ({ g, k: key(g) }));
  keyed.sort((a, b) => {
    if (!a.k || !b.k) return (a.k ? 0 : 1) - (b.k ? 0 : 1) || a.g.folder.id - b.g.folder.id;
    const c = a.k < b.k ? -1 : a.k > b.k ? 1 : 0;
    return (later ? -c : c) || a.g.folder.id - b.g.folder.id;
  });
  return keyed.map((x) => x.g);
}

// previewShiftGroups is previewShift over shiftGroups: first and last across
// every folder, the skipped and moved files summed, and each whole folder's
// new name in renames ([{ folder, name }]; null when not known).
//
// Each folder is previewed on its own, so the preview can promise more than
// the server does in two cases: a whole folder's new name that another folder
// still has when its turn comes (shiftOrder makes that rare; the server then
// keeps the name and says which it wanted), and a whole folder that a partial
// shift of another selected folder has moved files into first (it is no
// longer "whole" on the server, so it isn't renamed).
export function previewShiftGroups(groups, seconds, { dayStartsAt }) {
  const out = { skipped: 0, count: 0, first: null, last: null, moved: null, renames: null };
  for (const g of groups) {
    const p = previewShift(g.files, seconds, { dayStartsAt, folder: g.folder, whole: g.whole });
    if (p.error) return { ...out, error: p.error };
    out.skipped += p.skipped;
    out.count += p.count;
    if (p.first && (!out.first || p.first.capture < out.first.capture)) out.first = p.first;
    if (p.last && (!out.last || p.last.capture > out.last.capture)) out.last = p.last;
    if (p.moved !== null) out.moved = (out.moved ?? 0) + p.moved;
    if (p.folderName !== null) (out.renames ??= []).push({ folder: g.folder, name: p.folderName });
  }
  return out;
}
