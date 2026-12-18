// Direction A (Tidy) applied to every page. One renderer per page.
const POOL = [['d', dthumb(D.pan)], ['d', dthumb(D.g29)], ['d', dthumb(D.mag)], ['d', dthumb(D.g30)], ['d', dthumb(D.col)],
  ['d', dthumb(D.g31)], ['d', dthumb(D.g34)], ['d', dthumb(D.g32)], ['d', dthumb(D.g33)]];
const T = (i, w = 126, h = 84) => th(POOL[i % POOL.length][0], POOL[i % POOL.length][1], w, h);
const M = (row, i, w = 126, h = 84) => th('m', mthumb(row, i), w, h);
const crumbs = (...xs) => `<div class="crumbs">${xs.map((x) => `<a>${x}</a>`).join('<span class="sep">/</span>')}</div>`;
const tabsHtml = (xs, right = '', on = 0) => `<div class="tabs">${xs.map(([l, n], i) => `<a class="tab ${i === on ? 'on' : ''}">${l}${n !== undefined ? ` <span class="n">${n}</span>` : ''}</a>`).join('')}<span class="spacer"></span>${right}</div>`;
const box = (on) => `<span class="pick"><span class="box ${on ? 'on' : ''}">✓</span></span>`;
const sq = (s = '') => `<span class="pick"><span class="sq ${s}"></span></span>`;
const tile = (thumb, name, o = {}) => `<div class="tile ${o.sel ? 'sel' : ''}">${thumb}<span class="tb">✓</span>${o.badge ? `<span class="badge ${o.badge === 'Remove' ? 'rm' : ''}">${o.badge}</span>` : ''}<span class="fn">${o.warn ? '<span class="wr">⚠ </span>' : ''}${name}</span></div>`;
const WARN = '<svg class="ic" viewBox="0 0 24 24"><path d="M12 3 2 20h20z"/><path d="M12 10v4M12 17h.01"/></svg>';

const PAGES = {};

// ---------------------------------------------------------------- Card ingest
PAGES.ingest = () => [`
  <div class="page-top"><div class="titlerow"><h1>Card ingest</h1></div>
  <p class="meta">Imports start on their own when a card is mounted. Nothing is ever deleted from the card.</p></div>
  <div class="sec" style="margin-top:0"><h2>Importing now</h2></div>
  <section class="card">
    <div class="ch np"><div class="t"><div class="name">EOS_DIGITAL <span class="pill" style="background:var(--warn);color:#1b1b1b">live</span></div>
      <div class="sub"><span class="mono">/mnt/disks/EOS_DIGITAL</span> · 31.9 GB</div></div></div>
    <div class="cbody">
      <div class="steps"><span class="done">✓ Reading the card</span><span class="done">✓ Checking against the catalog</span><span class="cur">● Copying new files</span><span>○ Finishing</span></div>
      <div class="prog" style="margin:12px 0 8px"><i style="width:37%"></i></div>
      <div class="row" style="display:flex;gap:16px;font-size:13px"><span>312 / 840 new files copied · 4.2 GB of 11.8 GB</span><span class="spacer" style="flex:1"></span><span class="muted">85.3 MB/s · about 2 min left</span></div>
      <div class="small muted" style="margin-top:4px">Copying <span class="mono">C0012.MP4</span> · 1.1 GB of 3.4 GB</div>
    </div>
    <div class="figs" style="border-top:1px solid var(--line-soft)"><div class="fig acc"><b>840</b><span>new</span></div><div class="fig"><b>1,470</b><span>already known</span></div><div class="fig"><b>0</b><span>failed</span></div><div class="fig"><b>0</b><span>not imported</span></div></div>
  </section>
  <div class="sec"><h2>Recent imports</h2><span class="count">48</span></div>
  <section class="card"><table class="t"><tr><th>When</th><th>Card</th><th class="num">On card</th><th class="num">New</th><th class="num">Known</th><th class="num">Seen before</th><th>Status</th></tr>
    ${[['2026-12-18 09:12', 'EOS_DIGITAL', '31.9 GB', '840', '1,470', '0', ['Importing', 'live']],
       ['2026-12-14 21:40', 'GOPRO_A', '58.2 GB', '212', '0', '0', ['Done', 'ok']],
       ['2026-12-09 18:03', 'SONY_A7IV', '112.4 GB', '1,204', '3,880', '12', ['Done', 'ok']],
       ['2026-12-02 07:55', 'EOS_DIGITAL', '29.7 GB', '0', '2,310', '0', ['Done', 'ok']],
       ['2026-11-28 20:16', 'SD-64A', '61.0 GB', '96', '410', '3', ['Cancelled', 'warn']],
       ['2026-11-21 19:42', 'IPHONE_DUMP', '8.3 GB', '0', '0', '0', ['Refused', 'bad']],
       ['2026-11-14 12:30', 'SONY_A7IV', '98.1 GB', '2,004', '1,876', '0', ['Done', 'ok']],
       ['2026-11-08 17:05', 'GOPRO_A', '41.7 GB', '388', '0', '0', ['Done', 'ok']]].map((r) => `<tr>
      <td><a>${r[0]}</a></td><td>${r[1]}</td><td class="num muted">${r[2]}</td><td class="num ${r[3] !== '0' ? 'ok' : 'muted'}">${r[3]}</td><td class="num">${r[4]}</td><td class="num muted">${r[5]}</td>
      <td><span class="pill ${r[6][1]}" ${r[6][1] === 'live' ? 'style="background:var(--warn);color:#1b1b1b"' : ''}>${r[6][0]}</span></td></tr>`).join('')}</table>
    <div class="cfoot"><span>Showing 8 of 48</span><span class="spacer"></span><button class="btn quiet sm">Load more</button></div></section>`,
  'ingest', 'live'];

// ---------------------------------------------------------------- Ingest detail
PAGES['ingest-detail'] = () => [`
  <div class="page-top">${crumbs('Card ingest')}
  <div class="titlerow"><h1>SONY_A7IV</h1></div>
  <p class="meta">2026-12-09 18:03 · <span class="mono">/mnt/disks/SONY_A7IV</span> · 112.4 GB of photos and videos</p></div>
  <div class="note warn">${WARN}<span><b>3 files' archive copies are missing</b>, so this card isn't safe to format yet. Keep it until you've found or restored them.</span></div>
  <section class="card">
    <div class="figs"><div class="fig ok"><b>1,204</b><span>new → staging</span></div><div class="fig"><b>3,410</b><span>already in the archive</span></div><div class="fig"><b>470</b><span>already in staging</span></div><div class="fig warn"><b>12</b><span>imported before, since removed</span></div><div class="fig bad"><b>3</b><span>archive copies missing</span></div><div class="fig"><b>0</b><span>failed</span></div></div>
  </section>
  <div class="sec"><h2>Details</h2></div>
  <section class="card">
    <div class="ch np"><span class="wr">${ICON.chev}</span><div class="t"><div class="name" style="font-size:14px">3 files' archive copies are missing</div><div class="sub">SD2NAS knows these files, but their copies in the archive are gone.</div></div><div class="acts"><button class="btn sm">Re-import 3 missing files…</button></div></div>
    <div style="padding:0 16px 12px 44px"><div class="inset">
      ${[['DCIM/100MSDCF/DSC04412.ARW', 'Archive/2026-11-08 - Coast Drive/Capture/2026-11-08 14.22.33.ARW'], ['DCIM/100MSDCF/DSC04413.ARW', 'Archive/2026-11-08 - Coast Drive/Capture/2026-11-08 14.22.41.ARW'], ['DCIM/100MSDCF/DSC04420.JPG', 'Archive/2026-11-08 - Coast Drive/2026-11-08 14.30.02.JPG']].map((r) => `<div class="ir"><span>${r[0]} <span class="arrow">→</span> ${r[1]}</span></div>`).join('')}
    </div></div>
    ${[['Where the 3,880 known files already are', '3 folders'], ['12 files were imported before but are no longer kept', 'Re-import these anyway'], ['2 suspicious capture times', '']].map((r) => `
    <div class="ch np" style="border-top:1px solid var(--line-soft)"><span class="muted">${ICON.chevr}</span><div class="t"><div style="font-weight:500">${r[0]}</div></div><span class="muted small">${r[1] && !r[1].startsWith('Re-') ? r[1] : ''}</span>${r[1].startsWith('Re-') ? `<button class="btn quiet sm">${r[1]}</button>` : ''}</div>`).join('')}
  </section>
  <div class="sec"><h2>Forget this import</h2></div>
  <section class="card"><div class="ch np"><div class="t muted small" style="font-size:13px;max-width:720px">SD2NAS forgets the files this import brought in or skipped as culled, so inserting the same card imports them again. Files already in the archive stay known, and the import stays in this history.</div><div class="acts"><button class="btn danger">Forget this import…</button></div></div></section>`,
  'ingest'];

// ---------------------------------------------------------------- Staging (Timeline)
const stFolders = [
  { name: '2026-12-14 - Waterfall Hike', range: '2026-12-14', files: 212, size: '8.4 GB', tags: ['120 RAW', '88 JPG', '4 video'], pills: [], n: 7, off: 0 },
  { name: '2026-12-09 - Holiday Party', range: '2026-12-09 → 2026-12-10', files: 1204, size: '18.4 GB', tags: ['600 RAW', '580 JPG', '24 video'], pills: [['⚠ 2 warnings', 'warn'], ['37 in archive', 'ok']], n: 9, off: 3, sel: [1, 2] },
  { name: '2026-11-08 - Coast Drive', range: '2026-11-08 → 2026-11-10', files: 840, size: '31.2 GB', tags: ['612 RAW', '220 JPG', '8 video'], pills: [['40 days', 'warn']], n: 6, off: 5 },
];
const stHead = (f, s = '') => `<div class="ch">${sq(s)}<div class="t"><div class="name"><a style="color:var(--text)">${f.name}</a>${f.pills.map((p) => `<span class="pill ${p[1]}">${p[0]}</span>`).join('')}</div>
  <div class="sub"><span>${f.range}</span><span>·</span><span>${f.files.toLocaleString()} files · ${f.size}</span><span>·</span><span>${f.tags.join(' · ')}</span></div></div>
  <div class="acts"><button class="btn sm">Rename</button><button class="btn sm accent">Promote →</button><button class="btn sm" aria-label="More">⋯</button></div></div>`;
PAGES.staging = () => [`
  <div class="page-top"><div class="titlerow"><h1>Staging</h1><button class="btn">Rescan staging</button></div>
  <p class="meta">3 folders · 2,256 files · 58.0 GB</p></div>
  <div class="sec" style="margin-top:0"><h2>Promoting to the archive</h2></div>
  <section class="card"><div class="cbody" style="border-top:0">
    <div class="small muted">Promoting folder 1 of 2 · 410 of 1,416 files · 4.1 GB of 26.8 GB</div><div class="prog" style="margin:8px 0 4px"><i style="width:15%"></i></div></div>
    <div class="r keep" style="grid-template-columns:28px minmax(0,1fr) auto;padding-left:16px;min-height:44px"><span style="color:var(--accent)">●</span><span><b>2026-11-21 - Thanksgiving</b> <span class="mono muted">→ Archive/2026/2026-11-21 - Thanksgiving/</span></span><span></span></div>
    <div class="r keep" style="grid-template-columns:28px minmax(0,1fr) auto;padding-left:16px;min-height:44px"><span class="muted">○</span><span><b>2026-10</b> <span class="mono muted">→ Archive/2026/2026-10/</span> <span class="pill">merged into an existing folder</span></span><span></span></div>
    <div class="cfoot"><span class="strong" style="color:var(--text)">Waiting (1 promote)</span><span>1 folder · 96 files</span><span class="spacer"></span><button class="btn sm">Cancel</button></div></section>
  <div class="note warn">${WARN}<span>1 folder has been in staging longer than 30 days. Promote or cull it.</span></div>
  <div class="note warn">${WARN}<span>Found 1 folder SD2NAS doesn't track yet: 2026-12-15 - Phone.</span><button class="btn sm">Rescan to add it</button></div>
  <div class="selbar"><b>2 selected</b><span class="muted small">· 1 folder</span><a class="small">Select all</a><a class="small">Clear</a><span class="spacer"></span>
    <button class="btn sm">Move to…</button><button class="btn sm">Move to month</button><button class="btn sm">Shift times…</button><button class="btn sm danger">Cull</button></div>
  <div class="bar"><div class="seg"><a class="on">Timeline</a><a>List</a></div>
    <div class="chips"><a class="chip on">All <b>2,256</b></a><a class="chip">RAW <b>1,332</b></a><a class="chip">JPG <b>888</b></a><a class="chip">Video <b>36</b></a></div>
    <span class="spacer"></span><span class="muted">Ctrl-click or tick files to select them</span><button class="btn quiet sm">Select 37 in archive</button></div>
  <div class="sec" style="margin-top:6px"><h2>December 2026</h2></div>
  ${stFolders.slice(0, 2).map((f) => `<section class="card">${stHead(f, f.sel ? 'some' : '')}
    <div class="cbody" style="padding-left:44px"><div class="tiles">${Array.from({ length: f.n }, (_, i) => tile(T(i + f.off), `2026-12-${f.name.slice(8, 10)} 1${i}.2${i}.3${i}.${i % 3 ? 'ARW' : 'JPG'}`, { sel: f.sel && f.sel.includes(i), badge: f.pills.length && i === 4 ? 'In archive' : '', warn: f.sel && i === 6 })).join('')}</div></div></section>`).join('')}
  <div class="sec"><h2>November 2026</h2></div>
  <section class="card">${stHead(stFolders[2])}<div class="cbody" style="padding-left:44px"><div class="tiles">${Array.from({ length: 6 }, (_, i) => tile(T(i + 5), `2026-11-08 1${i}.0${i}.1${i}.ARW`)).join('')}</div></div></section>`,
  'staging'];

// ---------------------------------------------------------------- Staging (List)
PAGES['staging-list'] = () => {
  const rows = [...stFolders,
    { name: '2026-10-31 - Halloween', range: '2026-10-31', files: 96, size: '2.1 GB', tags: ['96 JPG'], pills: [['48 days', 'warn']] },
    { name: '2026-10', range: '2026-10-02 → 2026-10-29', files: 41, size: '1.3 GB', tags: ['30 JPG', '11 video'], pills: [['Promoting…', 'live']] }];
  const cols = 'grid-template-columns: var(--hit) minmax(0,1fr) 110px 90px 220px 210px';
  return [`
  <div class="page-top"><div class="titlerow"><h1>Staging</h1><button class="btn">Rescan staging</button></div>
  <p class="meta">5 folders · 2,393 files · 61.4 GB</p></div>
  <div class="selbar"><b>2 selected</b><a class="small">Select all</a><a class="small">Clear</a><span class="spacer"></span>
    <button class="btn sm">Merge</button><button class="btn sm" disabled style="opacity:.4">Rename</button><button class="btn sm">Move to month</button><button class="btn sm danger">Cull</button><button class="btn sm primary">Promote →</button></div>
  <div class="bar"><div class="seg"><a>Timeline</a><a class="on">List</a></div><div class="input" style="min-height:34px;font-size:13px">Sort: Name ${ICON.chev}</div></div>
  <section class="card"><div class="cols" style="${cols}"><span></span><span>Folder</span><span class="num">Files</span><span class="num">Size</span><span>Kinds</span><span>Status</span></div>
    ${rows.map((f, i) => `<div class="r ${i < 2 ? 'sel' : ''}" style="${cols};min-height:56px;${f.pills[0] && f.pills[0][1] === 'live' ? 'opacity:.75' : ''}">${box(i < 2)}
      <span><a style="color:var(--text);font-weight:600">${f.name}</a><span class="small muted" style="display:block">${f.range}</span></span>
      <span class="num">${f.files.toLocaleString()}</span><span class="num muted">${f.size}</span><span class="small muted">${f.tags.join(' · ')}</span>
      <span>${f.pills.map((p) => `<span class="pill ${p[1]}" ${p[1] === 'live' ? 'style="background:var(--warn);color:#1b1b1b"' : ''}>${p[0]}</span>`).join(' ')}</span></div>`).join('')}
  </section>`, 'staging'];
};

// ---------------------------------------------------------------- Staging folder
PAGES['staging-folder'] = () => [`
  <div class="page-top">${crumbs('Staging')}
  <div class="titlerow"><h1>2026-12-09 - Holiday Party</h1><div class="acts"><button class="btn">Rename</button><button class="btn accent" style="border-color:var(--accent)">Promote →</button><button class="btn">⋯</button></div></div>
  <p class="meta">2026-12-09 → 2026-12-10 · 1,204 files · 18.4 GB</p></div>
  <div class="note warn">${WARN}<span>2 files have a capture time before the card's other files. Check the camera clock.</span></div>
  <div class="selbar"><b>3 selected</b><a class="small">Select all</a><a class="small">Clear</a><span class="spacer"></span>
    <button class="btn sm">Move to…</button><button class="btn sm">Move to month</button><button class="btn sm">Shift times…</button><button class="btn sm danger">Cull</button></div>
  <div class="bar"><div class="chips"><a class="chip on">All <b>1,204</b></a><a class="chip">RAW <b>600</b></a><a class="chip">JPG <b>580</b></a><a class="chip">Video <b>24</b></a></div>
    <div class="seg"><a class="on">Grid</a><a>List</a></div><span class="spacer"></span><button class="btn quiet sm">Select 37 in archive</button></div>
  <div class="tiles" style="grid-template-columns:repeat(auto-fill,126px)">${Array.from({ length: 24 }, (_, i) => tile(T(i), `2026-12-09 19.${String(10 + i).padStart(2, '0')}.4${i % 10}.${i % 4 ? 'ARW' : 'JPG'}`, { sel: [2, 3, 9].includes(i), badge: [5, 12].includes(i) ? 'In archive' : '', warn: [14, 15].includes(i) })).join('')}</div>`,
  'staging'];

// ---------------------------------------------------------------- Archive
PAGES.archive = () => [`
  <div class="page-top"><div class="titlerow"><h1>Archive index</h1><div class="acts"><button class="btn quiet">Re-index everything…</button><button class="btn">Rescan now</button></div></div>
  <p class="meta">Hash catalog of <span class="mono">/mnt/user/photos/Archive</span>, used to skip files you already have.</p></div>
  <section class="card">
    <div class="figs"><div class="fig"><b>152,340</b><span>files indexed</span></div><div class="fig"><b>1.8 TB</b><span>archive size</span></div><div class="fig"><b>48,210</b><span>files in ingest history</span></div><div class="fig"><b style="font-size:16px;padding:3px 0 2px">2026-12-18 03:12</b><span>last scan</span></div></div>
    <div class="cfoot" style="display:block;line-height:1.7"><div>Next scan 2026-12-19 03:00 · catalog backups in <span class="mono">/photos/Management/SD2NAS</span> · last backup 2026-12-18 03:20, 412.3 MB</div>
      <div>Not indexed inside session folders: Output/, CaptureOne/, *.cosessiondb, plus hidden and NAS metadata folders.</div></div>
  </section>
  <div class="sec"><h2>Checks</h2><span class="spacer"></span><button class="btn quiet sm">Open checks →</button></div>
  <section class="card"><table class="t"><tr><th>Check</th><th>Open</th><th>Last run</th><th style="width:30px"></th></tr>
    ${[['HEIC/JPG twins', '312 pairs', 'wr', '2026-12-18 03:40'], ['Exact duplicates', '18 groups', 'wr', '2026-12-18 03:52'], ['Broken files', '4 files', 'bd', '2026-12-18 04:05'],
       ['Bad capture dates', '2,370 photos', 'wr', '2026-12-18 06:38'], ['Folder/date mismatch', '253 folders', 'wr', '2026-12-16 18:30', 'Wrong year 7 · Wrong month 5 · Days off 6 · Off by one day (UTC) 235'], ['Old file names', 'Nothing found', 'muted', '2026-12-12 02:10']]
      .map((r) => `<tr><td><a style="color:var(--text)">${r[0]}</a>${r[4] ? `<span class="small muted" style="display:block;margin-top:-2px">${r[4]}</span>` : ''}</td><td class="${r[2]} tnum">${r[1]}</td><td class="muted">${r[3]}</td><td class="muted">${ICON.chevr}</td></tr>`).join('')}</table>
    <div class="cfoot"><span>Quarantine holds 37 files (1.2 GB) until you purge them. <a>Open quarantine</a></span><span class="spacer"></span><span>Nightly: Exact duplicates and Broken files</span></div></section>
  <div class="sec"><h2>3 files are missing from the archive</h2><span class="pill warn">Needs a look</span></div>
  <section class="card warnc"><div class="ch np"><div class="t small muted" style="font-size:13px">SD2NAS indexed these files, but they're no longer in the archive. Cards that still hold them won't be reported as safe to format. If you moved them, the next scan finds them. Ignore the ones you deleted on purpose.</div></div>
    ${['Archive/2019-08-10 - Lake/Capture/IMG_1234.HEIC|2.4 MB', 'Archive/2019-08-10 - Lake/Capture/IMG_1235.HEIC|2.2 MB', 'Archive/2021-02-14 - Valentines/IMG_0042.JPG|3.1 MB'].map((x) => `<div class="r" style="grid-template-columns:1fr 80px 90px;padding-left:16px"><span class="mono">${x.split('|')[0]}</span><span class="num muted small">${x.split('|')[1]}</span><span class="end"><button class="btn quiet sm">Ignore</button></span></div>`).join('')}</section>
  <div class="sec"><h2>5 archive files changed since they were indexed</h2><span class="pill warn">Needs a look</span></div>
  <section class="card warnc"><div class="ch np"><div class="t small muted" style="font-size:13px">Same path, different content. Usually an editor writing metadata into the file.</div></div>
    <table class="t" style="border-top:1px solid var(--line-soft)"><tr><th>File</th><th>Last indexed</th><th class="num">Size change</th></tr>
    ${[['Archive/2019-08-10 - Lake/Capture/IMG_1301.HEIC', '2026-11-02', '+12.3 KB'], ['Archive/2019-08-10 - Lake/Capture/IMG_1302.HEIC', '2026-11-02', '+12.1 KB'], ['Archive/2021-02-14 - Valentines/IMG_0040.JPG', '2026-10-28', 'same size']].map((r) => `<tr><td class="mono" style="color:var(--text)">${r[0]}</td><td class="muted">${r[1]}</td><td class="num muted">${r[2]}</td></tr>`).join('')}</table>
    <div class="cfoot"><button class="btn sm primary">Accept new hashes</button><span>The old hash is kept as an alias, so the original file from a card still counts as a duplicate.</span></div></section>
  <section class="card"><div class="ch np"><span class="muted">${ICON.chev}</span><div class="t" style="font-weight:500">2 ignored missing files</div></div>
    <div style="padding:0 16px 8px 44px" class="small muted">Deleted on purpose, so they count as culled: cards that still hold them are safe to format and don't import them again.</div>
    ${['Archive/2018-05-01 - Blurry/IMG_0001.JPG|1.9 MB', 'Archive/2018-05-01 - Blurry/IMG_0002.JPG|2.0 MB'].map((x) => `<div class="r" style="grid-template-columns:1fr 80px 110px;padding-left:44px"><span class="mono">${x.split('|')[0]}</span><span class="num muted small">${x.split('|')[1]}</span><span class="end"><button class="btn quiet sm">Un-ignore</button></span></div>`).join('')}</section>
  <div class="sec"><h2>Recently promoted</h2></div>
  <section class="card"><table class="t"><tr><th>Folder</th><th class="num">Files</th><th>Promoted</th></tr>
    ${[['2026-11-21 - Thanksgiving', '412', '2026-11-28'], ['2026-11-08 - Coast Drive', '840', '2026-11-21'], ['2026-10-31 - Halloween', '96', '2026-11-14']].map((r) => `<tr><td>${r[0]} <span class="mono" style="margin-left:6px">Archive/2026/${r[0]}/</span></td><td class="num">${r[1]}</td><td class="muted">${r[2]}</td></tr>`).join('')}</table></section>`,
  'archive'];
