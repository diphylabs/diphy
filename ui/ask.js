// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Labs UI kit: Ask, a quick question to the Assistant from any page. The C key opens a
// single field over the page (diphy.js loads this file the first time). The answer comes in
// below it, with the Handbook pages it used; the pages that match show at once, so there is
// something to click while the model writes. It knows which app it is opened on. When the
// Assistant is off or not running, it is a quick search of the Handbook instead.
//   Ask.open() / Ask.close()          the field over the page
//   Ask.ready()                       the Handbook in sections (loads howto.js and handbook.js if needed)
//   Ask.search(q, prev)               the sections for a question
//   Ask.send(q, o)                    asks the Assistant, streams the answer (o.onText, o.onSources)
//   Ask.answerHTML / Ask.sourcesHTML  an answer and its sources, as HTML
//   Ask.chat() / Ask.keep(chat)       the conversation, shared with the Assistant's page (this tab only)
(function () {
  const API = '/tools/assistant/api/';
  const UNKNOWN = "I don't know.";
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const plain = h => { const d = document.createElement('div'); d.innerHTML = h; return d.textContent.replace(/\s+/g, ' ').trim(); };
  const norm = s => s.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '');
  const slug = s => s.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
  const fmtF = hz => hz >= 1e9 ? +(hz / 1e9).toFixed(4) + ' GHz' : hz >= 1e6 ? +(hz / 1e6).toFixed(3) + ' MHz' : +(hz / 1e3).toFixed(1) + ' kHz';

  // ---------------------------------------------------------------- the Handbook, in sections
  // The same pages as /handbook/: each app's guide (ui/howto.js) in its parts, and each band of
  // the band plan (ui/handbook.js). A section has the text the model reads and the links shown
  // with the answer; the model never writes a link.
  let DOCS = [], DF = {}, loading = null;
  const SVC = { amateur: 'Amateur', broadcast: 'Broadcast', aero: 'Aviation', maritime: 'Maritime', land: 'Land mobile', mobile: 'Mobile networks',
    satellite: 'Satellite', science: 'Science', ism: 'Licence free (ISM)' };

  function build(bands) {
    const out = [];
    for (const [id, g] of Object.entries(Howto.GUIDES)) {
      const name = g.name === 'Diphy Labs' ? 'The home page and radios' : g.name;
      const page = `/handbook/#/operate/${id}`, open = [id === 'labs' ? 'Open the home page' : `Open ${g.name}`, g.path];
      const rows = r => r.map(([a, b]) => `${plain(a)}: ${plain(b)}`).join('\n');
      const parts = [
        ['what it is for', plain(g.for)],
        ['getting started', g.start.map((s, i) => `${i + 1}. ${plain(s)}`).join('\n')],
        ['on the screen', rows(g.screen)],
        ['things to try', rows(g.try)],
        ['keyboard', rows(g.keys)],
        ['if something is wrong', rows(g.wrong)],
      ];
      for (const [part, text] of parts) {
        if (text) out.push({ title: `${name}: ${part}`, text, page, links: [open], app: id, part });
      }
    }
    for (const b of bands) {
      const d = Handbook.doc(b);
      const text = [`From ${fmtF(b.lo)} to ${fmtF(b.hi)}. Service: ${SVC[b.svc] || b.svc}.${b.mod ? ` Typical signal: ${b.mod}.` : ''}`,
        d.use && 'What it is for: ' + plain(d.use), d.hear && 'What you will hear: ' + plain(d.hear),
        d.listen && 'How to listen: ' + plain(d.listen), d.antenna && 'Antenna and radio: ' + plain(d.antenna)].filter(Boolean).join('\n');
      out.push({ title: `${b.name} (band)`, text, page: `/handbook/#/bands/${slug(b.name)}`, links: d.go || [], band: b });
    }
    DF = {};
    for (const s of out) {
      s.toks = tokens(s.title + ' ' + s.text);
      s.titleToks = new Set(tokens(s.title));
      s.tf = {};
      for (const t of s.toks) s.tf[t] = (s.tf[t] || 0) + 1;
      for (const t of new Set(s.toks)) DF[t] = (DF[t] || 0) + 1;
    }
    const avg = out.reduce((a, s) => a + s.toks.length, 0) / Math.max(1, out.length);
    for (const s of out) s.norm = 1.2 * (0.25 + 0.75 * s.toks.length / avg);
    DOCS = out;
  }

  const script = src => new Promise((ok, bad) => {
    const s = document.createElement('script');
    s.src = src; s.onload = ok; s.onerror = () => bad(new Error('could not load ' + src));
    document.head.append(s);
  });
  // The guides, the band texts and the band plan, once per page.
  function ready() {
    loading ||= (async () => {
      if (!window.Howto) await script('/ui/howto.js');
      if (!window.Handbook) await script('/ui/handbook.js');
      let bands = [];
      try { bands = (await (await fetch('/api/labs/bands')).json()).bands || []; } catch { /* the guides alone */ }
      build(bands);
      return DOCS;
    })();
    return loading;
  }

  // Words, lower case, without the common endings, and without the words every question has.
  const STOP = new Set(('a an and are as at be by can could do does doing done for from get go had has have how i if in into is it its me my no not of on or ' +
    'please so some than that the their them then there these they this to too up us use using want was we what when where which who why will with would you your ' +
    'show tell see find make work look one get got any all about out there here just also need').split(' '));
  function stem(w) {
    if (w.length > 5 && w.endsWith('ing')) return w.slice(0, -3);
    if (w.length > 4 && w.endsWith('ed')) return w.slice(0, -2);
    if (w.length > 4 && w.endsWith('es')) return w.slice(0, -2);
    if (w.length > 3 && w.endsWith('s') && !w.endsWith('ss')) return w.slice(0, -1);
    return w;
  }
  const tokens = s => (norm(s).match(/[a-z0-9]+(?:\.[0-9]+)?/g) || []).filter(w => !STOP.has(w) && (w.length > 1 || /\d/.test(w))).map(stem);

  // A frequency in the question: 145.5, 433 MHz, 1090mhz, 7.1 MHz.
  function freqs(q) {
    const out = [];
    for (const m of norm(q).matchAll(/(\d+(?:[.,]\d+)?)\s*(ghz|mhz|khz|hz)?\b/g)) {
      const v = parseFloat(m[1].replace(',', '.')), u = m[2] || '';
      const hz = u === 'ghz' ? v * 1e9 : u === 'mhz' ? v * 1e6 : u === 'khz' ? v * 1e3 : u === 'hz' ? v : v >= 0.5 && v <= 2500 && (m[1].includes('.') || v >= 26) ? v * 1e6 : 0;
      if (hz) out.push(hz);
    }
    return out;
  }

  // The app whose page this is (its guide's path), for "what does this do?".
  function appHere() {
    if (!window.Howto) return '';
    const p = location.pathname;
    let best = '';
    for (const [id, g] of Object.entries(Howto.GUIDES)) {
      if ((p === g.path || (g.path !== '/' && p.startsWith(g.path))) && g.path.length > (Howto.GUIDES[best]?.path.length || 0)) best = id;
    }
    return best;
  }
  const HERE = /\b(this|here|page|screen|app|tool)\b/i;

  // The sections for a question (BM25, titles count double), with the last question to follow up on.
  // The app it is asked from counts a little more, and answers a question about "this page".
  function search(q, prev = '', app = appHere()) {
    const N = DOCS.length, score = new Map();
    const add = (s, v) => score.set(s, (score.get(s) || 0) + v);
    const weigh = (text, w) => {
      for (const t of new Set(tokens(text))) {
        const df = DF[t];
        if (!df) continue;
        const idf = Math.log(1 + (N - df + 0.5) / (df + 0.5));
        for (const s of DOCS) {
          const tf = s.tf[t];
          if (tf) add(s, w * idf * (tf * 2.2) / (tf + s.norm) * (s.titleToks.has(t) ? 2 : 1));
        }
      }
    };
    weigh(q, 1);
    if (prev) weigh(prev, 0.4);
    for (const hz of freqs(q)) for (const s of DOCS) if (s.band && hz >= s.band.lo && hz <= s.band.hi) add(s, 12);
    if (app) for (const [s, v] of score) if (s.app === app) score.set(s, v * 1.3);
    const hits = [...score].sort((a, b) => b[1] - a[1]);
    if (!hits.length || hits[0][1] < 2) {
      return app && HERE.test(q) ? DOCS.filter(s => s.app === app && (s.part === 'what it is for' || s.part === 'getting started')) : [];
    }
    const top = hits[0][1];
    return hits.filter(([, v]) => v >= top * 0.35).slice(0, 4).map(([s]) => s);
  }

  // ---------------------------------------------------------------- the answer, as HTML
  // Plain text with **bold**, numbered and dotted lists, and [n] for the sections it used.
  function answerHTML(text, srcs) {
    const cite = s => esc(s).replace(/\*\*(.+?)\*\*/g, '<b>$1</b>').replace(/\[(\d+)\]/g, (m, n) => {
      const src = srcs[n - 1];
      return src ? `<a class="cite" href="${esc(src.page)}" target="diphy-handbook" title="${esc(src.title)}">${n}</a>` : '';
    });
    let html = '', list = null;
    const close = () => { if (list) { html += `</${list}>`; list = null; } };
    for (const raw of text.split('\n')) {
      const line = raw.trim();
      const m = /^(\d+[.)]|[-*•])\s+(.*)$/.exec(line);
      if (m) {
        const kind = /\d/.test(m[1]) ? 'ol' : 'ul';
        if (list !== kind) { close(); html += `<${kind}>`; list = kind; }
        html += `<li>${cite(m[2])}</li>`;
      } else if (line) { close(); html += `<p>${cite(line)}</p>`; }
      else close();
    }
    close();
    return html;
  }

  // The sections it used (all of them while it writes, or when it cited none), with their actions.
  // One quiet line per source: the number the answer cites, where it comes from, what it opens.
  // An instruction's link is the point of it, so it leads, and its title (the same words) goes.
  const where = t => t.replace(/^Station now: (.)(.*)$/, (m, c, r) => c.toUpperCase() + r + ', now')
    .replace(/^Logbook: (.*)$/, '$1 in the Logbook').replace(/^Instruction: /, '');
  function sourcesHTML(text, srcs, q) {
    const act = ([label, href]) => `<a class="act" href="${esc(href)}">${esc(label)}</a>`;
    if (text.startsWith(UNKNOWN)) {
      return `<ul class="src"><li><span class="n"></span><span class="s"><a class="go" href="/handbook/#/search/${encodeURIComponent(q)}"
        target="diphy-handbook">Search the Handbook for it →</a></span></li></ul>`;
    }
    // The ones it cites; citing none, the station's when it answered, else all it found.
    const used = new Set([...text.matchAll(/\[(\d+)\]/g)].map(m => +m[1]).filter(n => srcs[n - 1]));
    const all = srcs.map((_, i) => i + 1), now = all.filter(n => srcs[n - 1].now);
    const list = used.size ? [...used].sort((a, b) => a - b) : now.length ? now : all;
    if (!list.length) return '';
    return `<ul class="src">${list.map(n => {
      const s = srcs[n - 1], links = s.links || [];
      const line = s.kind === 'instruction' && links.length
        ? `<a class="go" href="${esc(links[0][1])}">${esc(links[0][0])} →</a>${links.slice(1, 3).map(act).join('')}`
        : `<a class="title" href="${esc(s.page)}" target="diphy-handbook">${esc(where(s.title))}</a>${links.slice(0, 2).map(act).join('')}`;
      return `<li><span class="n">${n}</span><span class="s">${line}</span></li>`;
    }).join('')}</ul>`;
  }

  // One answer, whole: the prose (the model's as it writes, else the instant one, muted while a
  // model is still to write it), who wrote it, the key figures as tiles, then the sources. The
  // tiles and sources come from the station and the Handbook, so they show at once either way.
  function answerBlockHTML(a, q) {
    const srcs = a.srcs || [], text = a.content || a.draft || '';
    const pending = !a.content && !!a.by && !a.done;
    let prose;
    if (a.error && !text) prose = `<p class="err">${esc(a.error)}</p>`;
    else if (text) prose = `<div class="prose${pending ? ' pending' : ''}">${answerHTML(text, srcs)}</div>`;
    else prose = '<p class="wait">Looking…</p>';
    const who = pending ? `<p class="who writing">${esc(a.by)} is writing a fuller answer…</p>`
      : a.content && a.by ? `<p class="who">Written by ${esc(a.by)}</p>` : '';
    // One figure per label, the first: two counts of "alerts in 24 h" would only puzzle.
    const seen = new Set(), tiles = [];
    for (const s of srcs) for (const f of s.facts || []) {
      if (!seen.has(f.label) && tiles.length < 6) { seen.add(f.label); tiles.push(f); }
    }
    const facts = tiles.length ? `<div class="facts">${tiles.map(f => `<div><b>${esc(f.value)}</b><span>${esc(f.label)}</span></div>`).join('')}</div>` : '';
    return prose + who + facts + (text || srcs.length ? sourcesHTML(text, srcs, q) : '');
  }
  // What a turn said, for the next question's history.
  const said = m => m.content || m.draft || '';

  // ---------------------------------------------------------------- asking
  // The conversation, kept for this tab, so the Assistant's page goes on from a quick question.
  const KEY = 'diphy.assistant.chat';
  const chat = () => { try { return JSON.parse(sessionStorage.getItem(KEY)) || []; } catch { return []; } };
  const keep = c => { try { sessionStorage.setItem(KEY, JSON.stringify(c.slice(-20))); } catch { /* not kept */ } };

  // Asks with these sections and the last turns. o.onSources gets the station's sections
  // (numbered after srcs), o.onText each piece of the answer. Throws what went wrong.
  // o.onDraft gets the instant answer and the model's name when a model is to write the answer.
  async function send(q, { srcs, history = [], signal, onText, onSources, onDraft } = {}) {
    const r = await fetch(API + 'chat', { method: 'POST', headers: { 'Content-Type': 'application/json' }, signal,
      body: JSON.stringify({ question: q, sections: srcs.map(({ title, text }) => ({ title, text })), history }) });
    if (!r.ok) { const j = await r.json().catch(() => ({})); throw new Error(j.error || 'The Assistant did not answer.'); }
    const rd = r.body.getReader(), dec = new TextDecoder();
    let buf = '';
    for (;;) {
      const { value, done } = await rd.read();
      if (done) return;
      buf += dec.decode(value, { stream: true });
      let i;
      while ((i = buf.indexOf('\n\n')) >= 0) {
        const ev = buf.slice(0, i); buf = buf.slice(i + 2);
        const data = ev.split('\n').filter(l => l.startsWith('data:')).map(l => l.slice(5)).join('');
        if (!data) continue;
        const j = JSON.parse(data);
        if (j.sources) onSources?.(j.sources.map(n => ({ title: n.title, text: n.text, page: n.page, links: n.links || [], facts: n.facts || [], now: true, kind: n.kind })), !!j.replace);
        if (j.draft !== undefined) onDraft?.(j.draft, j.model);
        if (j.t) onText?.(j.t);
        if (j.error) throw new Error(j.error);
      }
    }
  }

  // ---------------------------------------------------------------- the field over the page
  let el = null, back = null, busy = null;
  const GEAR = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
    '<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3h.1a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8v.1a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z"/></svg>';

  function make() {
    el = document.createElement('div');
    el.className = 'ask-modal';
    el.hidden = true;
    // A pill while it is only the field; the answer opens under it with the same round ends.
    el.innerHTML = `<div class="ask-sheet" role="dialog" aria-modal="true" aria-label="Ask the Assistant">
      <form class="ask-field"><input type="text" maxlength="600" autocomplete="off" spellcheck="true" aria-label="Your question"
        placeholder="Ask anything, or type / for commands" />
        <a class="ask-set" href="/tools/assistant/#settings" title="The Assistant's settings" aria-label="The Assistant's settings">${GEAR}</a></form>
      <div class="ask-out" aria-live="polite" hidden></div></div>`;
    document.body.append(el);
    const input = el.querySelector('input');
    input.addEventListener('input', () => complete(input.value));
    input.addEventListener('keydown', e => {
      const first = el.querySelector('.ask-cmds [data-cmd]');
      if (e.key === 'Tab' && first && input.value.startsWith('/') && !input.value.includes(' ')) {
        e.preventDefault(); e.stopPropagation();
        input.value = '/' + first.dataset.cmd + ' '; complete(input.value);
      }
    });
    el.addEventListener('click', e => {
      const c = e.target.closest('[data-cmd]');
      if (c) { input.value = '/' + c.dataset.cmd + ' '; complete(input.value); input.focus(); }
    });
    el.addEventListener('mousedown', e => { if (e.target === el) close(); });
    el.addEventListener('keydown', e => {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); }
      if (e.key === 'Tab') { // keep the focus in the sheet
        const f = [...el.querySelectorAll('input, a[href]')].filter(x => x.offsetParent);
        if (!f.length) return;
        const i = f.indexOf(document.activeElement), next = e.shiftKey ? (i <= 0 ? f.length - 1 : i - 1) : (i + 1) % f.length;
        e.preventDefault(); f[next].focus();
      }
    });
    el.querySelector('form').addEventListener('submit', e => {
      e.preventDefault();
      if (!input.value.trim() && el.dataset.go) location.href = el.dataset.go;
      else ask(input.value);
    });
  }

  // The slash commands, from the Assistant, listed while a command is typed.
  let COMMANDS = null, before = null;
  async function commands() {
    if (!COMMANDS) {
      try { COMMANDS = (await (await fetch(API + 'commands', { cache: 'no-store' })).json()).commands || []; } catch { return []; }
    }
    return COMMANDS;
  }
  async function complete(v) {
    const out = el.querySelector('.ask-out');
    if (!v.startsWith('/') || v.includes(' ')) { // back to the last answer, if a list hid it
      if (before !== null) { out.innerHTML = before; out.hidden = !before; before = null; }
      return;
    }
    const want = v.slice(1).toLowerCase(), list = (await commands()).filter(c => c.name.startsWith(want));
    if (!input().value.startsWith('/')) return; // typed on meanwhile
    if (before === null) before = out.hidden ? '' : out.innerHTML;
    out.hidden = false;
    out.innerHTML = list.length ? `<div class="ask-cmds">${list.map(c => `<button type="button" data-cmd="${esc(c.name)}"><b>/${esc(c.name)}</b>
      <span>${esc(c.help)}</span><code>${esc(c.usage)}</code></button>`).join('')}</div>`
      : '<p class="ask-q">No command starts like that. Type /help for the list.</p>';
  }
  const input = () => el.querySelector('input');

  // How the Assistant is: 'ready', 'loading', 'off', or 'none' (not running here).
  async function state() {
    try {
      const r = await fetch(API + 'status', { cache: 'no-store' });
      if (!r.ok) return 'none';
      const j = await r.json();
      return !j.settings?.enabled ? 'off' : j.server?.state === 'ready' ? 'ready' : 'loading';
    } catch { return 'none'; }
  }
  const NOTES = {
    ready: '', loading: '', off: '', none: 'The Assistant is not running here, so these are the Handbook pages that match.',
  };

  function show(q, a) {
    before = null;
    const out = el.querySelector('.ask-out');
    out.hidden = false;
    const body = a.mode === 'none' && !a.srcs.length ? '<p class="wait">The Handbook has nothing on that.</p>' : answerBlockHTML(a, q);
    // An instruction's first link opens with Enter on the empty field: C, "listen 145.5", Enter, Enter.
    const go = a.srcs.find(s => s.kind === 'instruction')?.links?.[0]?.[1] || '';
    el.dataset.go = go;
    const note = go ? 'Press Enter again to open it.' : NOTES[a.mode] || '';
    out.innerHTML = `<p class="ask-q">${esc(q)}</p><div class="ask-a">${body}</div>${note ? `<p class="ask-note">${esc(note)}</p>` : ''}`;
    out.scrollTop = 0;
  }

  async function ask(q) {
    q = q.trim();
    if (!q || busy) return;
    const input = el.querySelector('input');
    const c = chat();
    const prev = [...c].reverse().find(m => m.role === 'user')?.content || '';
    await ready();
    const srcs = search(q, prev).map(s => ({ title: s.title, text: s.text, page: s.page, links: s.links }));
    const a = { role: 'assistant', content: '', srcs, done: false, mode: await state() };
    input.value = '';
    input.placeholder = 'Ask a follow-up';
    show(q, a);
    if (a.mode === 'none') return; // the Assistant's service is not running: the matching Handbook pages are the answer
    busy = new AbortController();
    const history = c.filter(m => !m.error && m.done !== false).slice(-4).map(m => ({ role: m.role, content: said(m) }));
    try {
      await send(q, { srcs, history, signal: busy.signal, onSources: (s, replace) => { if (replace) srcs.length = 0; srcs.push(...s); show(q, a); },
        onDraft: (d, by) => { a.draft = d; a.by = by; show(q, a); }, onText: t => { a.content += t; show(q, a); } });
    } catch (e) {
      if (e.name === 'AbortError') return;
      a.error = e.message || 'The Assistant did not answer.';
    } finally { busy = null; }
    a.done = true;
    if (!a.content && a.draft) { a.content = a.draft; a.by = undefined; } // the model did not write: the instant answer stands
    show(q, a);
    keep([...c, { role: 'user', content: q }, { role: 'assistant', content: a.content, by: a.by, srcs, done: true, error: a.error }]);
  }

  function open() {
    if (!el) make();
    if (!el.hidden) return;
    back = document.activeElement;
    el.hidden = false;
    el.querySelector('input').focus();
    ready(); // the Handbook, while the question is typed
  }
  function close() {
    if (!el || el.hidden) return;
    busy?.abort();
    el.hidden = true;
    back?.focus?.();
  }

  window.Ask = { open, close, ready, search, send, answerHTML, sourcesHTML, answerBlockHTML, said, chat, keep, UNKNOWN };
})();
