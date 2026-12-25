// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Labs UI kit: the radios menu, over any page. R opens it (diphy.js loads this file the
// first time), and so do the home page's radios pill and card. It shows what the radios cover,
// which tool uses each one (with the switch to give it to another), the radio hosts and the
// server. A tool's own radios pill stays in its header for the radios it has connected; this is
// the shortcut to change who uses what without going home first.
//   Radios.open({ want })   the menu, with the tool `want` proposed on every radio (default: this page's tool)
//   Radios.close() / Radios.toggle() / Radios.isOpen()
// Every change it loads is sent to the page as a 'diphy:radios' event ({ devices, hosts }).
(function () {
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const getJSON = async url => { const r = await fetch(url, { cache: 'no-store' }); if (!r.ok) throw new Error(r.status + ' ' + url); return r.json(); };
  async function send(method, url, body) {
    const r = await fetch(url, { method, headers: body ? { 'Content-Type': 'application/json' } : {}, body: body ? JSON.stringify(body) : undefined });
    if (!r.ok) {
      let msg = r.status + '';
      try { msg = (await r.json()).error || msg; } catch { /* not JSON */ }
      throw new Error(msg);
    }
    return r.status === 204 ? null : r.json();
  }
  function fmtF(hz) {
    if (!hz) return '';
    if (hz >= 1e9) return +(hz / 1e9).toFixed(4) + ' GHz';
    if (hz >= 1e6) return +(hz / 1e6).toFixed(3) + ' MHz';
    if (hz >= 1e3) return +(hz / 1e3).toFixed(1) + ' kHz';
    return Math.round(hz) + ' Hz';
  }
  function ago(t) {
    const s = (Date.now() - new Date(t).getTime()) / 1000;
    if (!(s >= 0)) return '';
    return s < 60 ? `${s | 0}s ago` : s < 3600 ? `${(s / 60) | 0}m ago` : s < 86400 ? `${(s / 3600) | 0}h ago` : `${(s / 86400) | 0}d ago`;
  }
  function dur(s) {
    return s < 3600 ? `${(s / 60) | 0}m` : s < 86400 ? `${(s / 3600) | 0}h ${((s % 3600) / 60) | 0}m` : `${(s / 86400) | 0}d ${((s % 86400) / 3600) | 0}h`;
  }
  function parseFreq(t) {
    const m = /^\s*([0-9]*\.?[0-9]+)\s*([kmg]?)/i.exec(t || '');
    return m ? +m[1] * ({ k: 1e3, m: 1e6, g: 1e9 }[m[2].toLowerCase()] || 1) : NaN;
  }
  // Log position of f across 500 kHz – 2 GHz, in %.
  const covPct = f => Math.min(1, Math.max(0, Math.log(f / 5e5) / Math.log(2e9 / 5e5))) * 100;

  let TOOLS = [], RADIOS = [], HOSTS = [], ANTENNAS = [];
  const openDetails = new Set();   // keep disclosures (command, settings, connect) open across refreshes
  let showPast = false;            // radios a tool attached once (old scanners, agents) and that are gone
  let wantFor = null;              // the tool proposed on every radio until the menu closes
  const toolOf = id => TOOLS.find(t => t.id === id);
  const toolName = id => toolOf(id)?.name || id;
  // The tool whose page this is, when it drives radios: proposed when R opens the menu here.
  const toolHere = () => TOOLS.find(t => !t.radioless && t.path && t.path !== '/' && location.pathname.startsWith(t.path))?.id || null;

  // A radio's setting for the tool it is assigned to: the user's value, else the tool's default.
  function settingOf(d, key) {
    const set = d.settings ? JSON.parse(d.settings) : {};
    if (set[key]) return set[key];
    const f = (toolOf(d.assigned_to)?.radio_settings || []).find(x => x.key === key);
    return f?.defaults?.[d.driver] ?? f?.defaults?.['*'] ?? '';
  }

  // The tool that may use a radio now: the one it is lent to for a booking, else its own.
  const userOf = d => d.loan?.tool || d.assigned_to;
  const clock = t => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });

  // "144M-148M, 430M-440M" as ranges in Hz.
  const parseRanges = s => (s || '').split(',').map(r => r.split('-').map(parseFreq)).filter(([lo, hi]) => lo < hi).map(([lo, hi]) => ({ lo, hi }));

  // Where a radio's antenna works: the operator's ranges, else its type's. Null when it has no tag.
  function antennaRanges(d) {
    const t = ANTENNAS.find(a => a.id === d.antenna);
    if (!t) return null;
    const own = parseRanges(d.antenna_ranges);
    return own.length ? own : t.ranges || [];
  }
  // Said on the radio when its antenna works nowhere its tool listens.
  function antennaWarning(d, segs) {
    const rs = antennaRanges(d);
    if (!rs?.length || !segs.length || d.status?.lo && d.connected || segs.some(s => rs.some(r => s.lo <= r.hi && r.lo <= s.hi))) return '';
    return `Its antenna works at ${rs.map(r => `${fmtF(r.lo)} – ${fmtF(r.hi)}`).join(', ')}, not where ${toolName(d.assigned_to)} listens.`;
  }

  // The ranges a radio covers: what its tool sweeps, or its attached scanner's segments.
  function rangesOf(d) {
    if (d.host_id) {
      if (!d.assigned_to) return [];
      if (d.status?.lo && d.status?.hi && d.connected) return [{ lo: d.status.lo, hi: d.status.hi }]; // tuned freely (the Receiver)
      return parseRanges(settingOf(d, 'ranges') || toolOf(d.assigned_to)?.covers);
    }
    try { return JSON.parse(d.config || '{}').segments || []; } catch { return []; }
  }

  // A radio's state as [dot class, label]. Only a connected radio (one that answers)
  // counts as in use; a lease on an unplugged radio is just waiting for it.
  function radioState(d) {
    const st = d.status, L = d.lease;
    if (!d.online) return ['offline', 'offline'];
    const user = userOf(d);
    if (d.host_id && L && L.holder !== user) return ['starting', user ? `switching to ${toolName(user)}…` : 'releasing…'];
    if (d.host_id && !L) {
      if (!user) return ['free', 'free for other apps'];
      if (!toolOf(user) || toolOf(user).status !== 'available') return ['stopped', `${toolName(user)} not running`];
      if (st?.state === 'waiting') return ['backoff', 'waiting'];
      return ['starting', `starting in ${toolName(user)}…`];
    }
    if (!d.connected) {
      if (st?.state === 'starting') return ['starting', 'connecting…'];
      if (st?.state === 'waiting') return ['backoff', 'waiting'];
      if (st?.state === 'backoff' && st.error) return ['backoff', 'failed, trying again'];
      return [L ? 'backoff' : 'stopped', 'not connected'];
    }
    if (st) return [st.state, st.state];
    return L ? ['leased', 'leased'] : ['free', 'connected · free'];
  }

  // ---------------------------------------------------------------- the sheet
  let el = null, sheet = null, back = null, timers = [];
  const $ = id => sheet.querySelector('#rad-' + id);
  const CLOSE = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>';

  function make() {
    el = document.createElement('div');
    el.className = 'radios-modal';
    el.hidden = true;
    el.innerHTML = `<div class="radios-sheet" role="dialog" aria-modal="true" aria-labelledby="rad-title">
      <div class="radios-head"><h2 id="rad-title">Radios</h2><span class="h4-note" id="rad-summary"></span>
        <button type="button" class="radios-x" title="Close (Esc or R)" aria-label="Close the radios">${CLOSE}</button></div>
      <section>
        <h4>Coverage</h4>
        <div id="rad-coverage"></div>
      </section>
      <section>
        <h4>Radios <span class="h4-note">pick the tool that uses each one</span></h4>
        <div id="rad-list" class="rad-col"><span class="hint">Waiting for the server…</span></div>
      </section>
      <section>
        <h4>Radio hosts <span class="h4-note">computers running SoapySDRServer</span></h4>
        <div id="rad-hosts" class="rad-col"></div>
        <form id="rad-host-add" class="host-add" autocomplete="off">
          <input name="name" placeholder="Name (e.g. Shack Pi)" aria-label="Host name" spellcheck="false">
          <input name="address" placeholder="host:55132" aria-label="Host address" required spellcheck="false">
          <button type="submit">Add</button>
        </form>
      </section>
      <section>
        <h4>Server</h4>
        <div class="stats" id="rad-stats"></div>
        <div class="status-line" id="rad-status"><i class="dot"></i><span>Checking…</span></div>
      </section>
    </div>`;
    document.body.append(el);
    sheet = el.firstElementChild;
    wire();
  }

  async function load(force) {
    // Never wipe a field being edited.
    if (!force && sheet.contains(document.activeElement) && document.activeElement.matches('input, select, textarea')) return;
    try {
      const [{ groups, tools }, { devices }, { hosts }, { antennas }] = await Promise.all([
        getJSON('/api/labs/tools'), getJSON('/api/labs/devices'), getJSON('/api/labs/hosts'),
        ANTENNAS.length ? { antennas: ANTENNAS } : getJSON('/api/labs/antennas')]);
      ANTENNAS = antennas;
      TOOLS = groups.flatMap(g => tools.filter(t => t.group === g));
      RADIOS = devices; HOSTS = hosts;
      changed();
    } catch { $('list').innerHTML = '<span class="hint">Server not reachable.</span>'; return; }
    render();
  }
  // The page hears of every change (the home page's cards and pill follow it).
  const changed = () => document.dispatchEvent(new CustomEvent('diphy:radios', { detail: { devices: RADIOS, hosts: HOSTS } }));

  function render() {
    const past = RADIOS.filter(d => !d.host_id && !d.online);
    const devices = showPast ? RADIOS : RADIOS.filter(d => d.host_id || d.online);
    const pastBtn = past.length ? `<button type="button" class="linkish" data-past>${showPast ? 'Hide' : 'Show'} ${past.length} radio${past.length === 1 ? '' : 's'} no longer attached</button>` : '';
    const conn = devices.filter(d => d.connected), inUse = conn.filter(d => d.lease);
    $('summary').textContent = devices.length ? `${conn.length} connected · ${inUse.length} in use` : '';
    renderHosts();
    if (!devices.length) {
      $('coverage').innerHTML = '<span class="hint">No radios.</span>';
      $('list').innerHTML = '<span class="hint">No radios yet. Add a radio host below (a computer running SoapySDRServer).</span>' + pastBtn;
      return;
    }

    // Coverage map: one bar per radio, the ranges its tool sweeps placed on the log axis.
    $('coverage').innerHTML = devices.map(d => {
      const [cls, label] = radioState(d), segs = rangesOf(d), cur = d.status && d.connected ? d.status.segment : -1;
      return `<div class="cov-row"><span title="${esc(d.label || d.name)}: ${esc(label)}">${esc(d.label || d.name)}</span>
        <div class="cov-bar ${esc(cls)}">${segs.map((g, i) =>
          `<i class="${i === cur ? 'cur' : ''}" style="left:${covPct(g.lo)}%;width:${Math.max(0.6, covPct(g.hi) - covPct(g.lo))}%"
            data-range="${fmtF(g.lo)} to ${fmtF(g.hi)}"></i>`).join('')}</div></div>`;
    }).join('') + `<div class="cov-axis">${[5e5, 1e7, 1e8, 2e9].map(f => `<span style="left:${covPct(f)}%">${fmtF(f)}</span>`).join('')}</div>`;
    if (covHover) showCovTips($('coverage').querySelector('.cov-bar:hover'));   // the redraw replaced the hovered bar

    // Only tools that drive radios can be given one (not the Logbook or Exposure, which read other tools' data).
    const tools = TOOLS.filter(t => t.status !== 'planned' && !t.radioless);
    // Its reason stays until a radio is given to it; then the radio's own card says how it is starting.
    const want = toolOf(wantFor), wantWhy = want && !RADIOS.some(d => d.assigned_to === wantFor) && window.Diphy?.toolState(want, RADIOS)[2];
    const used = document.activeElement?.closest?.('[data-assign] button[data-use]');
    const focusAt = used && sheet.contains(used) && [used.closest('[data-assign]').dataset.assign, used.dataset.use];
    $('list').innerHTML = (wantWhy ? `<p class="want-note"><b>${esc(want.name)}</b>: ${esc(wantWhy)}</p>` : '') + devices.map(d => {
      const L = d.lease, st = d.connected || ['waiting', 'backoff'].includes(d.status?.state) ? d.status : null; // not connected: why not
      const [cls, label] = radioState(d);
      const segs = rangesOf(d), seg = st && d.connected ? segs[st.segment] : null;
      const seen = d.last_seen && !d.last_seen.startsWith('0001') ? ago(d.last_seen) : '';
      const useBtn = (id, name, extra = '', title = '') => `<button type="button" data-use="${esc(id)}" aria-pressed="${(d.assigned_to || '') === id}"
          class="${extra}${id && id === wantFor ? ' want' : ''}" title="${esc(title || name)}">${esc(name)}</button>`;
      const assign = d.host_id ? `<div class="use"><span class="lbl" id="rad-use-${esc(d.name)}">Used by</span>
        <div class="use-seg" role="group" aria-labelledby="rad-use-${esc(d.name)}" data-assign="${esc(d.name)}">
          ${tools.map(t => useBtn(t.id, t.name, t.status === 'available' ? '' : 'off',
            t.status === 'available' ? `Give this radio to ${t.name}` : `${t.name} (not running)`)).join('')}
          ${useBtn('', 'Free', 'free', 'Nobody: free for other apps (SDR++, GQRX, rtl_433…)')}
        </div></div>` : '';
      const facts = [
        d.host_id ? null : ['Attached to', `<span class="holder">${esc(toolName(d.owner) || 'a tool')}</span>`],
        d.loan ? ['On a watch', `${esc(d.loan.job.name)} · until ${esc(clock(d.loan.until))}` +
          (d.assigned_to && d.assigned_to !== d.loan.tool ? `, then back to ${esc(toolName(d.assigned_to))}` : '')] : null,
        L ? ['Held by', `<span class="holder">${esc(toolName(L.holder))}</span> · ${esc(L.mode)} · ` +
          (d.connected || st?.state === 'backoff' && st.error ? `since ${esc(new Date(L.since).toLocaleTimeString())}` : 'waiting for the radio')] : null,
        seg ? ['Now', esc(`${fmtF(seg.lo)} – ${fmtF(seg.hi)}` + (segs.length > 1 ? ` · range ${st.segment + 1} of ${segs.length}` : ''))]
          : segs.length ? [d.host_id && toolOf(d.assigned_to)?.covers ? 'Listens on' : 'Sweeps', esc(segs.map(g => `${fmtF(g.lo)} – ${fmtF(g.hi)}`).join(', '))] : null,
        st && d.connected ? ['Data', st.rows ? esc(`${st.rows.toLocaleString()} ${st.unit || 'rows'}`) : 'none yet'] : null,
        st?.restarts ? ['Restarts', st.restarts] : null,
        ['Host', d.host_id ? esc(d.host || 'radio host') : d.remote ? 'agent (remote machine)' : 'inside the tool'],
        !d.online && seen ? ['Last seen', seen] : null,
      ].filter(Boolean);
      const err = st?.error || '', antWarn = antennaWarning(d, segs);
      const ant = ANTENNAS.find(a => a.id === d.antenna), antId = `rad-ant-${d.name}`.replace(/[^a-z0-9-]/gi, '-');
      const antenna = d.host_id ? `<form class="use ant" data-antenna="${esc(d.name)}"><label class="lbl" for="${esc(antId)}">Antenna</label>
          <select id="${esc(antId)}" name="antenna" title="The antenna on this radio: Labs picks a radio for a watch by it">
            <option value="">Not said</option>${ANTENNAS.map(a => `<option value="${esc(a.id)}"${a.id === d.antenna ? ' selected' : ''}>${esc(a.name)}</option>`).join('')}</select>
          ${ant ? `<input name="antenna_ranges" value="${esc(d.antenna_ranges || '')}" aria-label="Where the antenna works" spellcheck="false" autocomplete="off"
            title="Where it works, if not here: e.g. 144M-148M, 430M-440M. Enter saves it."
            placeholder="${esc((ant.ranges || []).map(r => `${fmtF(r.lo)} – ${fmtF(r.hi)}`).join(', ') || '144M-148M')}">` : ''}</form>` : '';
      const fields = (toolOf(d.assigned_to)?.radio_settings || []).filter(f => !f.kinds?.length || f.kinds.includes(d.driver));
      const key = n => `${d.name}:${n}`;
      const settings = d.host_id && d.assigned_to && fields.length ? `<details data-key="${esc(key('settings'))}" ${openDetails.has(key('settings')) ? 'open' : ''}>
          <summary>Settings for ${esc(toolName(d.assigned_to))}</summary>
          <form class="rset" data-settings="${esc(d.name)}">${fields.map(f => settingField(d, f)).join('')}
            <div class="rset-row"><button type="submit" class="primary">Save</button><span class="rset-note">The tool restarts the radio with the new settings.</span></div>
          </form></details>` : '';
      const connect = d.host_id && d.online && !d.assigned_to ? `<details data-key="${esc(key('connect'))}" ${openDetails.has(key('connect')) ? 'open' : ''}>
          <summary>Use it from another app</summary><code>${esc(d.args)},remote:prot=tcp</code>
          <span class="rset-note">SoapySDR device string for SDR++, GQRX, rtl_433 (-d), AIS-catcher …</span></details>` : '';
      const cmd = st?.command ? `<details data-key="${esc(key('cmd'))}" ${openDetails.has(key('cmd')) ? 'open' : ''}><summary>Command</summary><code>${esc(st.command)}</code></details>` : '';
      return `<div class="dev"><div class="dev-top"><span class="sdot ${esc(cls)}"></span><b title="${esc(d.name)}">${esc(d.label || d.name)}</b>
        <span class="tag">${esc(d.driver)}${d.remote && !d.host_id ? ' · agent' : ''}</span><span class="spacer"></span>
        <span class="m">${esc(label)}</span>${!d.online && !L ? `<button type="button" data-forget="${esc(d.name)}" title="Forget this radio (it is gone)"
          aria-label="Forget ${esc(d.label || d.name)}">✕</button>` : ''}</div>
        ${assign}${antenna}<dl class="facts">${facts.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join('')}</dl>
        ${err ? `<div class="derr">${esc(err)}</div>` : ''}${antWarn ? `<div class="meta">${esc(antWarn)}</div>` : ''}${settings}${connect}${cmd}
      </div>`;
    }).join('') + pastBtn;
    // The list is redrawn every few seconds: a focused Used by button keeps its focus,
    // and the list stays where it was scrolled to.
    if (focusAt) $('list').querySelector(`[data-assign="${CSS.escape(focusAt[0])}"] button[data-use="${CSS.escape(focusAt[1])}"]`)?.focus({ preventScroll: true });
  }

  function settingField(d, f) {
    const set = d.settings ? JSON.parse(d.settings) : {};
    const def = f.defaults?.[d.driver] ?? f.defaults?.['*'] ?? '';
    const id = `rs-${d.name}-${f.key}`.replace(/[^a-z0-9-]/gi, '-');
    // A field that only applies while another setting has a value ("measurement=hydrogen").
    const [wk, wv] = (f.when || '').split('=');
    const when = f.when ? ` data-when="${esc(f.when)}"${settingOf(d, wk) === wv ? '' : ' hidden'}` : '';
    if (f.type === 'bool') {
      const on = (set[f.key] ?? def) === 'true';
      return `<label class="rset-bool" title="${esc(f.help || '')}"${when}><input type="checkbox" name="${esc(f.key)}" ${on ? 'checked' : ''}> ${esc(f.label)}</label>`;
    }
    if (f.type === 'choice') {
      const cur = set[f.key] || def;
      return `<label class="rset-field" for="${id}" title="${esc(f.help || '')}"${when}><span>${esc(f.label)}</span>
        <select id="${id}" name="${esc(f.key)}">${(f.options || []).map(o =>
          `<option value="${esc(o.value)}" ${o.value === cur ? 'selected' : ''}>${esc(o.label)}</option>`).join('')}</select></label>`;
    }
    return `<label class="rset-field" for="${id}" title="${esc(f.help || '')}"${when}><span>${esc(f.label)}</span>
      <input id="${id}" name="${esc(f.key)}" value="${esc(set[f.key] ?? '')}" placeholder="${esc(def)}" ${f.type === 'number' ? 'inputmode="decimal"' : ''} spellcheck="false" autocomplete="off"></label>`;
  }

  function renderHosts() {
    $('hosts').innerHTML = HOSTS.length ? HOSTS.map(h => {
      const state = !h.last_scan ? ['starting', 'scanning…'] : h.ok ? ['scanning', `${h.radios.length} radio${h.radios.length === 1 ? '' : 's'}`] : ['backoff', 'unreachable'];
      return `<div class="dev"><div class="dev-top"><span class="sdot ${state[0]}"></span><b>${esc(h.name)}</b>
          <span class="tag">${esc(h.address)}</span><span class="spacer"></span><span class="m">${esc(state[1])}</span>
          <button type="button" data-host-scan="${h.id}" title="Look for radios on this host now">Scan</button>
          <button type="button" data-host-remove="${h.id}" title="Forget this host" aria-label="Remove ${esc(h.name)}">✕</button></div>
        ${h.last_scan ? `<div class="meta">checked ${ago(h.last_scan)}${h.radios.length ? ' · ' + h.radios.map(esc).join(', ') : ''}</div>` : ''}
        ${h.last_error ? `<div class="derr">${esc(h.last_error)}</div>` : ''}</div>`;
    }).join('') : '<span class="hint">No radio hosts yet.</span>';
  }

  async function loadStatus() {
    const line = $('status');
    try {
      const [h, sum] = await Promise.all([fetch('/api/labs/health').then(r => r.json()), getJSON('/api/labs/summary')]);
      const st = h.storage || {}, ok = h.database && h.database.ok;
      const n = Object.values(sum.events || {}).reduce((a, b) => a + b, 0);
      const ev = k => sum.events?.[k] || 0;
      $('stats').innerHTML = [
        [n.toLocaleString(), 'events, last 24 h'],
        [(sum.entities || 0).toLocaleString(), 'entities on record'],
        [(sum.first_heard || 0).toLocaleString(), 'first heard, 24 h'],
        [(ev('aircraft.emergency') + ev('vessel.distress') + ev('drone.emergency') + ev('wildlife.mortality') + ev('exposure.high') +
          ev('watch.appeared') + ev('watch.identified') + ev('watch.changed') + ev('watch.still') + ev('watch.quiet')).toLocaleString(), 'alerts, 24 h'],
      ].map(([v, l]) => `<div class="stat"><b>${v}</b><span>${l}</span></div>`).join('');
      const store = st.hypertable ? `TimescaleDB ${esc(st.timescale_version || '')}` : 'PostgreSQL (no TimescaleDB)';
      line.innerHTML = `<i class="dot ${ok ? 'on' : 'err'}"></i><span>${ok ? `Postgres ${esc((h.database.postgres || '').split(' ')[0])} · ${store}` :
        'Database unreachable'} · up ${dur(h.uptime_s || 0)}${h.version && h.version !== 'dev' ? ' · ' + esc(h.version) : ''}</span>`;
    } catch {
      line.innerHTML = '<i class="dot err"></i><span>Server not reachable</span>';
    }
  }

  // Hovering a radio's coverage bar shows the bands it uses, each range above its coloured
  // band. The tips live in the sheet, not the map, so a redraw keeps them.
  let covTips = null, covHover = null;
  function showCovTips(bar) {
    covHover = bar;
    covTips.replaceChildren();
    if (!bar) return;
    const box = sheet.getBoundingClientRect(), b = bar.getBoundingClientRect();
    const segs = [...bar.children];
    const at = segs.length ? segs.map(seg => [seg.dataset.range, seg.getBoundingClientRect()]) : [['no band in use', b]];
    for (const [text, r] of at) {
      const tip = Object.assign(document.createElement('div'), { className: 'cov-tip', textContent: text });
      covTips.append(tip);
      const w = tip.offsetWidth;
      tip.style.left = Math.min(Math.max(r.left + r.width / 2 - box.left - w / 2, 6), box.width - w - 6) + 'px';
      tip.style.top = b.top - box.top + sheet.scrollTop - tip.offsetHeight - 5 + 'px';
    }
  }

  function wire() {
    covTips = document.createElement('div');
    sheet.append(covTips);
    $('coverage').addEventListener('mouseover', e => {
      const bar = e.target.closest('.cov-bar');
      if (bar !== covHover) showCovTips(bar);
    });
    $('coverage').addEventListener('mouseleave', () => showCovTips(null));

    const list = $('list');
    // The antenna is saved as it is chosen, its ranges when they are entered. One of
    // another kind has none of its own, so it is saved with them.
    async function saveAntenna(form, ranges) {
      const antenna = form.elements.antenna.value;
      try {
        RADIOS = (await send('PATCH', `/api/labs/radios/${encodeURIComponent(form.dataset.antenna)}`, { antenna, antenna_ranges: ranges })).devices;
        changed();
      } catch (err) { alert('Could not save the antenna: ' + err.message); }
      render();
      $('list').querySelector(`[data-antenna="${CSS.escape(form.dataset.antenna)}"] select`)?.focus();
    }
    list.addEventListener('change', e => {
      const ant = e.target.closest('form[data-antenna]');
      if (ant && e.target.name === 'antenna_ranges') return saveAntenna(ant, e.target.value.trim());
      if (ant) {
        const t = ANTENNAS.find(a => a.id === e.target.value);
        if (!t || t.ranges) return saveAntenna(ant, '');
        const ranges = prompt('Where does this antenna work? For example 144M-148M, 430M-440M');
        if (ranges?.trim()) return saveAntenna(ant, ranges.trim());
        return render();
      }
    });
    // Fields that depend on a choice follow it before it is saved.
    list.addEventListener('change', e => {
      const form = e.target.closest('form[data-settings]');
      if (!form || e.target.tagName !== 'SELECT') return;
      for (const f of form.querySelectorAll('[data-when]')) {
        const [k, v] = f.dataset.when.split('=');
        f.hidden = form.elements[k]?.value !== v;
      }
    });
    list.addEventListener('click', async e => {
      if (e.target.closest('button[data-past]')) { showPast = !showPast; render(); return; }
      // Assigning a radio: the current tool lets go on its next check-in, then the new one takes it.
      const btn = e.target.closest('button[data-use]'), group = btn?.closest('[data-assign]');
      if (btn && group && btn.getAttribute('aria-pressed') !== 'true') {
        group.setAttribute('aria-busy', 'true');
        try { RADIOS = (await send('PATCH', `/api/labs/radios/${encodeURIComponent(group.dataset.assign)}`, { assigned_to: btn.dataset.use })).devices; changed(); }
        catch (err) { alert('Could not assign: ' + err.message); }
        render();
        $('list').querySelector(`[data-assign="${CSS.escape(group.dataset.assign)}"] button[aria-pressed="true"]`)?.focus();
        setTimeout(() => load(true), 1500); setTimeout(() => load(true), 4500);
        return;
      }
      const forget = e.target.closest('button[data-forget]');
      if (forget) {
        const d = RADIOS.find(x => x.name === forget.dataset.forget);
        const tool = d?.assigned_to ? ` It is still given to ${toolName(d.assigned_to)}.` : '';
        if (!confirm(`Forget ${d ? d.label || d.name : 'this radio'}?${tool} If its host offers it again, it comes back as a new radio, without its name and settings.`)) return;
        try { RADIOS = (await send('DELETE', `/api/labs/radios/${encodeURIComponent(forget.dataset.forget)}`)).devices; changed(); }
        catch (err) { alert('Could not forget the radio: ' + err.message); }
        render();
      }
    });
    list.addEventListener('submit', async e => {
      if (e.target.closest('form[data-antenna]')) { e.preventDefault(); document.activeElement.blur(); return; } // Enter: its change event saves it
      const form = e.target.closest('form[data-settings]');
      if (!form) return;
      e.preventDefault();
      const settings = {};
      for (const f of form.elements) {
        if (!f.name) continue;
        settings[f.name] = f.type === 'checkbox' ? String(f.checked) : f.value.trim();
      }
      const btn = form.querySelector('button[type=submit]');
      btn.disabled = true;
      try {
        RADIOS = (await send('PATCH', `/api/labs/radios/${encodeURIComponent(form.dataset.settings)}`, { settings })).devices;
        changed();
        btn.focus(); // off the field, so the next refresh redraws it
        render();
      } catch (err) { alert('Could not save: ' + err.message); btn.disabled = false; }
    });
    sheet.addEventListener('toggle', e => {
      const d = e.target.closest('details[data-key]');
      if (d) d.open ? openDetails.add(d.dataset.key) : openDetails.delete(d.dataset.key);
    }, true);

    // Radio hosts
    $('hosts').addEventListener('click', async e => {
      const scanBtn = e.target.closest('button[data-host-scan]'), rm = e.target.closest('button[data-host-remove]');
      if (scanBtn) {
        scanBtn.disabled = true; scanBtn.textContent = '…';
        try { HOSTS = (await send('POST', `/api/labs/hosts/${scanBtn.dataset.hostScan}/scan`)).hosts; } catch (err) { alert(err.message); }
        load(true);
      }
      if (rm) {
        const h = HOSTS.find(x => x.id === +rm.dataset.hostRemove);
        if (!confirm(`Forget radio host ${h ? h.name : ''}? Its radios go offline here (nothing changes on the host).`)) return;
        try { await send('DELETE', `/api/labs/hosts/${rm.dataset.hostRemove}`); } catch (err) { alert(err.message); }
        load(true);
      }
    });
    $('host-add').addEventListener('submit', async e => {
      e.preventDefault();
      const f = e.target, btn = f.querySelector('button');
      btn.disabled = true;
      try {
        await send('POST', '/api/labs/hosts', { name: f.elements.name.value.trim(), address: f.elements.address.value.trim() });
        f.reset();
        btn.focus();
        setTimeout(() => load(true), 2500);
      } catch (err) { alert('Could not add the host: ' + err.message); }
      btn.disabled = false;
      load(true);
    });

    // Closing: the ✕, a click outside, Escape, or R again. While it is open the page's own keys stay quiet.
    sheet.querySelector('.radios-x').addEventListener('click', close);
    el.addEventListener('mousedown', e => { if (e.target === el) close(); });
    el.addEventListener('keydown', e => {
      e.stopPropagation();
      const typing = e.target.matches('input, select, textarea');
      if (e.key === 'Escape') { e.preventDefault(); typing ? e.target.blur() : close(); return; }
      if (!typing && (e.key === 'r' || e.key === 'R') && !e.ctrlKey && !e.metaKey && !e.altKey) { e.preventDefault(); close(); return; }
      if (e.key === 'Tab') { // keep the focus in the sheet
        const f = [...sheet.querySelectorAll('button:not(:disabled), input, select, summary, a[href]')].filter(x => x.offsetParent);
        if (!f.length) return;
        const i = f.indexOf(document.activeElement), next = e.shiftKey ? (i <= 0 ? f.length - 1 : i - 1) : (i + 1) % f.length;
        e.preventDefault(); f[next].focus();
      }
    });
  }

  // Focus where a quick change starts: for a proposed tool, a free radio that answers, else one
  // that answers, else the first; otherwise the first radio's current choice; else the ✕.
  function focusStart(explicit) {
    const btns = wantFor ? [...$('list').querySelectorAll(`button[data-use="${CSS.escape(wantFor)}"]`)] : [];
    const dev = b => RADIOS.find(d => d.name === b.closest('[data-assign]').dataset.assign) || {};
    const best = explicit && (btns.find(b => dev(b).online && !dev(b).assigned_to) || btns.find(b => dev(b).online) || btns[0]);
    (best || $('list').querySelector('button[data-use][aria-pressed="true"]') || sheet.querySelector('.radios-x')).focus();
  }

  async function open(o = {}) {
    if (!el) make();
    const explicit = 'want' in o;
    if (el.hidden) {
      back = document.activeElement;
      el.hidden = false;
      sheet.scrollTop = 0;
      sheet.querySelector('.radios-x').focus();
      timers = [setInterval(load, 5000), setInterval(loadStatus, 30000)];
      loadStatus();
    }
    await load(true);
    if (el.hidden) return; // closed while it loaded
    wantFor = explicit ? o.want : toolHere();
    render();
    focusStart(explicit);
  }
  function close() {
    if (!el || el.hidden) return;
    el.hidden = true;
    timers.forEach(clearInterval); timers = [];
    wantFor = null;
    showCovTips(null);
    back?.focus?.();
  }
  const isOpen = () => !!el && !el.hidden;
  const toggle = o => (isOpen() ? close() : open(o));

  window.Radios = { open, close, toggle, isOpen };
})();
