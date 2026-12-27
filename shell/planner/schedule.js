// SPDX-License-Identifier: AGPL-3.0-or-later
// The Planner's timeline, one row per radio (the tasks at set times on it, and what it does the
// rest of the time), and beside it the list of every task, one task's details, or the form.
// A task at set times is a booking in Labs, which picks the radio and lends it
// (internal/core/labs/bookings.go); one that looks all the time takes no radio (watch.go), and
// its form is the page's. Uses the page's $, esc, getJSON, WATCHES and how it words a task.
'use strict';
const Schedule = (() => {
  const MIN = 6e4, HOUR = 36e5, DAY = 864e5;
  const SPANS = [[6, '6 h'], [24, '24 h'], [168, '7 days']], SNAP = { 6: 5 * MIN, 24: 15 * MIN, 168: 30 * MIN };
  const keep = (k, v) => { try { if (v === undefined) return localStorage.getItem('diphy.bookings.' + k); localStorage.setItem('diphy.bookings.' + k, v); } catch { return null; } };
  let SPAN = SPANS.some(([h]) => String(h) === keep('span')) ? +keep('span') : 24, FROM = null; // FROM null: it follows the clock
  let ZONE = keep('zone') === 'UTC' ? 'UTC' : ''; // '' is this browser's
  let TOOLS = [], RADIOS = [], ANTENNAS = [], BOOKINGS = [], SLOTS = [], PLANNED = [], LOADED = false, FAILED = '';
  let SEL = null;  // what is shown: a time of a booking { booking, start }, or a task that looks all the time { watch }
  let ASK = false, MORE = false, FIND = ''; // asked before deleting; all of what comes is listed; the list's search
  let F = null, PLAN = null; // the form, and what Labs says it would do
  let DRAG = null;

  // ---------------------------------------------------------------- words and times
  const tz = () => (ZONE === 'UTC' ? { timeZone: 'UTC' } : {});
  const myZone = () => (ZONE === 'UTC' ? 'UTC' : Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC');
  // One formatter for each kind of date and zone: making one takes far longer than using it.
  const FMT = new Map();
  const fmt = (kind, t, locale, o) => { const k = kind + ZONE; if (!FMT.has(k)) FMT.set(k, new Intl.DateTimeFormat(locale, { ...tz(), ...o })); return FMT.get(k).format(new Date(t)); };
  const hm = t => fmt('hm', t, [], { hour: '2-digit', minute: '2-digit' });
  const dayKey = t => fmt('key', t, 'en-CA', {});
  const shortDay = t => fmt('short', t, [], { weekday: 'short', day: 'numeric', month: 'short' });
  function dayName(t, long) {
    const k = dayKey(t), now = Date.now();
    if (k === dayKey(now)) return 'Today';
    if (k === dayKey(now + DAY)) return 'Tomorrow';
    if (k === dayKey(now - DAY)) return 'Yesterday';
    return long ? fmt('long', t, [], { weekday: 'long', day: 'numeric', month: 'long' }) : shortDay(t);
  }
  const range = (a, b) => `${dayName(a)} ${hm(a)} – ${dayKey(a) === dayKey(b - 1) ? '' : dayName(b) + ' '}${hm(b)}${ZONE === 'UTC' ? ' UTC' : ''}`;
  const moment = t => `${dayName(t)} ${hm(t)}${ZONE === 'UTC' ? ' UTC' : ''}`.replace(/^(Today|Tomorrow|Yesterday)/, x => x.toLowerCase());
  const length = m => (m === 90 ? '1½ h' : m < 60 ? `${m} min` : m % 60 ? `${Math.floor(m / 60)} h ${m % 60} min` : `${m / 60} h`);
  const stamp = t => { const d = new Date(t); return new Date(+d - (ZONE === 'UTC' ? 0 : d.getTimezoneOffset() * MIN)).toISOString().slice(0, 16); };
  const unstamp = v => +new Date(v + (ZONE === 'UTC' ? 'Z' : ''));
  const inMHz = hz => +(hz / 1e6).toFixed(5), mhz = hz => inMHz(hz) + ' MHz';
  // The form's fields for what the Receiver tunes to, with the passband it was given in; and for a band.
  const tuned = (hz, mode, decoder, low = 0, high = 0, pick = 0) => { const as = decoder || mode; return { tool: 'receiver', freq: hz ? String(inMHz(hz)) : '', as, from: as ? { as, mode, low, high, pick } : null }; };
  const banded = rs => ({ tool: 'observatory', settings: { ranges: rs.map(([lo, hi]) => `${inMHz(lo)}M-${inMHz(hi)}M`).join(',') } });
  // How often a task repeats: daily, weekly, or every so many minutes or hours (90m, 6h).
  const everyMins = r => { const m = /^(\d+)([mh])$/.exec(r || ''); return m ? m[1] * (m[2] === 'h' ? 60 : 1) : 0; };
  const stepOf = r => ({ daily: DAY, weekly: 7 * DAY }[r] || everyMins(r) * MIN);
  const repeats = r => { const n = everyMins(r); return { daily: 'every day', weekly: 'every week' }[r] || (n === 60 ? 'every hour' : n % 60 ? `every ${n} min` : n ? `every ${n / 60} hours` : ''); };
  const toolOf = id => TOOLS.find(t => t.id === id), toolName = id => toolOf(id)?.name || id, takesRadio = id => !!toolOf(id) && !toolOf(id).radioless;
  const radioOf = n => RADIOS.find(d => d.name === n), radioName = n => radioOf(n)?.label || Diphy.radioName(n);
  const antennaOf = d => ANTENNAS.find(a => a.id === d?.antenna)?.name || '';
  const icon = (id, size = 16) => Diphy.iconSVG(toolOf(id)?.icon, size);
  const defaultOf = (f, kind) => f?.defaults?.[kind] ?? f?.defaults?.['*'] ?? '';
  const fieldsOf = id => toolOf(id)?.radio_settings || [];

  // What the Receiver can be booked for: a mode to record, or a decoder with the mode it listens in.
  // off: a decoder that reads one place in the passband, or a timetable that gives the middle of the
  // signal: how far below it the dial is.
  const AS = {
    wfm: ['FM radio station', 'wfm'], nfm: ['FM voice (two-way radio)', 'nfm'], am: ['AM', 'am'], usb: ['USB', 'usb'], lsb: ['LSB', 'lsb'],
    cw: ['Morse, to listen to', 'cw', 800, 'In CW you hear what is 0.8 kHz above the dial: tune that much below the station.'],
    fax: ['Weather fax pictures', 'usb', 1900, 'Weather fax timetables give the middle of the signal: the dial is 1.9 kHz lower.'],
    sstv: ['SSTV pictures', 'usb'], navtex: ['NAVTEX (ship warnings)', 'usb', 1500, 'NAVTEX is on 518 and 490 kHz: the dial is 1.5 kHz lower.'],
    sitorb: ['SITOR-B', 'usb', 1500, 'Timetables give the middle of the signal: the dial is 1.5 kHz lower.'],
    dsc: ['DSC (ship calls)', 'usb', 1500, 'DSC channels give the middle of the signal: the dial is 1.5 kHz lower.'],
    cwdecoder: ['Morse, as text', 'usb', 1500, 'The Morse decoder listens 1.5 kHz above the dial: tune that much below the station.'],
    rtty170: ['RTTY, 170 Hz shift', 'usb', 1500, 'Timetables give the middle of the signal: the dial is 1.5 kHz lower.'],
    rtty450: ['RTTY, 450 Hz shift', 'usb', 1500, 'Timetables give the middle of the signal: the dial is 1.5 kHz lower.'],
    packet: ['APRS and packet', 'nfm'], page: ['Pagers', 'nfm'], ft8: ['FT8', 'usb'], ft4: ['FT4', 'usb'], wspr: ['WSPR', 'usb'], js8: ['JS8', 'usb'],
    selcall: ['Selective calls', 'nfm'], eas: ['Emergency alerts (EAS)', 'nfm'],
  };
  const LISTEN = ['wfm', 'nfm', 'am', 'usb', 'lsb', 'cw'];
  const asName = b => (AS[b.decoder || b.mode]?.[0] || b.decoder || b.mode || '');
  const BANDS = [['FM radio', '88-108'], ['Airband', '118-137'], ['2 m', '144-146'], ['Marine', '156-162.5'], ['70 cm', '430-440'], ['433', '433.05-434.79']];
  // What each tool is booked for, in the form.
  const JOB = { receiver: ['Record or decode', 'one frequency'], observatory: ['Watch a band', 'every signal in it'], satellites: ['Satellite pass', 'its pictures'],
    aircraft: ['Aircraft', 'positions, 1090 MHz'], vessels: ['Vessels', 'positions, AIS'], sensors: ['Sensors', '433, 868 MHz'], drones: ['Drones', 'Remote ID'],
    wildlife: ['Animal tags', 'Motus, collars'], science: ['Science', 'meteors, hydrogen'] };
  const ORDER = ['receiver', 'observatory', 'satellites', 'vessels', 'aircraft', 'sensors', 'drones', 'wildlife', 'science'];

  // "88-108, 144-146" in MHz to the tool's 88M-108M,144M-146M, and back. What is written with units stays as it is.
  const toRanges = s => (/[a-z:]/i.test(s) ? s.trim() : s.split(',').map(p => p.trim().split(/\s*[-–]\s*/).map(x => `${x.trim().replace(',', '.')}M`).join('-')).filter(p => p !== 'M').join(','));
  const fromRanges = s => (/^[\d.]+M-[\d.]+M(,\s*[\d.]+M-[\d.]+M)*$/.test(s || '') ? s.replace(/M/g, '').replace(/,\s*/g, ', ') : s || '');
  const nice = s => s.replace(/\s*-\s*/g, ' – ');
  function what(b) { // what a booking does, short
    if (b.tool === 'receiver') return `${mhz(b.freq_hz)}, ${asName(b)}`;
    if (b.tool === 'observatory') { const r = fromRanges(b.settings?.ranges); return /[a-z]/i.test(r) ? r : `${nice(r)} MHz`; }
    if (b.lo_hz) return b.hi_hz > b.lo_hz + 3e6 ? `${mhz(b.lo_hz)} – ${mhz(b.hi_hz)}` : mhz((b.lo_hz + b.hi_hz) / 2);
    return '';
  }

  // ---------------------------------------------------------------- how a slot stands
  const bookingOf = id => BOOKINGS.find(b => b.id === id);
  const at = t => +new Date(t);
  function stateOf(s) { // [class, dot, words]
    const r = s.run, now = Date.now();
    if (s.paused) return ['pause', 'paused', 'Paused'];
    if (!r) return ['next', '', ''];
    const wait = r.note ? `Waiting: ${r.note}` : 'Getting the radio…';
    if (r.state === 'recording') return ['on', 'rec', 'Recording now'];
    if (r.state === 'listening') return ['on', 'on', s.tool === 'receiver' && now >= at(s.start) ? 'Listening now' : now < at(s.start) ? 'Ready to start' : 'On now'];
    if (r.state === 'waiting') return at(r.end) > now ? ['on', 'wait', wait] : ['on', 'wait', 'Finishing…'];
    if (r.state === 'done') return ['done', '', r.note === 'stopped by hand' ? 'Stopped by hand' : 'Done'];
    if (r.state === 'skipped') return ['skip', '', 'Skipped'];
    if (r.state === 'yielded') return ['skip', '', cap(r.note || 'gave way')];
    return ['bad', '', `${r.state === 'missed' ? 'Missed' : 'Failed'}${r.note ? ': ' + r.note : ''}`];
  }
  function made(s) { // what came of it, in words
    const r = s.run, n = (k, one, many) => (k ? plural(k, one, many) : '');
    if (!r) return '';
    const parts = s.tool === 'receiver' ? [n(r.recordings, 'recording', 'recordings'), n(r.pictures, 'picture', 'pictures'), n(r.decodes, 'decode', 'decodes')]
      : s.tool === 'satellites' ? [n(r.pictures, 'pass with pictures', 'passes with pictures')] : [r.decodes ? `heard ${r.decodes.toLocaleString()}` : ''];
    return parts.filter(Boolean).join(', ');
  }
  // Two tasks on one radio at the same time: one goes first, and the other gives way to it (gives, from Labs).
  const names = xs => { const n = [...new Set(xs.map(x => `“${x.name}”`))]; return n.length > 3 ? `${n.slice(0, 2).join(', ')} and ${n.length - 2} more` : n.join(', ').replace(/, (?=“[^“]*$)/, ' and '); };
  const meets = (x, g) => at(x.start) < at(g.end) && at(x.end) > at(g.start);
  const gaveHTML = gs => gs.slice(0, 4).map(g => `to “${esc(g.name)}”<small>${esc(range(at(g.start), at(g.end)))}</small>`).join('') + (gs.length > 4 ? `<small>and ${gs.length - 4} more times</small>` : '');
  // What to say of a task that is on again, over what its radio was given to meanwhile.
  const turns = j => { const [f, g] = [true, false].map(v => (j.overlaps || []).filter(o => !!o.first === v)); return (f.length ? `. It goes first over ${names(f)}` : '') + (g.length ? `. It gives way to ${names(g)}` : ''); };

  // ---------------------------------------------------------------- reading
  const ask = async (method, path, body) => {
    const r = await fetch('/api/labs/bookings' + path, { method, headers: { 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) });
    return [r.ok, r.status === 204 ? {} : await r.json().catch(() => ({ error: r.statusText })), r.status];
  };
  const midnight = t => { const d = new Date(t); return ZONE === 'UTC' ? d.setUTCHours(0, 0, 0, 0) : d.setHours(0, 0, 0, 0); };
  const from = () => FROM ?? (SPAN > 24 ? midnight(Date.now()) : Math.floor((Date.now() - SPAN * HOUR / 12) / HOUR) * HOUR);
  const to = () => from() + SPAN * HOUR;
  let seq = 0;
  async function load() {
    const my = ++seq;
    // From now even when a later day is shown: what a radio does then depends on what comes before.
    const a = Math.min(from() - SPAN * HOUR / 2, Date.now()), b = Math.min(Math.max(to(), Date.now() + 7 * DAY) + SPAN * HOUR / 2, a + 31 * DAY);
    try {
      const [bk, dev, tl, an] = await Promise.all([getJSON(`/api/labs/bookings?from=${new Date(a).toISOString()}&to=${new Date(b).toISOString()}`),
        getJSON('/api/labs/devices'), getJSON('/api/labs/tools'), ANTENNAS.length ? { antennas: ANTENNAS } : getJSON('/api/labs/antennas')]);
      if (my !== seq) return;
      TOOLS = tl.tools; ANTENNAS = an.antennas; BOOKINGS = bk.bookings;
      RADIOS = dev.devices.filter(d => d.host_id).sort((x, y) => (x.label || x.name).localeCompare(y.label || y.name));
      SLOTS = bk.slots.map(s => ({ ...s, tool: bookingOf(s.booking)?.tool })).filter(s => s.tool);
      LOADED = true; FAILED = '';
    } catch (err) { if (my !== seq) return; FAILED = err.message; }
    if (DRAG) return;
    render();
  }
  // The passes the Satellites tool records by itself, on the radio it has.
  async function loadPlanned() {
    if (!RADIOS.some(d => d.assigned_to === 'satellites')) { PLANNED = []; return; }
    try { PLANNED = ((await getJSON('/tools/satellites/api/plan?hours=36')).items || []).filter(p => p.radio && /^record/.test(p.state)); } catch { PLANNED = []; }
    if (!DRAG) renderLanes();
  }

  // ---------------------------------------------------------------- the page
  function shell() {
    $('tl').innerHTML = `<div class="tl-bar"><h2 id="tl-title"></h2>
        <div class="nav" role="group" aria-label="Move in time"><button type="button" data-go="-1" aria-label="Earlier">‹</button><button type="button" data-go="0">Now</button><button type="button" data-go="1" aria-label="Later">›</button></div>
        <div class="seg span" role="group" aria-label="How much to show">${SPANS.map(([h, l]) => `<button type="button" data-span="${h}">${l}</button>`).join('')}</div>
        <div class="seg" role="group" aria-label="Clock"><button type="button" data-zone="">My time</button><button type="button" data-zone="UTC">UTC</button></div>
        <span class="sp"></span><button type="button" class="primary" id="bk-new">New task</button></div>
      <div class="tl-body" id="tl-body"></div>
      <div class="tl-foot" id="tl-foot"></div>`;
  }
  function render() { renderBar(); renderLanes(); renderSide(); renderStat(); Activity.render(); }
  function renderBar() {
    const a = from(), b = to(), d = shortDay;
    $('tl-title').textContent = SPAN > 24 || dayKey(a) !== dayKey(b - 1) ? `${d(a)} – ${d(b - 1)}` : dayName(a, true);
    for (const x of document.querySelectorAll('[data-span]')) x.setAttribute('aria-pressed', String(+x.dataset.span === SPAN));
    for (const x of document.querySelectorAll('[data-zone]')) x.setAttribute('aria-pressed', String(x.dataset.zone === ZONE));
    document.querySelector('[data-go="0"]').setAttribute('aria-pressed', String(FROM === null));
  }
  // The hours of the axis, on the clock shown: [time, label, a new day?].
  function hours() {
    const out = [], a = from(), b = to(), w = $('tl-body').clientWidth - 196;
    const step = SPAN === 6 ? 1 : SPAN === 24 ? (w < 620 ? 4 : 2) : 24;
    for (let t = Math.ceil(a / (15 * MIN)) * 15 * MIN; t < b; t += 15 * MIN) { // quarter hours: some clocks are 30 or 45 minutes off
      const d = new Date(t), [h, m] = ZONE === 'UTC' ? [d.getUTCHours(), d.getUTCMinutes()] : [d.getHours(), d.getMinutes()];
      if (m) continue;
      if (h === 0) out.push([t, fmt('tick', t, [], { weekday: 'short', day: 'numeric' }), true]);
      else if (h % step === 0) out.push([t, hm(t), false]);
      else if (SPAN > 24 && h === 12) out.push([t, '', false]);
    }
    return out;
  }
  const pct = t => (t - from()) / (SPAN * HOUR) * 100;
  // What a radio does between its bookings, from now on: its own tool's, until a booking hands it to another.
  function restOf(d, slots) {
    const out = [];
    let t = Date.now(), tool = d.assigned_to, set = 0; // set: the end of the one that said where it goes
    for (const s of slots) {
      const st = stateOf(s)[0];
      if (st === 'skip' || at(s.end) <= t && st !== 'on') continue;
      if (at(s.start) > t) out.push([t, at(s.start), tool]);
      t = Math.max(t, at(s.end));
      const then = bookingOf(s.booking)?.then;
      if (then && at(s.end) >= set) { tool = then === 'free' ? '' : then; set = at(s.end); }
    }
    out.push([t, Infinity, tool]);
    return out;
  }
  const slotsOn = name => SLOTS.filter(s => s.radio === name).sort((a, b) => at(a.start) - at(b.start));
  const keyOf = s => `${s.booking}@${at(s.start)}`;

  // The times of a repeat that are too close together to draw one by one are one block, with a
  // mark for each: many, by the block's key. Only those in view: what is outside it stays as it is.
  const CLOSE = 56, SERIES = new Map();
  function pack(slots, px) {
    const out = [], a = from(), b = to();
    for (const s of slots) {
      const cls = stateOf(s)[0], was = out.at(-1), seen = at(s.end) > a && at(s.start) < b;
      if (was && seen && was.seen && was.booking === s.booking && was.cls === cls && ['next', 'done'].includes(cls) && px(at(s.start)) - px(at(was.last.start)) < CLOSE) {
        (was.many ||= [was.last]).push(s); was.last = s; was.end = s.end; was.over = Math.max(was.over || 0, s.over || 0);
      } else out.push({ ...s, cls, seen, last: s });
    }
    return out;
  }
  // The time of a block that is under the pointer: of a block for many, the nearest one.
  function slotUnder(e) {
    const el = e.target.closest?.('.blk'), many = el && SERIES.get(el.dataset.series);
    if (!many) return el?.dataset.slot && slotAt(el.dataset.slot);
    if (e.type === 'click' && e.detail === 0) return stateOf(many[0])[0] === 'done' ? many.at(-1) : many[0]; // by keyboard
    const t = timeAt(e.clientX), off = s => Math.abs((at(s.start) + at(s.end)) / 2 - t);
    return many.reduce((x, s) => (off(s) < off(x) ? s : x));
  }

  function renderLanes() {
    const body = $('tl-body'); if (!body || document.activeElement?.dataset?.else !== undefined && body.contains(document.activeElement)) return; // a menu open on a row stays open
    if (!RADIOS.length) {
      body.innerHTML = `<p class="nothing">${FAILED ? `Could not read the radios: ${esc(FAILED)}` : !LOADED ? 'Reading the radios…'
        : 'There is no radio here yet. Press <b>R</b> to open the radios menu and add a radio host: each of its radios gets a row here.'}</p>`;
      $('tl-foot').innerHTML = ''; return;
    }
    const focus = document.activeElement?.closest?.('#tl-body [data-k]')?.dataset.k;
    const a = from(), b = to(), now = Date.now(), w = Math.max(200, body.clientWidth - 196), px = t => pct(t) / 100 * w, hs = hours(), seen = now > a && now < b;
    const aim = SEL?.watch && WATCHES.find(x => x.id === SEL.watch)?.hearing; // what hears the task selected stands out
    $('tl').classList.toggle('aim', !!aim);
    const grid = hs.map(([t, , day]) => `<span class="grid${day ? ' day' : ''}" style="left:${pct(t)}%"></span>`).join('');
    const shown = new Set(); SERIES.clear();
    const lanes = RADIOS.map(d => {
      const slots = pack(stacked(slotsOn(d.name)), px), draft = F && draftRadio() === d.name ? draftSlots() : [];
      const vis = slots.filter(s => at(s.end) > a && at(s.start) < b && !(F?.id && s.booking === F.id && !s.run));
      // Where the room beside a block ends: at the next one, or at the form's.
      const roomTo = i => Math.min(i + 1 < vis.length ? at(vis[i + 1].start) : b, ...draft.map(x => x[0]).filter(t => t >= at(vis[i].start)));
      const rest = restOf(d, slots).filter(([x, y]) => y > a && x < b).map(([x, y, tool]) => {
        const l = Math.max(x, a), r = Math.min(y, b), wide = px(r) - px(l);
        const passes = tool === 'satellites' ? PLANNED.filter(p => p.radio === d.name && at(p.aos) >= l && at(p.los) <= r).map(p => `<span class="pass-t" style="left:${pct(at(p.aos))}%;width:${(at(p.los) - at(p.aos)) / (SPAN * HOUR) * 100}%"></span>`).join('') : '';
        // A name beside a short block before it needs its room.
        const before = vis.findLastIndex(s => at(s.end) <= x + 1000), pad = before >= 0 && outside(vis[before], px, roomTo(before)) ? Math.max(0, px(at(vis[before].end)) - px(l) + 18 + bookingOf(vis[before].booking).name.length * 7) : 0;
        return `<div class="rest${tool ? '' : ' idle'}${aim && tool === d.assigned_to && aim.radios.includes(d.name) ? ' hears' : ''}" style="left:calc(${pct(l)}% + 2px);width:calc(${(r - l) / (SPAN * HOUR) * 100}% - 4px)${pad ? `;padding-left:${pad}px` : ''}">${wide - pad > 34 ? (tool ? icon(tool, 14) : '') : ''}${wide - pad > 96 ? esc(tool ? toolName(tool) : wide > 230 ? 'Nothing: free to use' : 'Free') : ''}</div>${passes}`;
      }).join('');
      const blocks = vis.map((s, i) => { shown.add(s.tool); return (s.many ? series : block)(s, px, roomTo(i), aim && aim.bookings.includes(s.booking)); }).join('')
        + (draft.length > 1 && px(draft[1][0]) - px(draft[0][0]) < CLOSE ? draftSeries(draft, px) : draft.map(([x, y]) => draftBlock(x, y, px)).join(''));
      const ant = antennaOf(d);
      return `<div class="lane${d.online ? '' : ' off'}"><div class="who"><b title="${esc(d.name)}">${esc(radioName(d.name))}</b>
          <span class="ant" title="${esc(ant)}">${d.online ? '' : 'Offline · '}${ant ? esc(ant) : `<button type="button" data-k="ant-${esc(d.name)}" data-tag="${esc(d.name)}" title="Labs picks a radio by its antenna">Which antenna?</button>`}</span>
          <label class="else"><span>Default</span><select data-k="else-${esc(d.name)}" data-else="${esc(d.name)}" title="What it does when no task has it">${elseOptions(d)}</select></label></div>
        <div class="track" data-radio="${esc(d.name)}">${seen ? `<span class="gone" style="width:${pct(now)}%"></span>` : ''}${grid}${rest}${blocks}${seen ? `<span class="now" style="left:${pct(now)}%"></span>` : ''}</div></div>`;
    }).join('');
    body.style.setProperty('--row', (RADIOS.length < 6 ? 82 : 74) + 'px');
    body.innerHTML = `<div class="axis" aria-hidden="true"><span></span><div class="ticks">${hs.map(([t, l, day]) => {
      const x = px(t); return l && (day ? x < w - 50 : x > 18 && x < w - 18 && !hs.some(h => h[2] && x > px(h[0]) && x < px(h[0]) + 74)) ? `<span class="${day ? 'day' : ''}" style="left:${pct(t)}%">${esc(l)}</span>` : `<i style="left:${pct(t)}%"></i>`;
    }).join('')}${seen ? `<b class="now" style="left:${pct(now)}%"></b>` : ''}</div></div>${lanes}`;
    if (focus) body.querySelector(`[data-k="${CSS.escape(focus)}"]`)?.focus({ preventScroll: true });
    const named = ['observatory', 'receiver', 'satellites'].filter(id => shown.has(id)), other = [...shown].some(id => !named.includes(id));
    $('tl-foot').innerHTML = named.map(id => `<span class="key"><i style="--t:var(--t-${id})"></i>${esc(toolName(id))}</span>`).join('')
      + (other ? '<span class="key"><i></i>Other tools</span>' : '') + (RADIOS.some(d => restOf(d, slotsOn(d.name)).some(r => !r[2])) ? '<span class="key"><i class="idle"></i>Doing nothing</span>' : '')
      + (PLANNED.length ? '<span class="key"><i class="pass"></i>Passes it records by itself</span>' : '') + '<span class="how">Drag across a row to schedule a task. Drag one to move it, or its edge to change its length.</span>';
  }
  // Those that others give way to, in view, are drawn over them: over is how many deep.
  function stacked(slots) {
    const a = from(), b = to(), of = new Map(), under = new Map(), deep = new Map();
    for (const s of slots) if (at(s.end) > a && at(s.start) < b) { if (!of.has(s.booking)) of.set(s.booking, []); of.get(s.booking).push(s); }
    for (const xs of of.values()) for (const s of xs) for (const g of s.gives || []) for (const x of of.get(g.booking) || []) if (meets(x, g)) { if (!under.has(x)) under.set(x, new Set()); under.get(x).add(s); }
    const depth = (x, n = 0) => { if (!under.has(x) || n > 8) return 0; if (!deep.has(x)) deep.set(x, 1 + Math.max(...[...under.get(x)].map(y => depth(y, n + 1)))); return deep.get(x); };
    return under.size ? slots.map(s => (under.has(s) ? { ...s, over: depth(s) } : s)) : slots;
  }
  const zOf = s => (s.over ? `;z-index:${1 + Math.min(s.over, 5)}` : '');
  const overClass = s => (s.over ? s.over > 1 ? ' over top' : ' over' : '');
  // The parts of a block, from a on, that it gives up.
  const cuts = (gives, a, px) => gives.map(g => { const l = px(at(g.start)) - px(a); return `<span class="cut" style="left:${l}px;width:${px(at(g.end)) - px(a) - l}px"></span>`; }).join('');
  // The widest part of a block that it keeps, from its left edge: where its name is.
  function kept(s, px) {
    const a = px(at(s.start)), z = px(at(s.end)), out = [0, 0];
    let x = a;
    for (const g of [...s.gives, { start: s.end, end: s.end }].sort((p, q) => at(p.start) - at(q.start))) { const l = px(at(g.start)); if (l - x > out[1] - out[0]) { out[0] = x - a; out[1] = l - a; } x = Math.max(x, px(at(g.end))); }
    return [out[0], out[1], z - a];
  }
  // Whether a block too short for its name has it beside it: when there is room before the next one.
  function outside(s, px, until) {
    if (s.many || s.over || s.gives) return false;
    if (at(s.end) <= Date.now()) until = Math.min(until, Date.now()); // what is over stays before the now line
    const z = px(at(s.end)), wide = z - px(at(s.start));
    return wide < 46 && px(until) - z > bookingOf(s.booking).name.length * 7 + 14;
  }
  // Where a block is. A short one is drawn wider than its time: one that is over keeps its end, so
  // that it does not reach over the now line, and the others keep their start.
  const place = (a, z) => `${z <= Date.now() ? `right:${100 - pct(z)}%` : `left:${pct(a)}%`};width:${(z - a) / (SPAN * HOUR) * 100}%`;
  const sizeOf = w => (w >= 74 ? '' : w >= 46 ? ' slim' : w >= 26 ? ' mid' : ' tiny');
  const elseOptions = d => [['', 'nothing'], ...TOOLS.filter(t => !t.radioless && (t.status === 'available' || t.id === d.assigned_to)).map(t => [t.id, t.name])]
    .map(([v, l]) => `<option value="${esc(v)}"${v === (d.assigned_to || '') ? ' selected' : ''}>${esc(l)}</option>`).join('');
  // Gives a radio to a tool for good: what it does whenever nothing is booked on it.
  async function give(name, tool, undo = true) {
    const was = radioOf(name)?.assigned_to || '';
    try {
      await send('PATCH', `/api/labs/radios/${encodeURIComponent(name)}`, { assigned_to: tool });
      toast(tool ? `${radioName(name)} is with ${toolName(tool)} whenever no task has it` : `${radioName(name)} does nothing when no task has it`, undo && ['Undo', () => give(name, was, false)]);
    } catch (err) { toast(`Could not change it: ${err.message}`, null, true); }
    await load(); loadPlanned();
  }
  const givesWord = s => (at(s.end) > Date.now() ? 'gives way to' : 'gave way to');
  function block(s, px, until, hears) {
    const b = bookingOf(s.booking), [cls, dot, words] = stateOf(s), a = at(s.start), z = at(s.end), wide = px(z) - px(a);
    const keeps = s.gives && kept(s, px), size = sizeOf(keeps ? keeps[1] - keeps[0] : wide);
    const out = outside(s, px, until);
    const sel = SEL && SEL.booking === s.booking && SEL.start === a;
    const k = keyOf(s), sub = cls === 'bad' ? words : cls === 'on' && a <= Date.now() ? words : size === ' slim' ? hm(a) : `${hm(a)} – ${hm(z)}`;
    return `<button type="button" class="blk ${cls}${size}${overClass(s)}${hears ? ' hears' : ''}" data-t="${esc(s.tool)}" data-k="${k}" data-slot="${k}" aria-pressed="${!!sel}" style="${place(a, z)}${zOf(s)}"
      aria-label="${esc(`${b.name}, ${toolName(s.tool)}, ${range(a, z)}, on ${radioName(s.radio)}${words ? ', ' + words : ''}${s.gives ? `, ${givesWord(s)} ${names(s.gives)}` : ''}`)}">
      ${s.gives ? cuts(s.gives, a, px) : ''}<span class="in"${keeps ? ` style="left:${keeps[0]}px;right:${keeps[2] - keeps[1]}px"` : ''}>${icon(s.tool, 16)}<span class="nm">${dot ? `<i class="live ${dot}"></i>` : cls === 'done' ? '✓ ' : ''}${esc(b.name)}</span><span class="tm">${esc(sub)}</span></span>${out ? `<span class="out">${esc(b.name)}</span>` : ''}
      <span class="ends l" data-end="l"></span><span class="ends r" data-end="r"></span></button>`;
  }
  // A block for many times: its name, how often, and below them a mark for each, when there is room for marks.
  function marks(times, px) {
    const [a, z] = times[0], pitch = px(times[1][0]) - px(a);
    return `<span class="marks${pitch < 5 ? ' solid' : ''}" style="--p:${pitch}px;--w:${Math.max(2, px(z) - px(a))}px"></span>`;
  }
  const seriesBox = (a, z, px) => `${place(a, z)};--in:${Math.max(0, -px(a))}px`; // the name of one that began earlier is in view
  function series(s, px, until, hears) {
    const b = bookingOf(s.booking), a = at(s.start), z = at(s.end), k = keyOf(s), often = b.repeat ? repeats(b.repeat) : '', n = s.many.length;
    const sel = SEL && SEL.booking === s.booking && s.many.find(x => at(x.start) === SEL.start);
    SERIES.set(k, s.many);
    return `<button type="button" class="blk many ${s.cls}${sizeOf(px(z) - px(a))}${overClass(s)}${hears ? ' hears' : ''}" data-t="${esc(s.tool)}" data-k="${k}" data-series="${k}" aria-pressed="${!!sel}" style="${seriesBox(a, z, px)}${zOf(s)}"
      aria-label="${esc(`${b.name}, ${toolName(s.tool)}, ${n} times, ${[often, range(a, z)].filter(Boolean).join(', ')}, on ${radioName(s.radio)}${s.cls === 'done' ? ', done' : ''}`)}">
      <span class="in">${icon(s.tool, 14)}<span class="nm">${s.cls === 'done' ? '✓ ' : ''}${esc(b.name)}</span><span class="tm">${esc(often)}</span></span>${marks(s.many.map(x => [at(x.start), at(x.end)]), px)}${cuts(s.many.flatMap(x => x.gives || []), a, px)}${
      sel ? `<span class="pick" style="left:${px(at(sel.start)) - px(a)}px;width:${Math.max(3, px(at(sel.end)) - px(at(sel.start)))}px"></span>` : ''}</button>`;
  }
  // The form's booking, drawn where it would be.
  const draftRadio = () => (F && F.tool && F.start && F.minutes > 0 ? F.radio || PLAN?.radio || '' : '');
  function draftSlots() {
    const out = [], step = stepOf(F.repeat), gone = step ? Math.max(0, Math.floor((from() - F.start - F.minutes * MIN) / step)) : 0; // those before the window
    if (step && step <= F.minutes * MIN) return [[F.start, F.start + F.minutes * MIN]]; // the form says that this cannot be
    for (let t = F.start + gone * step; t < to() && !(step && F.until > 0 && t >= F.until); t += step || Infinity) if (t + F.minutes * MIN > from()) out.push([t, t + F.minutes * MIN]);
    return out;
  }
  const sharedNow = () => (PLAN?.overlaps || []).filter(o => o.shared);
  function draftSeries(times, px) {
    const a = times[0][0], z = times.at(-1)[1];
    return `<div class="blk many draft${sizeOf(px(z) - px(a))}${sharedNow().length ? ' over' : ''}${PLAN?.problem && F.radio ? ' clash' : ''}" data-t="${esc(F.tool)}" style="${seriesBox(a, z, px)}"><span class="in">${icon(F.tool, 14)}<span class="nm">${esc(F.name || autoName())}</span><span class="tm">${esc(repeats(F.repeat))}</span></span>${marks(times, px)}</div>`;
  }
  function draftBlock(a, z, px) {
    const wide = px(z) - px(a), clash = PLAN?.problem && F.radio;
    return `<div class="blk draft${sizeOf(wide)}${sharedNow().length ? ' over' : ''}${clash ? ' clash' : ''}" data-t="${esc(F.tool)}" ${a === F.start ? 'data-draft' : ''} style="left:${pct(a)}%;width:${(z - a) / (SPAN * HOUR) * 100}%">
      <span class="in">${icon(F.tool, 16)}<span class="nm">${esc(F.name || autoName())}</span><span class="tm">${hm(a)} – ${hm(z)}</span></span><span class="ends l" data-end="l"></span><span class="ends r" data-end="r"></span></div>`;
  }

  // ---------------------------------------------------------------- pointing at the timeline
  const snap = t => Math.round(t / SNAP[SPAN]) * SNAP[SPAN];
  const slotAt = k => SLOTS.find(s => keyOf(s) === k);
  const laneAt = y => [...document.querySelectorAll('#tl-body .track')].find(t => { const r = t.getBoundingClientRect(); return y >= r.top && y < r.bottom; });
  const timeAt = x => { const r = document.querySelector('#tl-body .track').getBoundingClientRect(); return from() + (x - r.left) / r.width * SPAN * HOUR; };
  function down(e) {
    if (e.button || e.pointerType === 'touch') return; // a finger scrolls and taps
    const track = e.target.closest('.track'); if (!track) return;
    const el = e.target.closest('.blk'), s = el?.dataset.slot && slotAt(el.dataset.slot), end = e.target.closest('[data-end]')?.dataset.end;
    if (s && !['next', 'on'].includes(stateOf(s)[0])) return; // over: only to read
    if (el && !s && !('draft' in el.dataset)) return;
    const t = timeAt(e.clientX);
    if (el) {
      const going = s && stateOf(s)[0] === 'on';
      if (going && end !== 'r') return; // on now: only its end moves
      DRAG = { el, s, end, going, x: e.clientX, y: e.clientY, a0: s ? at(s.start) : F.start, z0: s ? at(s.end) : F.start + F.minutes * MIN, grab: t, radio: track.dataset.radio };
    } else DRAG = { make: true, x: e.clientX, y: e.clientY, t0: t, radio: track.dataset.radio };
    DRAG.a = DRAG.a0; DRAG.z = DRAG.z0;
    e.preventDefault(); el?.focus?.({ preventScroll: true });
    addEventListener('pointermove', move); addEventListener('pointerup', up, { once: true }); addEventListener('pointercancel', cancel, { once: true });
  }
  // The tasks on a radio at a time, but for one.
  const onThen = (radio, a, z, not) => slotsOn(radio).filter(s => s.booking !== not && ['next', 'on'].includes(stateOf(s)[0]) && at(s.start) < z && at(s.end) > a).map(s => bookingOf(s.booking));
  function move(e) {
    const D = DRAG; if (!D) return;
    if (!D.moved && Math.hypot(e.clientX - D.x, e.clientY - D.y) < 5) return;
    if (!D.moved) { D.moved = true; document.body.classList.add('dragging'); document.body.classList.toggle('sizing', !!D.end); tip(null); }
    const t = timeAt(e.clientX), soon = snap(Date.now() + SNAP[SPAN] / 2);
    if (D.make) {
      D.a = Math.max(soon, snap(Math.min(D.t0, t))); D.z = Math.max(D.a + SNAP[SPAN], snap(Math.max(D.t0, t)));
      if (!D.el) { D.el = document.createElement('div'); D.el.className = 'blk draft'; D.el.innerHTML = '<span class="in"><span class="nm"></span><span class="tm"></span></span>'; D.el.querySelector('.in').style.gridTemplateColumns = '1fr'; laneAt(D.y).append(D.el); }
      D.el.querySelector('.nm').textContent = length(Math.round((D.z - D.a) / MIN));
    } else if (D.end === 'l') D.a = Math.min(Math.max(soon, snap(t)), D.z0 - 5 * MIN);
    else if (D.end === 'r') D.z = Math.max(D.going ? Date.now() + MIN : 0, D.a0 + 5 * MIN, snap(t));
    else {
      D.a = Math.max(soon, snap(D.a0 + t - D.grab)); D.z = D.a + D.z0 - D.a0;
      const lane = laneAt(e.clientY);
      if (lane && lane.dataset.radio !== D.radio) { D.radio = lane.dataset.radio; lane.append(D.el); }
    }
    D.el.classList.add('lift');
    const others = onThen(D.radio, D.a, D.z, D.s?.booking ?? F?.id);
    D.el.classList.toggle('over', others.length > 0);
    D.el.style.left = pct(D.a) + '%'; D.el.style.width = (D.z - D.a) / (SPAN * HOUR) * 100 + '%';
    const tm = D.el.querySelector('.tm'); if (tm) tm.textContent = `${hm(D.a)} – ${hm(D.z)}`;
    showTip(e.clientX, e.clientY, `<b>${esc(range(D.a, D.z))}</b>${esc(radioName(D.radio))}, ${length(Math.round((D.z - D.a) / MIN))}${others.length ? `<br>at the same time as ${esc(names(others))}` : ''}`);
  }
  function undrag() { removeEventListener('pointermove', move); removeEventListener('pointerup', up); removeEventListener('pointercancel', cancel); document.body.classList.remove('dragging', 'sizing'); tip(null); const D = DRAG; DRAG = null; return D; }
  function cancel() { undrag(); render(); }
  function up() {
    const D = undrag(); if (!D) return;
    if (D.make) {
      const a = D.moved ? D.a : Math.max(snap(Date.now() + SNAP[SPAN] / 2), Math.floor(D.t0 / SNAP[SPAN]) * SNAP[SPAN]);
      // A click takes an hour, or the room there is until the next booking.
      const next = slotsOn(D.radio).find(s => at(s.start) >= a && stateOf(s)[0] !== 'skip'), mins = D.moved ? (D.z - D.a) / MIN : Math.min(60, next ? (at(next.start) - a) / MIN : 60);
      if (F && !F.id) { Object.assign(F, { start: a, minutes: Math.round(mins) || 60, radio: D.radio, lane: D.radio }); if (F.tool === 'satellites') F.pass = null; whenChanged(); renderForm(); }
      else if (!F || leaveForm()) openForm({ start: a, minutes: Math.round(mins) || 60, radio: D.radio });
      return;
    }
    if (!D.moved) { if (D.s) select(D.s); return; }
    if (!D.s) { Object.assign(F, { start: D.a, minutes: Math.round((D.z - D.a) / MIN), radio: D.radio }); if (F.tool === 'satellites') F.pass = null; whenChanged(); renderForm(); return; }
    shift(D);
  }
  // Moves a booking where it was dragged. A repeat moves with all its days.
  async function shift(D) {
    const b = bookingOf(D.s.booking), was = asRequest(b), start = at(b.start) + (D.a - D.a0), minutes = Math.round((D.z - D.a) / MIN);
    if (b.tool === 'satellites' && !D.end && D.a !== D.a0) { render(); return toast('A satellite comes when it comes: only its radio can change.', null, true); }
    const next = { ...was, start: new Date(start).toISOString(), minutes, radio: D.radio };
    const say = D.radio !== b.radio ? `“${b.name}” is on ${radioName(D.radio)} now, ${range(D.a, D.z)}` : D.end === 'r' ? `“${b.name}” ends at ${hm(D.z)} now` : `“${b.name}” is ${b.repeat ? repeats(b.repeat) + ' ' : ''}${everyMins(b.repeat) ? 'from' : 'at'} ${b.repeat ? hm(D.a) : range(D.a, D.z)} now`;
    await put(b, next, say, was);
  }
  async function put(b, next, say, undo) {
    const [ok, j] = await ask('PUT', '/' + b.id, next);
    if (!ok && j.plan?.radio && j.plan.overlaps?.length) { // something else is on at that time: the person says
      render();
      const over = j.plan.overlaps, shared = over.filter(o => o.shared), yes = more => put(b, { ...next, ...more, accept: over.map(o => o.id) }, say, undo);
      if (shared.length) toast(`That overlaps ${names(shared)} on the same radio. Which goes first?`, [[`“${b.name}”`, () => yes({ first: true })], [shared.length > 1 ? 'The others' : `“${shared[0].name}”`, () => yes({ first: false })]]);
      else toast(`That is at the same time as ${names(over)}, on another radio.`, ['Do it alongside', () => yes()]);
      return;
    }
    if (ok && SEL?.booking === b.id && j.next) SEL.start = at(j.next.start);
    await load();
    if (!ok) return toast(j.error || 'It could not be changed.', null, true);
    toast(say, undo && ['Undo', () => put(b, { ...undo, accept: BOOKINGS.map(x => x.id) }, `“${b.name}” is as it was`, null)]);
  }
  const asRequest = b => ({ name: b.name, tool: b.tool, settings: b.settings || {}, lo_hz: b.lo_hz, hi_hz: b.hi_hz, then: b.then, freq_hz: b.freq_hz, mode: b.mode, decoder: b.decoder || '', low_hz: b.low_hz, high_hz: b.high_hz,
    pick_hz: b.pick_hz, trigger: b.trigger, start: b.start, minutes: b.minutes, repeat: b.repeat, until: b.until, zone: b.zone, radio: b.radio, alert: !!b.watch, record: !!b.record });

  // The tip on a block: what it is, for one too short to say it.
  function showTip(x, y, html) { const t = $('bk-tip'); t.innerHTML = html; t.hidden = false; const r = t.getBoundingClientRect(); t.style.left = Math.min(Math.max(8, x + 14), innerWidth - r.width - 8) + 'px'; t.style.top = (y + 18 + r.height > innerHeight ? y - r.height - 12 : y + 18) + 'px'; }
  function tip(s, x, y) {
    if (!s) { $('bk-tip').hidden = true; return; }
    const b = bookingOf(s.booking), [, , words] = stateOf(s), m = made(s);
    showTip(x, y, `<b>${esc(b.name)}</b>${esc([toolName(s.tool), what(b)].filter(Boolean).join(' · '))}<br>${esc(range(at(s.start), at(s.end)))}${everyMins(b.repeat) ? `, ${repeats(b.repeat)}` : ''}${words ? `<br>${esc(words)}` : ''}${m ? `<br>${esc(m)}` : ''}${s.gives ? `<br>${givesWord(s)} ${esc(names(s.gives))}` : ''}`);
  }

  // ---------------------------------------------------------------- beside it
  function renderSide() {
    if (F) { renderPlan(); return; }
    const side = $('side'), focus = side.contains(document.activeElement) ? document.activeElement.dataset.k : null, caret = focus === 'find' ? document.activeElement.selectionStart : 0, html = SEL && (SEL.watch ? watchHTML() : detailsHTML()) || agendaHTML();
    onSelect(SEL, SEL ? SEL.watch || bookingOf(SEL.booking)?.watch || 0 : 0);
    if (side.dataset.html === html) return;
    side.dataset.html = html; side.innerHTML = html;
    if (focus) { const el = side.querySelector(`[data-k="${CSS.escape(focus)}"]`); el?.focus({ preventScroll: true }); if (focus === 'find') el?.setSelectionRange(caret, caret); }
  }
  // The tasks that look all the time, and those of them that nothing hears.
  const always = () => WATCHES.filter(w => !w.booking);
  const unheard = w => !w.paused && !w.on_air && w.hearing && !w.hearing.radios.length && !w.hearing.bookings.length;
  const hzRange = h => (h.hi > h.lo ? (h.hi >= 10e9 ? `above ${fmtF(h.lo)}` : `${h.lo ? fmtF(h.lo) : '0'} – ${fmtF(h.hi)}`) : h.hi ? fmtF(h.hi) : '');
  function agendaHTML() {
    if (!LOADED) return `<section><p class="muted" style="margin:0">${FAILED ? esc('Could not read the tasks: ' + FAILED) : 'Reading the tasks…'}</p></section>`;
    const f = FIND.toLowerCase(), has = (...xs) => !f || xs.some(x => String(x || '').toLowerCase().includes(f));
    const now = Date.now(), all = SLOTS.filter(s => { const b = bookingOf(s.booking); return has(b.name, what(b), toolName(s.tool)); }).sort((a, b) => at(a.start) - at(b.start));
    const going = all.filter(s => stateOf(s)[0] === 'on'), once = new Set();
    // Of a repeat, the next time: the timeline has them all.
    const coming = all.filter(s => stateOf(s)[0] === 'next' && at(s.end) > now && !once.has(s.booking) && once.add(s.booking));
    const row = s => {
      const b = bookingOf(s.booking), [cls, dot, words] = stateOf(s), m = made(s), k = keyOf(s);
      return `<button type="button" class="item" data-t="${esc(s.tool)}" data-k="i-${k}" data-open="${k}"><time>${hm(s.start)}</time>${icon(s.tool, 17)}<span><b>${esc(b.name)}</b>
        <small${cls === 'bad' ? ' class="bad"' : ''}>${esc(cls === 'next' ? `until ${hm(s.end)}${b.repeat ? ', ' + repeats(b.repeat) : ''}, ${radioName(s.radio)}` : [words, m].filter(Boolean).join(' · '))}</small></span></button>`;
    };
    const days = new Map();
    const first = MORE || f ? coming : coming.slice(0, 8);
    for (const s of first) { const k = dayName(s.start, true); if (!days.has(k)) days.set(k, []); days.get(k).push(s); }
    const idle = RADIOS.find(d => d.online && restOf(d, slotsOn(d.name)).some(r => !r[2] && r[0] < now + DAY));
    const gap = idle && restOf(idle, slotsOn(idle.name)).find(r => !r[2]);
    const free = idle ? `<div class="idle-tip"><b>${esc(radioName(idle.name))}</b> does nothing ${gap[0] <= now + MIN ? 'now' : `from ${esc(dayName(gap[0]).toLowerCase())} ${hm(gap[0])}`}${gap[1] === Infinity ? '' : ` until ${hm(gap[1])}`}.
      <div class="acts"><button type="button" class="act" data-k="fill" data-fill="${esc(idle.name)}">Schedule something</button><button type="button" class="act" data-k="give" data-give="${esc(idle.name)}">Give it something to do all the time</button></div></div>` : '';
    const alwaysRow = w => `<button type="button" class="row${w.paused ? ' paused' : ''}" data-k="w-${w.id}" data-watch="${w.id}"><span class="sdot${w.paused ? ' paused' : w.on_air ? ' on' : ''}" role="img" aria-label="${w.paused ? 'Paused' : w.on_air ? 'On the air' : 'Quiet'}"></span>
        <span class="nm">${esc(w.name)}</span><span class="n" title="Alerts in the last 24 hours">${w.alerts_24h ? `<b>${w.alerts_24h.toLocaleString()}</b> today` : ''}</span>
        <span class="sub${unheard(w) ? ' warn' : ''}">${unheard(w) ? 'No radio listens here' : esc(cap(describe(w.query)))}</span></button>`;
    const pausedRow = b => `<button type="button" class="row paused" data-k="p-${b.id}" data-booking="${b.id}"><span class="sdot paused" role="img" aria-label="Paused"></span><span class="nm">${esc(b.name)}</span><span class="n"></span>
        <span class="sub">${esc([b.repeat ? cap(repeats(b.repeat)) : dayName(b.next.start), hm(b.next.start), what(b)].filter(Boolean).join(', '))}</span></button>`;
    const standing = always().filter(w => has(w.name, describe(w.query)));
    const off = [...standing.filter(w => w.paused).map(alwaysRow), ...BOOKINGS.filter(b => b.paused && b.next && has(b.name, what(b))).map(pausedRow)];
    const total = always().length + BOOKINGS.filter(b => b.next).length, group = (l, html) => (html ? `<div class="grp"><h2>${l}</h2>${html}</div>` : '');
    if (!total) return `<section class="agenda"><h2>Nothing is planned yet</h2><p class="lead">A task looks for something so that you don't have to. It can look all the time and tell you when something comes on the air, or take a radio at set times: record a concert, catch a satellite passing over, watch a band while you sleep.</p>${free}</section>`;
    const lists = group('On now', going.map(row).join(''))
      + group('Coming up', [...days].map(([d, ss]) => `<h3>${esc(d)}</h3>${ss.map(row).join('')}`).join('') + (coming.length > first.length ? `<button type="button" class="act" data-k="more" data-more>and ${coming.length - first.length} more</button>` : ''))
      + group('All the time', standing.filter(w => !w.paused).map(alwaysRow).join('')) + group('Paused', off.join('')) + (f ? '' : free);
    return `<section class="agenda" style="--at:${hm(now).length > 5 ? 62 : 46}px">${total >= 8 || f ? `<input type="search" class="find" data-k="find" id="bk-find" value="${esc(FIND)}" placeholder="Find a task" aria-label="Find a task by name or what it looks for" autocomplete="off" spellcheck="false">` : ''}
      ${lists || '<p class="lead">No task is like that.</p>'}</section>`;
  }
  // A task that looks all the time: what it does, and what can hear it.
  function watchHTML() {
    const w = WATCHES.find(x => x.id === SEL.watch);
    if (!w) { SEL = null; return ''; }
    const h = w.hearing, lb = logbookHref(w.query), where = h && hzRange(h), tool = h?.tool;
    const state = w.paused ? 'Paused. It raises no alerts until you resume it.' : w.on_air ? `${plural(w.on_air, 'entry', 'entries')} on the air now` : 'Nothing it looks for is on the air now';
    const none = unheard(w) && `<div class="unheard"><b>${tool === 'receiver' ? 'Nothing listens here by itself' : 'No radio listens here'}</b>
      <p>${tool === 'receiver' ? `The Receiver hears ${where || 'it'} only while someone tunes to it, or at set times.` : tool && !where ? `No radio is with ${esc(toolName(tool))} now.` : `No radio${tool ? ` with ${esc(toolName(tool))}` : ''} is on ${where} now, so this task stays silent.`}</p>
      <button type="button" class="small" data-k="w-plan" data-do="plan">Schedule it</button></div>`;
    const by = h && !none && [...h.radios.map(n => esc(radioName(n))), ...h.bookings.map(bookingOf).filter(Boolean).map(b => `${esc(b.name)}<small>at its set times</small>`)];
    const facts = [`${plural(w.alerts_24h, 'alert', 'alerts')} in the last 24 hours`, w.last_alert && `the last one ${ago(w.last_alert)}`].filter(Boolean).join(', ');
    const btn = (id, l, c = '') => `<button type="button" class="${c}" data-k="w-${id}" data-do="${id}">${l}</button>`;
    return `<section class="det"><div class="top"><div><h2>${esc(w.name)}</h2><div class="st"><span class="sdot${w.paused ? ' paused' : w.on_air ? ' on' : ''}" aria-hidden="true"></span><span>${state}</span></div></div>
      <button type="button" class="x" data-k="d-x" data-do="close" aria-label="Close">${X}</button></div>
      <p class="lead">${sentence(w)}</p>${none || ''}
      <dl><dt>When</dt><dd>All the time</dd>${by?.length && !w.paused ? `<dt>Heard by</dt><dd>${by.join('<br>')}</dd>` : ''}<dt>Alerts</dt><dd>${facts}</dd>${w.created_by ? `<dt>Made by</dt><dd>${esc(w.created_by)}</dd>` : ''}</dl>
      ${ASK ? `<div class="confirm" role="alertdialog" aria-label="Delete the task"><span>Delete “${esc(w.name)}” for everyone? Its alerts stay on the record.</span>${btn('yes', 'Delete', 'small')}${btn('no', 'Keep it', 'act')}</div>`
      : `<div class="bk-acts">${btn('change', 'Change')}${btn('pause', w.paused ? 'Resume' : 'Pause')}${lb ? `<a class="act" href="${esc(lb)}">In the Logbook</a>` : ''}${btn('ask', 'Delete', 'act del')}</div>`}</section>`;
  }
  async function actWatch(id) {
    const w = WATCHES.find(x => x.id === SEL.watch); if (!w) return;
    if (id === 'ask' || id === 'no') { ASK = id === 'ask'; renderSide(); $('side').querySelector(ASK ? '[data-do="no"]' : '[data-do="ask"]')?.focus(); return; }
    if (id === 'change') return window.openForm(w);
    if (id === 'plan') return schedule(w.query, w.name); // the task itself tells what is heard then
    try {
      if (id === 'yes') { await send('DELETE', `/api/labs/watches/${w.id}`); ASK = false; SEL = null; toast(`“${w.name}” is deleted. Its alerts stay on the record.`); }
      if (id === 'pause') await send('PATCH', `/api/labs/watches/${w.id}`, { paused: !w.paused });
    } catch (err) { toast(`Could not change it: ${err.message}`, null, true); }
    await loadWatches(); render();
  }
  // The time of a booking that is shown: the one picked, else its next, else its last.
  function shownSlot() {
    const b = bookingOf(SEL.booking); if (!b) return null;
    const s = SLOTS.find(x => x.booking === b.id && at(x.start) === SEL.start);
    if (s) return s;
    if (b.next) return SLOTS.find(x => x.booking === b.id && at(x.start) === at(b.next.start)) || { booking: b.id, tool: b.tool, radio: b.radio, start: b.next.start, end: b.next.end, paused: b.paused };
    return b.last ? { booking: b.id, tool: b.tool, radio: b.last.radio, start: b.last.start, end: b.last.end, run: b.last } : null;
  }
  // Where what a booking heard is kept.
  const whereTo = (b, c = '') => (b.tool === 'receiver' ? `<a${c} href="/logbook/?source=receiver&f=${b.freq_hz - 5e3}-${b.freq_hz + 5e3}">In the Logbook</a>` : b.tool === 'satellites' ? `<a${c} href="/tools/satellites/">In Satellites</a>`
    : `<a${c} href="/logbook/?source=${esc(b.tool)}">In the Logbook</a>`);
  function detailsHTML() {
    if (!LOADED) return '';
    const s = shownSlot(), b = bookingOf(SEL.booking);
    if (!s) { SEL = null; return ''; }
    const [cls, dot, words] = stateOf(s), a = at(s.start), z = at(s.end), m = made(s), d = radioOf(s.radio), going = cls === 'on', next = cls === 'next', paused = cls === 'pause';
    const under = SLOTS.filter(x => x.radio === s.radio && x.gives?.some(g => g.booking === b.id && meets(s, g))).map(x => bookingOf(x.booking));
    const other = z0 => (ZONE === 'UTC' ? `${new Date(z0).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })} my time` : `${new Date(z0).toLocaleTimeString([], { timeZone: 'UTC', hour: '2-digit', minute: '2-digit' })} UTC`);
    const rows = [['When', `${esc(range(a, z))}<small>${length(Math.round((z - a) / MIN))}, from ${other(a)}</small>`],
      b.repeat && ['Repeats', `${cap(repeats(b.repeat))}<small>until ${b.until ? esc(moment(at(b.until))) : 'someone stops it'}</small>`],
      ['Radio', `${esc(radioName(s.radio))}${antennaOf(d) ? `<small>${esc(antennaOf(d))}</small>` : ''}`],
      s.gives && [z > Date.now() ? 'Gives way' : 'Gave way', gaveHTML(s.gives)], under.length && [z > Date.now() ? 'Goes first' : 'Went first', `over ${esc(names(under))}`],
      what(b) && [s.tool === 'receiver' ? 'Frequency' : 'Listens on', esc(what(b)) + (b.trigger === 'signal' ? '<small>only while there is a signal</small>' : '')],
      ['Afterwards', esc(b.then === 'free' ? 'the radio is left free' : b.then ? `the radio stays with ${toolName(b.then)}` : d?.assigned_to ? `back to ${toolName(d.assigned_to)}` : 'the radio is free')],
      b.record && ['Records', 'The whole band\'s IQ<small>when it starts and as signals come on the air</small>'],
      ['Alerts', b.watch ? 'On, to what it hears' : 'Off'], s.run && !next && cls !== 'skip' && ['Made', `${esc(m || (going ? 'nothing yet' : 'nothing'))}<small>${whereTo(b)}</small>`]].filter(Boolean);
    const btn = (id, l, c = '') => `<button type="button" class="${c}" data-k="d-${id}" data-do="${id}">${l}</button>`;
    const acts = going ? [btn('stop', 'Stop now'), b.tool === 'satellites' ? '' : btn('more', '30 min longer'), b.repeat ? btn('edit', 'Change') : '', btn('after', 'Schedule what comes after', 'act')]
      : paused ? [btn('resume', 'Resume'), btn('edit', 'Change'), btn('del', 'Delete', 'act del')]
      : next ? [btn('edit', 'Change'), b.repeat ? btn('skip', 'Skip this one') : '', btn('pause', 'Pause'), btn('after', 'Schedule what comes after', 'act'), btn('del', b.repeat ? 'Delete them all' : 'Delete', 'act del')]
      : cls === 'skip' && z > Date.now() ? [btn('unskip', 'Do it after all'), btn('del', 'Delete them all', 'act del')]
      : [b.tool === 'satellites' ? '' : btn('again', 'Do it again'), btn('del', b.repeat ? 'Delete them all' : 'Remove from the list', 'act del')];
    return `<section class="det"><div class="top"><div><h2>${esc(b.name)}</h2><div class="st${cls === 'bad' ? ' bad' : ''}">${dot ? `<span class="sdot ${dot === 'paused' ? 'paused' : dot === 'wait' ? 'starting' : 'recording'}"></span>` : icon(s.tool, 15)}<span>${esc([toolName(s.tool), words].filter(Boolean).join(' · '))}</span></div></div>
      <button type="button" class="x" data-k="d-x" data-do="close" aria-label="Close">${X}</button></div>
      <dl>${rows.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join('')}</dl><div class="bk-acts">${acts.join('')}</div></section>`;
  }
  // What one time of a task was, for the activity: [[label, HTML]].
  function facts(x) {
    const a = at(x.start), z = at(x.end), b = bookingOf(x.booking), d = radioOf(x.radio), long = Math.round((z - a) / MIN);
    return [['When', `${esc(range(a, z))}<small>${[long >= 1 ? length(long) : '', b?.repeat ? repeats(b.repeat) : ''].filter(Boolean).join(', ')}</small>`],
      x.radio && ['Radio', `${esc(radioName(x.radio))}${antennaOf(d) ? `<small>${esc(antennaOf(d))}</small>` : ''}`],
      x.run?.gave?.length && ['Gave way', gaveHTML(x.run.gave)],
      b && what(b) && [b.tool === 'receiver' ? 'Frequency' : 'Listened on', esc(what(b)) + (b.trigger === 'signal' ? '<small>only while there is a signal</small>' : '')]].filter(Boolean);
  }
  // Whether what is being filled in, here or in the page's form, can be left; it is closed then.
  function leave() { if (F && !leaveForm() || !leaveEdit()) return false; F = null; PLAN = null; ASK = false; return true; }
  // Shows a task from the list or another page: { watch } or { booking }, or null for none.
  function pick(x) {
    if (!leave()) return;
    Activity.close();
    SEL = x; render();
    if (x) { $('side').scrollTop = 0; if (innerWidth <= 1080) $('side').scrollIntoView({ block: 'nearest' }); }
  }
  function select(s) { if (!leave()) return; Activity.close(); SEL = { booking: s.booking, start: at(s.start) }; show(at(s.start)); render(); $('side').scrollTop = 0; if (innerWidth <= 1080) $('side').scrollIntoView({ block: 'nearest' }); }
  function show(a) { // moves the window when a time is outside it
    if (a >= from() && a < to() - SPAN * HOUR / 24) return;
    FROM = Math.floor((a - SPAN * HOUR / 4) / HOUR) * HOUR; load();
  }
  async function act(id) {
    if (id === 'close') { SEL = null; ASK = false; render(); return; }
    if (SEL.watch) return actWatch(id);
    const s = shownSlot(), b = bookingOf(SEL.booking);
    if (!s || !b) return;
    const skip = async (undo, say, back) => { const [ok, j] = await ask('POST', `/${b.id}/skip`, { start: s.start, undo }); await load(); if (!ok) toast(j.error, null, true); else toast(say + turns(j), back); };
    const pause = async (paused, say, back) => { const [ok, j] = await ask('PATCH', '/' + b.id, { paused }); await Promise.all([load(), loadWatches()]); if (!ok) toast(j.error, null, true); else toast(say + turns(j), back); };
    if (id === 'pause') return pause(true, `“${b.name}” is paused. Its radio is free meanwhile.`, ['Undo', () => pause(false, `“${b.name}” is on again`)]);
    if (id === 'resume') return pause(false, `“${b.name}” is on again`);
    if (id === 'edit') return openForm({ ...fromBooking(b), id: b.id, on: stateOf(s)[0] === 'on' });
    if (id === 'again') { const soon = Math.ceil((Date.now() + 2 * MIN) / (5 * MIN)) * 5 * MIN, t = at(b.start) + Math.ceil((soon - at(b.start)) / DAY) * DAY; return openForm({ ...fromBooking(b), start: t, until: b.until ? at(b.until) + t - at(b.start) : 0 }); }
    if (id === 'after') { // from its end, or from the end of those already booked right after it
      let a = at(s.end), room = Infinity;
      for (const x of slotsOn(s.radio)) {
        if (stateOf(x)[0] !== 'next' || at(x.end) <= a) continue;
        if (at(x.start) - a >= 5 * MIN) { room = (at(x.start) - a) / MIN; break; }
        a = at(x.end);
      }
      return openForm({ start: a, minutes: Math.floor(Math.min(60, room)), radio: s.radio });
    }
    if (id === 'more') return put(b, { ...asRequest(b), minutes: b.minutes + 30 }, `“${b.name}” ends at ${hm(at(s.end) + 30 * MIN)} now`, asRequest(b));
    if (id === 'stop') return skip(false, `“${b.name}” is stopped. What it made is kept.`);
    if (id === 'skip') return skip(false, `“${b.name}” is skipped ${dayName(s.start).toLowerCase()}${everyMins(b.repeat) ? ` at ${hm(s.start)}` : ''}`, ['Undo', () => ask('POST', `/${b.id}/skip`, { start: s.start, undo: true }).then(load)]);
    if (id === 'unskip') return skip(true, `“${b.name}” is on again`);
    if (id === 'del') {
      const was = { ...asRequest(b), first: SLOTS.some(x => x.gives?.some(g => g.booking === b.id)) || undefined }, canUndo = !!b.next;
      const [ok, j] = await ask('DELETE', '/' + b.id);
      SEL = null; await load();
      if (!ok) return toast(j.error, null, true);
      toast(`“${b.name}” is deleted. What it made stays.`, canUndo && ['Undo', async () => { const [ok2, j2] = await ask('POST', '', { ...was, accept: BOOKINGS.map(x => x.id) }); if (ok2 && b.paused) await ask('PATCH', '/' + j2.id, { paused: true }); await load(); if (!ok2) toast(j2.error, null, true); }]);
    }
  }

  // ---------------------------------------------------------------- the form
  const nextQuarter = () => Math.ceil((Date.now() + 2 * MIN) / (15 * MIN)) * 15 * MIN;
  function openForm(o = {}) {
    if (!leaveEdit()) return;
    Activity.close();
    F = { id: 0, tool: '', settings: {}, freq: '', as: '', from: null, trigger: 'time', start: nextQuarter(), minutes: 60, repeat: '', until: 0, radio: '', then: '', alert: false, record: false, name: '', lo: 0, hi: 0, pass: null, group: '', passes: null, more: false, own: false, about: null, ahead: null, ...o }; // ahead: whether it goes first over those it overlaps (null: not said)
    F.lane = F.radio; F.first = JSON.stringify(plain()); PLAN = null; SEL = null;
    show(F.start); renderBar(); renderForm(); whenChanged();
    $('side').scrollTop = 0; $('side').querySelector(F.tool ? 'input, select' : F.about ? '#bf-all' : '.tools button:not(:disabled)')?.focus({ preventScroll: innerWidth > 1080 });
    if (F.tool === 'satellites' && !F.id) loadPasses();
  }
  function fromBooking(b) {
    return { ...tuned(b.freq_hz, b.mode, b.decoder, b.low_hz, b.high_hz, b.pick_hz), tool: b.tool, settings: { ...b.settings }, trigger: b.trigger, start: at(b.start),
      minutes: b.minutes, repeat: b.repeat, until: b.until ? at(b.until) : 0, radio: b.radio, then: b.then, alert: !!b.watch, record: !!b.record, name: b.name, lo: b.lo_hz, hi: b.hi_hz, zone: b.zone };
  }
  const plain = () => ({ ...F, about: 0, first: 0, passes: 0, lane: 0, more: 0, own: 0, zone: 0 });
  const dirty = () => F && JSON.stringify(plain()) !== F.first && (F.tool || F.name);
  const leaveForm = () => !dirty() || confirm(F.id ? 'Leave without saving the changes?' : 'Leave without scheduling it?');
  function closeForm() { F = null; PLAN = null; render(); remember(); $('bk-new').focus({ preventScroll: true }); }
  const fieldWhen = f => { if (!f.when) return true; const [k, v] = f.when.split('='); const g = fieldsOf(F.tool).find(x => x.key === k); return (F.settings[k] || defaultOf(g, radioOf(draftRadio())?.driver)) === v; };
  function autoName() {
    if (F.tool === 'receiver') return F.freq ? `${F.freq.replace(',', '.')} MHz` : 'New task';
    if (F.tool === 'observatory') return F.settings.ranges ? `${nice(fromRanges(F.settings.ranges))}${/[a-z]/i.test(fromRanges(F.settings.ranges)) ? '' : ' MHz'}`.slice(0, 64) : 'New task';
    return F.pass?.name || (F.tool ? toolName(F.tool) : 'New task');
  }
  function settingHTML(f) {
    const kind = radioOf(draftRadio())?.driver, def = defaultOf(f, kind), v = F.settings[f.key] ?? '', hide = fieldWhen(f) ? '' : ' hidden';
    if (f.type === 'bool') return `<label class="chk" data-f="${esc(f.key)}"${hide}><input type="checkbox" data-set="${esc(f.key)}"${(v || def) === 'true' ? ' checked' : ''}><span>${esc(f.label)}${f.help ? `<small>${esc(f.help)}</small>` : ''}</span></label>`;
    const input = f.type === 'choice' ? `<select data-set="${esc(f.key)}">${f.options.map(o => `<option value="${esc(o.value)}"${o.value === (v || def) ? ' selected' : ''}>${esc(o.label)}</option>`).join('')}</select>`
      : `<input data-set="${esc(f.key)}" value="${esc(v)}" placeholder="${esc(def)}" spellcheck="false" autocomplete="off"${f.type === 'number' ? ' inputmode="decimal"' : ''}>`;
    return `<label class="f" data-f="${esc(f.key)}" title="${esc(f.help || '')}"${hide}><span>${esc(f.label)}</span>${input}</label>`;
  }
  const FIRST = { sensors: 'frequencies', science: 'measurement', wildlife: 'motus' }; // the setting a tool is booked for
  const TAKEN = ['ranges', 'satellites', 'min_elevation'];   // the form has its own way to say these
  function whatHTML() {
    const t = F.tool, first = fieldsOf(t).find(f => f.key === FIRST[t]);
    if (t === 'receiver') {
      const group = (l, ids) => `<optgroup label="${l}">${ids.map(id => `<option value="${id}"${F.as === id ? ' selected' : ''}>${esc(AS[id][0])}</option>`).join('')}</optgroup>`;
      return `<div class="two"><label class="f"><span>Frequency</span><span class="unit"><input id="bf-freq" inputmode="decimal" autocomplete="off" value="${esc(F.freq)}" placeholder="99.1"><span>MHz</span></span></label>
        <label class="f"><span>Receive it as</span><select id="bf-as"><option value="">Choose…</option>${group('Record', LISTEN)}${group('Record and decode', Object.keys(AS).filter(k => !LISTEN.includes(k)))}${F.as && !AS[F.as] ? `<option value="${esc(F.as)}" selected>${esc(F.as.toUpperCase())}</option>` : ''}</select></label></div>
        <div id="bf-dial" class="hint"></div>
        <label class="chk"><input type="checkbox" id="bf-trig"${F.trigger === 'signal' ? ' checked' : ''}><span>Record only while there is a signal</span></label>`;
    }
    if (t === 'observatory') return `<label class="f"><span>Band, in MHz</span><input id="bf-band" autocomplete="off" spellcheck="false" value="${esc(fromRanges(F.settings.ranges))}" placeholder="88 – 108, or several: 118-137, 144-146"></label>
      <div class="picks" role="group" aria-label="Common bands">${BANDS.map(([n, r]) => `<button type="button" data-band="${r}" aria-pressed="${fromRanges(F.settings.ranges) === r}">${n}</button>`).join('')}</div>`;
    if (t === 'satellites') return F.id ? `<p class="hint">A pass comes at its own time. To take another one, delete this task and make one for that.</p>` : '<div id="bf-passes"></div>';
    return first ? settingHTML(first) : '';
  }
  function renderForm() {
    if (!F) return;
    const side = $('side'); side.dataset.html = '';
    const usable = TOOLS.filter(t => !t.radioless && t.status !== 'planned').sort((a, b) => (ORDER.indexOf(a.id) + 99) % 99 - (ORDER.indexOf(b.id) + 99) % 99);
    const top = `<div class="top"><h2>${F.id ? 'Change the task' : 'New task'}</h2><button type="button" class="x" id="bf-x" aria-label="Close">${X}</button></div>`;
    if (!F.tool) {
      const fits = F.about ? ways(F.about) : new Map(), fit = [...fits.keys()].map(id => usable.find(t => t.id === id)).filter(Boolean);
      const tile = (t, say) => `<button type="button" data-tool="${esc(t.id)}"${t.status === 'available' ? '' : ' disabled'}>${Diphy.iconSVG(t.icon, 18)}<b>${esc(JOB[t.id]?.[0] || t.name)}</b><small>${t.status === 'available' ? esc(say || '') : 'not running'}</small></button>`;
      side.innerHTML = `<section><form class="bkf" id="bkf" autocomplete="off">${top}${F.about ? aboutHTML() : `<p class="lead" style="margin-bottom:12px">${F.lane ? `${esc(radioName(F.lane))}, ${esc(range(F.start, F.start + F.minutes * MIN))}. ` : ''}${F.lane ? 'What should it do?' : 'What should it do, and when?'}</p>`}
        ${F.lane ? '' : `<button type="button" class="all-time" id="bf-all">${BELL}<b>Alert me, all the time</b><small>${F.about ? 'when it comes on the air, changes or goes quiet' : 'to anything the tools hear'}; it takes no radio</small></button>`}${
        fit.length ? `<p class="lbl gap">Or take a radio for it at set times</p><div class="tools one">${fit.map(t => tile(t, fits.get(t.id).say)).join('')}</div>` : ''}${
        F.lane ? '' : `<p class="lbl gap">${fit.length ? 'Something else at set times' : 'Or take a radio at set times'}</p>`}<div class="tools">${usable.filter(t => !fits.has(t.id)).map(t => tile(t, JOB[t.id]?.[1])).join('')}</div></form></section>`;
      renderLanes(); return;
    }
    const rest = fieldsOf(F.tool).filter(f => f.key !== FIRST[F.tool] && !TAKEN.includes(f.key)), sat = F.tool === 'satellites';
    side.innerHTML = `<section><form class="bkf" id="bkf" autocomplete="off">${top}${F.on ? '<p class="hint" style="margin:4px 0 10px">It is on now. To change the rest, stop it first.</p>' : ''}
      <div class="blk-sec"><div class="picked" >${icon(F.tool, 18)}<span>${esc(JOB[F.tool]?.[0] || toolName(F.tool))}</span>${F.id ? '' : '<button type="button" class="act" id="bf-tool">Something else</button>'}</div>${whatHTML()}
        ${rest.length ? `<details id="bf-more"${F.more ? ' open' : ''}><summary>Radio settings for this</summary><div class="in-d">${rest.map(settingHTML).join('')}</div></details>` : ''}</div>
      <div class="blk-sec"${sat ? ' hidden' : ''}><div class="two"><label class="f"><span id="bf-from">From</span><input type="datetime-local" id="bf-start"></label><label class="f"><span id="bf-until">Until</span><input type="datetime-local" id="bf-end"></label></div>
        <div class="picks" role="group" aria-label="Length" id="bf-len"></div>
        <div class="every" id="bf-own" hidden><label for="bf-min">Lasts</label><input id="bf-min" inputmode="numeric" autocomplete="off"><span>minutes</span></div>
        <div class="seg full" role="group" aria-label="Repeat" id="bf-rep">${[['', 'Once'], ['daily', 'Daily'], ['weekly', 'Weekly'], ['every', 'Every…']].map(([v, l]) => `<button type="button" data-rep="${v}"${v === 'every' ? ' title="Every so many minutes or hours"' : ''}>${l}</button>`).join('')}</div>
        <div class="every" id="bf-every" title="From one start to the next" hidden><label for="bf-n">Every</label><input id="bf-n" inputmode="decimal" autocomplete="off"><select id="bf-u" aria-label="Minutes or hours"><option value="m">minutes</option><option value="h">hours</option></select></div>
        <div class="every" id="bf-stops" hidden><label for="bf-stop">Repeat until</label><select id="bf-stop"><option value="">I stop it</option><option value="at">a set time</option></select></div>
        <input type="datetime-local" id="bf-last" aria-label="Repeat until" title="None starts from then on" hidden></div>
      <div class="blk-sec"><div class="lbl" id="bf-rl">On this radio</div><div class="radios-l" id="bf-radios" role="radiogroup" aria-labelledby="bf-rl"></div>
        <div class="turns" id="bf-turns" hidden></div>
        <label class="f"><span>And then the radio</span><select id="bf-then"></select></label></div>
      <div class="blk-sec">${F.tool === 'observatory' ? `<label class="chk"><input type="checkbox" id="bf-rec"${F.record ? ' checked' : ''}><span>Record the whole band's IQ<small>all of it at once for a moment, when it starts and as signals come on the air in it. Up to 14 MHz wide on a HackRF, 2 MHz on an RTL-SDR</small></span></label>` : ''}
        <label class="chk"><input type="checkbox" id="bf-alert"${F.alert ? ' checked' : ''}><span>Alert me ${sat ? 'when its pictures are ready' : 'to what it hears'}<small>${sat ? 'or when nothing came of it' : F.tool === 'observatory' ? 'each signal that comes on the air in the band' : 'only while this is on'}</small></span></label>
        <label class="f"><span>Name</span><input id="bf-name" maxlength="64" value="${esc(F.name)}"></label></div>
      <div class="bk-foot"><div id="bf-sum" role="status"></div><div class="btns"><button type="submit" class="primary" id="bf-go" disabled>Schedule it</button><button type="button" class="act" id="bf-cancel">Cancel</button></div></div></form></section>`;
    renderWhen(); renderPlan(); renderPasses(); renderDial(); renderLanes(); holdOn();
  }
  function renderDial() {
    const box = $('bf-dial'); if (!box) return;
    const [, , off, why] = AS[F.as] || [], known = F.from && F.from.as === F.as;
    const down = off && F.freq && !known && F.dialled !== F.freq + F.as;
    box.hidden = !off || known; box.innerHTML = off && !known ? `${esc(why)}${down ? ` <button type="button" class="small" id="bf-down">Take off ${off / 1000} kHz</button>` : ''}` : '';
  }
  function renderWhen() {
    if (!$('bf-start')) return;
    const a = document.activeElement;
    if (a !== $('bf-start')) $('bf-start').value = stamp(F.start);
    if (a !== $('bf-end')) $('bf-end').value = stamp(F.start + F.minutes * MIN);
    if (a !== $('bf-min')) $('bf-min').value = F.minutes > 0 ? F.minutes : '';
    $('bf-from').textContent = F.repeat ? 'First from' : 'From'; $('bf-until').textContent = F.repeat ? 'First until' : 'Until';
    const presets = F.tool === 'receiver' ? [15, 30, 60, 90, 120] : [30, 60, 120, 240, 480], own = F.own || !presets.includes(F.minutes);
    const lens = presets.map(m => `<button type="button" data-len="${m}" aria-pressed="${!own && F.minutes === m}">${length(m)}</button>`).join('') + `<button type="button" data-len="own" aria-pressed="${own}">Custom</button>`;
    $('bf-own').hidden = !own;
    if ($('bf-len').dataset.html !== lens) { $('bf-len').innerHTML = lens; $('bf-len').dataset.html = lens; } // drawn anew, they would miss the click that left a field
    const often = ['', 'daily', 'weekly'].includes(F.repeat) ? F.repeat : 'every', n = everyMins(F.repeat);
    for (const b of $('bf-rep').children) b.setAttribute('aria-pressed', String(b.dataset.rep === often));
    $('bf-every').hidden = often !== 'every';
    if (n && !$('bf-every').contains(a)) { $('bf-u').value = n % 60 ? 'm' : 'h'; $('bf-n').value = n % 60 ? n : n / 60; }
    $('bf-stops').hidden = !F.repeat; $('bf-last').hidden = !F.repeat || !F.until; $('bf-stop').value = F.until ? 'at' : '';
    if (a !== $('bf-last')) $('bf-last').value = F.until > 0 ? stamp(F.until) : '';
  }
  // While a task is on, only how long it lasts, until when it repeats and what comes after can change.
  function holdOn() {
    if (F.on) for (const x of $('bkf').querySelectorAll('.blk-sec :is(input, select, button)')) if (!x.closest('#bf-len, #bf-own, #bf-stops, #bf-turns') && !['bf-end', 'bf-last', 'bf-then', 'bf-alert', 'bf-rec', 'bf-name'].includes(x.id)) x.disabled = true;
  }
  // Labs says which radio it would be and what else is on, each time something changes.
  let planTimer = null, planSeq = 0;
  function whenChanged() { renderWhen(); replan(); }
  function replan() { PLAN = PLAN && { ...PLAN, stale: true }; clearTimeout(planTimer); planTimer = setTimeout(plan, 250); renderPlan(); renderLanes(); }
  function request() { // the form as Labs takes it, or null while something is missing
    if (!F?.tool || !F.start || !(F.minutes >= 1) || F.repeat && (!stepOf(F.repeat) || F.until < 0)) return null;
    const b = { name: F.name.trim(), tool: F.tool, settings: Object.fromEntries(Object.entries(F.settings).filter(([, v]) => v)), then: F.then, start: new Date(F.start).toISOString(), minutes: F.minutes, repeat: F.repeat,
      until: F.repeat && F.until ? new Date(F.until).toISOString() : undefined, zone: F.zone || myZone(), radio: F.radio, trigger: F.trigger, alert: F.alert, record: F.tool === 'observatory' && F.record, first: F.ahead ?? undefined };
    if (F.tool === 'receiver') {
      const f = Math.round(parseFloat(F.freq.replace(',', '.')) * 1e6);
      if (!(f > 0) || !F.as) return null;
      Object.assign(b, { freq_hz: f, mode: AS[F.as]?.[1] || F.from?.mode || F.as, decoder: LISTEN.includes(F.as) || !AS[F.as] && F.from?.mode === F.as ? '' : F.as });
      if (F.from && F.from.as === F.as) Object.assign(b, { mode: F.from.mode, low_hz: F.from.low, high_hz: F.from.high, pick_hz: F.from.pick });
    } else {
      if (F.tool === 'observatory' && !F.settings.ranges || F.tool === 'satellites' && !F.settings.satellites) return null;
      if (F.tool === 'satellites') Object.assign(b, { lo_hz: F.lo, hi_hz: F.hi });
      if (!b.name) b.name = autoName();
    }
    return b;
  }
  async function plan() {
    const b = request(), my = ++planSeq;
    if (!b) { PLAN = null; renderPlan(); renderLanes(); return; }
    const [ok, j] = await ask('POST', `/plan${F.id ? `?change=${F.id}` : ''}`, b).catch(e => [false, { error: e.message }]);
    if (my !== planSeq || !F) return;
    PLAN = ok ? j : { problem: j.error, options: PLAN?.options || [], overlaps: [], bad: true };
    renderPlan(); if (!DRAG) renderLanes();
  }
  // Which of the two goes first, when others have the radio at that time.
  function renderTurns() {
    const box = $('bf-turns'), over = sharedNow();
    if (PLAN && !over.length || !PLAN) { box.hidden = true; box.innerHTML = box.dataset.html = ''; return; }
    const first = F.ahead ?? (over.every(o => o.first) ? true : over.some(o => o.first) ? null : false), one = over[0], again = F.repeat || bookingOf(one.id)?.repeat;
    const parts = (receiver, whose) => (receiver ? `, so ${whose} recording comes in parts` : '');
    const say = PLAN.never || over.every(o => o.never) ? '' : first === null ? `It goes first over ${names(over.filter(o => o.first))} and gives way to ${names(over.filter(o => !o.first))}.`
      : first ? `${names(over)} ${over.length > 1 ? 'are' : 'is'} without the radio meanwhile${parts(over.some(o => o.tool === 'receiver'), over.length > 1 ? 'a' : 'its')}.` : `This one is without the radio meanwhile${parts(F.tool === 'receiver', 'its')}.`;
    const never = PLAN.never ? `It would never have the radio: ${names(over.filter(o => !o.first))} would have it all that time.` : over.some(o => o.never) ? `${names(over.filter(o => o.never))} would never have the radio.` : '';
    const html = `<div class="lbl">Overlaps ${esc(names(over))}, ${again || over.length > 1 ? 'first ' : ''}${esc(range(at(one.both.start), at(one.both.end)).replace(/^(Today|Tomorrow)/, x => x.toLowerCase()))}</div>
      <div class="seg full" role="group" aria-label="Which goes first"><button type="button" data-turn="1" aria-pressed="${first === true}">Goes first</button><button type="button" data-turn="" aria-pressed="${first === false}">Gives way</button></div>
      <p class="hint">${esc(say)}${never && !PLAN.stale ? ` <b class="warn">${esc(never)}</b>` : ''}</p>`;
    box.hidden = false;
    if (box.dataset.html === html) return;
    const focus = box.contains(document.activeElement) ? document.activeElement.dataset.turn : null;
    box.innerHTML = box.dataset.html = html;
    if (focus !== null) box.querySelector(`[data-turn="${focus}"]`)?.focus({ preventScroll: true });
  }
  function renderPlan() {
    if (!F || !$('bf-sum')) return;
    const p = PLAN, b = request(), opts = p?.options?.length ? p.options : RADIOS.map(d => ({ radio: d.name, label: radioName(d.name), notes: [] })), got = F.radio || p?.radio || '';
    const focus = document.activeElement?.name === 'bf-radio';
    $('bf-radios').innerHTML = opts.map(o => {
      const no = (o.why || F.on) && o.radio !== F.radio, d = radioOf(o.radio);
      return `<label class="${no ? 'no' : ''}"><input type="radio" name="bf-radio" value="${esc(o.radio)}"${o.radio === got ? ' checked' : ''}${no ? ' disabled' : ''}><b>${esc(o.label)}</b><span class="best">${p && !p.bad && o === opts[0] && !o.why && !o.busy && o.fit !== 'poor' && opts.length > 1 ? 'suits it best' : ''}</span>
        <small>${esc(o.why || o.busy || (o.radio === got && o.notes?.length ? o.notes.join('; ') : antennaOf(d) || (d?.assigned_to ? `with ${toolName(d.assigned_to)}` : 'free')))}</small></label>`;
    }).join('');
    if (focus) $('bf-radios').querySelector('input:checked')?.focus({ preventScroll: true });
    const home = radioOf(got)?.assigned_to, then = $('bf-then');
    const list = [['', home ? `goes back to ${toolName(home)}` : 'is free again'], ...TOOLS.filter(t => !t.radioless && t.status === 'available' && t.id !== home).map(t => [t.id, `stays with ${t.name}`]), ...(home ? [['free', 'is left free']] : [])];
    if (F.then && !list.some(([v]) => v === F.then)) list.push([F.then, F.then === 'free' ? 'is left free' : `stays with ${toolName(F.then)}`]);
    const html = list.map(([v, l]) => `<option value="${esc(v)}">${esc(l)}</option>`).join('');
    if (then.dataset.html !== html) { then.innerHTML = html; then.dataset.html = html; } then.value = F.then;
    $('bf-name').placeholder = autoName();
    // What is about to be booked, in one sentence.
    renderTurns();
    const go = $('bf-go'), over = (p?.overlaps || []).filter(o => !o.shared);
    go.textContent = F.id ? 'Save' : over.length && p.radio ? 'Schedule it alongside' : 'Schedule it';
    go.disabled = !b || !p || p.stale || !p.radio;
    let say = '';
    if (!b) say = !(F.minutes >= 1) ? 'Say how long it lasts: it ends after it starts.' : F.repeat && !stepOf(F.repeat) ? 'Say how often it repeats.' : F.repeat && F.until < 0 ? 'Say until when it repeats.' : F.tool === 'receiver' ? 'Say which frequency, and what to receive it as.' : F.tool === 'observatory' ? 'Say which band to watch.' : 'Pick a pass.';
    else if (p?.problem) say = `<span class="bad">${esc(cap(p.problem))}.</span>`;
    else if (got) {
      const does = { receiver: () => `${LISTEN.includes(F.as) ? 'records' : 'records and decodes'} <b>${esc(mhz(b.freq_hz))}</b>`, observatory: () => `${F.record ? 'watches and records' : 'watches'} <b>${esc(what({ tool: 'observatory', settings: F.settings }))}</b>`, satellites: () => `records <b>${esc(F.pass?.name || F.name)}</b>` }[F.tool] || (() => `is with <b>${esc(toolName(F.tool))}</b>`);
      say = `<p class="sum"><b>${esc(radioName(got))}</b> ${does()} ${esc(range(F.start, F.start + F.minutes * MIN).replace(/^(Today|Tomorrow)/, x => x.toLowerCase()))}${F.repeat ? `, ${repeats(F.repeat)}${p?.times ? `, ${p.times === 1 ? 'only once' : `${p.times.toLocaleString()} times`}` : ''}` : ''}, then ${esc(list.find(([v]) => v === F.then)?.[1] || '')}.</p>`
        + (F.repeat && p?.times > 1 ? `<p class="sum">The last is ${esc(range(at(p.last.start), at(p.last.end)).replace(/^(Today|Tomorrow)/, x => x.toLowerCase()))}.</p>` : F.repeat && !F.until ? '<p class="sum">It goes on until someone stops it.</p>' : '')
        + (over.length ? `<p class="sum">At the same time: ${over.map(o => `“${esc(o.name)}” on ${esc(radioName(o.radio))}`).join(', ')}.</p>` : '');
    }
    if ($('bf-sum').innerHTML !== say) $('bf-sum').innerHTML = say;
    for (const f of fieldsOf(F.tool)) { const el = $('side').querySelector(`[data-f="${CSS.escape(f.key)}"]`); if (el) el.hidden = !fieldWhen(f); }
  }

  // The passes to come, whether or not Satellites has a radio now.
  const sims = () => RADIOS.length > 0 && RADIOS.every(d => d.driver === 'diphysim');
  async function loadPasses() {
    const q = new URLSearchParams({ hours: 36, min_el: 10 }), mine = F;
    if (F.group) q.set('satellites', F.group); if (sims()) q.set('sim', 1); if (F.settings.location) q.set('location', F.settings.location);
    try { F.passes = await getJSON('/tools/satellites/api/upcoming?' + q); } catch (e) { mine.passes = { passes: [], error: true }; }
    if (F === mine) renderPasses();
  }
  function renderPasses() {
    const box = $('bf-passes'); if (!box) return;
    const p = F.passes, groups = [...(F.about && F.sat ? [[F.sat, F.about.name || 'This one']] : []), ['', 'Weather'], ['weather-l', 'Weather, L band'], ['amateur', 'Amateur and ISS']];
    const scroll = box.querySelector('.passes-l')?.scrollTop || 0;
    box.innerHTML = (sims() && !F.sat ? '' : `<div class="picks" role="group" aria-label="Satellites" style="margin-bottom:8px">${groups.map(([v, l]) => `<button type="button" data-group="${v}" aria-pressed="${F.group === v}">${l}</button>`).join('')}</div>`)
      + (!p ? '<p class="hint">Working out the passes…</p>' : p.error ? '<p class="hint">The passes could not be read. Is Satellites running?</p>'
      : p.need_location ? `<label class="f"><span>Where your antenna is</span><input id="bf-loc" placeholder="52.31, 4.77" autocomplete="off"></label><p class="hint">Latitude and longitude, to predict the passes. Enter shows them.</p>`
      : p.passes.length ? `<ul class="passes-l">${p.passes.map((x, i) => `<li><button type="button" data-pass="${i}" aria-pressed="${F.pass?.norad === x.norad && F.pass?.aos === x.aos}"><b>${esc(x.name)}</b><span class="el">${Math.round(x.max_el)}° up</span><small>${esc(range(at(x.aos), at(x.los)))}</small><small>${x.max_el >= 40 ? 'high' : x.max_el >= 20 ? 'fair' : 'low'}</small></button></li>`).join('')}</ul>`
      : p.unknown ? '<p class="hint">Satellites does not know their orbits yet: it fetches them, or takes them under Satellites → Elements.</p>'
      : '<p class="hint">None passes over in the next day and a half.</p>');
    const l = box.querySelector('.passes-l'); if (l) l.scrollTop = scroll;
  }
  function takePass(x) {
    const start = Math.max(Math.floor(at(x.aos) / MIN) * MIN, Math.floor(Date.now() / MIN) * MIN), end = Math.ceil(at(x.los) / MIN) * MIN + MIN; // a minute more, to finish the file
    F.settings = { ...F.settings, satellites: String(x.norad), min_elevation: '0' }; // this pass, however low
    Object.assign(F, { pass: x, lo: x.downlink.freq, hi: x.downlink.freq, start, minutes: Math.round((end - start) / MIN), repeat: '' });
    show(start); renderPasses(); whenChanged();
  }
  async function submit() {
    const b = request(); if (!b || !PLAN || $('bf-go').disabled) return;
    $('bf-go').disabled = true;
    const body = { ...b, radio: PLAN.radio, accept: PLAN.overlaps.map(o => o.id) }, id = F.id; // the radio and the overlaps are those shown
    const [ok, j] = await ask(id ? 'PUT' : 'POST', id ? '/' + id : '', body).catch(e => [false, { error: e.message }]);
    if (!F) return;
    if (!ok) { PLAN = j.plan || { problem: j.error, options: PLAN.options, overlaps: [], bad: true }; renderPlan(); return; }
    BOOKINGS = [...BOOKINGS.filter(x => x.id !== j.id), j]; // known at once: one that is not would count as deleted
    F = null; PLAN = null; SEL = j.next ? { booking: j.id, start: at(j.next.start) } : null;
    await Promise.all([load(), loadWatches()]);
    toast(`${id ? 'Saved' : 'Scheduled'}: “${j.name}” on ${radioName(j.radio)}, ${range(at(j.next.start), at(j.next.end))}`);
  }

  // ---------------------------------------------------------------- toast
  let toastTimer = null, toastDo = [];
  function toast(text, action, bad) { // action: [label, what it does], or several of them
    const acts = !action ? [] : Array.isArray(action[0]) ? action : [action];
    const t = $('bk-toast'); clearTimeout(toastTimer); toastDo = acts.map(x => x[1]);
    t.className = 'toast' + (bad ? ' bad' : ''); t.innerHTML = `<span>${esc(cap(text))}</span>${acts.map(([l], i) => `<button type="button" class="small" data-i="${i}">${esc(l)}</button>`).join('')}`; t.hidden = false;
    toastTimer = setTimeout(() => { t.hidden = true; }, action ? 9000 : 5000);
  }

  // ---------------------------------------------------------------- events
  function wire() {
    const side = $('side'), body = $('tl-body');
    $('bk-toast').addEventListener('click', e => { const x = e.target.closest('button'); if (x) { $('bk-toast').hidden = true; toastDo[x.dataset.i]?.(); } });
    $('bk-new').onclick = () => { if (leave()) openForm(); };
    $('tl').querySelector('.tl-bar').addEventListener('click', e => {
      const b = e.target.closest('button'); if (!b) return;
      if (b.dataset.go !== undefined) { FROM = +b.dataset.go ? from() + +b.dataset.go * SPAN * HOUR / 2 : null; render(); load(); }
      if (b.dataset.span) { const mid = FROM === null ? null : from() + SPAN * HOUR / 2; SPAN = +b.dataset.span; keep('span', SPAN); if (mid) FROM = Math.round((mid - SPAN * HOUR / 2) / HOUR) * HOUR; render(); load(); }
      if (b.dataset.zone !== undefined) { ZONE = b.dataset.zone; keep('zone', ZONE); render(); if (F) { renderForm(); replan(); } }
    });
    body.addEventListener('pointerdown', down);
    body.addEventListener('change', e => { const s = e.target.closest('[data-else]'); if (s) { s.blur(); give(s.dataset.else, s.value); } });
    body.addEventListener('focusout', e => { if (e.target.dataset?.else !== undefined) setTimeout(renderLanes); });
    body.addEventListener('click', e => { // keyboard, touch, and blocks that do not move
      const tag = e.target.closest('[data-tag]'); if (tag) return Diphy.radios();
      const s = slotUnder(e);
      if (s && (e.detail === 0 || e.pointerType === 'touch' || e.target.closest('[data-series]') || stateOf(s)[0] !== 'next')) select(s);
    });
    body.addEventListener('pointermove', e => { if (DRAG || e.pointerType === 'touch') return; const s = slotUnder(e); s ? tip(s, e.clientX, e.clientY) : tip(null); });
    body.addEventListener('pointerleave', () => { if (!DRAG) tip(null); });
    let wheel = null, drawn = 0; // drawn: once a frame, however many events a trackpad sends
    body.addEventListener('wheel', e => { if (Math.abs(e.deltaX) <= Math.abs(e.deltaY) || DRAG) return; e.preventDefault(); FROM = from() + e.deltaX / Math.max(200, body.clientWidth - 196) * SPAN * HOUR; drawn ||= requestAnimationFrame(() => { drawn = 0; renderBar(); renderLanes(); }); clearTimeout(wheel); wheel = setTimeout(load, 250); }, { passive: false });
    addEventListener('resize', () => { renderLanes(); });
    addEventListener('keydown', e => { if (e.key !== 'Escape' || MODE === 'edit' && e.target.closest?.('#pane')) return; if (DRAG) return cancel(); if (e.defaultPrevented || document.querySelector('dialog[open], .radios-sheet:not([hidden])')) return; if (MODE === 'edit') { leaveEdit(); return; } if (F) { if (leaveForm()) closeForm(); } else if (SEL) { SEL = null; render(); } });
    addEventListener('beforeunload', e => { if (F && dirty()) e.preventDefault(); });

    side.addEventListener('click', e => {
      const b = e.target.closest('button'); if (!b) return;
      if (b.dataset.open) return select(slotAt(b.dataset.open));
      if (b.dataset.do) return act(b.dataset.do);
      if (b.dataset.watch) return pick({ watch: +b.dataset.watch });
      if (b.dataset.booking) return pick({ booking: +b.dataset.booking });
      if (b.dataset.more !== undefined) { MORE = true; return renderSide(); }
      if (b.dataset.fill) { const r = restOf(radioOf(b.dataset.fill), slotsOn(b.dataset.fill)).find(x => !x[2]), a = Math.max(nextQuarter(), r[0]); return openForm({ radio: b.dataset.fill, start: a, minutes: Math.min(60, Math.max(5, (r[1] - a) / MIN)) }); }
      if (b.dataset.give) { const s = body.querySelector(`[data-else="${CSS.escape(b.dataset.give)}"]`); s.focus(); try { s.showPicker(); } catch { /* it has the focus */ } return; }
      if (!F) return;
      if (b.id === 'bf-all') { const a = F.about; F = null; PLAN = null; render(); return window.openForm(null, a || {}); }
      if (b.dataset.tool) { F.tool = b.dataset.tool; F.settings = {}; Object.assign(F, F.about && ways(F.about).get(F.tool)?.form); if (F.tool === 'receiver') F.minutes = Math.min(F.minutes, 240); renderForm(); replan(); if (F.tool === 'satellites') loadPasses(); side.querySelector('.blk-sec input, .blk-sec select')?.focus({ preventScroll: true }); return; }
      if (b.id === 'bf-tool') { F.tool = ''; F.settings = {}; F.pass = null; F.group = F.sat = ''; F.passes = null; PLAN = null; renderForm(); side.querySelector('.tools button:not(:disabled)')?.focus(); return; }
      if (b.id === 'bf-cancel') return closeForm();
      if (b.id === 'bf-x') { if (leaveForm()) closeForm(); return; }
      if (b.dataset.len === 'own') { F.own = true; renderWhen(); $('bf-min').select(); return; }
      if (b.dataset.len) { F.own = false; F.minutes = +b.dataset.len; whenChanged(); return; }
      if (b.dataset.rep === 'every') { // starts from the first of these that leaves room for its length
        if (!everyMins(F.repeat)) F.repeat = [1, 2, 3, 4, 6, 12, 24, 48].find(h => h * 60 > F.minutes) + 'h';
        whenChanged(); $('bf-n').select(); return;
      }
      if (b.dataset.turn !== undefined) { F.ahead = !!b.dataset.turn; replan(); return; }
      if (b.dataset.rep !== undefined) { F.repeat = b.dataset.rep; whenChanged(); return; }
      if (b.dataset.band) { F.settings.ranges = toRanges(b.dataset.band); $('bf-band').value = b.dataset.band; bandPicks(); replan(); return; }
      if (b.dataset.pass) return takePass(F.passes.passes[+b.dataset.pass]);
      if (b.dataset.group !== undefined) { F.group = b.dataset.group; F.passes = null; renderPasses(); loadPasses(); return; }
      if (b.id === 'bf-down') { F.freq = String(inMHz(parseFloat(F.freq.replace(',', '.')) * 1e6 - AS[F.as][2])); F.dialled = F.freq + F.as; $('bf-freq').value = F.freq; renderDial(); replan(); $('bf-freq').focus(); }
    });
    const bandPicks = () => side.querySelectorAll('[data-band]').forEach(x => x.setAttribute('aria-pressed', String(toRanges(x.dataset.band) === F.settings.ranges)));
    side.addEventListener('toggle', e => { if (F && e.target.id === 'bf-more') F.more = e.target.open; }, true);
    const input = e => {
      if (e.target.id === 'bk-find') { FIND = e.target.value.trim(); return renderSide(); }
      if (!F) return;
      // Leaving a field says once more what was typed in it. That plans nothing anew: it would take
      // the click on "Schedule it" that left the field.
      const t = e.target, was = JSON.stringify(plain()), changed = () => { if (JSON.stringify(plain()) !== was) replan(); };
      if (t.dataset.set) { F.settings[t.dataset.set] = t.type === 'checkbox' ? String(t.checked) : t.value.trim(); if (t.dataset.set === 'location' && F.tool === 'satellites' && e.type === 'change') loadPasses(); return changed(); }
      if (t.name === 'bf-radio') { F.radio = t.value; return changed(); }
      const every = () => { const v = parseFloat($('bf-n').value.replace(',', '.')), m = Math.round(v * ($('bf-u').value === 'h' ? 60 : 1)); F.repeat = m > 0 ? `${m}m` : 'every'; }; // 'every': not said yet
      const set = { 'bf-min': () => { F.own = true; F.minutes = Math.round(parseFloat(t.value.replace(',', '.'))) || 0; renderWhen(); }, 'bf-n': every, 'bf-u': every,
        // A day of one that is on many times a day, a week of a daily one, four of a weekly one: from its start, or from now.
        'bf-stop': () => { if (!t.value !== !F.until) { const day = stepOf(F.repeat) || HOUR; F.until = t.value ? Math.max(F.start, Date.now() - Date.now() % MIN) + (day < DAY ? DAY : day < 7 * DAY ? 7 * DAY : 28 * DAY) : 0; } renderWhen(); },
        'bf-last': () => { F.until = unstamp(t.value) || -1; }, 'bf-freq': () => { F.freq = t.value.trim(); renderDial(); }, 'bf-as': () => { F.as = t.value; renderDial(); }, 'bf-trig': () => { F.trigger = t.checked ? 'signal' : 'time'; },
        'bf-band': () => { F.settings.ranges = toRanges(t.value); bandPicks(); }, 'bf-then': () => { F.then = t.value; }, 'bf-alert': () => { F.alert = t.checked; }, 'bf-rec': () => { F.record = t.checked; }, 'bf-name': () => { F.name = t.value; },
        // Moving the start keeps the length; the end sets it.
        'bf-start': () => { const v = unstamp(t.value); if (v) { F.start = v; renderWhen(); if (e.type === 'change') show(v); } }, 'bf-end': () => { const v = unstamp(t.value); if (v) { F.minutes = Math.round((v - F.start) / MIN); renderWhen(); } } }[t.id];
      if (set) { set(); changed(); }
    };
    side.addEventListener('input', input); side.addEventListener('change', input);
    side.addEventListener('keydown', e => { if (e.target.id === 'bf-loc' && e.key === 'Enter') { e.preventDefault(); F.settings.location = e.target.value.replace(/\s/g, ''); F.passes = null; renderPasses(); loadPasses(); } });
    side.addEventListener('submit', e => { e.preventDefault(); submit(); });
  }

  // What a task can be made about, from the Logbook or another page: { query, name, … }, the filters
  // of one entry, several, or a range. ways gives the tools that suit it, the best first, each with
  // what the form starts from (form) and that in words (say).
  function ways(about) {
    const p = new URLSearchParams(about.query), out = new Map(), es = entitiesOf(p).map(id => ENTITIES.get(String(id))).filter(Boolean);
    const one = k => { const v = list(p.get(k)); return v.length === 1 && !v[0].startsWith('!') ? v[0] : ''; };
    const receive = (hz, how) => { const [mode, dec] = (how || '').split('+'), form = about.tuned || tuned(hz, mode, dec); out.set('receiver', { form, say: [mhz(hz), AS[form.as]?.[0]].filter(Boolean).join(', ') }); };
    // A signal alone is watched with a little room around it, and ranges that meet are one.
    const watch = rs => {
      const wide = rs.map(([lo, hi]) => { const m = (lo + hi) / 2, h = Math.max((hi - lo) / 2, 1e5); return [Math.max(0, m - h), m + h]; }).sort((x, y) => x[0] - y[0]), met = [];
      for (const [lo, hi] of wide) { const l = met.at(-1); if (l && lo <= l[1]) l[1] = Math.max(l[1], hi); else met.push([lo, hi]); }
      if (!met.length || met.length > 12) return;
      const form = banded(met);
      out.set('observatory', { form, say: met.length > 2 ? `${met.length} bands` : what(form) });
    };
    const radioed = [], others = [];
    for (const e of es) {
      const a = Heard.attrsOf(e), lo = +a.lo_hz, hi = +a.hi_hz, f = e.freq_hz, w = +a.bandwidth_hz || 0;
      if (e.kind === 'band' && hi > lo) radioed.push([lo, hi]);
      else if (['receiver', 'observatory'].includes(e.source) && f) { if (es.length === 1) receive(f, Heard.mode(e.name, a, f)); radioed.push([f - w / 2, f + w / 2]); }
      else others.push(e);
    }
    for (const e of others) {
      const norad = Heard.attrsOf(e).norad, sat = es.length === 1 && e.source === 'satellites' && norad ? String(norad) : '';
      if (takesRadio(e.source)) out.set(e.source, { form: sat ? { group: sat, sat } : {}, say: sat ? 'its next passes' : JOB[e.source]?.[1] });
    }
    const lo = +p.get('lo'), hi = +p.get('hi'), id = one('source') || TOOLS.find(t => t.hears?.includes(one('kind')))?.id;
    if (!es.length && lo > 0 && hi > lo) {
      const fm = lo > 87e6 && hi < 108.5e6;
      if (hi - lo <= (fm ? 25e4 : 3e4)) receive((lo + hi) / 2, fm ? 'wfm' : '');
      radioed.push([lo, hi]);
    } else if (!es.length && takesRadio(id)) out.set(id, { form: {}, say: JOB[id]?.[1] });
    watch(radioed);
    return out;
  }
  // What the form is about, with the tasks that are on it already.
  function aboutHTML() {
    const { name, query } = F.about, ids = entitiesOf(query), e = ids.length === 1 && ENTITIES.get(ids[0]);
    const hz = e && e.kind !== 'band' && ['receiver', 'observatory'].includes(e.source) ? e.freq_hz : 0;
    const row = (k, id, n, sub) => `<button type="button" class="row" data-${k}="${id}"><span class="sdot" aria-hidden="true"></span><span class="nm">${esc(n)}</span><span class="n"></span><span class="sub">${esc(sub)}</span></button>`;
    const on = ids.length !== 1 ? [] : [...always().filter(w => entitiesOf(w.query).includes(ids[0])).map(w => row('watch', w.id, w.name, w.paused ? 'Paused' : 'All the time')),
      ...BOOKINGS.filter(b => hz && b.next && b.tool === 'receiver' && Math.abs(b.freq_hz - hz) <= 5e3).map(b => row('booking', b.id, b.name, `${range(at(b.next.start), at(b.next.end))}${b.repeat ? ', ' + repeats(b.repeat) : ''}`))];
    return `<div class="about"><b>${esc(name || cap(describe(query)))}</b>${e ? `<small>${esc(cap(entFacts(e)))}</small>` : ''}</div>
      ${on.length ? `<div class="agenda on-it"><p class="lbl">On it already</p>${on.join('')}</div>` : ''}<p class="lead" style="margin-bottom:10px">What should ${on.length ? 'the new task' : 'it'} do?</p>`;
  }
  // Asks what to do about something: everything a task can do, with what is known filled in.
  function planFor(about) { const name = (about.name || '').slice(0, 64); openForm({ about: { ...about, name }, name, alert: !!about.alert }); }
  // Goes straight to the way that suits a task that looks all the time, when nothing hears it.
  function schedule(query, name) {
    const about = { query, name }, [tool, way] = [...ways(about)][0] || ['', {}];
    openForm({ about, name, ...way.form, tool });
  }

  // ---------------------------------------------------------------- in and out
  async function open(p) {
    shell(); wire(); render();
    setInterval(() => { if (!DRAG && !document.hidden) load(); }, 5000); setInterval(() => { if (!document.hidden) loadPlanned(); }, 6e4);
    document.addEventListener('visibilitychange', () => { if (!document.hidden && !DRAG) { load(); loadPlanned(); } });
    await load(); loadPlanned();
    // From another page: ?book=<tool>, with what is tuned there. The address goes back to plain, so a reload does not make it twice.
    const tool = p.get('book');
    if (tool === null) return;
    history.replaceState(null, '', location.pathname);
    const o = { tool: takesRadio(tool) ? tool : '' }, hz = +p.get('f');
    if (tool === 'receiver' && hz > 0) {
      o.about = { query: `lo=${Math.round(hz) - 5000}&hi=${Math.round(hz) + 5000}`, name: '' }; // for Something else
      const word = k => (p.get(k) || '').toLowerCase(), hzOf = k => Math.round(+p.get(k)) || 0;
      Object.assign(o, o.about.tuned = tuned(hz, word('mode'), word('dec'), hzOf('low'), hzOf('high'), hzOf('pick')));
    }
    if (tool === 'observatory' && +p.get('hi') > +p.get('lo')) Object.assign(o, banded([[+p.get('lo'), +p.get('hi')]]));
    if (p.get('name')) o.name = p.get('name').slice(0, 64);
    openForm(o);
  }
  return { open, select: pick, openAt: select, plan: planFor, about: () => !!F?.about, stateOf, made, facts, range, hm, radioName, icon, logbook: id => { const b = bookingOf(id); return b ? whereTo(b, ' class="act"') : ''; }, bookings: () => BOOKINGS, refresh() { if (LOADED && !DRAG) { renderLanes(); renderSide(); } } };
})();
