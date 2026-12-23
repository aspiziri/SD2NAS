# Direction A "Tidy" (MYPR-609)

The approved visual cleanup of the web UI.

Its colours, type and control styles were replaced by [Aurora](../aurora/README.md); the layout and the controls still follow this spec.

- **[SPEC.md](SPEC.md)**: tokens, components, per-page changes and phone rules. Build from this.
- **[CONTROLS.md](CONTROLS.md)**: every control in the UI today and where it lives after the change. Check every row before review.
- **`mockups/`**: the static HTML the approved images were rendered from. It is a reference only: none of it is app code, and its class names don't need to match the app's.

## Viewing the mockups
```
cd docs/design/tidy/mockups
python3 -m http.server 8609
```
Open `http://localhost:8609/tidy.html?p=<page>`, where `<page>` is one of:

`ingest`, `ingest-detail`, `staging`, `staging-list`, `staging-folder`, `archive`, `checks`, `quarantine`, `check-heic-jpg-twins`, `check-exact-duplicates`, `check-broken-files`, `check-old-file-names`, `check-fixed-tab`, `settings`, `login`, `dialog-shift-times`, `dialog-promote`.

Bad capture dates and Folder/date mismatch are in `a.html?p=dates` and `a.html?p=mm`.

Use a 1440px-wide window for desktop and a 390px-wide window for phone (the CSS has the 760px breakpoint).

The thumbnails in the approved images are crops of the owner's screenshots. Those aren't committed (personal photos), so the thumbnails render as grey placeholders here. Folder names are example data. The full-colour renders are attached to MYPR-609.
