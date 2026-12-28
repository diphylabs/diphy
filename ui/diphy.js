// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Labs UI kit: the theme shared by every Labs page.
// Load it in <head> (not deferred) so the stored theme applies before first paint.
(function () {
  const THEME_KEY = 'diphy.theme';
  const LEGACY_KEY = 'observatory.theme'; // the Observatory's key before Labs
  const THEMES = ['midnight', 'daylight'];

  const get = k => { try { return localStorage.getItem(k); } catch { return null; } };
  const set = (k, v) => { try { localStorage.setItem(k, v); } catch { /* private mode: not remembered */ } };

  // The stored theme id as written (may be a retired one a tool knows how to map).
  function storedTheme() { return get(THEME_KEY) ?? get(LEGACY_KEY); }

  function currentTheme() {
    const t = storedTheme();
    if (THEMES.includes(t)) return t;
    return matchMedia('(prefers-color-scheme: light)').matches ? 'daylight' : 'midnight';
  }

  const listeners = [];
  function setTheme(id) {
    if (!THEMES.includes(id)) id = 'midnight';
    document.documentElement.dataset.theme = id;
    set(THEME_KEY, id);
    for (const fn of listeners) fn(id);
  }

  // Calls fn(id) when the theme changes on this page or in another Labs tab.
  function onTheme(fn) { listeners.push(fn); }
  addEventListener('storage', e => {
    if (e.key !== THEME_KEY || !THEMES.includes(e.newValue)) return;
    document.documentElement.dataset.theme = e.newValue;
    for (const fn of listeners) fn(e.newValue);
  });

  document.documentElement.dataset.theme = currentTheme();

  // ---------------------------------------------------------------- signal palette
  // The colour map for signal levels (spiral, waterfalls, heard-when grids), shared by
  // every tool like the theme, and independent of it. Low level first.
  const PALETTE_KEY = 'diphy.palette';
  const LEGACY_PALETTE_KEY = 'observatory.palette'; // the Observatory's own before it was shared
  const PALETTES = {
    turbo: { name: 'Turbo (rainbow)' },
    labs: { name: 'Labs', stops: ['#00000c', '#0a1450', '#1a3e8a', '#1e7fb0', '#1ebebe', '#8ed58e', '#f0dc3c', '#ff961e', '#ff5a1e', '#ffffff'] },
    viridis: { name: 'Viridis', stops: ['#440154', '#482878', '#3e4989', '#31688e', '#26828e', '#1f9e89', '#35b779', '#6ece58', '#b5de2b', '#fde725'] },
    inferno: { name: 'Inferno', stops: ['#000004', '#1b0c41', '#4a0c6b', '#781c6d', '#a52c60', '#cf4446', '#ed6925', '#fb9b06', '#f7d13d', '#fcffa4'] },
    cividis: { name: 'Cividis (CVD-safe)', note: 'designed to read the same with colour-vision deficiency', stops: ['#00224e', '#123570', '#3b496c', '#575d6d', '#707173', '#8a8779', '#a69d75', '#c4b56c', '#e4cf5b', '#fee838'] },
    amber: { name: 'Amber', stops: ['#000000', '#1c0d00', '#4f2600', '#8f4800', '#d97a06', '#ffad33', '#ffd98a', '#fff3d9'] },
    night: { name: 'Night red', stops: ['#000000', '#2a0000', '#6e0700', '#c41a05', '#ff4a20', '#ffb199'] },
    phosphor: { name: 'Phosphor green', stops: ['#000000', '#002a0c', '#006b22', '#16b844', '#6dff8f', '#e6ffec'] },
  };
  const clamp01 = x => x < 0 ? 0 : x > 1 ? 1 : x;
  const turbo = () => Array.from({ length: 256 }, (_, i) => { // Google's polynomial approximation
    const x = i / 255, x2 = x * x, x3 = x2 * x, x4 = x3 * x, x5 = x4 * x;
    return [0.13572138 + 4.61539260 * x - 42.66032258 * x2 + 132.13108234 * x3 - 152.94239396 * x4 + 59.28637943 * x5,
      0.09140261 + 2.19418839 * x + 4.84296658 * x2 - 14.18503333 * x3 + 4.27729857 * x4 + 2.82956604 * x5,
      0.10667330 + 12.64194608 * x - 60.58204836 * x2 + 110.36276771 * x3 - 89.90310912 * x4 + 27.34824973 * x5].map(c => clamp01(c) * 255 | 0);
  });
  const ramp = stops => {
    const rgb = stops.map(h => { const n = parseInt(h.slice(1), 16); return [n >> 16 & 255, n >> 8 & 255, n & 255]; });
    return Array.from({ length: 256 }, (_, i) => {
      const x = i / 255 * (rgb.length - 1), k = Math.min(rgb.length - 2, Math.floor(x)), t = x - k;
      return rgb[k].map((c, j) => Math.round(c + (rgb[k + 1][j] - c) * t));
    });
  };
  const maps = {};
  // colormap(id) → 256 × [r, g, b] (the current palette when id is left out).
  function colormap(id = palette()) { return maps[id] ||= PALETTES[id]?.stops ? ramp(PALETTES[id].stops) : turbo(); }
  function gradient(id = palette()) {
    const m = colormap(id);
    return `linear-gradient(90deg, ${Array.from({ length: 9 }, (_, i) => `rgb(${m[Math.round(i * 255 / 8)].join(',')})`).join(',')})`;
  }
  // Palettes since removed as near-duplicates, and the one that takes their place.
  const RETIRED = { magma: 'inferno', plasma: 'inferno', classic: 'turbo', ocean: 'labs', grayscale: 'amber' };
  function palette() {
    let p = get(PALETTE_KEY) ?? get(LEGACY_PALETTE_KEY);
    p = RETIRED[p] || p;
    return PALETTES[p] ? p : 'turbo';
  }
  const palListeners = [];
  function setPalette(id) {
    if (!PALETTES[id]) id = 'turbo';
    set(PALETTE_KEY, id);
    for (const fn of palListeners) fn(id);
  }
  // Calls fn(id) when the palette changes on this page or in another Labs tab.
  function onPalette(fn) { palListeners.push(fn); }
  addEventListener('storage', e => {
    if (e.key === PALETTE_KEY && PALETTES[e.newValue]) for (const fn of palListeners) fn(e.newValue);
  });

  // ---------------------------------------------------------------- the View menu
  // Every Labs page has one View button: the page's own display settings (sections
  // it passes in), then the global ones (theme, signal palette), then its keys.
  //   Diphy.view({ mount, sections: [Element…], keys: 'html', manage: true })
  // returns { button, pop, setOpen }. With manage: false the page opens and closes it.
  const THEME_NAMES = { midnight: 'Midnight', daylight: 'Daylight' };
  const THEME_SWATCH = { midnight: '#0b0f17', daylight: '#eef1f6' };
  function view(o = {}) {
    const wrap = document.createElement('div');
    wrap.className = 'pop-wrap view-wrap';
    wrap.innerHTML = `<button type="button" class="view-btn" ${o.id ? `id="${o.id}-btn"` : ''} aria-haspopup="dialog" aria-expanded="false"
        aria-label="View: theme, colours and display" title="View: theme, colours and display${o.key ? ` (${o.key})` : ''}"><i class="view-swatch" aria-hidden="true"></i><span aria-hidden="true">▾</span></button>
      <div class="pop view-pop" ${o.id ? `id="${o.id}-pop"` : ''} role="dialog" aria-label="View" hidden>
        <section><h2>Theme</h2><div class="seg wide view-theme" role="group" aria-label="Theme">${THEMES.map(t =>
          `<button type="button" data-theme="${t}" aria-pressed="false"><i style="background:${THEME_SWATCH[t]}"></i>${THEME_NAMES[t]}</button>`).join('')}</div></section>
        <section><h2>Signal palette</h2><div class="swatches view-palettes">${Object.entries(PALETTES).map(([id, p]) =>
          `<button type="button" data-pal="${id}" aria-pressed="false" title="${p.name}${p.note ? ' — ' + p.note : ''}"><span>${p.name}</span><i style="background:${gradient(id)}"></i></button>`).join('')}</div></section>
        ${o.keys ? `<section class="view-keys"><h2>Keyboard</h2><p>${o.keys.split('<br>').map(k => `<span>${k}</span>`).join('')}</p></section>` : ''}
        <section class="view-account" hidden><span>Signed in as <b></b></span><button type="button" class="view-signout">Sign out</button></section>
      </div>`;
    const button = wrap.querySelector('.view-btn'), pop = wrap.querySelector('.view-pop');
    for (const sec of (o.sections || []).slice().reverse()) pop.prepend(sec);
    const mark = () => {
      const t = document.documentElement.dataset.theme, p = palette();
      for (const b of pop.querySelectorAll('[data-theme]')) b.setAttribute('aria-pressed', String(b.dataset.theme === t));
      for (const b of pop.querySelectorAll('[data-pal]')) { b.setAttribute('aria-pressed', String(b.dataset.pal === p)); b.classList.toggle('on', b.dataset.pal === p); }
      button.querySelector('.view-swatch').style.background = gradient(p);
    };
    pop.addEventListener('click', e => {
      const t = e.target.closest('[data-theme]'), p = e.target.closest('[data-pal]');
      if (t) setTheme(t.dataset.theme);
      if (p) setPalette(p.dataset.pal);
    });
    onTheme(mark); onPalette(mark); mark();
    const account = pop.querySelector('.view-account');
    signedIn().then(name => { if (name) { account.querySelector('b').textContent = name; account.hidden = false; } });
    account.querySelector('.view-signout').addEventListener('click', signOut);
    const setOpen = on => {
      pop.hidden = !on; button.setAttribute('aria-expanded', String(on));
      if (on) {
        pop.style.transform = '';
        const r = pop.getBoundingClientRect(); // keep it on screen
        const shift = r.right > innerWidth - 8 ? innerWidth - 8 - r.right : r.left < 8 ? 8 - r.left : 0;
        if (shift) pop.style.transform = `translateX(${shift}px)`;
        pop.querySelector('[aria-pressed="true"], button, input, select')?.focus();
      }
    };
    if (o.manage !== false) {
      button.addEventListener('click', () => setOpen(pop.hidden));
      document.addEventListener('mousedown', e => { if (!pop.hidden && !wrap.contains(e.target)) setOpen(false); });
      pop.addEventListener('keydown', e => { if (e.key === 'Escape') { setOpen(false); button.focus(); } });
    }
    if (o.mount) o.mount.replaceWith(wrap);
    // Every page with a View menu gets the alerts bell too, before the guide button when there is one.
    if (o.alerts !== false && wrap.parentNode) {
      const prev = wrap.previousElementSibling;
      (prev?.matches('#howto-mount, .howto-btn') ? prev : wrap).before(alerts().wrap);
    }
    return { wrap, button, pop, setOpen };
  }

  // ---------------------------------------------------------------- signing in
  // Every page needs someone signed in. When the session runs out, Labs answers a
  // script with 401 and X-Diphy-Sign-In: the page goes to sign in, and comes back after.
  const fetchFirst = window.fetch.bind(window);
  let leaving = false;
  window.fetch = async (...args) => {
    const r = await fetchFirst(...args);
    if (r.status === 401 && !leaving && r.headers.get('X-Diphy-Sign-In')) {
      leaving = true;
      location.href = '/login?next=' + encodeURIComponent(location.pathname + location.search + location.hash);
    }
    return r;
  };
  let who = null;
  function signedIn() {
    return who ||= fetchFirst('/api/labs/session', { cache: 'no-store' }).then(r => (r.ok ? r.json() : {})).then(j => j.name || '', () => '');
  }
  async function signOut() {
    await fetchFirst('/logout', { method: 'POST' }).catch(() => {});
    location.href = '/login';
  }

  // ---------------------------------------------------------------- the title and the icon
  // Every page's <h1 class="crumbs"><a href="/">Diphy Labs</a>…</h1> gets the mark, so the
  // title looks the same on the home page and in every tool. The mark is the one on
  // diphy.gitlab.io: the hexagonal d (ui/mark.png, 96px; ui/favicon.png is the 64px tab icon,
  // ui/apple-touch-icon.png the 180px home-screen icon).
  // Absolute, so pages of Labs itself (/logbook/, /handbook/) find it as well as tools under /tools/<id>/.
  const LOGO = '<img src="/ui/mark.png" width="30" height="30" alt="">';
  if (!document.querySelector('link[rel="icon"]')) {
    document.head.insertAdjacentHTML('beforeend', '<link rel="icon" href="/ui/favicon.png" type="image/png">' +
      '<link rel="apple-touch-icon" href="/ui/apple-touch-icon.png">');
  }
  function brand() {
    for (const a of document.querySelectorAll('h1.crumbs > a[href="/"]')) {
      if (a.classList.contains('brand')) continue;
      a.classList.add('brand');
      a.insertAdjacentHTML('afterbegin', LOGO);
      const h1 = a.closest('h1');
      appSwitch(h1);
      if (h1.querySelector('.app-switch')) experimental(h1);
    }
  }

  // A tool not yet tested or measured on real signals says so beside its name (Labs' catalog marks it).
  const xpTag = () => '<span class="xp-tag" title="Not yet tested or measured on real signals: it may miss or misread what it hears.">experimental</span>';
  function experimental(h1) {
    fetch('/api/labs/tools', { cache: 'no-store' }).then(r => r.json()).then(j => {
      const here = (j.tools || []).filter(t => t.path && location.pathname.startsWith(t.path))
        .sort((a, b) => b.path.length - a.path.length)[0]; // the page's own tool: Drones, not Aircraft, under /tools/drones/
      if (here?.experimental && !h1.querySelector('.xp-tag')) h1.insertAdjacentHTML('beforeend', xpTag());
    }).catch(() => {});
  }

  // A tool's state, for its home-page card and the apps menu: its service checking in is not
  // enough, its radios must work too. radios: Labs' radio list (/api/labs/devices), which tells
  // an assigned radio that is offline from no radio at all.
  // A connector's service running is not enough either: what it links to must be set up and work
  // (t.links: the networks it feeds, the model server).
  // → [badge class: on | warn | idle | off | '', badge text, what is wrong ('' when all is well)]
  function toolState(t, radios = []) {
    if (t.status === 'planned') return ['', 'planned', ''];
    if (t.status !== 'available') return ['off', 'not running', 'Its service is not running.'];
    const l = t.links;
    if (l) {
      if (!l.total) return ['idle', 'not set up', l.problem || '']; // its card's live line says what is off
      if (!l.working) return ['warn', 'not working', l.problem || 'What it links to does not answer yet.'];
      if (l.working < l.total) return ['warn', `${l.working} of ${l.total} working`, l.problem || 'One of its links is not working.'];
      return ['on', 'running', ''];
    }
    const r = t.radios;
    if (!r) return ['on', 'running', ''];   // a tool without radios (the Logbook)
    if (!r.total) {
      // Labs hands a tool only the radios it can reach: an assigned radio may be offline.
      const mine = radios.filter(d => d.assigned_to === t.id), lent = mine.filter(d => d.loan && d.loan.tool !== t.id);
      if (lent.length && lent.length === mine.length) {
        const l = lent[0].loan;
        return ['idle', 'radio lent', `${lent[0].label || lent[0].name} is with the task “${l.job.name}” and comes back at ${new Date(l.until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}.`];
      }
      if (mine.length) return ['warn', 'radio offline', `${mine.map(d => d.label || d.name).join(', ')}: not reachable (is its radio host running?).`];
      return ['warn', 'no radio', `No radio assigned: in the radios menu, set Used by → ${t.name}.`];
    }
    if (!r.working) return ['warn', 'radio not working', r.problem || 'Its radio has not started yet.'];
    if (r.working < r.total) return ['warn', `${r.working} of ${r.total} radios`, r.problem || 'One of its radios is not working.'];
    return ['on', 'running', ''];
  }

  // The tools' icons, by the name each tool gives in Labs (its "icon"): the home page's cards and the apps menu.
  const ICONS = {
    spiral: '<path d="M12 12a1.5 1.5 0 0 1 1.5 1.5A3 3 0 0 1 10.5 16.5 4.5 4.5 0 0 1 6 12a6 6 0 0 1 6-6 7.5 7.5 0 0 1 7.5 7.5A9 9 0 0 1 10.5 22"/>',
    plane: '<path d="M10.5 3.5c0-1 .7-1.5 1.5-1.5s1.5.5 1.5 1.5V9l7 4v2l-7-2v4.5l2.5 2V21L12 20l-4 1v-1.5l2.5-2V13l-7 2v-2l7-4z"/>',
    ship: '<path d="M3 15l2 5h14l2-5-9-3zM12 12V4M12 4l5 6M12 4L7 10"/>',
    sensor: '<path d="M12 14a2 2 0 1 0 0-.01M8.5 10.5a5 5 0 0 1 7 0M5.6 7.6a9 9 0 0 1 12.8 0M12 16v5"/>',
    antenna: '<path d="M12 9v12M8 21h8M12 9l-5-6M12 9l5-6M9 6h6"/>',
    wave: '<path d="M2 12c2-6 4-6 6 0s4 6 6 0 4-6 6 0M2 20h20"/>',
    headphones: '<path d="M4 15v-3a8 8 0 0 1 16 0v3"/><rect x="3" y="14" width="4" height="7" rx="1.5"/><rect x="17" y="14" width="4" height="7" rx="1.5"/>',
    pulse: '<path d="M2 12h4l2-6 4 12 3-9 2 3h5"/>',
    gauge: '<path d="M3.5 17a8.5 8.5 0 1 1 17 0M12 17l4.5-5.5M3.5 17h17"/>',
    bell: '<path d="M6 16V11a6 6 0 0 1 12 0v5l2 2H4zM10 21h4"/>',
    calendar: '<rect x="3" y="5" width="18" height="16" rx="2"/><path d="M3 10h18M8 3v4M16 3v4M8 14h.01M12 14h.01M16 14h.01M8 17.5h.01M12 17.5h.01"/>',
    // Plan a task on something (it opens the Planner), and the same once a task is on it.
    plan: '<path d="M20 11V7a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v11a2 2 0 0 0 2 2h7M3 9.5h17M7.5 3v4M15.5 3v4M18 14.5v7M14.5 18h7"/>',
    planned: '<path d="M20 11V7a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v11a2 2 0 0 0 2 2h7M3 9.5h17M7.5 3v4M15.5 3v4M14.5 18l2.5 2.5 4.5-5"/>',
    chat: '<path d="M4 5h16v11H9l-5 4z"/><path d="M8 9.5h8M8 12.5h5"/>',
    book: '<path d="M4 4h7a2 2 0 0 1 2 2v14a2 2 0 0 0-2-2H4zM20 4h-5a2 2 0 0 0-2 2v14a2 2 0 0 1 2-2h5z"/>',
    map: '<path d="M9 4L3 6v14l6-2 6 2 6-2V4l-6 2zM9 4v14M15 6v14"/>',
    drone: '<path d="M9 10h6v4H9zM9 10L6 7M15 10l3-3M9 14l-3 3M15 14l3 3"/><circle cx="5" cy="6" r="2.5"/><circle cx="19" cy="6" r="2.5"/><circle cx="5" cy="18" r="2.5"/><circle cx="19" cy="18" r="2.5"/>',
    satellite: '<path d="M8 8l5 5M10.5 5.5l8 8-3 3-8-8zM5 13l6 6M3 15a6 6 0 0 0 6 6M13.5 10.5l3-3M14 4l2-2 6 6-2 2"/>',
    grid: '<path d="M2 18h20M4 18V8M8 18V4M12 18V10M16 18V6M20 18V12M2 22h20"/>',
    radio: '<rect x="3" y="9" width="18" height="12" rx="2"/><path d="M7 9l10-6M7 15h.01M12 13.5h5M12 16.5h5"/>',
    dish: '<path d="M4 6a10 10 0 0 0 14 14zM11 13l6-6M17 7h.01M8 21h8M12 17v4"/>',
    paw: '<path d="M8 17.5c0-2.5 1.8-4.5 4-4.5s4 2 4 4.5c0 1.6-1.3 2.5-2.6 2.5-.6 0-.9-.3-1.4-.3s-.8.3-1.4.3C9.3 20 8 19.1 8 17.5z"/><circle cx="6.5" cy="11" r="1.6"/><circle cx="9.5" cy="7" r="1.6"/><circle cx="14.5" cy="7" r="1.6"/><circle cx="17.5" cy="11" r="1.6"/>',
  };
  const iconSVG = (n, size = 18) => `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${ICONS[n] || ICONS.wave}</svg>`;

  // The app's name after “Diphy Labs /” opens the apps menu: every app as a small tile (its icon,
  // its name under it) in the home page's sections (System, Tools, Connectors), so all of them fit
  // at once. A green dot marks a tool at work; one not running or without a radio is muted with a
  // dashed edge and says why on hover. The app open now is marked. Arrows move, Esc closes. The
  // home page and the Handbook are in the header already (the title and the Guide button).
  const MENU_SECTIONS = [['System', t => t.group === 'System'], ['Tools', t => t.group !== 'System' && t.group !== 'Connectors'],
    ['Connectors', t => t.group === 'Connectors']];
  function appSwitch(h1) {
    const text = [...h1.childNodes].filter(n => n.nodeType === 3 && n.textContent.trim()).pop();
    if (!text) return; // the home page: no app name
    const name = text.textContent.trim();
    const wrap = document.createElement('span');
    wrap.className = 'app-switch';
    wrap.innerHTML = `<button type="button" class="app-btn" aria-haspopup="dialog" aria-expanded="false" aria-controls="app-menu" title="All apps">${name}</button>
      <nav class="app-menu" id="app-menu" aria-label="Apps" hidden></nav>`;
    text.replaceWith(wrap);
    const btn = wrap.querySelector('.app-btn'), menu = wrap.querySelector('.app-menu');
    const esc = s => String(s ?? '').replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
    const here = location.pathname;
    let devices = [];
    const tile = t => {
      const [cls, label, why] = toolState(t, devices), mine = here.startsWith(t.path);
      return `<a href="${esc(t.path)}" class="app-tile${cls === 'on' ? ' on' : ' out'}${mine ? ' here' : ''}"${mine ? ' aria-current="page"' : ''}
        title="${esc(t.name + (cls === 'on' ? '' : `: ${why || label}`))}">${iconSVG(t.icon, 20)}<span class="n">${esc(t.name)}</span></a>`;
    };
    // Radios, as on the home page's System cards: not a page, it opens the radios menu (R) over this one.
    const radiosTile = () => {
      const shownRadios = devices.filter(d => d.host_id || d.online), conn = shownRadios.filter(d => d.connected).length;
      const state = !shownRadios.length ? 'no radios' : conn ? `${conn} of ${shownRadios.length} connected` : 'none connected';
      return `<a href="/#radios" class="app-tile${conn ? ' on' : ' out'}" data-radios title="Radios: ${state} (R)">${iconSVG('radio', 20)}<span class="n">Radios</span></a>`;
    };
    async function fill() {
      const get = u => fetch(u, { cache: 'no-store' }).then(r => r.json());
      try {
        const [tools, devs] = await Promise.all([get('/api/labs/tools').then(j => j.tools), get('/api/labs/devices').then(j => j.devices).catch(() => [])]);
        devices = devs;
        const shown = tools.filter(t => t.status !== 'planned' && !t.under && t.path); // Drones lives in Aircraft
        menu.innerHTML = MENU_SECTIONS.map(([title, has]) => {
          const list = shown.filter(has).map(tile);
          if (title === 'System') list.push(radiosTile());
          return list.length ? `<section><h2>${title}</h2><div class="app-grid">${list.join('')}</div></section>` : '';
        }).join('');
      } catch { menu.innerHTML = '<p class="hint">Could not load the apps.</p>'; }
    }
    const tiles = () => [...menu.querySelectorAll('.app-tile')];
    const setOpen = async on => {
      if (on) await fill();
      menu.hidden = !on;
      wrap.classList.toggle('open', on);
      btn.setAttribute('aria-expanded', String(on));
      if (on) (menu.querySelector('.app-tile.here') || tiles()[0])?.focus({ preventScroll: true });
    };
    btn.addEventListener('click', () => setOpen(menu.hidden));
    menu.addEventListener('click', e => {
      if (!e.target.closest('[data-radios]')) return;
      e.preventDefault();
      setOpen(false);
      btn.focus(); // where the focus goes back when the radios close
      radios({});
    });
    document.addEventListener('mousedown', e => { if (!menu.hidden && !wrap.contains(e.target)) setOpen(false); });
    // Arrows: left and right along the tiles, up and down to the nearest tile in the row above or below.
    function step(from, key) {
      const l = tiles(), i = l.indexOf(from);
      if (key === 'ArrowRight' || key === 'ArrowLeft') return l[(i + (key === 'ArrowRight' ? 1 : -1) + l.length) % l.length];
      const r = from.getBoundingClientRect(), x = r.left + r.width / 2, down = key === 'ArrowDown';
      let best = null, bd = Infinity;
      for (const t of l) {
        const o = t.getBoundingClientRect();
        if (down ? o.top <= r.top + 4 : o.top >= r.top - 4) continue;
        const d = Math.abs(o.top - r.top) * 4 + Math.abs(o.left + o.width / 2 - x);
        if (d < bd) { bd = d; best = t; }
      }
      return best;
    }
    wrap.addEventListener('keydown', e => {
      if (menu.hidden) return;
      if (e.key === 'Escape') { setOpen(false); btn.focus(); }
      else if (e.key.startsWith('Arrow') && document.activeElement?.classList.contains('app-tile')) { e.preventDefault(); step(document.activeElement, e.key)?.focus(); }
      else if (e.key !== 'Enter' && e.key !== 'Tab') return;
      e.stopPropagation(); // the app's own shortcuts stay quiet while choosing
    });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', brand); else brand();

  // ---------------------------------------------------------------- the radios pill
  // Every page's header shows its radios the same way: "n/m <what they do>" (or "no radio"),
  // green when all of them are at it, amber when some are, red when none is; on hover each
  // radio by the name the Radios list gives it (its label in Labs, else its device name) and
  // its state. radios: [{ name, on, state }] with name the Labs device name.
  const STATE_WORD = { backoff: 'not reachable', streaming: 'listening', idle: 'stopped', standby: 'waiting for the next pass' };
  let labels = null, labelsAsked = false;
  const pills = new Map(); // element → its last radios, to redraw when the labels arrive
  function radioName(name) { return labels?.get(name) || name; }
  function radioPill(el, radios, doing, hint = '') {
    if (!el) return;
    pills.set(el, [radios, doing, hint]);
    const on = radios.filter(r => r.on).length;
    el.className = 'pill ' + (!radios.length ? '' : on === radios.length ? 'ok' : on ? 'warn' : 'bad');
    el.children[1].textContent = radios.length ? `${on}/${radios.length} ${doing}` : 'no radio';
    el.title = (radios.map(r => `${radioName(r.name)}: ${STATE_WORD[r.state] || r.state}`).join('\n') || 'No radio') + (hint ? '\n' + hint : '');
    if (!labelsAsked) {
      labelsAsked = true;
      fetch('/api/labs/devices', { cache: 'no-store' }).then(r => (r.ok ? r.json() : null)).then(j => {
        const list = Array.isArray(j) ? j : j?.devices || [];
        labels = new Map(list.filter(d => d.label).map(d => [d.name, d.label]));
        for (const [e, args] of pills) radioPill(e, ...args);
      }).catch(() => {}); // on its own (not behind Labs): device names
    }
  }

  // ---------------------------------------------------------------- the alerts bell
  // A bell in the header with what deserves attention in the last 24 hours: aircraft and drone
  // emergencies, vessels in distress, collars in mortality mode, exposure above the limits, and
  // what the Planner saw. Its count is what came since this browser last opened it. Every
  // page's View menu adds one; it stays hidden where Labs does not answer (a tool on its own).
  // Once someone turns them on in the bell, what arrives in it also shows as browser notifications,
  // from every open Labs page. Pages open side by side all look: a notification tagged with its
  // alert replaces its twin, and the newest alert shown is shared.
  const ALERT_KINDS = 'aircraft.emergency,vessel.distress,drone.emergency,wildlife.mortality,exposure.high,' +
    'watch.appeared,watch.identified,watch.changed,watch.still,watch.quiet';
  const URGENT = /\.(emergency|distress|mortality|high)$/;
  const READ_KEY = 'diphy.alerts.read', NOTIFY_KEY = 'diphy.watch.notify', SEEN_KEY = 'diphy.watch.seen';
  const BELL = '<svg viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" ' +
    'stroke-linejoin="round"><path d="M6 16V11a6 6 0 0 1 12 0v5l2 2H4zM10 21h4"/></svg>';
  const SOURCE = { watch: 'Planner' };
  const sourceOf = v => SOURCE[v.source] || (v.source || '').replace(/^./, c => c.toUpperCase());
  const hrefOf = v => v.entity_id ? `/logbook/?id=${v.entity_id}` : v.source === 'watch' ? '/planner/' : '';
  const escHTML = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const since = t => {
    const s = (Date.now() - Date.parse(t)) / 1000;
    return !(s >= 0) ? '' : s < 60 ? 'just now' : s < 3600 ? `${s / 60 | 0}m ago` : s < 86400 ? `${s / 3600 | 0}h ago` : `${s / 86400 | 0}d ago`;
  };
  function notifyState() {
    if (!('Notification' in window)) return 'unsupported';
    if (!window.isSecureContext) return 'insecure';
    if (Notification.permission === 'denied') return 'blocked';
    return get(NOTIFY_KEY) === '1' && Notification.permission === 'granted' ? 'on' : 'off';
  }
  async function toggleNotify() {
    const st = notifyState();
    if (st === 'on') { set(NOTIFY_KEY, '0'); return; }
    if (st !== 'off') return;
    if (Notification.permission !== 'granted' && (await Notification.requestPermission()) !== 'granted') return;
    set(SEEN_KEY, new Date().toISOString()); // from now on, not what happened before
    set(NOTIFY_KEY, '1');
  }
  function notifyOf(list) { // newest first, as the bell has them
    if (notifyState() !== 'on') return;
    const seen = Date.parse(get(SEEN_KEY) || '');
    if (!seen) { set(SEEN_KEY, new Date().toISOString()); return; }
    const fresh = list.filter(v => Date.parse(v.time) > seen);
    if (!fresh.length) return;
    set(SEEN_KEY, fresh[0].time);
    const urgent = fresh.filter(v => URGENT.test(v.kind)), rest = fresh.filter(v => !URGENT.test(v.kind));
    for (const v of [...urgent, ...rest.slice(0, 5)].reverse()) { // a burst: every emergency and the latest few; the bell has them all
      const n = new Notification(`Diphy Labs ${sourceOf(v)}`.trim(), { body: v.summary || v.kind, tag: 'diphy-alert-' + v.id, icon: '/ui/favicon.png' });
      n.onclick = () => { window.focus(); const href = hrefOf(v); if (href) location.href = href; n.close(); };
    }
  }
  function alerts(o = {}) {
    const wrap = document.createElement('div');
    wrap.className = 'pop-wrap alerts-wrap';
    wrap.hidden = true; // until Labs answers
    wrap.innerHTML = `<button type="button" class="alerts-btn" aria-haspopup="dialog" aria-expanded="false" aria-label="Alerts"
        title="Alerts, last 24 hours${o.key ? ` (${o.key})` : ''}">${BELL}<span class="alerts-n" hidden></span></button>
      <div class="pop alerts-pop" role="dialog" aria-label="Alerts" hidden>
        <section><h2>Alerts <span class="h4-note">last 24 hours</span></h2><ul class="alerts-list"><li class="alerts-empty">Looking…</li></ul></section>
        <section class="alerts-foot"><a href="/planner/">Open the Planner</a><button type="button" class="alerts-notify" hidden></button></section>
      </div>`;
    const button = wrap.querySelector('.alerts-btn'), pop = wrap.querySelector('.alerts-pop'), badge = wrap.querySelector('.alerts-n');
    const ul = wrap.querySelector('.alerts-list'), notify = wrap.querySelector('.alerts-notify');
    let list = null, failed = false, lit = 0; // lit: what was unread when the bell was opened, still marked while it stays open
    const read = () => Date.parse(get(READ_KEY) || '') || 0;
    const render = () => {
      const r = read(), fresh = (list || []).filter(v => Date.parse(v.time) > r);
      badge.hidden = !fresh.length;
      badge.textContent = fresh.length > 9 ? '9+' : String(fresh.length);
      badge.classList.toggle('urgent', fresh.some(v => URGENT.test(v.kind)));
      button.setAttribute('aria-label', fresh.length ? `Alerts: ${fresh.length} new` : 'Alerts');
      const st = notifyState();
      notify.hidden = st === 'unsupported';
      notify.disabled = st === 'blocked' || st === 'insecure';
      notify.textContent = { on: 'Notifications on', off: 'Notify me', blocked: 'Notifications blocked', insecure: 'Notifications need https' }[st] || '';
      notify.title = { on: 'New alerts show as notifications while a Labs page is open in this browser. Click to stop.',
        off: 'Show new alerts as notifications while a Labs page is open in this browser',
        blocked: 'This browser blocks notifications from Labs: allow them in the site settings.',
        insecure: 'Browsers only notify from https addresses (or localhost).' }[st] || '';
      notify.setAttribute('aria-pressed', String(st === 'on'));
      if (pop.hidden) return;
      if (failed && !list) { ul.innerHTML = '<li class="alerts-empty">Could not load the alerts.</li>'; return; }
      if (!list) return;
      ul.innerHTML = list.map(v => {
        const k = v.kind.split('.').pop(), href = hrefOf(v), s = escHTML(v.summary || v.kind);
        return `<li class="${Date.parse(v.time) > lit ? 'new' : ''}"><i class="k k-${escHTML(k)}" aria-hidden="true"></i>
          <span class="s">${href ? `<a href="${href}">${s}</a>` : s}</span>
          <time class="t" datetime="${escHTML(v.time)}" title="${escHTML(new Date(v.time).toLocaleString())}">${since(v.time)}</time>
          <span class="f">${escHTML(sourceOf(v))}</span></li>`;
      }).join('') || '<li class="alerts-empty">Nothing unusual in the last 24 hours.</li>';
    };
    const load = async () => {
      try {
        const r = await fetch(`/api/labs/events?limit=40&since=24h&kinds=${encodeURIComponent(ALERT_KINDS)}`, { cache: 'no-store' });
        if (!r.ok) throw new Error(r.status);
        list = (await r.json()).events || [];
        failed = false;
        wrap.hidden = false;
      } catch { failed = true; /* Labs not reachable: next time */ }
      if (!pop.hidden && list?.length) set(READ_KEY, list[0].time); // open: what arrives is seen
      render();
      if (!failed) notifyOf(list);
    };
    const setOpen = on => {
      pop.hidden = !on; button.setAttribute('aria-expanded', String(on));
      if (!on) { render(); return; }
      lit = read();
      if (list?.length) set(READ_KEY, list[0].time);
      render();
      pop.style.transform = '';
      const r = pop.getBoundingClientRect(); // keep it on screen
      const shift = r.right > innerWidth - 8 ? innerWidth - 8 - r.right : r.left < 8 ? 8 - r.left : 0;
      if (shift) pop.style.transform = `translateX(${shift}px)`;
      pop.querySelector('a, button')?.focus();
      load();
    };
    button.addEventListener('click', () => setOpen(pop.hidden));
    notify.addEventListener('click', async () => { await toggleNotify(); render(); });
    document.addEventListener('mousedown', e => { if (!pop.hidden && !wrap.contains(e.target)) setOpen(false); });
    pop.addEventListener('keydown', e => { if (e.key === 'Escape') { setOpen(false); button.focus(); } });
    addEventListener('storage', e => { if (e.key === READ_KEY || e.key === NOTIFY_KEY) render(); }); // opened, or turned on, on another page
    if (o.mount) o.mount.replaceWith(wrap);
    load();
    setInterval(load, 20000);
    return { wrap, button, pop, setOpen };
  }

  // ---------------------------------------------------------------- ⌘K / Ctrl+K: ask the Assistant
  // On every page, ⌘K (Ctrl+K off a Mac) opens a question to the Assistant over the page (ui/ask.js,
  // loaded the first time), and closes it again. It works while typing in a field too, and keeps
  // the browser's own search from opening. On the Assistant's own page it goes to its question
  // field ([data-ask-here]) instead.
  const askKey = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K';
  let askLoad = null;
  function ask() {
    const here = document.querySelector('[data-ask-here]');
    if (here) { here.focus(); return; }
    askLoad ||= new Promise((ok, bad) => {
      if (window.Ask) return ok();
      const s = document.createElement('script');
      s.src = '/ui/ask.js'; s.onload = ok; s.onerror = () => { askLoad = null; bad(); };
      document.head.append(s);
    });
    askLoad.then(() => window.Ask.open(), () => {});
  }
  addEventListener('keydown', e => {
    if ((e.key !== 'k' && e.key !== 'K') || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey || e.defaultPrevented || e.isComposing) return;
    e.preventDefault();
    if (document.querySelector('.howto:not([hidden])')) return;
    if (document.querySelector('.ask-modal:not([hidden])')) window.Ask?.close();
    else ask();
  });

  // ---------------------------------------------------------------- R: the radios
  // On every page, R opens the radios menu over the page (ui/radios.js, loaded the first time):
  // which tool uses each radio, to change it from wherever one is. A tool's own radios pill
  // stays for the radios it has connected. o.want: the tool to propose on every radio.
  let radiosLoad = null;
  function radios(o) {
    radiosLoad ||= new Promise((ok, bad) => {
      if (window.Radios) return ok();
      const s = document.createElement('script');
      s.src = '/ui/radios.js'; s.onload = ok; s.onerror = () => { radiosLoad = null; bad(); };
      document.head.append(s);
    });
    return radiosLoad.then(() => o ? window.Radios.open(o) : window.Radios.toggle(), () => {});
  }
  addEventListener('keydown', e => {
    if ((e.key !== 'r' && e.key !== 'R') || e.ctrlKey || e.metaKey || e.altKey || e.defaultPrevented || e.isComposing) return;
    if (e.target.closest?.('input, textarea, select, [contenteditable=""], [contenteditable="true"]')) return;
    if (document.querySelector('.howto:not([hidden]), .ask-modal:not([hidden])')) return;
    e.preventDefault();
    radios();
  });

  // The credit in the corner of a Leaflet map: Leaflet, with the Earth in place of the flag it adds by default.
  const mapCredit = map => map.attributionControl.setPrefix('<a href="https://leafletjs.com" title="Leaflet, the library that draws this map"><img src="/ui/earth.png" width="14" height="14" alt="" style="vertical-align:-3px;margin-right:3px">Leaflet</a>');

  window.Diphy = { THEME_KEY, THEMES, storedTheme, currentTheme, setTheme, onTheme, ask, askKey, radios,
    PALETTES, palette, setPalette, onPalette, colormap, gradient, view, signedIn, signOut, ICONS, iconSVG, toolState, xpTag, radioPill, radioName, alerts, mapCredit };
})();
