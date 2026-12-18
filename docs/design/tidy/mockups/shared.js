// Shared data and helpers for the MYPR-609 mockups. Thumbnails are crops of
// the screenshots on the issue (s1 = Bad capture dates, s2 = Folder/date mismatch).
const SRC = { d: { img: 's1.png', W: 1486, H: 1355 }, m: { img: 's2.png', W: 1462, H: 1302 } };

// A crop of a screenshot at (x, y, w, h), drawn ow x oh.
function th(k, c, ow, oh) {
  const [x, y, w, h] = c, s = SRC[k], sx = ow / w, sy = oh / h;
  return `<span class="th" style="width:${ow}px;height:${oh}px;background-image:url(${s.img});background-size:${s.W * sx}px ${s.H * sy}px;background-position:-${x * sx}px -${y * sy}px"></span>`;
}
const dthumb = (y) => [290, y + 1, 82, 54];
const mthumb = (row, i) => [287 + 68 * i, [456, 738, 1038][row], 62, 40];
const strip = (row, ow = 64, oh = 42, n = 5) => Array.from({ length: n }, (_, i) => th('m', mthumb(row, i), ow, oh)).join('');

const D = { pan: 406, mag: 558, col: 710, g29: 862, g30: 936, g31: 1010, g32: 1084, g33: 1158, g34: 1232 };

// Bad capture dates
const DATES = {
  title: 'Bad capture dates', meta: '2,370 photos in 126 folders', run: '18 Dec 2026, 06:38',
  open: '2,370', dismissed: '188',
  lead: "SD2NAS doesn't change files in the archive. Fix the dates in Capture One or Immich, then run this check again. Dismiss the ones that are fine as they are.",
  groups: [
    { name: 'Mountain Views', path: '2007-03-10 - Spring Trip/Mountain Views/', count: 1, files: [{ f: 'panoram.jpg', t: D.pan, r: 'none' }] },
    { name: '2007-09-25 - Birthday Party', path: '2007-09-25 - Birthday Party/', count: 1, files: [{ f: '2_IMG_4035.JPG', t: D.mag, r: 'none' }] },
    { name: '2007-10-31 - Halloween', path: '2007-10-31 - Halloween/', count: 1, files: [{ f: 'collage.jpg', t: D.col, r: 'none' }] },
    { name: '2008-07-04 - Fourth of July', path: '2008-07-04 - Fourth of July/', count: 3, files: [
      { f: 'IMG_0412.JPG', t: D.g32, r: 'reset', d: '2000-01-01 00:00:14' },
      { f: 'IMG_0413.JPG', t: D.g33, r: 'reset', d: '2000-01-01 00:02:51' },
      { f: 'IMG_0420.JPG', t: D.g34, r: 'future', d: '2031-07-04 21:16:09' }] },
    { name: '2010-05-15 - Ceremony', path: '2010-05-15 - Ceremony/', count: 49, files: [
      { f: 'DSCN1829.JPG', t: D.g29, r: 'none' }, { f: 'DSCN1830.JPG', t: D.g30, r: 'none' }, { f: 'DSCN1831.JPG', t: D.g31, r: 'none' },
      { f: 'DSCN1832.JPG', t: D.g32, r: 'none' }, { f: 'DSCN1833.JPG', t: D.g33, r: 'none' }, { f: 'DSCN1834.JPG', t: D.g34, r: 'none' },
      { f: 'DSCN1835.JPG', t: D.g29, r: 'none' }, { f: 'DSCN1836.JPG', t: D.g30, r: 'none' }, { f: 'DSCN1837.JPG', t: D.g31, r: 'none' },
      { f: 'DSCN1838.JPG', t: D.g32, r: 'none' }, { f: 'DSCN1839.JPG', t: D.g33, r: 'none' }, { f: 'DSCN1840.JPG', t: D.g34, r: 'none' }] },
  ],
};
const REASON = { none: ['No date', 'warn'], reset: ['Camera reset date', 'warn'], future: ['In the future', 'bad'] };
const reason = (r) => `<span class="pill ${REASON[r][1]}">${REASON[r][0]}</span>`;

// Folder/date mismatch. cams: [name, files, from, to, matchesFolder]
const MM = {
  title: 'Folder/date mismatch', meta: '253 folders', run: '16 Dec 2026, 18:30', open: '253', dismissed: '0', fixed: '7',
  lead: "If a folder's name is wrong, Rename folder. If one camera's clock was wrong, Shift times corrects the dates inside its files. Both can be undone from the Fixed tab.",
  sections: [
    { key: 'year', title: 'Wrong year', n: 7, note: 'About a year or more off: a mistyped year, or a camera clock that was reset.' },
    { key: 'month', title: 'Wrong month', n: 5, note: 'A month or more off.' },
    { key: 'days', title: 'Days off', n: 6, note: 'A few days to a few weeks off.' },
    { key: 'utc', title: 'Off by one day (UTC)', n: 235, note: 'Late-evening photos that read as the next day in UTC.' },
  ],
  folders: [
    { name: '2015-06-21 - Lake Trip', leaf: 'Lake Trip', date: '2015-06-21', strip: 0, out: 66, total: 83, from: '2010-01-21', to: '2015-06-19', off: '~5 years early',
      suggest: '2010-01-21 - Lake Trip',
      cams: [['Unknown camera', 50, '2010-01-21', '2015-06-21', false], ['LG Electronics LG-D850', 33, '2015-06-18', '2015-06-20', true]] },
    { name: '2019-07-21 - River Float', leaf: 'River Float', date: '2019-07-21', strip: 1, out: 120, total: 127, from: '2014-12-31', to: '2015-05-14', off: '~5 years early',
      suggest: '2014-12-31 - River Float',
      cams: [['GoPro HERO4 Silver', 101, '2014-12-31', '2015-05-14', false], ['Unknown camera', 19, '2014-12-31', '2015-05-14', false], ['Apple iPhone XS', 7, '2019-07-21', '2019-07-21', true]] },
    { name: '2012-06-10 - Music Festival', leaf: 'Music Festival', date: '2012-06-10', strip: 2, out: 65, total: 99, from: '2009-06-19', to: '2012-06-08', off: '~3 years early',
      suggest: '2009-06-19 - Music Festival',
      cams: [['Nokia Lumia 900', 69, '2012-06-03', '2012-06-10', true], ['Unknown camera', 30, '2009-06-19', '2012-06-10', false]] },
    { name: '2013-08-23 - Lake Trip', leaf: 'Lake Trip', date: '2013-08-23', strip: 0, out: 41, total: 58, from: '2012-08-24', to: '2012-08-26', off: '~1 year early',
      suggest: '2012-08-24 - Lake Trip',
      cams: [['Canon PowerShot S95', 41, '2012-08-24', '2012-08-26', false], ['Apple iPhone 5', 17, '2013-08-23', '2013-08-25', true]] },
    { name: '2016-03-12 - Whistler', leaf: 'Whistler', date: '2016-03-12', strip: 1, out: 212, total: 212, from: '2017-03-11', to: '2017-03-14', off: '~1 year late',
      suggest: '2017-03-11 - Whistler', cams: [['Sony ILCE-6000', 212, '2017-03-11', '2017-03-14', false]] },
    { name: '2018-12-25 - Christmas', leaf: 'Christmas', date: '2018-12-25', strip: 2, out: 38, total: 38, from: '2017-12-24', to: '2017-12-26', off: '~1 year early',
      suggest: '2017-12-24 - Christmas', cams: [['Apple iPhone 7', 38, '2017-12-24', '2017-12-26', false]] },
    { name: '2014-02-02 - Super Bowl Party', leaf: 'Super Bowl Party', date: '2014-02-02', strip: 0, out: 24, total: 31, from: '2013-02-03', to: '2013-02-03', off: '~1 year early',
      suggest: '2013-02-03 - Super Bowl Party', cams: [['Samsung SM-N900', 24, '2013-02-03', '2013-02-03', false], ['Apple iPhone 5s', 7, '2014-02-02', '2014-02-02', true]] },
  ],
};

const ICON = {
  ingest: '<svg viewBox="0 0 24 24"><rect x="6" y="3" width="12" height="18" rx="2"/><path d="M12 8v6M9.5 11.5 12 14l2.5-2.5"/></svg>',
  staging: '<svg viewBox="0 0 24 24"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>',
  archive: '<svg viewBox="0 0 24 24"><rect x="3" y="4" width="18" height="4" rx="1"/><path d="M5 8v11a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V8"/><path d="M10 12h4"/></svg>',
  settings: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M4.2 4.2l2.1 2.1M17.7 17.7l2.1 2.1M2 12h3M19 12h3M4.2 19.8l2.1-2.1M17.7 6.3l2.1-2.1"/></svg>',
  info: '<svg class="ic" viewBox="0 0 24 24"><circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/></svg>',
  chev: '<svg class="ic" viewBox="0 0 24 24"><path d="m6 9 6 6 6-6"/></svg>',
  chevr: '<svg class="ic" viewBox="0 0 24 24"><path d="m9 6 6 6-6 6"/></svg>',
  search: '<svg class="ic" viewBox="0 0 24 24"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>',
};

function shell(tag, sub, body, tab = 'archive', foot = '') {
  const on = (t) => (t === tab ? 'on' : '');
  document.body.innerHTML = `<div class="app"><nav class="side">
    <div class="brand"><span class="dot"></span>SD2NAS</div>
    <a class="ntab ${on('ingest')}">${ICON.ingest}Card ingest${foot === 'live' ? '<span class="pill" style="background:var(--warn);color:#1b1b1b">live</span>' : ''}</a>
    <a class="ntab ${on('staging')}">${ICON.staging}Staging</a>
    <a class="ntab ${on('archive')}">${ICON.archive}Archive<span class="pill warn">7</span></a>
    <a class="ntab ${on('settings')}">${ICON.settings}Settings</a>
    <div class="mocktag"><b>${tag}</b>${sub}</div>
  </nav><main>${body}</main></div>`;
}
const page = new URLSearchParams(location.search).get('p') || 'mm';
