// Per-device preferences in localStorage. Storage can be missing or throw
// (private mode, blocked site data): reads fall back, writes report false.

// The default promote pattern, written only by Settings. Promotes used to
// save their pattern under sd2nas.promotePattern, so a one-off such as
// "{name} - Halloween" opened every later promote; that key is no longer
// read, which drops what was saved there (MYPR-492).
export const PATTERN_KEY = 'sd2nas.defaultPattern';
export const STAGING_VIEW_KEY = 'sd2nas.stagingView';
export const FOLDER_VIEW_KEY = 'sd2nas.folderView';

// loadPref returns the stored value if it is one of `allowed` (any non-empty
// value when allowed is null), else the fallback.
export function loadPref(key, allowed, fallback) {
  try {
    const v = localStorage.getItem(key);
    if (v === null || v === undefined || v === '') return fallback;
    return allowed === null || allowed.includes(v) ? v : fallback;
  } catch {
    return fallback; // storage unavailable: use the default
  }
}

export function savePref(key, value) {
  try {
    localStorage.setItem(key, value);
    return true;
  } catch {
    return false; // storage unavailable: the choice lasts until the page closes
  }
}
