// SPDX-License-Identifier: AGPL-3.0-or-later
// The Planner's activity, under the timeline: each time a task was on, the latest first, with
// what it captured to play and look at there (GET /api/labs/activity). It shows every task's, or
// the one selected. Uses the page's helpers, and the Schedule's words and times.
'use strict';
const Activity = (() => {
  const STEP = 12, FEW = { sound: 3, picture: 8 }; // how many are asked for at once; files shown before "Show all"
  const URLS = /^\/tools\/(receiver|observatory)\/api\/recordings\/[\w.-]+$/;
  let LIST = [], MORE = false, LIMIT = STEP, FOR = null, LOADED = false, FAILED = '', seq = 0;
  const PASSES = new Map(); // a satellite pass → its files, from the Satellites tool; null when they cannot be had
  const OPEN = new Set(), GONE = new Set(); // activities with every file shown; files that are no longer kept

  const keyOf = a => `${a.booking ? 'b' + a.booking : 'w' + a.watch}@${+new Date(a.start)}`;
  const size = n => (n >= 1048576 ? `${(n / 1048576).toFixed(n < 10485760 ? 1 : 0)} MB` : n ? `${Math.max(1, Math.round(n / 1024))} kB` : '');
  const long = s => (s >= 60 ? `${Math.floor(Math.round(s) / 60)} min${Math.round(s) % 60 ? ` ${Math.round(s) % 60} s` : ''}` : s ? `${+s.toFixed(s < 10 ? 1 : 0)} s` : '');

  // ---------------------------------------------------------------- the files
  // One file as the page shows it: { kind: 'sound' | 'picture' | 'file', url, thumb, name, facts, save }.
  function files(a) {
    return a.files.flatMap(f => {
      if (f.kind === 'pass') return PASSES.get(f.pass) || [];
      if (!URLS.test(f.url || '')) return [];
      const at = Schedule.hm(f.time);
      if (f.kind === 'picture') return [{ kind: 'picture', url: f.url, thumb: f.url, save: f.url, file: 'receiver-' + f.file, name: `${a.name}, ${at}`, facts: '' }];
      if (f.kind === 'recording') return [{ kind: 'sound', url: f.url, save: f.url, file: 'receiver-' + f.file, name: at, facts: [long(f.seconds), size(f.bytes)].filter(Boolean).join(', ') }];
      // The Observatory's IQ: heard when its modulation can be, and always there as SigMF.
      const mode = (Heard.mode(f.name || '', { modulation: f.modulation }, f.freq_hz) || '').split('+')[0], on = [at, fmtF(f.freq_hz)].join(', ');
      return [{ kind: ['wfm', 'nfm', 'am', 'usb', 'lsb'].includes(mode) ? 'sound' : 'file', url: f.url.replace(/\.sigmf$/, '.wav') + '?mode=' + mode, save: f.url, file: f.file, saveAs: 'SigMF', name: on,
        facts: [f.name, long(f.seconds), size(f.bytes)].filter(Boolean).join(', ') }];
    }).filter(f => !GONE.has(f.url));
  }
  // The files of the passes listed that are not read yet.
  async function readPasses() {
    const ids = [...new Set(LIST.flatMap(a => a.files.filter(f => f.kind === 'pass').map(f => f.pass)))].filter(id => !PASSES.has(id));
    if (!ids.length) return;
    await Promise.all(ids.map(async id => {
      try {
        const { pass } = await getJSON(`/tools/satellites/api/passes/${id}`), url = f => `/tools/satellites/api/files/${id}/${f.split('/').map(encodeURIComponent).join('/')}`;
        const kept = typeof pass.products === 'string' ? JSON.parse(pass.products || '[]') : pass.products || [];
        PASSES.set(id, kept.filter(p => p.kind === 'picture' || p.kind === 'audio').sort((x, y) => !!y.main - !!x.main).map(p => ({ kind: p.kind === 'audio' ? 'sound' : 'picture', url: url(p.file), thumb: url(p.thumb || p.file),
          save: url(p.file) + '?download=1', file: '', name: p.kind === 'audio' ? pass.name : `${pass.name}, ${p.name}`, facts: p.kind === 'audio' ? size(p.bytes) : '' })));
      } catch { PASSES.set(id, null); }
    }));
    render();
  }

  function soundHTML(f) {
    return `<li class="snd">${f.kind === 'sound' ? `<audio controls preload="none" src="${esc(f.url)}" aria-label="Recording, ${esc(f.name)}"></audio>` : ''}<span class="ab"><b>${esc(f.name)}</b>${f.facts ? `<small>${esc(f.facts)}</small>` : ''}</span>
      <a class="act" href="${esc(f.save)}" download="${esc(f.file)}" aria-label="Download ${f.saveAs || 'the recording'}, ${esc(f.name)}">${f.saveAs || 'Download'}</a></li>`;
  }
  const pictureHTML = f => `<li><button type="button" class="pic" data-pic="${esc(f.url)}" aria-label="Open the picture: ${esc(f.name)}"><img loading="lazy" src="${esc(f.thumb)}" alt=""></button></li>`;

  // ---------------------------------------------------------------- one time a task was on
  function itemHTML(a) {
    const k = keyOf(a), all = OPEN.has(k), fs = files(a), sounds = fs.filter(f => f.kind !== 'picture'), pics = fs.filter(f => f.kind === 'picture');
    const slot = { booking: a.booking, tool: a.tool, start: a.start, end: a.end, radio: a.radio, run: a.run };
    const [cls, dot, words] = a.run ? Schedule.stateOf(slot) : ['done', '', ''], made = a.run ? Schedule.made(slot) : plural(a.total, 'IQ recording', 'IQ recordings');
    const lost = a.files.some(f => f.kind === 'pass' && PASSES.get(f.pass) === null), gone = a.files.length && !fs.length && !a.files.some(f => f.kind === 'pass');
    const hidden = all ? 0 : Math.max(0, sounds.length - FEW.sound) + Math.max(0, pics.length - FEW.picture);
    const some = (xs, n) => (all ? xs : xs.slice(0, n)), link = a.run && a.run.decodes ? Schedule.logbook(a.booking) : '';
    const say = [cls === 'done' && words === 'Done' ? '' : words, made || (cls === 'done' ? 'nothing captured' : '')].filter(Boolean).join(' · ');
    return `<div class="ac-h">${Schedule.icon(a.tool, 17)}<button type="button" class="nm" data-open title="Show the task">${esc(a.name)}</button>
        <span class="st${cls === 'bad' ? ' bad' : ''}">${dot ? `<span class="sdot ${dot === 'wait' ? 'starting' : dot === 'rec' ? 'recording' : 'on'}"></span>` : ''}${esc(cap(say))}</span>
        <span class="wh"><time datetime="${esc(a.start)}">${esc(Schedule.range(+new Date(a.start), +new Date(a.end)))}</time>${a.radio ? ` · ${esc(Schedule.radioName(a.radio))}` : ''}</span></div>
      ${pics.length ? `<ul class="pics">${some(pics, FEW.picture).map(pictureHTML).join('')}</ul>` : ''}${sounds.length ? `<ul class="snds">${some(sounds, FEW.sound).map(soundHTML).join('')}</ul>` : ''}
      ${gone ? '<p class="hint">Its files are no longer kept: the oldest go first when there is no more room.</p>' : ''}${lost ? '<p class="hint">Its pictures are in <a href="/tools/satellites/">Satellites</a>, which does not answer now.</p>' : ''}
      ${hidden || a.total > a.files.length && all || link ? `<div class="ac-more">${hidden ? `<button type="button" class="act" data-every>Show all ${fs.length.toLocaleString()} files</button>` : ''}${
        a.total > a.files.length && !hidden ? `<span class="hint">The latest ${a.files.length} of ${a.total.toLocaleString()}. The others are in the Logbook.</span>` : ''}${link}</div>` : ''}`;
  }
  const nothing = () => {
    const w = FOR?.watch && WATCHES.find(x => x.id === FOR.watch);
    if (FAILED) return `Could not read the activity: ${esc(FAILED)}`;
    if (!LOADED) return 'Reading the activity…';
    if (w && !w.record) return 'This task alerts and captures no files. What it saw is under Alerts.';
    if (w) return 'No recordings yet. The Observatory makes one when something this task looks for comes on the air.';
    return FOR ? 'It has not been on yet. What it captures appears here.' : 'What your tasks capture appears here, to play and look at: recordings, pictures and files.';
  };
  // Puts the list on the page, touching only what changed: a recording that plays goes on.
  function render() {
    const ol = $('activity'); if (!ol) return;
    const want = LIST.map(a => [keyOf(a), itemHTML(a)]), have = new Map([...ol.children].filter(li => li.dataset.key).map(li => [li.dataset.key, li]));
    if (!want.length) { const t = nothing(); if (ol.dataset.none !== t) { ol.dataset.none = t; ol.innerHTML = `<li class="empty">${t}</li>`; } }
    else {
      delete ol.dataset.none;
      const lis = want.map(([k, html]) => {
        const li = have.get(k) || Object.assign(document.createElement('li'), { className: 'ac' });
        if (li.html !== html && ![...li.querySelectorAll('audio')].some(x => !x.error && (!x.paused || x === document.activeElement))) { li.dataset.key = k; li.innerHTML = li.html = html; }
        return li;
      });
      for (const li of [...ol.children]) if (!lis.includes(li)) li.remove();
      lis.forEach((li, i) => { if (ol.children[i] !== li) ol.insertBefore(li, ol.children[i] || null); });
    }
    $('ac-earlier').hidden = !MORE;
  }

  // ---------------------------------------------------------------- reading
  async function load() {
    const my = ++seq, q = FOR ? (FOR.booking ? `&booking=${FOR.booking}` : `&watch=${FOR.watch}`) : '';
    try {
      const j = await getJSON(`/api/labs/activity?limit=${LIMIT}${q}`);
      if (my !== seq) return;
      LIST = j.activity; MORE = j.more && LIMIT < 200; LOADED = true; FAILED = '';
    } catch (err) { if (my !== seq) return; if (!LIST.length) FAILED = err.message; }
    render(); readPasses();
  }
  // Which task's is shown: { booking } or { watch }, or null for every task's.
  function of(sel) { FOR = sel && (sel.booking || sel.watch) ? sel : null; LIST = []; LIMIT = STEP; LOADED = false; FAILED = ''; load(); }

  // ---------------------------------------------------------------- a picture, large
  let SHOWN = [], AT = 0;
  function show(i) {
    AT = (i + SHOWN.length) % SHOWN.length;
    const f = SHOWN[AT], one = SHOWN.length < 2;
    $('pic-img').src = f.url; $('pic-img').alt = f.name; $('pic-name').textContent = f.name;
    $('pic-n').textContent = one ? '' : `${AT + 1} of ${SHOWN.length}`; $('pic-prev').hidden = $('pic-next').hidden = one;
    $('pic-save').href = f.save; $('pic-save').download = f.file;
  }
  const entryOf = el => { const k = el.closest('li.ac')?.dataset.key; return LIST.find(a => keyOf(a) === k); };
  function click(e) {
    if (e.target.closest('#ac-earlier')) { LIMIT = Math.min(200, LIMIT + STEP); load(); return; }
    const a = e.target.closest('#activity') && entryOf(e.target); if (!a) return;
    if (e.target.closest('[data-open]')) { if (a.booking) Schedule.openAt({ booking: a.booking, start: a.start }); else Schedule.select({ watch: a.watch }); return; }
    if (e.target.closest('[data-every]')) { OPEN.add(keyOf(a)); const li = e.target.closest('li.ac'); render(); li.querySelector('.nm')?.focus({ preventScroll: true }); return; }
    const p = e.target.closest('[data-pic]');
    if (p) { SHOWN = files(a).filter(f => f.kind === 'picture'); show(Math.max(0, SHOWN.findIndex(f => f.url === p.dataset.pic))); $('pic-dlg').showModal(); }
  }
  function wire() {
    const pane = $('pane'), dlg = $('pic-dlg');
    pane.addEventListener('click', click);
    // One recording at a time. These events do not bubble, so they are taken on the way down.
    pane.addEventListener('play', e => { for (const x of pane.querySelectorAll('audio')) if (x !== e.target) x.pause(); }, true);
    // A file that is gone is no longer offered: the tools delete the oldest when there is no more room.
    pane.addEventListener('error', async e => {
      const el = e.target, a = el.closest?.('#activity') && entryOf(el), src = el.getAttribute?.('src'); if (!a || !src) return;
      const f = files(a).find(x => x.url === src || x.thumb === src); if (!f) return;
      const r = await fetch(f.url, { method: 'GET', headers: { Range: 'bytes=0-0' } }).catch(() => null);
      if (r?.status === 404) { GONE.add(f.url); render(); }
    }, true);
    dlg.addEventListener('click', e => { if (e.target === dlg || e.target.closest('[data-close]')) dlg.close(); if (e.target.closest('#pic-prev')) show(AT - 1); if (e.target.closest('#pic-next')) show(AT + 1); });
    dlg.addEventListener('keydown', e => { const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key]; if (d && SHOWN.length > 1) { e.preventDefault(); show(AT + d); } });
  }
  return { load, of, render, wire };
})();
