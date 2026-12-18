// Direction A (Tidy), part 2: checks, quarantine, check reviews, settings, login, dialogs.
const reviewTop = (title, meta, hint, tabs, right = '<span class="muted small" style="margin-bottom:12px">Select findings to dismiss or quarantine them.</span><button class="btn quiet sm">Select all</button>', warnHint = false, on = 0) => `
  <div class="page-top" style="margin-bottom:0">${crumbs('Archive', 'Checks')}
  <div class="titlerow"><h1>${title}</h1><button class="btn">Run now</button></div>
  <p class="meta">${meta}</p>
  ${hint ? (warnHint ? `<div class="note warn" style="margin-top:12px">${WARN}<span>${hint}</span></div>` : `<p class="hint">${ICON.info}<span>${hint}</span></p>`) : ''}</div>
  ${tabsHtml(tabs, right, on)}`;

// ---------------------------------------------------------------- Checks
PAGES.checks = () => {
  const chk = (c) => `<section class="card">
    <div class="ch np" style="align-items:flex-start;padding-top:14px"><div class="t"><div class="name">${c.t} <span class="pill ${c.pc}">${c.p}</span></div>
      <div class="small muted" style="margin-top:2px;font-size:13px">${c.b}</div></div>
      <div class="acts">${c.acts}</div></div>
    ${c.run || ''}
    <div class="cfoot"><span class="switch ${c.nightly ? '' : 'off'}"></span><span style="color:var(--text)">Run nightly</span><span>${c.foot}</span><span class="spacer"></span>${c.settings ? '<a class="small">Settings</a>' : ''}</div></section>`;
  const list = [
    { t: 'HEIC/JPG twins', p: '312 open', pc: 'warn', b: 'JPG copies of HEIC originals, from the old conversion. Keeps the HEIC.', acts: '<button class="btn sm">Run now</button><button class="btn sm primary">Review 312 →</button>', nightly: false, foot: 'Last run 2026-12-18 03:40', settings: true },
    { t: 'Exact duplicates', p: 'Running', pc: '', b: 'The same file, byte for byte, in more than one folder. Keeps one copy.', acts: '<button class="btn sm">Pause</button><button class="btn sm">Stop</button>', nightly: true, foot: 'After the 03:00 archive scan',
      run: `<div class="cbody" style="padding-top:12px"><div class="steps"><span class="done">✓ Reading the index</span><span class="cur">● Comparing files</span></div>
        <div class="prog" style="margin:10px 0 6px"><i style="width:42%"></i></div><div class="small muted">64,021 of 152,340 files · <span class="mono">Archive/2019-08-10 - Lake/Capture/IMG_1234.HEIC</span></div></div>` },
    { t: 'Broken files', p: '4 open', pc: 'bad', b: 'Empty, cut-short or unreadable photos and videos.', acts: '<button class="btn sm">Run now</button><button class="btn sm primary">Review 4 →</button>', nightly: true, foot: 'After the 03:00 archive scan · last run 2026-12-18 04:05' },
    { t: 'Bad capture dates', p: '2,370 open', pc: 'warn', b: "Photos dated at a camera's reset default, in the future, or with no date.", acts: '<button class="btn sm">Run now</button><button class="btn sm primary">Review 2,370 →</button>', nightly: false, foot: 'Last run 2026-12-18 06:38', settings: true },
    { t: 'Folder/date mismatch', p: '253 open', pc: 'warn', b: 'Folders whose name says one date while most of their photos say another.', acts: '<button class="btn sm">Run now</button><button class="btn sm primary">Review 253 →</button>', nightly: false, foot: 'Last run 2026-12-16 18:30', settings: true },
    { t: 'Old file names', p: '✓ Nothing found', pc: 'ok', b: 'Files that still have the names they arrived with (IMG_1234.HEIC), not SD2NAS’s date and time.', acts: '<button class="btn sm">Run now</button><button class="btn sm">Review →</button>', nightly: false, foot: 'Last run 2026-12-12 02:10', settings: true },
  ];
  return [`<div class="page-top">${crumbs('Archive')}<div class="titlerow"><h1>Archive checks</h1></div>
    <p class="meta">Each check looks for one kind of problem. Nothing is deleted until you purge it from Quarantine.</p>
    <p class="hint">${ICON.info}<span>The first check that needs file details reads every archive file's header once. For about 150,000 files that's likely under an hour. Imports and promotes still go first.</span></p></div>
    <section class="card"><div class="ch np"><div class="t"><span class="strong">Quarantine</span> <span class="muted">· 37 files · 1.2 GB, waiting for you to purge</span></div><button class="btn sm">Open quarantine →</button></div></section>
    <div class="sec"><h2>Checks</h2><span class="count">6</span></div>${list.map(chk).join('')}`, 'archive'];
};

// ---------------------------------------------------------------- Quarantine
PAGES.quarantine = () => [`<div class="page-top">${crumbs('Archive', 'Checks')}<div class="titlerow"><h1>Quarantine</h1><button class="btn danger">Purge all…</button></div>
  <p class="meta">37 files · 1.2 GB in <span class="mono">Management/SD2NAS/Quarantine/</span></p>
  <p class="hint">${ICON.info}<span>They're outside Archive/, so the index and Capture One don't see them. Nothing is deleted until you purge.</span></p></div>
  <div class="selbar"><b>2 selected</b><span class="muted small">· 4.9 MB</span><a class="small">Clear</a><span class="spacer"></span><button class="btn sm">Restore</button><button class="btn sm danger">Purge…</button></div>
  ${[{ t: '2026-12-18 · Exact duplicates', s: '12 copies · 48.2 MB', n: 12, sel: [1, 4] },
     { t: '2026-12-16 · Shift times · 2015-06-21 - Lake Trip', s: '50 files · 7.2 GB', n: 8, change: true }].map((b) => `
  <section class="card"><div class="ch np"><div class="t"><div class="name">${b.t}</div><div class="sub">${b.s}</div></div>
    <div class="acts">${b.change ? '' : '<button class="btn sm">Restore all</button>'}<button class="btn sm danger">Purge…</button></div></div>
    ${b.change ? `<div class="cbody" style="padding-bottom:0;padding-top:10px"><p class="hint" style="margin:0">${ICON.info}<span>The originals of a Shift times change. Revert the change on Folder/date mismatch's Fixed tab to put them back; once purged, they can't come back.</span></p></div>` : ''}
    <div class="cbody" ${b.change ? 'style="border-top:0"' : ''}><div class="tiles">${Array.from({ length: b.n }, (_, i) => `<div class="tile ${b.sel && b.sel.includes(i) ? 'sel' : ''}">${b.change ? M(i % 3, i % 5, 126, 81) : T(i)}<span class="tb">✓</span><span class="fn">${b.change ? `GOPR07${String(i).padStart(2, '0')}.MP4` : `IMG_${4012 + i}.JPG`}</span><span class="fn" style="font-size:10px;margin-top:0;color:var(--faint)">${b.change ? '2015-06-21 - Lake Trip' : '2019-08 - misc'}</span></div>`).join('')}</div>
    ${b.n >= 12 ? '<div class="small" style="margin-top:12px"><span class="muted">…and 6 more.</span> <a>Show all</a></div>' : ''}</div></section>`).join('')}`, 'archive'];

// ---------------------------------------------------------------- HEIC/JPG twins
PAGES['check-heic-jpg-twins'] = () => {
  const pair = (stem, i, possible, on) => `<div class="pc ${on ? 'on' : ''}"><div class="pt">${box(on)}<b>${stem}</b>${possible ? '<span class="pill warn">Possible</span>' : ''}<span class="spacer"></span><span class="small" style="color:var(--faint)">4032×3024</span></div>
    <div class="tw"><figure>${T(i, 138, 92)}<span class="badge" style="${on ? '' : 'border-color:var(--muted)'}">Keep</span><figcaption>HEIC · 2.1 MB</figcaption></figure><figure>${T(i, 138, 92)}<span class="badge rm" style="${on ? '' : 'border-color:var(--muted)'}">Remove</span><figcaption>JPG · 3.4 MB</figcaption></figure></div>
    <div class="pf"><span class="small muted">${possible ? 'Same capture time and camera; names differ' : 'Same name, same folder, pictures match'}</span><span class="spacer"></span><a class="small">Swap</a></div></div>`;
  const grp = (name, path, n, poss, stems, off, sel) => `<section class="card"><div class="ch">${sq(sel ? 'some' : '')}<div class="t"><div class="name">${name}${ICON.chev}</div><div class="sub"><span class="mono">${path}</span><span>· ${n} pairs${poss ? ` · ${poss} possible` : ''}</span></div></div></div>
    <div class="cbody"><div class="pg">${stems.map((s, i) => pair(s, i + off, poss && i === stems.length - 1, sel && i < 2)).join('')}</div></div></section>`;
  return [`<style>
    .pg { display: grid; grid-template-columns: repeat(auto-fill, minmax(300px, 1fr)); gap: 10px; }
    .pc { border: 1px solid var(--line-soft); border-radius: 8px; padding: 0 10px 0 0; background: #1e2a3c; }
    .pc.on { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent); }
    .pt, .pf { display: flex; align-items: center; gap: 6px; min-height: 40px; } .pt .pick { width: 40px; }
    .pf { padding-left: 12px; border-top: 1px solid var(--line-soft); margin-top: 8px; }
    .tw { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; padding-left: 12px; } .tw figure { margin: 0; position: relative; }
    .tw figcaption { font-size: 11px; color: var(--muted); margin-top: 3px; }
  </style>` + reviewTop('HEIC/JPG twins', '312 pairs in 41 folders · last run 2026-12-18 03:40', 'Confident pairs are selected for you: same folder, same name, and the pictures match. Each keeps the HEIC original and quarantines the JPG copy. Possible pairs are left for you to look at.',
    [['Open', 312], ['Possible', 40], ['Dismissed', 3], ['Fixed', 0]]) + `
    <div class="selbar"><b>2 selected</b><span class="muted small">· 6.8 MB</span><a class="small">Clear</a><span class="spacer"></span><button class="btn sm">Dismiss</button><button class="btn sm primary">Quarantine 2 JPGs</button></div>
    ${grp('2019-08-10 - Lake', '2019/2019-08-10 - Lake/', 12, 3, ['IMG_4012', 'IMG_4013', 'IMG_4020'], 0, true)}
    ${grp('2020-12-25 - Christmas', '2020/2020-12-25 - Christmas/', 8, 0, ['IMG_7781', 'IMG_7782', 'IMG_7790'], 4, false)}`, 'archive'];
};

// ---------------------------------------------------------------- Exact duplicates
PAGES['check-exact-duplicates'] = () => {
  const cols = 'grid-template-columns: var(--hit) 72px minmax(0,1fr) minmax(0,1.4fr)';
  const grp = (a, b, n, size, files, off, s1, extra = '') => `<section class="card"><div class="ch">${sq()}<div class="t"><div class="name">${a} <span class="muted" style="font-weight:400">⇄</span> ${b}${ICON.chev}</div><div class="sub"><span>${n} files in both folders · ${size}</span>${extra}</div></div>
      <label class="acts small muted" style="display:flex;align-items:center;gap:8px">Keep copies in <span class="input" style="min-height:34px;font-size:13px">${a} ${ICON.chev}</span></label></div>
    <div class="cols" style="${cols};border-top:1px solid var(--line-soft)"><span></span><span></span><span>File</span><span>Copies</span></div>
    ${files.map((f, i) => `<div class="r ${s1 && i === 0 ? 'sel' : ''}" style="${cols};align-items:start;padding-top:8px;padding-bottom:8px">${box(s1 && i === 0)}${T(i + off, 72, 48)}
      <span><span style="display:block">${f}</span><span class="small muted">2.4 MB</span></span>
      <span style="display:grid;gap:4px">${[[a, 'Keep'], [b, 'Remove']].map(([p, k]) => `<span style="display:grid;grid-template-columns:18px 62px 1fr;gap:8px;align-items:center"><span class="radio ${k === 'Keep' ? 'on' : ''}"></span><span class="pill ${k === 'Keep' ? 'ok' : 'bad'}" style="text-align:center">${k}</span><span class="mono muted">${p}/Capture/</span></span>`).join('')}</span></div>`).join('')}
  </section>`;
  return [reviewTop('Exact duplicates', '18 groups · 240 files · removing the extra copies frees 3.2 GB once you purge · last run 2026-12-18 03:52', '',
    [['Open', 18], ['Dismissed', 2]]) + `
    <div class="selbar"><b>1 selected</b><span class="muted small">· 2.4 MB</span><a class="small">Select all</a><a class="small">Clear</a><span class="spacer"></span><button class="btn sm">Dismiss</button><button class="btn sm primary">Quarantine 1 copy</button></div>
    ${grp('2019-08-10 - Lake', '2019-08 - misc', 12, '48.2 MB', ['IMG_1234.JPG', 'IMG_1235.JPG', 'IMG_1240.JPG'], 0, true, '<span class="pill" style="background:rgba(79,156,249,.15);color:var(--accent)">Capture One session</span>')}
    ${grp('2021-07-04 - BBQ', '2021-07 - phone dump', 4, '14.0 MB', ['PXL_20210704_191200.jpg', 'PXL_20210704_191233.jpg'], 4, false)}`, 'archive'];
};

// ---------------------------------------------------------------- Broken files
PAGES['check-broken-files'] = () => {
  const cols = 'grid-template-columns: var(--hit) 72px minmax(0,1fr) 190px 120px';
  const rows = [['IMG_0042.JPG', 'Empty · 0 bytes', 'Archive/2021-02-14 - Valentines/', 'Imported 2021-02-15 from card SD-64A.', 'Open import'],
    ['C0012.MP4', 'Cut short · 1.2 of 4.8 GB', 'Archive/2026-11-08 - Coast Drive/Videos/', 'Imported 2026-11-09 from card SONY_A7IV.', 'Open import'],
    ['DSC_8812.NEF', "Can't be read", 'Archive/2012-06-10 - Music Festival/', 'Indexed before SD2NAS: no import to get it from.', ''],
    ['IMG_3301.HEIC', 'Cut short · 0.4 of 2.1 MB', 'Archive/2019-07-21 - River Float/', 'Imported 2019-07-22 from card (the import was forgotten).', '']];
  return [reviewTop('Broken files', '4 files · last run 2026-12-18 04:05', "Removing a broken file doesn't bring the photo back. If the card or another backup still has it, copy that over the broken one, then run this check again. Nothing here is selected for you.",
    [['Open', 4], ['Dismissed', 0]], undefined, true) + `
    <div class="selbar"><b>1 selected</b><span class="muted small">· 1.2 GB</span><a class="small">Select all</a><a class="small">Clear</a><span class="spacer"></span><button class="btn sm">Dismiss</button><button class="btn sm primary">Quarantine 1 file</button></div>
    <p class="small muted" style="margin:-6px 0 14px">Files the archive index couldn't read at all (a disk read error) aren't listed here: they show up under the last scan's problems on the Archive page.</p>
    <section class="card"><div class="cols" style="${cols}"><span></span><span></span><span>File</span><span>Problem</span><span></span></div>
    ${rows.map((r, i) => `<div class="r ${i === 1 ? 'sel' : ''}" style="${cols};padding-top:8px;padding-bottom:8px">${box(i === 1)}${T(i + 2, 72, 48)}
      <span><span style="display:block">${r[0]} <span class="mono muted" style="margin-left:6px">${r[2]}</span></span><span class="small muted">${r[3]}</span></span>
      <span><span class="pill bad">${r[1]}</span></span><span class="end">${r[4] ? `<button class="btn quiet sm">${r[4]}</button>` : ''}</span></div>`).join('')}</section>`, 'archive'];
};

// ---------------------------------------------------------------- Old file names
PAGES['check-old-file-names'] = () => {
  const f = (name, path, ready, decide, none, ex, off) => `<section class="card"><div class="ch">${sq()}<div class="t"><div class="name">${name}</div><div class="sub"><span class="mono">${path}</span></div></div>
      <div class="acts">${decide ? '<button class="btn sm">Rename anyway…</button>' : ''}<button class="btn sm accent">Rename files…</button></div></div>
    <div class="cbody" style="display:grid;grid-template-columns:300px minmax(0,1fr);gap:28px;padding-left:44px">
      <div style="font-size:13px;display:grid;gap:4px"><span>${ready}</span>${decide ? `<span class="wr">${decide}</span>` : ''}${none ? `<span class="muted">${none}</span>` : ''}</div>
      <div class="inset">${ex.map((e, i) => `<div class="ir" style="grid-template-columns:40px 1fr;align-items:center">${T(i + off, 40, 27)}<span>${e[0]} <span class="arrow">→</span> ${e[1]}</span></div>`).join('')}</div></div>
    <div class="cfoot" style="padding-left:44px"><a class="small">Never rename files here</a></div></section>`;
  return [reviewTop('Old file names', '14 folders with old file names · last run 2026-12-12 02:10', 'Rename files… shows every old and new name before anything changes. Revert any rename from the Fixed tab.',
    [['Open', 14], ['Dismissed', 1], ['Fixed', 3]], '<span class="muted small" style="margin-bottom:12px">Select findings to dismiss them.</span><button class="btn quiet sm">Select all</button>') + `
    <section class="card" style="margin-bottom:16px"><div class="ch np"><span class="muted">${ICON.chevr}</span><div class="t">Dry-run report: tiers, the name patterns found, and every folder</div><button class="btn quiet sm">Download as text</button></div></section>
    ${f('2019-08-10 - Lake', '2019/2019-08-10 - Lake/', '12 iPhone · 3 camera files ready to rename', '4 need your decision: Capture One (Session.cosessiondb) 3, a sidecar file with the same name 1', '2 have no capture time, so they keep their name',
      [['IMG_1234.HEIC', '2019-08-10_14-03-22.heic'], ['IMG_1235.HEIC', '2019-08-10_14-03-40.heic'], ['DSC_0042.JPG', '2019-08-10_15-12-09.jpg']], 0)}
    ${f('2020-12-25 - Christmas', '2020/2020-12-25 - Christmas/', '41 iPhone files ready to rename', '', '', [['IMG_7781.HEIC', '2020-12-25_08-14-02.heic'], ['IMG_7782.MOV', '2020-12-25_08-14-30.mov']], 4)}`, 'archive'];
};

// ---------------------------------------------------------------- Fixed tab
PAGES['check-fixed-tab'] = () => {
  const ch = (title, steps, more, meta, extra, warn) => `<div class="r" style="grid-template-columns:minmax(0,1fr) auto;padding:12px 16px;align-items:start">
    <span><span class="strong" style="display:block">${title}</span>
      <span style="display:grid;gap:2px;margin-top:6px">${steps.map((s) => `<span class="mono"><span class="muted">${s[0]}</span> <span class="arrow">→</span> ${s[1]}</span>`).join('')}</span>
      ${more ? `<span class="small muted" style="display:block;margin-top:4px">${more}</span>` : ''}
      <span class="small muted" style="display:block;margin-top:6px">${meta}</span>${extra ? `<span class="small" style="display:block;margin-top:2px">${extra}</span>` : ''}
      ${warn ? `<div class="note warn" style="margin:8px 0 0">${WARN}<span>${warn}</span></div>` : ''}</span>
    <button class="btn sm">Revert</button></div>`;
  return [reviewTop(MM.title, '253 folders · last run 2026-12-16 18:30', '', [['Open', 253], ['Dismissed', 0], ['Fixed', 7]], '', false, 2) + `
    <section class="card">
      ${ch('Renamed 2015-06-21 - Lake Trip', [['2015/2015-06-21 - Lake Trip/', '2015/2010-01-21 - Lake Trip/']], '', 'Applied 2026-12-17 10:02 · undo log <span class="mono">Management/SD2NAS/Changes/2026-12-17.tsv</span>')}
      ${ch('Shifted times: GoPro HERO4 Silver in 2019-07-21 - River Float', [['GOPR0704.MP4 2014-12-31 05:41:06', '2019-07-20 05:41:06'], ['GOPR0705.MP4 2014-12-31 05:44:34', '2019-07-20 05:44:34'], ['GOPR0706.MP4 2014-12-31 05:45:12', '2019-07-20 05:45:12']], 'and 98 more (all in the undo log)', 'Applied 2026-12-16 21:14 · originals in quarantine (7.2 GB)', 'Changed together with 2 others: Revert brings them all back.')}
      ${ch('Renamed 2018-12-25 - Christmas', [['2018/2018-12-25 - Christmas/', '2017/2017-12-24 - Christmas/']], '', 'Applied 2026-12-15 19:40', '', 'The last revert left it as it is: the folder was renamed again since.')}
    </section>`, 'archive'];
};

// ---------------------------------------------------------------- Settings
PAGES.settings = () => {
  const row = (label, help, ctrl, extra = '', first = false) => `<div class="srow ${first ? 'first' : ''}"><div class="lbl">${label}<small>${help}</small></div><div>${ctrl}</div><div class="help" style="padding-top:10px">${extra}</div></div>`;
  const inp = (v, ic = '') => `<div class="input">${v}<span class="spacer" style="flex:1"></span>${ic}</div>`;
  const clock = '<svg class="ic" viewBox="0 0 24 24"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></svg>';
  return [`<div class="page-top"><div class="titlerow"><h1>Settings</h1><div class="acts"><span class="muted small">2 unsaved changes</span><button class="btn">Discard</button><button class="btn primary">Save changes</button></div></div>
    <p class="meta">Changes apply at once. Save sends only what you changed.</p></div>
    <div class="sec" style="margin-top:0"><h2>Imports</h2></div><section class="card">
      ${row('Day starts at', 'Shots taken before this time count as the previous day.', inp('04:00', clock), 'Default 04:00', true)}
      ${row('Check known files', 'Quick compares size and date; Full reads every byte.', inp('Quick', ICON.chev), 'Default Quick')}
      ${row('Free-space reserve (GB)', 'An import stops before it would leave less than this free.', inp('50'), 'Default 50')}</section>
    <div class="sec"><h2>Staging</h2></div><section class="card">
      ${row('Flag folders older than (days)', '0 turns the flag off.', inp('14'), '<span class="wr">● Changed</span> · Default 30', true)}
      ${row('Daily notice at', 'When the stale-folder notice is checked each day.', inp('09:00', clock), 'Default 09:00')}</section>
    <div class="sec"><h2>Archive index</h2></div><section class="card">
      ${row('Nightly scan and backup at', 'The archive is scanned and the index backed up then.', inp('03:00', clock), 'Default 03:00', true)}
      ${row('Backup folder', 'Must be outside Archive/ and Staging/.', `<div style="display:flex;gap:8px">${inp('<span class="mono" style="font-size:13px">/photos/Management/SD2NAS</span>')}<button class="btn sm">Use default</button></div>`, '<span class="pill">Default</span>')}
      ${row('Skip in the archive', 'Comma-separated names or patterns, such as Output/, *.xmp.', `<div class="input" style="min-height:64px;align-items:flex-start;padding-top:8px">Output/, CaptureOne/, *.cosessiondb, *.xmp</div>`, '<span class="wr">● Changed</span> · Default Output/, CaptureOne/, *.cosessiondb')}</section>
    <div class="sec"><h2>Archive changes</h2></div><section class="card">
      <div class="srow first"><div class="lbl">Let SD2NAS change the archive<small>Off by default: with it off, the checks only list what they find.</small></div><div style="padding-top:9px"><span class="switch"></span></div><div class="help" style="padding-top:8px">Lets the checks rename archive folders, one at a time, after you see the old and new paths. Every change can be reverted from the check's Fixed tab, and is logged in Management/SD2NAS/Changes.</div></div></section>
    <div class="sec"><h2>This device</h2><span class="count">Kept in this browser only</span></div><section class="card">
      ${row('Default promote pattern', 'Tokens: {year} {month} {name}. The Staging promote dialog starts from it.', `<div style="display:flex;gap:8px">${inp('{year}/{name}')}<button class="btn sm">Save pattern</button></div>`, 'Example: <span class="mono">Archive/2024/2024-05-01 - Yosemite/</span>', true)}
      <div class="srow"><div class="lbl">Sign out<small>Forget the password on this device.</small></div><div><button class="btn danger sm">Sign out on this device</button></div><div></div></div></section>`, 'settings'];
};

// ---------------------------------------------------------------- Login
PAGES.login = () => [`<style>.app { display: block; } nav.side { display: none; } main { max-width: none; min-height: 100vh; display: grid; place-items: center; }</style>
  <form class="card" style="width:400px;padding:28px 28px 24px">
    <div class="brand" style="padding:0 0 18px"><span class="dot"></span>SD2NAS</div>
    <h1 style="font-size:20px">Sign in</h1><p class="meta" style="margin-bottom:18px">This SD2NAS is protected by a password. Enter it once; this browser remembers it for a year.</p>
    <div class="field"><label>Password</label><div class="input" style="min-height:44px;border-color:var(--bad)">••••••••••</div>
      <div class="help" style="color:var(--bad)">That password is not right.</div>
      <div class="help">It's the SD2NAS_TOKEN value in the container's settings.</div></div>
    <button class="btn primary" style="width:100%;justify-content:center;margin-top:18px">Sign in</button></form>`, ''];

// ---------------------------------------------------------------- Dialogs
const behind = () => `<div style="opacity:.35;pointer-events:none">${PAGES[dlgBg]()[0]}</div>`;
let dlgBg = 'check-heic-jpg-twins';
PAGES['dialog-shift-times'] = () => { dlgBg = 'check-fixed-tab'; return [`${behind()}<div class="scrim"><div class="dlg">
  <div class="dh"><h2>Shift times</h2><p>2015-06-21 - Lake Trip. Pick the camera whose clock was wrong; its files' capture dates are corrected inside the files, by the same amount.</p></div>
  <div class="db">
    <div class="grp">Camera</div>
    <div class="inset" style="padding:0 12px"><div class="opt"><span class="radio on"></span>Unknown camera <span class="spacer" style="flex:1"></span><span class="small muted">50 files · 2010-01-21 – 2015-06-21</span></div>
      <div class="opt" style="border-top:1px solid var(--line-soft)"><span class="radio"></span>LG Electronics LG-D850 <span class="spacer" style="flex:1"></span><span class="small muted">33 files · 2015-06-18 – 2015-06-20</span></div></div>
    <div class="grp">How far</div>
    <div class="opt"><span class="radio on"></span>From one of its files</div>
    <div style="display:grid;grid-template-columns:96px 1fr;gap:12px;padding:4px 0 8px 28px">${M(0, 0, 96, 62)}<div style="display:grid;gap:8px">
      <div class="input" style="font-size:13px">GOPR0704.MP4 · 2010-01-21 05:41:06 <span class="spacer" style="flex:1"></span>${ICON.chev}</div>
      <div class="small muted">It reads <span class="mono" style="color:var(--text)">2010-01-21 05:41:06</span>. It was really taken at:</div>
      <div class="input" style="font-size:13px">2010-01-06 05:41 <span class="spacer" style="flex:1"></span></div></div></div>
    <div class="opt"><span class="radio"></span>By an amount</div>
    <div class="grp" style="display:flex">Shift by <b style="color:var(--text);margin:0 4px">−15 days 0:00:00</b> · 50 files</div>
    <div class="inset">${['0704|05:41:06', '0705|05:44:34', '0706|05:45:12', '0707|05:52:54'].map((x) => `<div class="ir"><span>GOPR${x.split('|')[0]}.MP4</span><span><span class="muted">2010-01-21 ${x.split('|')[1]}</span> <span class="arrow">→</span> 2010-01-06 ${x.split('|')[1]}</span></div>`).join('')}<div class="ir" style="font-family:inherit;color:var(--muted)">and 46 more</div></div>
    <div class="note warn" style="margin-top:14px">${WARN}<span>The files are rewritten: every date and time inside them moves by −15 days (GPS times stay). The originals (7.2 GB) go to quarantine until you purge them; until then, Revert on the Fixed tab brings them back.</span></div>
    <p class="small muted" style="margin:0">Afterwards, run the check again. Immich and Frameleaf read the files again at their next scan.</p>
  </div>
  <div class="df"><button class="btn">Cancel</button><button class="btn primary">Shift 50 files</button></div></div></div>`, 'archive']; };

PAGES['dialog-promote'] = () => { dlgBg = 'staging'; return [`${behind()}<div class="scrim"><div class="dlg">
  <div class="dh"><h2>Promote 2 folders to the archive</h2><p>2026-12-14 - Waterfall Hike, 2026-12-09 - Holiday Party</p></div>
  <div class="db">
    <div class="seg" style="margin:6px 0 14px"><a class="on">Separate folders</a><a>One folder</a></div>
    <div class="field"><label>Destination pattern</label><div class="input"><span class="mono" style="font-size:13px">{year}/{name}</span></div><div class="help">Tokens: {year} {month} {name}</div></div>
    <div class="grp">Where they go</div>
    <div class="inset"><div class="ir"><span>Archive/2026/2026-12-14 - Waterfall Hike/</span><span class="pill" style="font-family:system-ui">New</span></div>
      <div class="ir"><span>Archive/2026/2026-12-09 - Holiday Party/</span><span class="pill" style="font-family:system-ui;background:rgba(79,156,249,.15);color:var(--accent)">Existing</span></div></div>
    <p class="small muted" style="margin:12px 0 0">1,416 files (26.8 GB) move into the archive. Within the photos share that is an instant rename. Holiday Party merges into the existing folder.</p>
  </div>
  <div class="df"><button class="btn">Cancel</button><button class="btn primary">Promote</button></div></div></div>`, 'staging']; };
