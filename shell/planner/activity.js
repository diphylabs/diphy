// SPDX-License-Identifier: AGPL-3.0-or-later
// The Planner's activity, under the timeline: each time a task was on, the latest first, with
// what it captured to play and look at there (GET /api/labs/activity). It shows every task's, or
// the one selected, and only what the page's filters leave. A click on one opens its details in a bar at the side, and leaves the rest of
// the page as it is. Uses the page's helpers, and the Schedule's words and times.
'use strict';
const Activity = (() => {
  const STEP = 12, FEW = { sound: 3, picture: 8 }; // how many are asked for at once; files shown before "Show all"
  const URLS = /^\/tools\/(receiver|observatory)\/api\/recordings\/[\w.-]+$/;
  let LIST = [], MORE = false, LIMIT = STEP, FOR = null, LOADED = false, FAILED = '', seq = 0, READ = ''; // READ: what LIST was asked for with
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
      const wav = Heard.iqAudio(f.url, Heard.mode(f.name || '', { modulation: f.modulation }, f.freq_hz));
      return [{ kind: wav ? 'sound' : 'file', url: wav || f.url, save: f.url, file: f.file, saveAs: 'SigMF', name: `${at}, ${fmtF(f.freq_hz)}`,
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
    const [cls, dot, words] = a.run ? Schedule.stateOf(a) : ['done', '', ''], made = a.run ? Schedule.made(a) : plural(a.total, 'IQ recording', 'IQ recordings');
    const lost = a.files.some(f => f.kind === 'pass' && PASSES.get(f.pass) === null);
    const hidden = all ? 0 : Math.max(0, sounds.length - FEW.sound) + Math.max(0, pics.length - FEW.picture);
    const some = (xs, n) => (all ? xs : xs.slice(0, n)), link = a.run && a.run.decodes ? Schedule.logbook(a.booking) : '';
    const say = [cls === 'done' && words === 'Done' ? '' : words, made || (cls === 'done' ? 'nothing captured' : '')].filter(Boolean).join(' · ');
    const foot = [hidden ? `<button type="button" class="act" data-every>Show all ${fs.length.toLocaleString()} files</button>` : '',
      !hidden && a.total > a.files.length ? `<span class="hint">The latest ${a.files.length} of ${a.total.toLocaleString()}. The others are in the Logbook.</span>` : '', link].join('');
    return `<div class="ac-h">${Schedule.icon(a.tool, 17)}<button type="button" class="nm" data-open title="Show the details">${esc(a.name)}</button>
        <span class="st${cls === 'bad' ? ' bad' : ''}">${dot ? `<span class="sdot ${dot === 'wait' ? 'starting' : dot === 'rec' ? 'recording' : 'on'}"></span>` : ''}${esc(cap(say))}</span>
        <span class="wh"><time datetime="${esc(a.start)}">${esc(Schedule.range(+new Date(a.start), +new Date(a.end)))}</time>${a.radio ? ` · ${esc(Schedule.radioName(a.radio))}` : ''}</span></div>
      ${pics.length ? `<ul class="pics">${some(pics, FEW.picture).map(pictureHTML).join('')}</ul>` : ''}${sounds.length ? `<ul class="snds">${some(sounds, FEW.sound).map(soundHTML).join('')}</ul>` : ''}
      ${gone(a) ? '<p class="hint">Its files are no longer kept: the oldest go first when there is no more room.</p>' : ''}${lost ? '<p class="hint">Its pictures are in <a href="/tools/satellites/">Satellites</a>, which does not answer now.</p>' : ''}
      ${foot ? `<div class="ac-more">${foot}</div>` : ''}`;
  }
  // ---------------------------------------------------------------- its details, in a bar at the side
  let SHOWS = null; // the one in the bar, as it was read last
  const gone = a => a.files.length && !files(a).length && !a.files.some(f => f.kind === 'pass');
  function barHTML(a) {
    const fs = files(a), sounds = fs.filter(f => f.kind !== 'picture'), pics = fs.filter(f => f.kind === 'picture'), w = a.watch && WATCHES.find(x => x.id === a.watch), lb = w && logbookHref(w.query);
    const [cls, dot, words] = a.run ? Schedule.stateOf(a) : ['done', '', ''], made = a.run ? Schedule.made(a) : plural(a.total, 'IQ recording', 'IQ recordings');
    const rows = [...Schedule.facts(a), w && ['Looks for', esc(cap(describe(w.query)))], ['Captured', esc(cap(made || (cls === 'on' ? 'nothing yet' : 'nothing')))]].filter(Boolean);
    const i = LIST.findIndex(x => keyOf(x) === keyOf(a)), step = (d, l, key) => `<button type="button" data-step="${d}" aria-label="${l} (${key})" title="${l} (${key})"${LIST[i + d] && i >= 0 ? '' : ' disabled'}>${d < 0 ? '‹' : '›'}</button>`;
    return `<div class="ab-nav">${step(-1, 'The one after it in time', 'K')}${step(1, 'The one before it in time', 'J')}<span>${i < 0 ? '' : `${i + 1} of ${LIST.length}${MORE ? '+' : ''}`}</span><button type="button" class="x" data-shut aria-label="Close the details" title="Close (Esc)">${X}</button></div>
      <h2 id="ab-h">${esc(a.name)}</h2><div class="st${cls === 'bad' ? ' bad' : ''}">${dot ? `<span class="sdot ${dot === 'wait' ? 'starting' : dot === 'rec' ? 'recording' : 'on'}"></span>` : Schedule.icon(a.tool, 15)}<span>${esc([TOOL_NAME[a.tool] || a.tool, words].filter(Boolean).join(' · '))}</span></div>
      <div class="bk-acts"><button type="button" data-task title="Its settings, its other times and its alerts">Show the task</button>${a.booking ? Schedule.logbook(a.booking) : lb ? `<a class="act" href="${esc(lb)}">In the Logbook</a>` : ''}</div>
      <h3>Facts</h3><dl>${rows.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join('')}</dl>
      ${pics.length ? `<h3>${pics.length > 1 ? 'Pictures' : 'Picture'}</h3><ul class="pics">${pics.map(pictureHTML).join('')}</ul>` : ''}${sounds.length ? `<h3>${sounds.length > 1 ? 'Recordings' : 'Recording'}</h3><ul class="snds">${sounds.map(soundHTML).join('')}</ul>` : ''}
      ${gone(a) ? '<p class="hint">Its files are no longer kept: the oldest go first when there is no more room.</p>' : ''}${a.total > a.files.length ? `<p class="hint">The latest ${a.files.length} of ${a.total.toLocaleString()} files. The others are in the Logbook.</p>` : ''}`;
  }
  const plays = el => [...el.querySelectorAll('audio')].some(x => !x.error && (!x.paused || x === document.activeElement));
  function renderBar() {
    const bar = $('ac-bar'), box = $('ac-side'), k = SHOWS && keyOf(SHOWS);
    for (const li of document.querySelectorAll('#activity > .ac')) li.classList.toggle('sel', li.dataset.key === k);
    bar.hidden = !k;
    if (!k) { box.innerHTML = box.html = box.dataset.key = ''; return; } // what plays there stops with it
    SHOWS = LIST.find(a => keyOf(a) === k) || SHOWS;
    const html = barHTML(SHOWS);
    if (box.dataset.key === k && (box.html === html || plays(box))) return;
    const focus = box.contains(document.activeElement) && box.dataset.key === k ? ['[data-shut]', '[data-task]', '[data-step="-1"]', '[data-step="1"]'].find(x => document.activeElement.matches(x)) : '';
    if (box.dataset.key !== k) box.scrollTop = 0;
    box.dataset.key = k; box.innerHTML = box.html = html;
    if (focus) (box.querySelector(focus + ':enabled') || box).focus({ preventScroll: true });
  }
  function details(a) { SHOWS = a; fit(); renderBar(); $('ac-side').focus({ preventScroll: true }); }
  const fit = () => $('ac-bar').style.setProperty('--top', document.querySelector('header').offsetHeight + 'px'); // from under the page's header
  function move(d) { // to the next in the list, which comes into view
    const i = SHOWS ? LIST.findIndex(a => keyOf(a) === keyOf(SHOWS)) : -1, a = i >= 0 && LIST[i + d]; if (!a) return;
    const by = document.activeElement?.closest?.('#ac-side [data-step]')?.dataset.step;
    details(a); if (by) $('ac-side').querySelector(`[data-step="${by}"]:enabled`)?.focus({ preventScroll: true });
    document.querySelector('#activity > .sel')?.scrollIntoView({ block: 'nearest' });
  }
  function close(back) {
    if (!SHOWS) return;
    const k = keyOf(SHOWS); SHOWS = null; renderBar();
    if (back) [...document.querySelectorAll('#activity > .ac')].find(li => li.dataset.key === k)?.querySelector('.nm').focus({ preventScroll: true });
  }
  // It lies over the tasks, or is as wide as someone made it: like the Logbook's entry.
  const WIDE = 380, KEY = 'diphy.planner.barwidth';
  function width(w, keep = true) {
    w = Math.round(Math.min(Math.max(w, 320), Math.max(320, innerWidth * .8)));
    document.body.style.setProperty('--bar', w + 'px'); $('ac-size').setAttribute('aria-valuenow', String(w));
    if (keep) try { localStorage.setItem(KEY, w); } catch { /* not remembered */ }
  }
  function wireBar() {
    const grip = $('ac-size'), now = () => $('ac-side').getBoundingClientRect().width;
    let was = 0; try { was = +localStorage.getItem(KEY); } catch { /* the usual width */ }
    width(was || WIDE, false);
    grip.addEventListener('pointerdown', e => {
      if (e.button) return;
      e.preventDefault(); grip.setPointerCapture(e.pointerId); grip.classList.add('dragging');
      const right = $('ac-side').getBoundingClientRect().right, move = ev => width(right - ev.clientX, false);
      grip.addEventListener('pointermove', move);
      const end = () => { grip.removeEventListener('pointermove', move); grip.classList.remove('dragging'); width(now()); };
      grip.addEventListener('lostpointercapture', end, { once: true });
    });
    grip.addEventListener('dblclick', () => width(WIDE));
    grip.addEventListener('keydown', e => { const w = { ArrowLeft: now() + 24, ArrowRight: now() - 24, Home: WIDE }[e.key]; if (w) { e.preventDefault(); width(w); } });
    addEventListener('resize', () => { if (SHOWS) fit(); });
    document.addEventListener('keydown', e => { // as in the Logbook
      const d = { j: 1, k: -1 }[e.key]; if (!d || !SHOWS || e.ctrlKey || e.metaKey || e.altKey || e.defaultPrevented || e.target.closest?.('input, select, textarea, [contenteditable]') || document.querySelector('dialog[open], .radios-sheet:not([hidden])')) return;
      e.preventDefault(); move(d);
    });
    // Before the Schedule's own Escape, which closes what is selected.
    document.addEventListener('keydown', e => { if (e.key !== 'Escape' || !SHOWS || e.defaultPrevented || document.querySelector('dialog[open], .radios-sheet:not([hidden]), body.dragging')) return; e.preventDefault(); close(true); });
  }

  const nothing = () => {
    const w = FOR?.watch && WATCHES.find(x => x.id === FOR.watch);
    if (FAILED) return `Could not read the activity: ${esc(FAILED)}`;
    if (!LOADED) return 'Reading the activity…';
    if (Object.keys(only()).length) return noMatch('Nothing matches.');
    if (w && !w.record) return 'This task alerts and captures no files. What it saw is under Alerts.';
    if (w) return 'No recordings yet. The Observatory makes one when something this task looks for comes on the air.';
    return FOR ? 'It has not been on yet. What it captures appears here.' : 'What your tasks capture appears here, to play and look at: recordings, pictures and files.';
  };
  // Puts the list on the page, touching only what changed: a recording that plays goes on.
  function render() {
    const ol = $('activity'); if (!ol) return;
    renderTools();
    const want = LIST.map(a => [keyOf(a), itemHTML(a)]), have = new Map([...ol.children].filter(li => li.dataset.key).map(li => [li.dataset.key, li]));
    if (!want.length) { const t = nothing(); if (ol.dataset.none !== t) { ol.dataset.none = t; ol.innerHTML = `<li class="empty">${t}</li>`; } }
    else {
      delete ol.dataset.none;
      const lis = want.map(([k, html]) => {
        const li = have.get(k) || Object.assign(document.createElement('li'), { className: 'ac' });
        if (li.html !== html && !plays(li)) { li.dataset.key = k; li.innerHTML = li.html = html; }
        return li;
      });
      for (const li of [...ol.children]) if (!lis.includes(li)) li.remove();
      lis.forEach((li, i) => { if (ol.children[i] !== li) ol.insertBefore(li, ol.children[i] || null); });
    }
    $('ac-earlier').hidden = !MORE;
    renderBar();
  }

  // ---------------------------------------------------------------- reading
  async function load() {
    if (!$('activity')) return; // the form of a task has its place
    const my = ++seq, q = new URLSearchParams({ ...(FOR?.booking ? { booking: FOR.booking } : FOR ? { watch: FOR.watch } : {}), ...only() }).toString();
    try {
      const j = await getJSON(`/api/labs/activity?limit=${LIMIT}${q && '&' + q}`);
      if (my !== seq) return;
      LIST = j.activity; MORE = j.more && LIMIT < 200; LOADED = true; FAILED = ''; READ = q;
    } catch (err) { if (my !== seq) return; if (q !== READ) { LIST = []; MORE = false; } if (!LIST.length) FAILED = err.message; }
    render(); readPasses();
  }
  // Which task's is shown: { booking } or { watch }, or null for every task's.
  function of(sel) { FOR = sel && (sel.booking || sel.watch) ? sel : null; LIST = []; LIMIT = STEP; LOADED = false; FAILED = ''; load(); }

  // The page's filters changed: what was there stays until the answer comes.
  function filter() { LIMIT = STEP; load(); }

  // ---------------------------------------------------------------- a picture, large
  let SHOWN = [], AT = 0;
  function show(i) {
    AT = (i + SHOWN.length) % SHOWN.length;
    const f = SHOWN[AT], one = SHOWN.length < 2;
    $('pic-img').src = f.url; $('pic-img').alt = f.name; $('pic-name').textContent = f.name;
    $('pic-n').textContent = one ? '' : `${AT + 1} of ${SHOWN.length}`; $('pic-prev').hidden = $('pic-next').hidden = one;
    $('pic-save').href = f.save; $('pic-save').download = f.file;
  }
  const entryOf = el => { const k = el.closest('#activity > .ac, #ac-side')?.dataset.key; return k && (LIST.find(a => keyOf(a) === k) || SHOWS && keyOf(SHOWS) === k && SHOWS); };
  function click(e) {
    if (e.target.closest('#ac-earlier')) { LIMIT = Math.min(200, LIMIT + STEP); load(); return; }
    const a = entryOf(e.target); if (!a) return;
    if (e.target.closest('[data-shut]')) return close(true);
    const by = e.target.closest('[data-step]'); if (by) return move(+by.dataset.step);
    if (e.target.closest('[data-task]')) { if (a.booking) Schedule.openAt({ booking: a.booking, start: a.start }); else Schedule.select({ watch: a.watch }); return; }
    if (e.target.closest('[data-every]')) { OPEN.add(keyOf(a)); const li = e.target.closest('li.ac'); render(); li.querySelector('.nm')?.focus({ preventScroll: true }); return; }
    const p = e.target.closest('[data-pic]');
    if (p) { SHOWN = files(a).filter(f => f.kind === 'picture'); show(Math.max(0, SHOWN.findIndex(f => f.url === p.dataset.pic))); $('pic-dlg').showModal(); return; }
    // Anywhere else on one, but not where text was just selected.
    if (e.target.closest('#activity') && (e.target.closest('[data-open]') || !e.target.closest('a, button, audio') && !String(getSelection()))) details(a);
  }
  function wire() {
    const dlg = $('pic-dlg'), both = [$('pane'), $('ac-side')], on = (type, f, down) => both.forEach(x => x.addEventListener(type, f, down));
    wireBar();
    on('click', click);
    // One recording at a time. These events do not bubble, so they are taken on the way down.
    on('play', e => { for (const x of both.flatMap(b => [...b.querySelectorAll('audio')])) if (x !== e.target) x.pause(); }, true);
    // A file that is gone is no longer offered: the tools delete the oldest when there is no more room.
    on('error', async e => {
      const el = e.target, a = el.closest && entryOf(el), src = el.getAttribute?.('src'); if (!a || !src) return;
      const f = files(a).find(x => x.url === src || x.thumb === src); if (!f) return;
      const r = await fetch(f.url, { method: 'GET', headers: { Range: 'bytes=0-0' } }).catch(() => null);
      if (r?.status === 404) { GONE.add(f.url); render(); }
    }, true);
    dlg.addEventListener('click', e => { if (e.target === dlg || e.target.closest('[data-close]')) dlg.close(); if (e.target.closest('#pic-prev')) show(AT - 1); if (e.target.closest('#pic-next')) show(AT + 1); });
    dlg.addEventListener('keydown', e => { const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key]; if (d && SHOWN.length > 1) { e.preventDefault(); show(AT + d); } });
  }
  return { load, of, filter, render, wire, close };
})();
